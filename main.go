// Command rahmen-chat serves role-play chatbots for language classes.
//
//	rahmen-chat                          run the server
//	rahmen-chat backup FILE              copy the database while the server runs
//	rahmen-chat import-bots FILE EMAIL   add bots from a JSON file to a teacher
//	rahmen-chat version                  show the version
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
	_ "time/tzdata" // for TZ on systems without time zone files

	"github.com/close2/rahmen-chat/internal/access"
	"github.com/close2/rahmen-chat/internal/store"
	"github.com/close2/rahmen-chat/internal/web"
)

// version is set by build-release.sh.
var version = "development"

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
	case command == "version" && len(args) == 1:
		fmt.Println(version)
		return nil
	default:
		return errors.New("usage: rahmen-chat [backup FILE | import-bots FILE EMAIL | version]")
	}

	open := store.Open
	if command == "backup" {
		open = store.OpenForBackup
	}
	st, err := openStore(open)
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

func openStore(open func(string, []byte) (*store.Store, error)) (*store.Store, error) {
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
	return open(dir, key)
}

func required(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("%s is not set", name)
	}
	return v, nil
}

func serve(ctx context.Context, st *store.Store) error {
	// The times on the teachers' pages.
	zone := os.Getenv("TZ")
	if zone == "" {
		zone = "Europe/Paris"
	}
	local, err := time.LoadLocation(zone)
	if err != nil {
		return fmt.Errorf("TZ: %w", err)
	}
	time.Local = local

	addr, err := required("LISTEN_ADDR")
	if err != nil {
		return err
	}
	cfg := web.Config{DevTeacher: os.Getenv("DEV_TEACHER_EMAIL")}
	if cfg.DevTeacher == "" {
		var team, audience string
		for name, v := range map[string]*string{
			"TEACHER_HOST": &cfg.TeacherHost, "STUDENT_HOST": &cfg.StudentHost,
			"ACCESS_TEAM_DOMAIN": &team, "ACCESS_AUD": &audience,
		} {
			if *v, err = required(name); err != nil {
				return err
			}
		}
		if strings.EqualFold(cfg.TeacherHost, cfg.StudentHost) {
			return errors.New("TEACHER_HOST and STUDENT_HOST must differ")
		}
		cfg.Access = access.New(team, audience)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if cfg.DevTeacher != "" && !ln.Addr().(*net.TCPAddr).IP.IsLoopback() {
		ln.Close()
		return errors.New("DEV_TEACHER_EMAIL switches off the login, so LISTEN_ADDR must be a local address such as 127.0.0.1:8080")
	}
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
	srv.RegisterOnShutdown(site.Stop)
	go cleanUp(ctx, st)
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	slog.Info("running", "version", version, "address", ln.Addr().String())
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
	site.Wait()
	return nil
}

// cleanUp deletes chats that have passed their teacher's retention period.
func cleanUp(ctx context.Context, st *store.Store) {
	for {
		if n, err := st.DeleteExpired(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("deleting old chats", "err", err)
		} else if n > 0 {
			slog.Info("old chats deleted", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(12 * time.Hour):
		}
	}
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
	readImage := func(name string) (*store.Image, error) {
		if name == "" {
			return nil, nil
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "images", filepath.Base(name)))
		if err != nil {
			return nil, err
		}
		kind := http.DetectContentType(data)
		if kind != "image/png" && kind != "image/jpeg" {
			return nil, fmt.Errorf("%s is neither PNG nor JPEG", name)
		}
		return &store.Image{Type: kind, Data: data}, nil
	}
	// The newest bot is listed first, so add them in reverse order.
	for i := len(bots) - 1; i >= 0; i-- {
		b := bots[i]
		avatar, err := readImage(b.AvatarFile)
		if err != nil {
			return err
		}
		thumbnail, err := readImage(b.ThumbnailFile)
		if err != nil {
			return err
		}
		if _, err := st.SaveBot(ctx, t.ID, b.Bot, avatar, thumbnail); err != nil {
			return err
		}
		fmt.Println("added:", b.Title)
	}
	return nil
}
