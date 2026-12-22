// Package web serves the pages.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/close2/rahmen-chat/internal/access"
	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/prompt"
	"github.com/close2/rahmen-chat/internal/store"
)

//go:embed templates static fr.json
var files embed.FS

const (
	maxMessage  = 2000 // characters in one student message
	maxMessages = 200  // messages in one conversation
	replyTokens = 4000 // includes the model's hidden reasoning
	chatEffort  = "low"
)

type Config struct {
	// TeacherHost and StudentHost are the public host names. The teacher
	// pages exist only on the first, protected by Access.
	TeacherHost string
	StudentHost string
	Access      *access.Verifier
	// DevTeacher, if set, replaces all of the above: every visitor on this
	// machine is logged in as this teacher.
	DevTeacher string
	// AllowedLLMHosts are the servers teachers may enter for
	// OpenAI-compatible providers, as host or host:port. A leading "http://"
	// permits unencrypted access, for a model on the same network.
	AllowedLLMHosts []string
}

type Server struct {
	cfg   Config
	store *store.Store
	texts map[string]string
	pages map[string]*template.Template
	// newClient is replaced in tests.
	newClient func(t store.Teacher, key string) llm.Client
}

func New(cfg Config, st *store.Store) (*Server, error) {
	s := &Server{cfg: cfg, store: st, pages: map[string]*template.Template{}, newClient: newClient}
	data, err := files.ReadFile("fr.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.texts); err != nil {
		return nil, fmt.Errorf("fr.json: %w", err)
	}
	for _, name := range []string{"bots", "editor", "settings", "error", "student"} {
		t, err := template.New("layout.html").Funcs(template.FuncMap{"t": s.text, "logout": func() bool { return s.cfg.DevTeacher == "" }}).
			ParseFS(files, "templates/layout.html", "templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		s.pages[name] = t
	}
	return s, nil
}

func newClient(t store.Teacher, key string) llm.Client {
	if t.Provider == "openai" {
		return llm.OpenAICompatible{Key: key, BaseURL: t.BaseURL}
	}
	return llm.Anthropic{Key: key}
}

// text fails on unknown keys, so a missing text is noticed by the tests.
func (s *Server) text(key string) (string, error) {
	v, ok := s.texts[key]
	if !ok {
		return "", fmt.Errorf("no text for %q", key)
	}
	return v, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(files, "static")
	serveStatic := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.Handle("GET /static/", serveStatic)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.fail(w, http.StatusNotFound, "error.notfound") })

	// The student host has its own routes, so teacher pages cannot leak there.
	students := http.NewServeMux()
	students.Handle("GET /static/", serveStatic)
	students.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if err := s.render(w, http.StatusNotFound, "student", map[string]any{"Title": "student.title"}); err != nil {
			slog.Error("student page", "err", err)
		}
	})
	byHost := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case s.cfg.DevTeacher != "" && isLocal(r.Host), s.cfg.DevTeacher == "" && sameHost(r.Host, s.cfg.TeacherHost):
			mux.ServeHTTP(w, r)
		case s.cfg.DevTeacher == "" && sameHost(r.Host, s.cfg.StudentHost):
			students.ServeHTTP(w, r)
		default:
			http.Error(w, "unknown host name", http.StatusMisdirectedRequest)
		}
	})
	mux.HandleFunc("GET /{$}", s.teacher(s.showBots))
	mux.HandleFunc("GET /bots/new", s.teacher(s.newBot))
	mux.HandleFunc("POST /bots", s.teacher(s.saveBot))
	mux.HandleFunc("GET /bots/{id}/edit", s.teacher(s.editBot))
	mux.HandleFunc("POST /bots/{id}", s.teacher(s.saveBot))
	mux.HandleFunc("POST /bots/{id}/duplicate", s.teacher(s.duplicateBot))
	mux.HandleFunc("POST /bots/{id}/delete", s.teacher(s.deleteBot))
	mux.HandleFunc("POST /preview", s.teacher(s.preview))
	mux.HandleFunc("GET /images/{id}", s.teacher(s.showImage))
	mux.HandleFunc("GET /settings", s.teacher(s.showSettings))
	mux.HandleFunc("POST /settings", s.teacher(s.saveSettings))
	mux.HandleFunc("POST /settings/test", s.teacher(s.testSettings))

	outer := http.NewServeMux()
	outer.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.store.Ping(r.Context()); err != nil {
			http.Error(w, "database not usable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	// Rejects form posts and scripts coming from other websites.
	outer.Handle("/", http.NewCrossOriginProtection().Handler(byHost))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		outer.ServeHTTP(w, r)
	})
}

type handler func(w http.ResponseWriter, r *http.Request, t store.Teacher) error

// teacher identifies the teacher and turns errors into pages.
func (s *Server) teacher(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		email := s.cfg.DevTeacher
		if email == "" {
			var err error
			if email, err = s.cfg.Access.Email(r); err != nil {
				if !errors.Is(err, access.ErrInvalid) {
					slog.Error("login check failed", "err", err)
				}
				s.fail(w, http.StatusForbidden, "error.forbidden")
				return
			}
		}
		t, err := s.store.EnsureTeacher(r.Context(), email)
		if err == nil {
			err = next(w, r, t)
		}
		var tooLarge *http.MaxBytesError
		switch {
		case err == nil:
		case errors.Is(err, store.ErrNotFound):
			s.fail(w, http.StatusNotFound, "error.notfound")
		case errors.Is(err, errBadRequest), errors.As(err, &tooLarge):
			s.fail(w, http.StatusBadRequest, "error.request")
		case r.Context().Err() != nil: // the browser went away
		default:
			slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
			s.fail(w, http.StatusInternalServerError, "error.internal")
		}
	}
}

var errBadRequest = errors.New("bad request")

func hostName(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

func sameHost(hostport, name string) bool {
	return name != "" && strings.EqualFold(hostName(hostport), name)
}

// isLocal protects the login-free development mode: other websites cannot
// reach it through a manipulated DNS entry, because their name is not local.
func isLocal(hostport string) bool {
	host := hostName(hostport)
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func (s *Server) render(w http.ResponseWriter, status int, page string, data map[string]any) error {
	var b bytes.Buffer
	if err := s.pages[page].Execute(&b, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := b.WriteTo(w)
	return err
}

func (s *Server) fail(w http.ResponseWriter, status int, key string) {
	if err := s.render(w, status, "error", map[string]any{"Title": "error.title", "Key": key}); err != nil {
		slog.Error("error page", "err", err)
	}
}

func (s *Server) bot(r *http.Request, t store.Teacher) (store.Bot, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return store.Bot{}, store.ErrNotFound
	}
	return s.store.Bot(r.Context(), t.ID, id)
}

func (s *Server) showImage(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	img, err := s.store.Image(r.Context(), t.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", img.Type)
	// The address of an image never gets different content.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, err = w.Write(img.Data)
	return err
}

// reply streams the bot's answer to the last message.
func (s *Server) reply(w http.ResponseWriter, r *http.Request, t store.Teacher, b prompt.Bot, messages []llm.Message) error {
	send := startEvents(w)
	client, err := s.client(r.Context(), t)
	if err == nil {
		_, err = client.Stream(r.Context(), llm.Request{
			Model: t.ChatModel, Effort: chatEffort, MaxTokens: replyTokens,
			System: prompt.System(b), Messages: messages,
		}, func(text string) error { return send("text", text) })
	}
	if r.Context().Err() != nil {
		return nil
	}
	if err != nil {
		return send("error", s.explain(err))
	}
	return send("done", "")
}

func validConversation(messages []llm.Message) bool {
	if len(messages)%2 == 0 || len(messages) > maxMessages {
		return false
	}
	for i, m := range messages {
		role, limit := llm.User, maxMessage
		if i%2 == 1 {
			role, limit = llm.Assistant, 4*replyTokens
		}
		if m.Role != role || strings.TrimSpace(m.Text) == "" || utf8.RuneCountInString(m.Text) > limit {
			return false
		}
	}
	return true
}

func (s *Server) client(ctx context.Context, t store.Teacher) (llm.Client, error) {
	key, err := s.store.APIKey(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, &llm.Error{Kind: llm.KindAuth, Detail: "no key stored"}
	}
	if t.Provider == "openai" && !s.allowed(t.BaseURL) {
		return nil, &llm.Error{Kind: llm.KindRequest, Detail: "provider address not allowed"}
	}
	return s.newClient(t, key), nil
}

// explain describes an error for the teacher.
func (s *Server) explain(err error) string {
	var e *llm.Error
	if !errors.As(err, &e) {
		slog.Error("chat failed", "err", err)
		return s.texts["error.internal"]
	}
	slog.Warn("provider error", "kind", e.Kind, "status", e.Status)
	return s.texts["llm."+string(e.Kind)]
}

// startEvents begins a stream of server-sent events with JSON strings as data.
func startEvents(w http.ResponseWriter) func(event, data string) error {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	return func(event, data string) error {
		encoded, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, encoded); err != nil {
			return err
		}
		return rc.Flush()
	}
}

func (s *Server) showSettings(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.settingsPage(w, http.StatusOK, t, "", false)
}

func (s *Server) settingsPage(w http.ResponseWriter, status int, t store.Teacher, notice string, ok bool) error {
	return s.render(w, status, "settings", map[string]any{"Title": "settings.title", "Teacher": t, "Notice": notice, "OK": ok, "Hosts": s.cfg.AllowedLLMHosts})
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		return errBadRequest
	}
	field := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	t.Provider, t.ChatModel, t.CheckModel = field("provider"), field("chat_model"), field("check_model")
	t.BaseURL = ""
	switch t.Provider {
	case "anthropic":
	case "openai":
		t.BaseURL = strings.TrimRight(field("base_url"), "/")
		if !s.allowed(t.BaseURL) {
			return s.settingsPage(w, http.StatusUnprocessableEntity, t, s.texts["settings.address_not_allowed"], false)
		}
	default:
		return errBadRequest
	}
	if t.ChatModel == "" || t.CheckModel == "" {
		return s.settingsPage(w, http.StatusUnprocessableEntity, t, s.texts["settings.model_missing"], false)
	}
	if err := s.store.SaveProvider(r.Context(), t, field("api_key")); err != nil {
		return err
	}
	t, err := s.store.EnsureTeacher(r.Context(), t.Email)
	if err != nil {
		return err
	}
	return s.settingsPage(w, http.StatusOK, t, s.texts["settings.saved"], true)
}

// testSettings makes one tiny request with each stored model.
func (s *Server) testSettings(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	client, err := s.client(ctx, t)
	for _, model := range slices.Compact([]string{t.ChatModel, t.CheckModel}) {
		if err != nil {
			break
		}
		_, err = client.Stream(ctx, llm.Request{
			Model: model, Effort: "low", MaxTokens: 500, System: "Answer with one word.",
			Messages: []llm.Message{{Role: llm.User, Text: "Hallo"}},
		}, nil)
	}
	if err != nil {
		notice := s.explain(err)
		var e *llm.Error
		if errors.As(err, &e) && e.Detail != "" {
			notice += " (" + e.Detail + ")"
		}
		return s.settingsPage(w, http.StatusOK, t, notice, false)
	}
	return s.settingsPage(w, http.StatusOK, t, s.texts["settings.test_ok"], true)
}

// allowed reports whether the server may contact this provider address.
func (s *Server) allowed(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return slices.Contains(s.cfg.AllowedLLMHosts, u.Host)
	case "http":
		return slices.Contains(s.cfg.AllowedLLMHosts, "http://"+u.Host)
	}
	return false
}
