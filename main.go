// Command rahmen-chat serves role-play chatbots for language classes.
//
//	rahmen-chat                          run the server
//	rahmen-chat backup FILE              copy the database while the server runs
//	rahmen-chat import-bots FILE EMAIL   add bots from a JSON file to a teacher
//
// Settings are environment variables; see docs/deployment.md.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/close2/rahmen-chat/internal/store"
	"github.com/close2/rahmen-chat/internal/web"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "rahmen-chat:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	switch {
	case command == "" && len(args) == 0:
	case command == "backup" && len(args) == 2:
	case command == "import-bots" && len(args) == 3:
	default:
		return errors.New("usage: rahmen-chat [backup FILE | import-bots FILE EMAIL]")
	}

	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()

	switch command {
	case "backup":
		return st.Backup(ctx, args[1])
	case "import-bots":
		return importBots(ctx, st, args[1], args[2])
	}
	return serve(ctx, st)
}

func openStore() (*store.Store, error) {
	dir, err := required("DATA_DIR")
	if err != nil {
		return nil, err
	}
	file, err := required("MASTER_KEY_FILE")
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(text)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("MASTER_KEY_FILE must contain 32 random bytes in base64 (create it with: openssl rand -base64 32)")
	}
	return store.Open(dir, key)
}

func required(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("%s is not set", name)
	}
	return v, nil
}

func serve(ctx context.Context, st *store.Store) error {
	addr, err := required("LISTEN_ADDR")
	if err != nil {
		return err
	}
	dev := os.Getenv("DEV_TEACHER_EMAIL")
	if dev == "" {
		return errors.New("DEV_TEACHER_EMAIL is not set; the Cloudflare login does not exist yet, so this version only runs locally")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if !ln.Addr().(*net.TCPAddr).IP.IsLoopback() {
		ln.Close()
		return errors.New("DEV_TEACHER_EMAIL switches off the login, so LISTEN_ADDR must be a local address such as 127.0.0.1:8080")
	}

	cfg := web.Config{DevTeacher: dev}
	for _, h := range strings.Split(os.Getenv("ALLOWED_LLM_HOSTS"), ",") {
		if h = strings.TrimSpace(h); h != "" {
			cfg.AllowedLLMHosts = append(cfg.AllowedLLMHosts, h)
		}
	}
	site, err := web.New(cfg, st)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           site.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	slog.Info("running", "address", ln.Addr().String())
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	slog.Info("stopping")
	// Replies in progress get a moment to finish.
	wait, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(wait); err != nil {
		return srv.Close()
	}
	return nil
}

func importBots(ctx context.Context, st *store.Store, file, email string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var bots []struct {
		store.Bot
		AvatarFile    string `json:"avatar"`
		ThumbnailFile string `json:"thumbnail"`
	}
	if err := json.Unmarshal(data, &bots); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	t, err := st.EnsureTeacher(ctx, email)
	if err != nil {
		return err
	}
	addImage := func(name string) (string, error) {
		if name == "" {
			return "", nil
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "images", filepath.Base(name)))
		if err != nil {
			return "", err
		}
		kind := http.DetectContentType(data)
		if kind != "image/png" && kind != "image/jpeg" {
			return "", fmt.Errorf("%s is neither PNG nor JPEG", name)
		}
		return st.AddImage(ctx, t.ID, store.Image{Type: kind, Data: data})
	}
	// The newest bot is listed first, so add them in reverse order.
	for i := len(bots) - 1; i >= 0; i-- {
		b := bots[i]
		if b.Avatar, err = addImage(b.AvatarFile); err != nil {
			return err
		}
		if b.Thumbnail, err = addImage(b.ThumbnailFile); err != nil {
			return err
		}
		if _, err := st.AddBot(ctx, t.ID, b.Bot); err != nil {
			return err
		}
		fmt.Println("added:", b.Title)
	}
	return nil
}
