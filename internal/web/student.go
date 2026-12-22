package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/close2/rahmen-chat/internal/check"
	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/prompt"
	"github.com/close2/rahmen-chat/internal/store"
)

const (
	maxStudentName = 40
	maxQuestion    = 300
	replyTimeout   = 2 * time.Minute
)

// A visit is a request to the students' link. Student is nil before joining.
type visit struct {
	store.Session
	Student *store.Student
}

// say shows a student a page with one sentence.
func (s *Server) say(w http.ResponseWriter, status int, key string) {
	if err := s.render(w, status, "message", map[string]any{"Title": "student.title", "Key": key}); err != nil {
		slog.Error("student page", "err", err)
	}
}

// student finds the session and the student. Logs contain no token and no name.
func (s *Server) student(next func(http.ResponseWriter, *http.Request, visit) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var v visit
		var err error
		v.Session, err = s.store.SessionByToken(r.Context(), r.PathValue("token"))
		if err == nil {
			if c, cookieErr := r.Cookie(cookieName); cookieErr == nil {
				var p store.Student
				if p, err = s.store.StudentBySecret(r.Context(), v.ID, c.Value); err == nil {
					v.Student = &p
				} else if errors.Is(err, store.ErrNotFound) {
					err = nil // deleted by the teacher
				}
			}
		}
		if err == nil {
			err = next(w, r, v)
		}
		var tooLarge *http.MaxBytesError
		switch {
		case err == nil:
		case errors.Is(err, store.ErrNotFound):
			s.say(w, http.StatusNotFound, "student.need_link")
		case errors.Is(err, store.ErrClosed):
			s.say(w, http.StatusForbidden, "student.closed")
		case errors.Is(err, store.ErrFull):
			s.say(w, http.StatusForbidden, "student.full")
		case errors.Is(err, errBadRequest), errors.As(err, &tooLarge):
			s.say(w, http.StatusBadRequest, "error.request")
		case r.Context().Err() != nil: // the browser went away
		default:
			slog.Error("student request failed", "session", v.ID, "err", err)
			s.say(w, http.StatusInternalServerError, "error.internal")
		}
	}
}

const cookieName = "student"

func (s *Server) setCookie(w http.ResponseWriter, v visit, secret string) {
	c := &http.Cookie{Name: cookieName, Value: secret, Path: "/s/" + v.Token, MaxAge: 60 * 24 * 60 * 60,
		HttpOnly: true, Secure: s.cfg.DevTeacher == "", SameSite: http.SameSiteLaxMode}
	if secret == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

func (s *Server) showStudent(w http.ResponseWriter, r *http.Request, v visit) error {
	data := map[string]any{"Title": "student.title", "Session": v.Session, "Student": v.Student, "MaxName": maxStudentName, "MaxMessage": maxMessage, "MaxQuestion": maxQuestion}
	switch {
	case v.Student != nil && v.Student.Ended:
		data["Key"], data["Again"] = "student.ended", v.Open
		return s.render(w, http.StatusOK, "message", data)
	case !v.Open:
		return store.ErrClosed
	case v.Student == nil:
		return s.render(w, http.StatusOK, "join", data)
	}
	messages, err := s.store.Messages(r.Context(), v.Student.ID)
	if err != nil {
		return err
	}
	avatar := "/static/person.svg"
	if v.Bot.Avatar != "" {
		avatar = "/s/" + v.Token + "/images/" + v.Bot.Avatar
	}
	// Only what the student may know: neither instructions nor rules.
	data["Data"] = map[string]any{"name": v.Bot.AIName, "avatar": avatar, "welcome": v.Bot.Welcome,
		"language": v.Bot.Language, "voice": v.Bot.Voice, "messages": forModel(messages)}
	return s.render(w, http.StatusOK, "talk", data)
}

func (s *Server) showStudentImage(w http.ResponseWriter, r *http.Request, v visit) error {
	id := r.PathValue("id")
	if id == "" || id != v.Bot.Avatar && id != v.Bot.Thumbnail {
		return store.ErrNotFound
	}
	return s.sendImage(w, r, v.TeacherID, id)
}

func (s *Server) join(w http.ResponseWriter, r *http.Request, v visit) error {
	name := strings.Join(strings.Fields(r.PostFormValue("name")), " ")
	if !validName(name, maxStudentName) {
		return errBadRequest
	}
	secret, err := s.store.Join(r.Context(), v.ID, name)
	if err != nil {
		return err
	}
	s.setCookie(w, v, secret)
	s.live.notify(v.ID)
	http.Redirect(w, r, "/s/"+v.Token, http.StatusSeeOther)
	return nil
}

func forModel(messages []store.Message) []llm.Message {
	all := make([]llm.Message, len(messages))
	for i, m := range messages {
		all[i] = llm.Message{Role: m.Role, Text: m.Text}
	}
	return all
}

// message stores what the student wrote and streams the reply. The browser
// says which message of the conversation it is, so repeating a request after a
// lost connection neither doubles the message nor asks for a second reply.
func (s *Server) message(w http.ResponseWriter, r *http.Request, v visit) error {
	var in struct {
		N    int    `json:"n"`
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return errBadRequest
	}
	in.Text = strings.TrimSpace(in.Text)
	if v.Student == nil {
		return store.ErrNotFound
	}
	if in.N < 0 || in.N%2 != 0 || in.Text == "" || utf8.RuneCountInString(in.Text) > maxMessage {
		return errBadRequest
	}
	release, err := s.turns.take(r.Context(), v.Student.ID)
	if err != nil {
		return err
	}
	defer release()

	// The reply is finished and stored even if the student's connection breaks.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), replyTimeout)
	defer cancel()
	id, err := s.store.AddStudentMessage(ctx, v.Student.ID, in.N, in.Text)
	send := startEvents(w)
	switch {
	case errors.Is(err, store.ErrConflict):
	case errors.Is(err, store.ErrClosed):
		return send("error", s.texts["student.closed"])
	case errors.Is(err, store.ErrChatFull):
		return send("error", s.texts["student.chat_full"])
	case errors.Is(err, store.ErrTooFast):
		return send("error", s.texts["student.too_fast"])
	case err != nil:
		return s.studentError(send, v, err)
	}
	stored, err := s.store.Messages(ctx, v.Student.ID)
	if err != nil {
		return s.studentError(send, v, err)
	}
	switch {
	case len(stored) >= in.N+2 && stored[in.N].Text == in.Text: // answered before
		if err := send("text", stored[in.N+1].Text); err != nil {
			return nil
		}
		return send("done", "")
	case len(stored) != in.N+1 || stored[in.N].Text != in.Text: // open in another tab
		return send("error", s.texts["student.reload"])
	}
	s.live.notify(v.ID)
	t, err := s.store.TeacherByID(ctx, v.TeacherID)
	if err != nil {
		return s.studentError(send, v, err)
	}
	client, err := s.client(ctx, t)
	if err != nil {
		return s.studentError(send, v, err)
	}
	if id != 0 {
		question := v.Bot.Welcome
		if in.N > 0 {
			question = stored[in.N-1].Text
		}
		s.running.Go(func() { s.check(context.WithoutCancel(ctx), client, t, v, id, question, in.Text) })
	}
	res, err := client.Stream(ctx, llm.Request{
		Model: t.ChatModel, Effort: chatEffort, MaxTokens: replyTokens,
		System: prompt.System(v.Bot.Bot), Messages: forModel(stored),
	}, func(text string) error {
		send("text", text)
		return nil
	})
	reply := strings.TrimSpace(res.Text)
	if err == nil && reply == "" {
		err = &llm.Error{Kind: llm.KindUnavailable, Detail: "empty reply"}
	}
	model := t.ChatModel
	if err != nil {
		if llm.KindOf(err) != llm.KindRefused {
			return s.studentError(send, v, err)
		}
		// Asking again would be refused again, so the chat goes on.
		reply, model = s.texts["student.refused"], ""
		send("replace", reply)
	}
	if err := s.store.AddReply(ctx, v.Student.ID, reply, model, res.Usage); err != nil {
		return s.studentError(send, v, err)
	}
	if err := s.store.SetProblem(ctx, v.ID, ""); err != nil {
		slog.Error("clearing the problem", "err", err)
	}
	s.live.notify(v.ID)
	send("done", "")
	return nil
}

// studentError shows the student a neutral text and the teacher the reason.
func (s *Server) studentError(send func(event, data string) error, v visit, err error) error {
	kind := string(llm.KindUnavailable)
	var e *llm.Error
	if errors.As(err, &e) {
		kind = string(e.Kind)
		slog.Warn("provider error", "session", v.ID, "kind", kind, "status", e.Status)
	} else {
		slog.Error("reply failed", "session", v.ID, "err", err)
		kind = "internal"
	}
	if err := s.store.SetProblem(context.Background(), v.ID, kind); err != nil {
		slog.Error("storing the problem", "err", err)
	}
	s.live.notify(v.ID)
	send("error", s.texts["student.failed"])
	return nil
}

// check looks for messages the teacher should see. If it fails, the chat goes
// on without it.
func (s *Server) check(ctx context.Context, client llm.Client, t store.Teacher, v visit, id int64, question, text string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	verdict, _, err := check.Message(ctx, client, t.CheckModel, v.Bot.Bot, question, text)
	if err != nil {
		slog.Warn("message not checked", "session", v.ID, "kind", llm.KindOf(err))
		return
	}
	flagged, err := s.store.SetVerdict(ctx, v.Student.ID, id, verdict.Kind, verdict.Reason)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Error("storing a verdict", "err", err)
	}
	if flagged {
		s.live.notify(v.ID)
	}
}

func (s *Server) question(w http.ResponseWriter, r *http.Request, v visit) error {
	text := strings.TrimSpace(r.PostFormValue("text"))
	if v.Student == nil || v.Student.Ended || !v.Questions || !v.Open {
		return store.ErrClosed
	}
	if utf8.RuneCountInString(text) > maxQuestion {
		return errBadRequest
	}
	if err := s.store.Ask(r.Context(), v.Student.ID, text); err != nil {
		return err
	}
	s.live.notify(v.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// state records whether the page is in the foreground.
func (s *Server) state(w http.ResponseWriter, r *http.Request, v visit) error {
	state, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if v.Student == nil {
		return store.ErrNotFound
	}
	away := string(state) == "hidden"
	if err := s.store.SetAway(r.Context(), v.Student.ID, away); err != nil {
		return err
	}
	if away {
		// Short absences do not show, so look again when it is no longer short.
		time.AfterFunc(store.ShortAbsence+100*time.Millisecond, func() { s.live.notify(v.ID) })
	} else {
		s.live.notify(v.ID)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) end(w http.ResponseWriter, r *http.Request, v visit) error {
	if v.Student != nil {
		if err := s.store.EndChat(r.Context(), v.Student.ID); err != nil {
			return err
		}
		s.live.notify(v.ID)
	}
	http.Redirect(w, r, "/s/"+v.Token, http.StatusSeeOther)
	return nil
}

// leave lets another student use the same device.
func (s *Server) leave(w http.ResponseWriter, r *http.Request, v visit) error {
	s.setCookie(w, v, "")
	http.Redirect(w, r, "/s/"+v.Token, http.StatusSeeOther)
	return nil
}
