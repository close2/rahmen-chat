package web

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/store"
)

// startSession launches session 1 from bot 1.
func startSession(t *testing.T, srv *httptest.Server, s *Server) store.Session {
	t.Helper()
	saveKey(t, srv.URL)
	form := url.Values{"name": {"2nde 4"}, "rules": {"geheime Regel"}, "welcome": {"Hallo!"}, "description": {"Sprich."}, "questions": {"1"}}
	if code, body := do(t, "POST", srv.URL+"/bots/1/launch", formType, form.Encode()); code != 200 || !strings.Contains(body, "2nde 4") {
		t.Fatalf("launch: %d", code)
	}
	me, _ := s.store.EnsureTeacher(t.Context(), "a@example.org")
	v, err := s.store.Session(t.Context(), me.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// joined returns a function that sends requests as a new student.
func joined(t *testing.T, base, name string) func(method, path, contentType, body string) (int, string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	send := func(method, path, contentType, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var b strings.Builder
		bufio.NewReader(res.Body).WriteTo(&b)
		return res.StatusCode, b.String()
	}
	if code, _ := send("POST", "/join", formType, url.Values{"name": {name}}.Encode()); code != 200 {
		t.Fatalf("join: %d", code)
	}
	return send
}

func TestStudent(t *testing.T) {
	srv, s, fake := setup(t)
	fake.verdict = store.Insult
	v := startSession(t, srv, s)
	base := srv.URL + "/s/" + v.Token
	if code, body := do(t, "GET", base, "", ""); code != 200 || strings.Contains(body, "geheime") {
		t.Errorf("join page: %d", code)
	}
	lea := joined(t, base, "Lea </script>")
	code, page := lea("GET", "", "", "")
	if code != 200 || !strings.Contains(page, "Hallo!") {
		t.Fatalf("chat page: %d", code)
	}
	for _, secret := range []string{"geheime Regel", "a@example.org", "Lea </script>"} {
		if strings.Contains(page, secret) {
			t.Errorf("the chat page contains %q", secret)
		}
	}

	const first = `{"n":0,"text":"Du Esel"}`
	want := `event: done`
	_, body := lea("POST", "/message", "application/json", first)
	if !strings.Contains(body, want) || !strings.Contains(fake.got.System, "geheime Regel") {
		t.Fatalf("first message: %s", body)
	}
	if strings.Contains(fake.got.System+fake.got.Messages[0].Text, "Lea") {
		t.Error("the student's name was sent to the provider")
	}
	if _, body = lea("POST", "/message", "application/json", first); !strings.Contains(body, want) || fake.calls != 1 {
		t.Errorf("repeated message: %s, %d calls", body, fake.calls)
	}
	if _, body = lea("POST", "/message", "application/json", `{"n":0,"text":"anders"}`); !strings.Contains(body, "event: error") {
		t.Errorf("conflicting message: %s", body)
	}

	// The provider fails: neutral text for the student, reason for the teacher.
	fake.err = &llm.Error{Kind: llm.KindBilling}
	const second = `{"n":2,"text":"Und?"}`
	if _, body = lea("POST", "/message", "application/json", second); !strings.Contains(body, "event: error") || strings.Contains(body, "crédit") {
		t.Errorf("failed reply: %s", body)
	}
	if _, body = do(t, "GET", srv.URL+"/sessions/1", "", ""); !strings.Contains(body, "crédit") {
		t.Error("the teacher does not see why replies fail")
	}
	fake.err = nil
	if _, body = lea("POST", "/message", "application/json", second); !strings.Contains(body, want) || len(fake.got.Messages) != 3 {
		t.Errorf("retry: %s", body)
	}
	fake.err = &llm.Error{Kind: llm.KindRefused}
	if _, body = lea("POST", "/message", "application/json", `{"n":4,"text":"x"}`); !strings.Contains(body, "event: replace") {
		t.Errorf("refused: %s", body)
	}
	fake.err = nil

	lea("POST", "/question", formType, "text=Hilfe+bitte")
	s.Wait()
	_, body = do(t, "GET", srv.URL+"/sessions/1?student=1", "", "")
	for _, text := range []string{"Du Esel", "Injure", "Hilfe bitte", "(1) ", "Lea &lt;/script&gt;"} {
		if !strings.Contains(body, text) {
			t.Errorf("the live view lacks %q", text)
		}
	}
	for id := 1; id <= 4; id++ {
		if code, _ := do(t, "POST", fmt.Sprintf("%s/sessions/1/events/%d/done", srv.URL, id), formType, "student=1"); code != 200 {
			t.Errorf("closing event %d: %d", id, code)
		}
	}
	if _, body = do(t, "GET", srv.URL+"/sessions/1", "", ""); strings.Contains(body, "badge alert") {
		t.Error("still needs attention")
	}

	// Another student cannot see Lea's chat.
	tom := joined(t, base, "Tom")
	if _, body = tom("GET", "", "", ""); strings.Contains(body, "Esel") {
		t.Error("Tom sees Lea's chat")
	}
	if code, _ = do(t, "POST", base+"/message", "application/json", first); code != 404 {
		t.Errorf("message without joining: %d", code)
	}
	if _, body = lea("POST", "/end", formType, ""); strings.Contains(body, "Esel") {
		t.Error("the chat is shown after its end")
	}
	if _, body = lea("POST", "/message", "application/json", `{"n":6,"text":"x"}`); !strings.Contains(body, "event: error") {
		t.Errorf("message after the end: %s", body)
	}
	do(t, "POST", srv.URL+"/sessions/1/close", formType, "")
	if code, _ = tom("GET", "", "", ""); code != 403 {
		t.Errorf("closed session: %d", code)
	}
}

func TestSessionActions(t *testing.T) {
	srv, s, _ := setup(t)
	startSession(t, srv, s)
	if code, body := do(t, "GET", srv.URL+"/sessions/1/qr.svg", "", ""); code != 200 || !strings.HasPrefix(body, "<svg") {
		t.Errorf("QR code: %d", code)
	}
	do(t, "POST", srv.URL+"/sessions/1/rename", formType, "name=Neu")
	do(t, "POST", srv.URL+"/sessions/1/duplicate", formType, "")
	if _, body := do(t, "GET", srv.URL+"/sessions", "", ""); !strings.Contains(body, "Neu (copie)") {
		t.Error("no copy in the list")
	}
	do(t, "POST", srv.URL+"/sessions/1/delete", formType, "")
	if code, _ := do(t, "GET", srv.URL+"/sessions/1", "", ""); code != 404 {
		t.Errorf("deleted session: %d", code)
	}
	if code, _ := do(t, "POST", srv.URL+"/settings/keep", formType, "months=3"); code != 200 {
		t.Errorf("retention: %d", code)
	}
	if code, _ := do(t, "POST", srv.URL+"/settings/keep", formType, "months=0"); code != 400 {
		t.Errorf("bad retention: %d", code)
	}
}

func TestLive(t *testing.T) {
	srv, s, _ := setup(t)
	v := startSession(t, srv, s)
	res, err := http.Get(srv.URL + "/sessions/1/changes")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	next := func() string {
		for lines.Scan() {
			if e, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
				return e
			}
		}
		return "closed"
	}
	if e := next(); e != "hello" {
		t.Fatal(e)
	}
	joined(t, srv.URL+"/s/"+v.Token, "Lea")
	if e := next(); e != "change" {
		t.Error(e)
	}
	s.Stop()
	time.AfterFunc(5*time.Second, func() { res.Body.Close() })
	for e := next(); e != "closed"; e = next() {
		if e != "change" {
			t.Error(e)
		}
	}
}

// A whole class writes at the same time while the teacher watches.
func TestClass(t *testing.T) {
	srv, s, fake := setup(t)
	fake.verdict = store.OK
	v := startSession(t, srv, s)
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Go(func() {
			send := joined(t, srv.URL+"/s/"+v.Token, fmt.Sprint("S", i))
			for n := range 5 {
				if _, body := send("POST", "/message", "application/json", fmt.Sprintf(`{"n":%d,"text":"Hallo"}`, 2*n)); !strings.Contains(body, "event: done") {
					t.Errorf("student %d, message %d: %s", i, n, body)
				}
				do(t, "GET", srv.URL+"/sessions/1?student=1", "", "")
			}
		})
	}
	wg.Wait()
	s.Wait()
	students, err := s.store.Students(t.Context(), v.ID)
	if err != nil || len(students) != 30 || fake.calls != 150 {
		t.Fatalf("%d students, %d replies, %v", len(students), fake.calls, err)
	}
	for _, p := range students {
		if p.Messages != 5 || p.Attention != nil {
			t.Errorf("%+v", p)
		}
	}
}
