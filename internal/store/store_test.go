package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/close2/rahmen-chat/internal/prompt"
)

var (
	ctx    = context.Background()
	master = bytes.Repeat([]byte{7}, 32)
)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir, master)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func teacher(t *testing.T, s *Store, email string) Teacher {
	t.Helper()
	v, err := s.EnsureTeacher(ctx, email)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAPIKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "with space & ?")
	s := open(t, dir)
	a := teacher(t, s, "A@example.org")
	if again := teacher(t, s, " a@example.org"); again.ID != a.ID {
		t.Error("same address created a second teacher")
	}
	if err := s.SaveProvider(ctx, a, "sk-secret-value"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveProvider(ctx, a, ""); err != nil {
		t.Fatal(err)
	}
	if key, err := s.APIKey(ctx, a.ID); key != "sk-secret-value" || err != nil {
		t.Errorf("key %q, err %v", key, err)
	}

	backup := filepath.Join(t.TempDir(), "copy.db")
	if err := s.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(backup)
	if len(data) == 0 || bytes.Contains(data, []byte("sk-secret-value")) {
		t.Error("backup is empty or contains the key in clear text")
	}
	if fi, _ := os.Stat(backup); fi.Mode().Perm() != 0o600 {
		t.Errorf("backup has mode %v", fi.Mode())
	}
	if err := s.Backup(ctx, backup); err == nil {
		t.Error("backup overwrote a file")
	}

	a.Provider, a.BaseURL = "openai", "https://other.example/v1"
	if err := s.SaveProvider(ctx, a, ""); err != nil {
		t.Fatal(err)
	}
	if key, _ := s.APIKey(ctx, a.ID); key != "" {
		t.Error("key was kept for a different provider")
	}
}

func TestTeachersAreSeparate(t *testing.T) {
	s := open(t, t.TempDir())
	a, b := teacher(t, s, "a@example.org"), teacher(t, s, "b@example.org")
	img, err := s.AddImage(ctx, a.ID, Image{"image/png", []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.AddBot(ctx, a.ID, Bot{Bot: prompt.Bot{Title: "T"}, Avatar: img})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Bot(ctx, a.ID, id); err != nil || got.Title != "T" || got.Avatar != img {
		t.Errorf("own bot: %+v, %v", got, err)
	}
	if _, err := s.Bot(ctx, b.ID, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("other teacher's bot: %v", err)
	}
	if _, err := s.Image(ctx, b.ID, img); !errors.Is(err, ErrNotFound) {
		t.Errorf("other teacher's image: %v", err)
	}
	if bots, _ := s.Bots(ctx, b.ID); len(bots) != 0 {
		t.Errorf("other teacher sees %d bots", len(bots))
	}
}

func TestReopen(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id := teacher(t, s, "a@example.org").ID
	s.Close()
	if s = open(t, dir); teacher(t, s, "a@example.org").ID != id {
		t.Error("data lost after reopening")
	}
}
