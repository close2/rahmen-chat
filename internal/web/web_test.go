package web

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/close2/rahmen-chat/internal/access"
	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/prompt"
	"github.com/close2/rahmen-chat/internal/store"
)

type fakeLLM struct {
	mu      sync.Mutex
	got     llm.Request
	calls   int
	err     error
	verdict string
}

func (f *fakeLLM) Stream(_ context.Context, r llm.Request, onText func(string) error) (llm.Result, error) {
	if r.Schema != nil { // the check of a student message
		return llm.Result{Text: `{"reason":"Injure","verdict":"` + f.verdict + `"}`}, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = r
	f.calls++
	if f.err == nil && onText != nil {
		onText("Guten ")
		onText("Tag\n\nDu")
	}
	return llm.Result{Text: "Guten Tag\n\nDu"}, f.err
}

func setup(t *testing.T) (*httptest.Server, *Server, *fakeLLM) {
	t.Helper()
	st, err := store.Open(t.TempDir(), bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{DevTeacher: "a@example.org", AllowedLLMHosts: []string{"api.mistral.ai", "http://localhost:11434"}}, st)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeLLM{}
	s.newClient = func(store.Teacher, string) llm.Client { return fake }
	me, err := st.EnsureTeacher(t.Context(), "a@example.org")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := st.EnsureTeacher(t.Context(), "b@example.org")
	bot := store.Bot{Bot: prompt.Bot{Title: "<b>Tell</b>", AIName: "KI", Instructions: "I", Language: "de", Welcome: "Grüezi!"}, Voice: "male"}
	for _, id := range []int64{me.ID, other.ID} { // bots 1 and 2
		if _, err := st.SaveBot(t.Context(), id, bot, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); st.Close() })
	return srv, s, fake
}

func do(t *testing.T, method, url, contentType, body string, change ...func(*http.Request)) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	for _, f := range change {
		f(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

const formType = "application/x-www-form-urlencoded"

func saveKey(t *testing.T, base string) {
	t.Helper()
	form := url.Values{"provider": {"anthropic"}, "api_key": {"sk-very-secret"}, "chat_model": {"m"}, "check_model": {"c"}}
	if code, body := do(t, "POST", base+"/settings", formType, form.Encode()); code != 200 || strings.Contains(body, "sk-very-secret") {
		t.Fatalf("saving the key: %d, or the key is shown", code)
	}
}

func TestPages(t *testing.T) {
	srv, _, _ := setup(t)
	for path, want := range map[string]int{
		"/": 200, "/?q=tell&sort=title": 200, "/bots/new": 200, "/bots/1/edit": 200, "/bots/2/edit": 404, "/bots/x/edit": 404, "/settings": 200, "/sessions": 200, "/bots/1/launch": 200, "/bots/2/launch": 404, "/sessions/1": 404, "/s/none": 404,
		"/images/none": 404, "/healthz": 200, "/static/chat.js": 200, "/static/app.webmanifest": 200, "/static/icon-192.png": 200, "/static/icon-maskable.png": 200, "/nothing": 404,
	} {
		code, body := do(t, "GET", srv.URL+path, "", "")
		if code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
		if strings.Contains(body, "<b>Tell</b>") {
			t.Errorf("%s: title is not escaped", path)
		}
	}
}

func TestChat(t *testing.T) {
	srv, _, fake := setup(t)
	const hello = `{"bot":{"welcome":"Grüezi!"},"messages":[{"role":"user","text":"Hallo"}]}`
	if _, body := do(t, "POST", srv.URL+"/preview", "application/json", hello); !strings.Contains(body, "event: error") {
		t.Errorf("without a key: %s", body)
	}
	saveKey(t, srv.URL)
	_, body := do(t, "POST", srv.URL+"/preview", "application/json", hello)
	if want := "event: text\ndata: \"Guten \"\n\nevent: text\ndata: \"Tag\\n\\nDu\"\n\nevent: done\ndata: \"\"\n\n"; body != want {
		t.Errorf("got %q", body)
	}
	if fake.got.Model != "m" || !strings.Contains(fake.got.System, "Grüezi!") || len(fake.got.Messages) != 1 {
		t.Errorf("request %+v", fake.got)
	}
	for _, bad := range []string{
		`{`, `{"messages":[]}`, `{"messages":[{"role":"system","text":"x"}]}`, `{"messages":[{"role":"user","text":" "}]}`,
		`{"messages":[{"role":"user","text":"a"},{"role":"assistant","text":"b"}]}`,
		`{"messages":[{"role":"user","text":"` + strings.Repeat("ä", maxMessage+1) + `"}]}`,
	} {
		if code, _ := do(t, "POST", srv.URL+"/preview", "application/json", bad); code != 400 {
			t.Errorf("%.60s: %d", bad, code)
		}
	}
}

func TestEveryProviderErrorHasAText(t *testing.T) {
	_, s, _ := setup(t)
	for _, k := range []llm.Kind{llm.KindAuth, llm.KindBilling, llm.KindModel, llm.KindRateLimit, llm.KindRefused, llm.KindRequest, llm.KindUnavailable} {
		if s.explain(&llm.Error{Kind: k}) == "" {
			t.Errorf("no text for %s", k)
		}
	}
}

func TestForeignRequestsAreRejected(t *testing.T) {
	srv, _, _ := setup(t)
	if code, _ := do(t, "POST", srv.URL+"/settings", formType, "provider=anthropic", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); code != 403 {
		t.Errorf("post from another website: %d", code)
	}
	if code, _ := do(t, "GET", srv.URL+"/", "", "", func(r *http.Request) { r.Host = "evil.example" }); code != 421 {
		t.Errorf("foreign host name: %d", code)
	}
}

func TestAllowedAddresses(t *testing.T) {
	_, s, _ := setup(t)
	for base, want := range map[string]bool{
		"https://api.mistral.ai/v1": true, "http://localhost:11434/v1": true,
		"http://api.mistral.ai/v1": false, "https://localhost:11434/v1": false, "https://evil.example/v1": false,
		"https://api.mistral.ai@evil.example/v1": false, "https://api.mistral.ai:444/v1": false, "": false, "file:///etc/passwd": false,
	} {
		if s.allowed(base) != want {
			t.Errorf("%q: want %v", base, want)
		}
	}
}

func botForm(t *testing.T, avatar []byte, change map[string]string) (contentType, body string) {
	t.Helper()
	fields := map[string]string{"title": "Neu", "instructions": "L'IA est Paul.\r\nSuite", "rules": "- A2", "ai_name": "Paul",
		"welcome": "Hallo!", "language": "de", "voice": "male", "level": "Seconde", "subject": "Allemand", "description": "Parle."}
	for k, v := range change {
		fields[k] = v
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	if avatar != nil {
		f, _ := w.CreateFormFile("avatar", "a.png")
		f.Write(avatar)
	}
	w.Close()
	return w.FormDataContentType(), b.String()
}

func TestEditor(t *testing.T) {
	srv, s, _ := setup(t)
	me, _ := s.store.EnsureTeacher(t.Context(), "a@example.org")
	var picture bytes.Buffer
	big := image.NewNRGBA(image.Rect(0, 0, 1600, 400))
	big.Set(0, 0, color.Black)
	png.Encode(&picture, big)

	kind, body := botForm(t, picture.Bytes(), nil)
	if code, _ := do(t, "POST", srv.URL+"/bots", kind, body); code != 200 { // after the redirect
		t.Fatalf("create: %d", code)
	}
	b, err := s.store.Bot(t.Context(), me.ID, 3)
	if err != nil || b.Instructions != "L'IA est Paul.\nSuite" || b.Voice != "male" {
		t.Fatalf("stored %+v, %v", b, err)
	}
	img, err := s.store.Image(t.Context(), me.ID, b.Avatar)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(img.Data))
	if err != nil || format != "jpeg" || cfg.Width != 800 || cfg.Height != 200 {
		t.Errorf("stored image: %s %dx%d %v", format, cfg.Width, cfg.Height, err)
	}

	kind, body = botForm(t, nil, map[string]string{"title": "Anders"})
	do(t, "POST", srv.URL+"/bots/3", kind, body)
	if c, _ := s.store.Bot(t.Context(), me.ID, 3); c.Title != "Anders" || c.Avatar != b.Avatar {
		t.Errorf("after the change: %+v", c)
	}
	for name, c := range map[string]struct {
		avatar []byte
		change map[string]string
	}{
		"no title": {nil, map[string]string{"title": " "}}, "too long": {nil, map[string]string{"rules": strings.Repeat("x", 9000)}},
		"language": {nil, map[string]string{"language": "xx"}}, "not an image": {[]byte("<svg onload=alert(1)>"), nil},
	} {
		kind, body = botForm(t, c.avatar, c.change)
		if code, _ := do(t, "POST", srv.URL+"/bots/3", kind, body); code != 422 {
			t.Errorf("%s: %d", name, code)
		}
	}
	kind, body = botForm(t, nil, nil)
	if code, _ := do(t, "POST", srv.URL+"/bots/2", kind, body); code != 404 {
		t.Errorf("saving another teacher's bot: %d", code)
	}

	do(t, "POST", srv.URL+"/bots/3/duplicate", formType, "")
	if c, err := s.store.Bot(t.Context(), me.ID, 4); err != nil || c.Title != "Anders (copie)" || c.Avatar != b.Avatar {
		t.Errorf("copy: %+v, %v", c, err)
	}
	do(t, "POST", srv.URL+"/bots/3/delete", formType, "")
	if bots, _ := s.store.Bots(t.Context(), me.ID); len(bots) != 2 {
		t.Errorf("%d bots after deleting", len(bots))
	}
	if code, _ := do(t, "POST", srv.URL+"/bots/2/delete", formType, ""); code != 404 {
		t.Errorf("deleting another teacher's bot: %d", code)
	}
}

func TestHosts(t *testing.T) {
	_, s, _ := setup(t)
	s.cfg = Config{TeacherHost: "prof.example.org", StudentHost: "chat.example.org", Access: access.New("team.example", "aud")}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	for _, c := range []struct {
		host, path string
		want       int
	}{
		{"prof.example.org", "/", 403}, // no login token
		{"prof.example.org", "/settings", 403},
		{"prof.example.org", "/static/style.css", 200},
		{"chat.example.org", "/", 404},
		{"chat.example.org", "/settings", 404},
		{"chat.example.org", "/sessions", 404},
		{"chat.example.org", "/bots/1/edit", 404},
		{"localhost", "/", 421},
		{"evil.example", "/", 421},
		{"127.0.0.1:1", "/healthz", 200},
	} {
		if code, _ := do(t, "GET", srv.URL+c.path, "", "", func(r *http.Request) { r.Host = c.host }); code != c.want {
			t.Errorf("%s%s: %d, want %d", c.host, c.path, code, c.want)
		}
	}
}
