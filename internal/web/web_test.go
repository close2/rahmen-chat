package web

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/prompt"
	"github.com/close2/rahmen-chat/internal/store"
)

type fakeLLM struct {
	got llm.Request
	err error
}

func (f *fakeLLM) Stream(_ context.Context, r llm.Request, onText func(string) error) (llm.Result, error) {
	f.got = r
	if f.err == nil && onText != nil {
		onText("Guten ")
		onText("Tag\n\nDu")
	}
	return llm.Result{}, f.err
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
	bot := store.Bot{Bot: prompt.Bot{Title: "<b>Tell</b>", AIName: "KI", Welcome: "Grüezi!"}}
	for _, id := range []int64{me.ID, other.ID} { // bots 1 and 2
		if _, err := st.AddBot(t.Context(), id, bot); err != nil {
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
		"/": 200, "/bots/1": 200, "/bots/2": 404, "/bots/x": 404, "/settings": 200,
		"/images/none": 404, "/healthz": 200, "/static/chat.js": 200, "/nothing": 404,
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
	const hello = `{"messages":[{"role":"user","text":"Hallo"}]}`
	if _, body := do(t, "POST", srv.URL+"/bots/1/chat", "application/json", hello); !strings.Contains(body, "event: error") {
		t.Errorf("without a key: %s", body)
	}
	saveKey(t, srv.URL)
	_, body := do(t, "POST", srv.URL+"/bots/1/chat", "application/json", hello)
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
		if code, _ := do(t, "POST", srv.URL+"/bots/1/chat", "application/json", bad); code != 400 {
			t.Errorf("%.60s: %d", bad, code)
		}
	}
	if code, _ := do(t, "POST", srv.URL+"/bots/2/chat", "application/json", hello); code != 404 {
		t.Errorf("another teacher's bot: %d", code)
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
	if code, _ := do(t, "GET", srv.URL+"/", "", "", func(r *http.Request) { r.Host = "evil.example" }); code != 403 {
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
