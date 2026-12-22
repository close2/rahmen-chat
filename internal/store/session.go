package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/close2/rahmen-chat/internal/llm"
)

// Limits protect the teacher's API budget: the students' link is public.
const (
	MaxStudents      = 150  // per session
	MaxChatMessages  = 100  // by one student
	maxPerMinute     = 12   // messages by one student
	maxSessionPerDay = 1500 // student messages in one session
)

var (
	ErrClosed   = errors.New("session closed or chat ended")
	ErrFull     = errors.New("too many students")
	ErrTooFast  = errors.New("too many messages in a short time")
	ErrChatFull = errors.New("chat has reached its limit")
	ErrConflict = errors.New("does not follow the stored conversation")
)

// A Session is one use of a bot with a class. It keeps its own copy of the
// bot, so later edits do not change it.
type Session struct {
	ID        int64
	TeacherID int64
	BotID     int64 // 0 if the bot was deleted
	Token     string
	Name      string
	Bot       Bot
	Questions bool
	Open      bool
	Problem   string // kind of the last LLM failure, "" after a success
	Created   time.Time
	Students  int
	Attention int // students with an open flag or question
}

const (
	needsAttention = `EXISTS (SELECT 1 FROM event WHERE participant_id = participant.id AND kind != 'away' AND done IS NULL)`
	sessionQuery   = `SELECT id, teacher_id, coalesce(bot_id, 0), token, name, bot, coalesce(avatar, ''), coalesce(thumbnail, ''), questions, open, problem, created,
		(SELECT count(*) FROM participant WHERE session_id = session.id),
		(SELECT count(*) FROM participant WHERE session_id = session.id AND ` + needsAttention + `) FROM session `
)

func scanSession(scan func(...any) error) (Session, error) {
	var s Session
	var bot string
	var created int64
	err := scan(&s.ID, &s.TeacherID, &s.BotID, &s.Token, &s.Name, &bot, &s.Bot.Avatar, &s.Bot.Thumbnail, &s.Questions, &s.Open, &s.Problem, &created, &s.Students, &s.Attention)
	if err != nil {
		return s, notFound(err)
	}
	s.Created = time.UnixMilli(created)
	return s, json.Unmarshal([]byte(bot), &s.Bot)
}

// CreateSession starts a session with a new link and returns its ID. The bot
// and its images must belong to the teacher.
func (s *Store) CreateSession(ctx context.Context, v Session) (int64, error) {
	bot, err := json.Marshal(v.Bot)
	if err != nil {
		return 0, err
	}
	// Short enough to type; 60 random bits cannot be guessed over the network.
	token := strings.ToLower(rand.Text()[:12])
	res, err := s.db.ExecContext(ctx, `INSERT INTO session (teacher_id, bot_id, token, name, bot, avatar, thumbnail, questions, created)
		VALUES (?, nullif(?, 0), ?, ?, ?, nullif(?, ''), nullif(?, ''), ?, ?)`,
		v.TeacherID, v.BotID, token, v.Name, string(bot), v.Bot.Avatar, v.Bot.Thumbnail, v.Questions, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) Sessions(ctx context.Context, teacherID int64) ([]Session, error) {
	return list(ctx, s.db, scanSession, sessionQuery+`WHERE teacher_id = ? ORDER BY id DESC`, teacherID)
}

func (s *Store) Session(ctx context.Context, teacherID, id int64) (Session, error) {
	return scanSession(s.db.QueryRowContext(ctx, sessionQuery+`WHERE id = ? AND teacher_id = ?`, id, teacherID).Scan)
}

// SessionByToken finds the session for a student's link.
func (s *Store) SessionByToken(ctx context.Context, token string) (Session, error) {
	return scanSession(s.db.QueryRowContext(ctx, sessionQuery+`WHERE token = ?`, token).Scan)
}

// TeacherByID is for work on behalf of a teacher who is not logged in.
func (s *Store) TeacherByID(ctx context.Context, id int64) (Teacher, error) {
	var email string
	if err := s.db.QueryRowContext(ctx, `SELECT email FROM teacher WHERE id = ?`, id).Scan(&email); err != nil {
		return Teacher{}, notFound(err)
	}
	return s.EnsureTeacher(ctx, email)
}

func (s *Store) RenameSession(ctx context.Context, teacherID, id int64, name string) error {
	return changedOne(s.db.ExecContext(ctx, `UPDATE session SET name = ? WHERE id = ? AND teacher_id = ?`, name, id, teacherID))
}

func (s *Store) SetSessionOpen(ctx context.Context, teacherID, id int64, open bool) error {
	return changedOne(s.db.ExecContext(ctx, `UPDATE session SET open = ? WHERE id = ? AND teacher_id = ?`, open, id, teacherID))
}

// SetProblem records why replies fail, for the teacher; "" means they work.
func (s *Store) SetProblem(ctx context.Context, id int64, kind string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE session SET problem = ?1 WHERE id = ?2 AND problem != ?1`, kind, id)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, teacherID, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := changedOne(tx.ExecContext(ctx, `DELETE FROM session WHERE id = ? AND teacher_id = ?`, id, teacherID)); err != nil {
			return err
		}
		return dropUnusedImages(ctx, tx, teacherID)
	})
}

type Count struct{ Sessions, Students int }

// BotCounts returns how often each of the teacher's bots was used.
func (s *Store) BotCounts(ctx context.Context, teacherID int64) (map[int64]Count, error) {
	type row struct {
		bot int64
		n   Count
	}
	rows, err := list(ctx, s.db, func(scan func(...any) error) (r row, err error) {
		return r, scan(&r.bot, &r.n.Sessions, &r.n.Students)
	}, `SELECT bot_id, count(DISTINCT session.id), count(participant.id) FROM session LEFT JOIN participant ON session_id = session.id
		WHERE teacher_id = ? AND bot_id IS NOT NULL GROUP BY bot_id`, teacherID)
	counts := map[int64]Count{}
	for _, r := range rows {
		counts[r.bot] = r.n
	}
	return counts, err
}

// A Student is one participation in a session.
type Student struct {
	ID         int64
	SessionID  int64
	Name       string
	Started    time.Time
	LastActive time.Time
	Ended      bool
	Messages   int       // written by the student
	Away       time.Time // when the student left the page; zero if present
	Attention  []string  // kinds of the open flags and questions
}

const studentQuery = `SELECT id, session_id, name, started, last_active, ended IS NOT NULL,
	(SELECT count(*) FROM message WHERE participant_id = participant.id AND role = 'user'),
	coalesce((SELECT max(created) FROM event WHERE participant_id = participant.id AND kind = 'away' AND done IS NULL), 0),
	coalesce((SELECT group_concat(DISTINCT kind) FROM event WHERE participant_id = participant.id AND kind != 'away' AND done IS NULL), '')
	FROM participant `

func scanStudent(scan func(...any) error) (Student, error) {
	var p Student
	var started, active, away int64
	var kinds string
	if err := scan(&p.ID, &p.SessionID, &p.Name, &started, &active, &p.Ended, &p.Messages, &away, &kinds); err != nil {
		return p, notFound(err)
	}
	p.Started, p.LastActive = time.UnixMilli(started), time.UnixMilli(active)
	if away != 0 && time.Since(time.UnixMilli(away)) >= ShortAbsence {
		p.Away = time.UnixMilli(away)
	}
	if kinds != "" {
		p.Attention = strings.Split(kinds, ",")
	}
	return p, nil
}

// Join adds a student and returns the secret for the cookie.
func (s *Store) Join(ctx context.Context, sessionID int64, name string) (secret string, err error) {
	secret = Token()
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var open bool
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT open, (SELECT count(*) FROM participant WHERE session_id = session.id) FROM session WHERE id = ?`, sessionID).Scan(&open, &n); err != nil {
			return notFound(err)
		}
		if !open {
			return ErrClosed
		}
		if n >= MaxStudents {
			return ErrFull
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO participant (session_id, secret, name, started, last_active) VALUES (?, ?, ?, ?4, ?4)`, sessionID, secret, name, now())
		return err
	})
	return secret, err
}

// StudentBySecret finds the student belonging to a cookie.
func (s *Store) StudentBySecret(ctx context.Context, sessionID int64, secret string) (Student, error) {
	return scanStudent(s.db.QueryRowContext(ctx, studentQuery+`WHERE session_id = ? AND secret = ?`, sessionID, secret).Scan)
}

// Students lists a session, those needing attention first.
func (s *Store) Students(ctx context.Context, sessionID int64) ([]Student, error) {
	return list(ctx, s.db, scanStudent, studentQuery+`WHERE session_id = ? ORDER BY `+needsAttention+` DESC, ended IS NOT NULL, name COLLATE NOCASE, id`, sessionID)
}

func (s *Store) DeleteStudent(ctx context.Context, sessionID, id int64) error {
	return changedOne(s.db.ExecContext(ctx, `DELETE FROM participant WHERE id = ? AND session_id = ?`, id, sessionID))
}

type Message struct {
	ID      int64
	Role    llm.Role
	Text    string
	Created time.Time
}

func (s *Store) Messages(ctx context.Context, studentID int64) ([]Message, error) {
	return list(ctx, s.db, func(scan func(...any) error) (m Message, err error) {
		var created int64
		err = scan(&m.ID, &m.Role, &m.Text, &created)
		m.Created = time.UnixMilli(created)
		return m, err
	}, `SELECT id, role, text, created FROM message WHERE participant_id = ? ORDER BY id`, studentID)
}

// AddStudentMessage stores message number n, counted from 0 and including the
// replies. It returns ErrConflict if the conversation has a different length.
func (s *Store) AddStudentMessage(ctx context.Context, studentID int64, n int, text string) (id int64, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var open bool
		var stored, minute, day int
		err := tx.QueryRowContext(ctx, `SELECT open AND ended IS NULL,
			(SELECT count(*) FROM message WHERE participant_id = participant.id),
			(SELECT count(*) FROM message WHERE participant_id = participant.id AND role = 'user' AND created > ?2 - 60000),
			(SELECT count(*) FROM message JOIN participant p ON p.id = participant_id WHERE p.session_id = session.id AND role = 'user' AND message.created > ?2 - 86400000)
			FROM participant JOIN session ON session.id = session_id WHERE participant.id = ?1`, studentID, now()).Scan(&open, &stored, &minute, &day)
		switch {
		case err != nil:
			return notFound(err)
		case !open:
			return ErrClosed
		case stored != n || n%2 != 0:
			return ErrConflict
		case n >= 2*MaxChatMessages || day >= maxSessionPerDay:
			return ErrChatFull
		case minute >= maxPerMinute:
			return ErrTooFast
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO message (participant_id, role, text, created) VALUES (?, 'user', ?, ?)`, studentID, text, now())
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE participant SET last_active = ? WHERE id = ?`, now(), studentID)
		return err
	})
	return id, err
}

// AddReply stores the AI's answer to the last message.
func (s *Store) AddReply(ctx context.Context, studentID int64, text, model string, u llm.Usage) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO message (participant_id, role, text, created, model, input, cache_read, cache_write, output)
		VALUES (?, 'assistant', ?, ?, ?, ?, ?, ?, ?)`, studentID, text, now(), model, u.Input, u.CacheRead, u.CacheWrite, u.Output)
	return err
}

// EndChat marks the chat as finished by the student.
func (s *Store) EndChat(ctx context.Context, studentID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE participant SET ended = ?1, last_active = ?1 WHERE id = ?2 AND ended IS NULL`, now(), studentID); err != nil {
			return err
		}
		return back(ctx, tx, studentID)
	})
}

// Verdicts of the check that watches the students' messages.
const (
	OK       = "ok"
	Nonsense = "nonsense"
	OffTopic = "off_topic"
	Insult   = "insult"
	Distress = "distress"
)

// SetVerdict stores the result of the check and reports whether the message was
// flagged. Nonsense and off-topic messages count from the second in a row, and
// only once until the teacher dismisses the flag.
func (s *Store) SetVerdict(ctx context.Context, studentID, messageID int64, verdict, reason string) (flagged bool, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := changedOne(tx.ExecContext(ctx, `UPDATE message SET verdict = ? WHERE id = ? AND participant_id = ?`, verdict, messageID, studentID)); err != nil {
			return err
		}
		switch verdict {
		case Insult, Distress:
			flagged = true
		case Nonsense, OffTopic:
			err := tx.QueryRowContext(ctx, `SELECT
				coalesce((SELECT verdict FROM message WHERE participant_id = ?1 AND role = 'user' AND id < ?2 ORDER BY id DESC LIMIT 1), '') IN ('nonsense', 'off_topic')
				AND NOT EXISTS (SELECT 1 FROM event WHERE participant_id = ?1 AND kind IN ('nonsense', 'off_topic') AND done IS NULL)`, studentID, messageID).Scan(&flagged)
			if err != nil {
				return err
			}
		}
		if !flagged {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO event (participant_id, message_id, kind, text, created) VALUES (?, ?, ?, ?, ?)`, studentID, messageID, verdict, reason, now())
		return err
	})
	return flagged, err
}

// Ask records that the student calls the teacher. A second call before the
// teacher has reacted replaces the first.
func (s *Store) Ask(ctx context.Context, studentID int64, text string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM event WHERE participant_id = ? AND kind = 'question' AND done IS NULL`, studentID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO event (participant_id, kind, text, created) VALUES (?, 'question', ?, ?)`, studentID, text, now())
		return err
	})
}

// ShortAbsence is how long a student may leave the page without a mark.
const ShortAbsence = 5 * time.Second

// SetAway records that the student left the page or came back.
func (s *Store) SetAway(ctx context.Context, studentID int64, away bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if !away {
			return back(ctx, tx, studentID)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO event (participant_id, kind, text, created) SELECT id, 'away', '', ?2 FROM participant
			WHERE id = ?1 AND ended IS NULL AND NOT EXISTS (SELECT 1 FROM event WHERE participant_id = ?1 AND kind = 'away' AND done IS NULL)`, studentID, now())
		return err
	})
}

func back(ctx context.Context, tx *sql.Tx, studentID int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM event WHERE participant_id = ? AND kind = 'away' AND done IS NULL AND created > ?`, studentID, now()-ShortAbsence.Milliseconds()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE event SET done = ? WHERE participant_id = ? AND kind = 'away' AND done IS NULL`, now(), studentID)
	return err
}

type Event struct {
	ID        int64
	MessageID int64 // 0 if it does not belong to a message
	Kind      string
	Text      string
	Created   time.Time
	Done      time.Time // zero while open
}

func (s *Store) Events(ctx context.Context, studentID int64) ([]Event, error) {
	return list(ctx, s.db, func(scan func(...any) error) (e Event, err error) {
		var created, done int64
		err = scan(&e.ID, &e.MessageID, &e.Kind, &e.Text, &created, &done)
		e.Created = time.UnixMilli(created)
		if done != 0 {
			e.Done = time.UnixMilli(done)
		}
		return e, err
	}, `SELECT id, coalesce(message_id, 0), kind, text, created, coalesce(done, 0) FROM event WHERE participant_id = ? ORDER BY created, id`, studentID)
}

// CloseEvent dismisses a flag or marks a question as answered.
func (s *Store) CloseEvent(ctx context.Context, sessionID, id int64) error {
	return changedOne(s.db.ExecContext(ctx, `UPDATE event SET done = coalesce(done, ?) WHERE id = ? AND kind != 'away'
		AND participant_id IN (SELECT id FROM participant WHERE session_id = ?)`, now(), id, sessionID))
}

func (s *Store) SetKeepMonths(ctx context.Context, teacherID int64, months int) error {
	return changedOne(s.db.ExecContext(ctx, `UPDATE teacher SET keep_months = ? WHERE id = ?`, months, teacherID))
}

// DeleteExpired removes chats, and then empty sessions, that are older than
// their teacher wants to keep them.
func (s *Store) DeleteExpired(ctx context.Context, at time.Time) (chats int64, err error) {
	teachers, err := list(ctx, s.db, func(scan func(...any) error) (t Teacher, err error) {
		return t, scan(&t.ID, &t.KeepMonths)
	}, `SELECT id, keep_months FROM teacher`)
	if err != nil {
		return 0, err
	}
	for _, t := range teachers {
		limit := at.AddDate(0, -t.KeepMonths, 0).UnixMilli()
		err := s.tx(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `DELETE FROM participant WHERE last_active < ? AND session_id IN (SELECT id FROM session WHERE teacher_id = ?)`, limit, t.ID)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			chats += n
			if _, err := tx.ExecContext(ctx, `DELETE FROM session WHERE teacher_id = ? AND created < ? AND NOT EXISTS (SELECT 1 FROM participant WHERE session_id = session.id)`, t.ID, limit); err != nil {
				return err
			}
			return dropUnusedImages(ctx, tx, t.ID)
		})
		if err != nil {
			return chats, err
		}
	}
	return chats, nil
}

func now() int64 { return time.Now().UnixMilli() }

func list[T any](ctx context.Context, db *sql.DB, scan func(func(...any) error) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []T
	for rows.Next() {
		v, err := scan(rows.Scan)
		if err != nil {
			return nil, err
		}
		all = append(all, v)
	}
	return all, rows.Err()
}
