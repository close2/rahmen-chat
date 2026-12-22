package web

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"rsc.io/qr"

	"github.com/close2/rahmen-chat/internal/store"
)

const maxSessionName = 150

func pathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return 0, store.ErrNotFound
	}
	return id, nil
}

func (s *Server) session(r *http.Request, t store.Teacher) (store.Session, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return store.Session{}, err
	}
	return s.store.Session(r.Context(), t.ID, id)
}

func sessionPath(id int64) string { return fmt.Sprintf("/sessions/%d", id) }

// launch shows the form that starts a session from a bot.
func (s *Server) launch(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	b, err := s.bot(r, t)
	if err != nil {
		return err
	}
	name := b.Title + " – " + time.Now().Format("02/01/2006")
	return s.launchPage(w, http.StatusOK, t, store.Session{BotID: b.ID, Name: name, Bot: b, Questions: true}, "")
}

func (s *Server) launchPage(w http.ResponseWriter, status int, t store.Teacher, v store.Session, problem string) error {
	return s.render(w, status, "launch", map[string]any{
		"Title": "launch.title", "Teacher": t, "Session": v, "Problem": problem, "Limits": limits, "MaxName": maxSessionName, "Levels": levels,
	})
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	b, err := s.bot(r, t)
	if err != nil {
		return err
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		return errBadRequest
	}
	b.Level, b.Rules, b.Description, b.Welcome = formText(r, "level"), formText(r, "rules"), formText(r, "description"), formText(r, "welcome")
	v := store.Session{TeacherID: t.ID, BotID: b.ID, Name: formText(r, "name"), Bot: b, Questions: r.PostFormValue("questions") != ""}
	switch {
	case !validName(v.Name, maxSessionName):
		return s.launchPage(w, http.StatusUnprocessableEntity, t, v, "launch.no_name")
	case tooLong(b):
		return s.launchPage(w, http.StatusUnprocessableEntity, t, v, "editor.too_long")
	}
	id, err := s.store.CreateSession(r.Context(), v)
	if err != nil {
		return err
	}
	http.Redirect(w, r, sessionPath(id), http.StatusSeeOther)
	return nil
}

func formText(r *http.Request, name string) string {
	return strings.TrimSpace(strings.ReplaceAll(r.PostFormValue(name), "\r\n", "\n"))
}

func validName(name string, limit int) bool {
	return name != "" && utf8.RuneCountInString(name) <= limit
}

func (s *Server) showSessions(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	all, err := s.store.Sessions(r.Context(), t.ID)
	if err != nil {
		return err
	}
	return s.render(w, http.StatusOK, "sessions", map[string]any{"Title": "sessions.title", "Teacher": t, "Sessions": all})
}

// An entry is one line of a transcript.
type entry struct {
	Message *store.Message
	Flags   []store.Event // on this message
	Event   *store.Event  // a question or an absence
}

func (e entry) time() time.Time {
	if e.Event != nil {
		return e.Event.Created
	}
	return e.Message.Created
}

func transcript(messages []store.Message, events []store.Event) []entry {
	var all []entry
	for i := range messages {
		e := entry{Message: &messages[i]}
		for _, ev := range events {
			if ev.MessageID == messages[i].ID {
				e.Flags = append(e.Flags, ev)
			}
		}
		all = append(all, e)
	}
	for i, ev := range events {
		if ev.MessageID == 0 && (ev.Kind != "away" || !ev.Done.IsZero() || time.Since(ev.Created) >= store.ShortAbsence) {
			all = append(all, entry{Event: &events[i]})
		}
	}
	slices.SortStableFunc(all, func(a, b entry) int { return a.time().Compare(b.time()) })
	return all
}

// showSession is the live view. The page fetches itself again when something
// has changed.
func (s *Server) showSession(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	v, err := s.session(r, t)
	if err != nil {
		return err
	}
	students, err := s.store.Students(r.Context(), v.ID)
	if err != nil {
		return err
	}
	data := map[string]any{"Title": "session.title", "Teacher": t, "Session": v, "Students": students, "Link": s.studentLink(r, v), "MaxName": maxSessionName}
	if v.Attention > 0 {
		data["Badge"] = v.Attention
	}
	if chosen, err := strconv.ParseInt(r.FormValue("student"), 10, 64); err == nil {
		for _, p := range students {
			if p.ID != chosen {
				continue
			}
			messages, err := s.store.Messages(r.Context(), p.ID)
			if err != nil {
				return err
			}
			events, err := s.store.Events(r.Context(), p.ID)
			if err != nil {
				return err
			}
			data["Student"], data["Transcript"] = p, transcript(messages, events)
		}
	}
	return s.render(w, http.StatusOK, "session", data)
}

func (s *Server) studentLink(r *http.Request, v store.Session) string {
	base := "https://" + s.cfg.StudentHost
	if s.cfg.DevTeacher != "" {
		base = "http://" + r.Host
	}
	return base + "/s/" + v.Token
}

func (s *Server) showQR(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	v, err := s.session(r, t)
	if err != nil {
		return err
	}
	code, err := qr.Encode(s.studentLink(r, v), qr.M)
	if err != nil {
		return err
	}
	const margin = 4 // the standard asks for a quiet zone of four modules
	size := code.Size + 2*margin
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %[1]d %[1]d" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h%[1]dv%[1]dH0z"/><path d="`, size)
	for y := range code.Size {
		for x := range code.Size {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+margin, y+margin)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	w.Header().Set("Content-Type", "image/svg+xml")
	_, err = w.Write([]byte(b.String()))
	return err
}

// change runs fn on the teacher's session, updates open pages and goes to the
// address fn returns.
func (s *Server) change(w http.ResponseWriter, r *http.Request, t store.Teacher, fn func(store.Session) (string, error)) error {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	v, err := s.session(r, t)
	if err != nil {
		return err
	}
	next, err := fn(v)
	if err != nil {
		return err
	}
	s.live.notify(v.ID)
	http.Redirect(w, r, next, http.StatusSeeOther)
	return nil
}

func (s *Server) renameSession(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.change(w, r, t, func(v store.Session) (string, error) {
		name := formText(r, "name")
		if !validName(name, maxSessionName) {
			return "", errBadRequest
		}
		return sessionPath(v.ID), s.store.RenameSession(r.Context(), t.ID, v.ID, name)
	})
}

func (s *Server) openSession(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.change(w, r, t, func(v store.Session) (string, error) {
		return sessionPath(v.ID), s.store.SetSessionOpen(r.Context(), t.ID, v.ID, true)
	})
}

func (s *Server) closeSession(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.change(w, r, t, func(v store.Session) (string, error) {
		return sessionPath(v.ID), s.store.SetSessionOpen(r.Context(), t.ID, v.ID, false)
	})
}

func (s *Server) duplicateSession(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.change(w, r, t, func(v store.Session) (string, error) {
		name := []rune(v.Name + " " + s.texts["bots.copy_suffix"])
		v.Name = string(name[:min(len(name), maxSessionName)])
		id, err := s.store.CreateSession(r.Context(), v)
		return sessionPath(id), err
	})
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.change(w, r, t, func(v store.Session) (string, error) {
		return "/sessions", s.store.DeleteSession(r.Context(), t.ID, v.ID)
	})
}

func (s *Server) deleteStudent(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.change(w, r, t, func(v store.Session) (string, error) {
		id, err := pathID(r, "student")
		if err != nil {
			return "", err
		}
		return sessionPath(v.ID), s.store.DeleteStudent(r.Context(), v.ID, id)
	})
}

func (s *Server) closeEvent(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.change(w, r, t, func(v store.Session) (string, error) {
		id, err := pathID(r, "event")
		if err != nil {
			return "", err
		}
		next := sessionPath(v.ID)
		if student, err := strconv.ParseInt(r.PostFormValue("student"), 10, 64); err == nil {
			next += fmt.Sprintf("?student=%d#chat", student)
		}
		return next, s.store.CloseEvent(r.Context(), v.ID, id)
	})
}
