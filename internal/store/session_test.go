package store

import (
	"errors"
	"testing"
	"time"

	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/prompt"
)

// class creates a teacher, a bot with a picture, a session and a student.
func class(t *testing.T, s *Store) (Teacher, Session, Student) {
	t.Helper()
	a := teacher(t, s, "a@example.org")
	img := &Image{Type: "image/png", Data: []byte("x")}
	id, err := s.SaveBot(ctx, a.ID, Bot{Bot: prompt.Bot{Title: "Tell", Rules: "A2"}}, img, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.Bot(ctx, a.ID, id)
	sid, err := s.CreateSession(ctx, Session{TeacherID: a.ID, BotID: id, Name: "2nde 4", Bot: b, Questions: true})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Session(ctx, a.ID, sid)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.Join(ctx, sid, "Lea")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.StudentBySecret(ctx, sid, secret)
	if err != nil {
		t.Fatal(err)
	}
	return a, v, p
}

func TestSessionKeepsItsBot(t *testing.T) {
	s := openTest(t, t.TempDir())
	a, v, _ := class(t, s)
	if !v.Open || !v.Questions || v.Bot.Rules != "A2" || len(v.Token) != 12 {
		t.Fatalf("%+v", v)
	}
	if n, _ := s.BotCounts(ctx, a.ID); n[v.BotID] != (Count{1, 1}) {
		t.Errorf("counts %v", n)
	}
	if err := s.DeleteBot(ctx, a.ID, v.BotID); err != nil {
		t.Fatal(err)
	}
	again, err := s.SessionByToken(ctx, v.Token)
	if err != nil || again.BotID != 0 || again.Bot.Title != "Tell" {
		t.Errorf("after deleting the bot: %+v %v", again, err)
	}
	if _, err := s.Image(ctx, a.ID, v.Bot.Avatar); err != nil {
		t.Errorf("the session's image: %v", err)
	}
	b := teacher(t, s, "b@example.org")
	if _, err := s.Session(ctx, b.ID, v.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another teacher sees the session: %v", err)
	}
	if err := s.DeleteSession(ctx, b.ID, v.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another teacher deletes the session: %v", err)
	}
	if err := s.DeleteSession(ctx, a.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Image(ctx, a.ID, v.Bot.Avatar); !errors.Is(err, ErrNotFound) {
		t.Errorf("unused image is still there: %v", err)
	}
}

func TestMessages(t *testing.T) {
	s := openTest(t, t.TempDir())
	a, v, p := class(t, s)
	add := func(n int) error { _, err := s.AddStudentMessage(ctx, p.ID, n, "Hallo"); return err }
	if err := add(0); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1, 2} {
		if err := add(n); !errors.Is(err, ErrConflict) {
			t.Errorf("message %d without a reply: %v", n, err)
		}
	}
	for n := 1; n < 2*maxPerMinute; n += 2 {
		if err := s.AddReply(ctx, p.ID, "Tag", "m", llm.Usage{Input: 1}); err != nil {
			t.Fatal(err)
		}
		err := add(n + 1)
		if want := (n+1)/2 >= maxPerMinute; errors.Is(err, ErrTooFast) != want {
			t.Fatalf("message %d: %v", n+1, err)
		}
	}
	s.SetSessionOpen(ctx, a.ID, v.ID, false)
	if err := add(2 * maxPerMinute); !errors.Is(err, ErrClosed) {
		t.Errorf("message in a closed session: %v", err)
	}
	if _, err := s.Join(ctx, v.ID, "Tom"); !errors.Is(err, ErrClosed) {
		t.Errorf("joining a closed session: %v", err)
	}
}

func TestAttention(t *testing.T) {
	s := openTest(t, t.TempDir())
	_, v, p := class(t, s)
	n := 0
	say := func(verdict string) bool {
		id, err := s.AddStudentMessage(ctx, p.ID, n, "x")
		if err != nil {
			t.Fatal(err)
		}
		s.AddReply(ctx, p.ID, "y", "m", llm.Usage{})
		n += 2
		flagged, err := s.SetVerdict(ctx, p.ID, id, verdict, "Warum")
		if err != nil {
			t.Fatal(err)
		}
		return flagged
	}
	for i, c := range []struct {
		verdict string
		want    bool
	}{{Nonsense, false}, {OK, false}, {OffTopic, false}, {Nonsense, true}, {Nonsense, false}, {Insult, true}, {Distress, true}} {
		if say(c.verdict) != c.want {
			t.Errorf("step %d, %s: want %v", i, c.verdict, c.want)
		}
	}
	s.Ask(ctx, p.ID, "eins")
	s.Ask(ctx, p.ID, "zwei")
	events, _ := s.Events(ctx, p.ID)
	if len(events) != 4 || events[3].Text != "zwei" {
		t.Fatalf("events %+v", events)
	}
	if err := s.CloseEvent(ctx, v.ID+1, events[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("closing an event of another session: %v", err)
	}
	for _, e := range events {
		if err := s.CloseEvent(ctx, v.ID, e.ID); err != nil {
			t.Error(err)
		}
	}
	if all, _ := s.Students(ctx, v.ID); len(all) != 1 || len(all[0].Attention) != 0 {
		t.Errorf("students %+v", all)
	}
}

func TestAway(t *testing.T) {
	s := openTest(t, t.TempDir())
	_, v, p := class(t, s)
	s.SetAway(ctx, p.ID, true)
	s.SetAway(ctx, p.ID, false)
	if e, _ := s.Events(ctx, p.ID); len(e) != 0 {
		t.Errorf("a short absence was recorded: %+v", e)
	}
	s.SetAway(ctx, p.ID, true)
	s.db.Exec(`UPDATE event SET created = created - 60000`)
	s.SetAway(ctx, p.ID, true)
	if all, _ := s.Students(ctx, v.ID); all[0].Away.IsZero() || all[0].Attention != nil {
		t.Errorf("%+v", all[0])
	}
	if err := s.EndChat(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	s.SetAway(ctx, p.ID, true)
	e, _ := s.Events(ctx, p.ID)
	if len(e) != 1 || e[0].Done.Sub(e[0].Created) < time.Minute {
		t.Errorf("events %+v", e)
	}
}

func TestDeleteExpired(t *testing.T) {
	s := openTest(t, t.TempDir())
	a, v, p := class(t, s)
	id, _ := s.AddStudentMessage(ctx, p.ID, 0, "x")
	s.SetVerdict(ctx, p.ID, id, Insult, "")
	if err := s.SetKeepMonths(ctx, a.ID, 3); err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteExpired(ctx, time.Now().AddDate(0, 2, 20)); n != 0 || err != nil {
		t.Errorf("too early: %d %v", n, err)
	}
	if n, err := s.DeleteExpired(ctx, time.Now().AddDate(0, 3, 5)); n != 1 || err != nil {
		t.Errorf("expired: %d %v", n, err)
	}
	if _, err := s.Session(ctx, a.ID, v.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("session: %v", err)
	}
	var rest int
	s.db.QueryRow(`SELECT (SELECT count(*) FROM message) + (SELECT count(*) FROM event)`).Scan(&rest)
	if rest != 0 {
		t.Errorf("%d rows left", rest)
	}
}
