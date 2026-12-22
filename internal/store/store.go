// Package store keeps everything in one SQLite file, images included, so a
// backup is a single file.
package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/close2/rahmen-chat/internal/prompt"
)

// defaultChatModel made the fewest mistakes in our comparison, see docs/plan.md.
const defaultChatModel = "claude-opus-5-5"

var ErrNotFound = errors.New("not found")

type Store struct {
	db   *sql.DB
	aead cipher.AEAD
}

// migrations run in order, each once. Never change one that has been released;
// append a new one.
var migrations = []string{
	`CREATE TABLE teacher (
		id          INTEGER PRIMARY KEY,
		email       TEXT NOT NULL UNIQUE,
		provider    TEXT NOT NULL DEFAULT 'anthropic',
		base_url    TEXT NOT NULL DEFAULT '',
		api_key     BLOB,
		chat_model  TEXT NOT NULL DEFAULT 'claude-sonnet-5-5',
		check_model TEXT NOT NULL DEFAULT 'claude-haiku-5-5',
		created     INTEGER NOT NULL
	) STRICT;
	CREATE TABLE image (
		id         TEXT PRIMARY KEY,
		teacher_id INTEGER NOT NULL REFERENCES teacher(id) ON DELETE CASCADE,
		type       TEXT NOT NULL,
		data       BLOB NOT NULL
	) STRICT;
	CREATE TABLE bot (
		id           INTEGER PRIMARY KEY,
		teacher_id   INTEGER NOT NULL REFERENCES teacher(id) ON DELETE CASCADE,
		title        TEXT NOT NULL,
		instructions TEXT NOT NULL,
		rules        TEXT NOT NULL,
		level        TEXT NOT NULL,
		ai_name      TEXT NOT NULL,
		welcome      TEXT NOT NULL,
		language     TEXT NOT NULL,
		voice        TEXT NOT NULL,
		description  TEXT NOT NULL,
		subject      TEXT NOT NULL,
		avatar       TEXT REFERENCES image(id),
		thumbnail    TEXT REFERENCES image(id),
		created      INTEGER NOT NULL
	) STRICT;
	CREATE INDEX bot_teacher ON bot(teacher_id);`,

	// Times in these tables are in milliseconds.
	`ALTER TABLE teacher ADD COLUMN keep_months INTEGER NOT NULL DEFAULT 12;
	UPDATE teacher SET chat_model = 'claude-opus-5-5' WHERE provider = 'anthropic' AND chat_model = 'claude-sonnet-5-5';
	CREATE TABLE session (
		id         INTEGER PRIMARY KEY,
		teacher_id INTEGER NOT NULL REFERENCES teacher(id) ON DELETE CASCADE,
		bot_id     INTEGER REFERENCES bot(id) ON DELETE SET NULL,
		token      TEXT NOT NULL UNIQUE, -- in the students' link
		name       TEXT NOT NULL,
		bot        TEXT NOT NULL,        -- JSON copy of the bot at the start
		avatar     TEXT REFERENCES image(id),
		thumbnail  TEXT REFERENCES image(id),
		questions  INTEGER NOT NULL,     -- "I have a question" button shown
		open       INTEGER NOT NULL DEFAULT 1,
		problem    TEXT NOT NULL DEFAULT '', -- kind of the last LLM failure
		created    INTEGER NOT NULL
	) STRICT;
	CREATE INDEX session_teacher ON session(teacher_id);
	CREATE INDEX session_bot ON session(bot_id);
	CREATE TABLE participant (
		id          INTEGER PRIMARY KEY,
		session_id  INTEGER NOT NULL REFERENCES session(id) ON DELETE CASCADE,
		secret      TEXT NOT NULL UNIQUE, -- in the student's cookie
		name        TEXT NOT NULL,
		started     INTEGER NOT NULL,
		last_active INTEGER NOT NULL,
		ended       INTEGER
	) STRICT;
	CREATE INDEX participant_session ON participant(session_id);
	CREATE TABLE message (
		id             INTEGER PRIMARY KEY,
		participant_id INTEGER NOT NULL REFERENCES participant(id) ON DELETE CASCADE,
		role           TEXT NOT NULL, -- "user" or "assistant"
		text           TEXT NOT NULL,
		created        INTEGER NOT NULL,
		verdict        TEXT NOT NULL DEFAULT '', -- result of the check
		model          TEXT NOT NULL DEFAULT '',
		input          INTEGER NOT NULL DEFAULT 0,
		cache_read     INTEGER NOT NULL DEFAULT 0,
		cache_write    INTEGER NOT NULL DEFAULT 0,
		output         INTEGER NOT NULL DEFAULT 0
	) STRICT;
	CREATE INDEX message_participant ON message(participant_id);
	CREATE TABLE event (
		id             INTEGER PRIMARY KEY,
		participant_id INTEGER NOT NULL REFERENCES participant(id) ON DELETE CASCADE,
		message_id     INTEGER REFERENCES message(id) ON DELETE CASCADE,
		kind           TEXT NOT NULL, -- "question", "away", or a verdict
		text           TEXT NOT NULL,
		created        INTEGER NOT NULL,
		done           INTEGER -- dismissed, answered, or back on the page
	) STRICT;
	CREATE INDEX event_participant ON event(participant_id);
	CREATE INDEX event_message ON event(message_id);`,
}

// Open opens or creates the database in dir. masterKey has 32 bytes and
// encrypts the teachers' API keys.
func Open(dir string, masterKey []byte) (*Store, error) {
	s, err := open(dir, masterKey)
	if err != nil {
		return nil, err
	}
	if err := s.migrate(); err != nil {
		s.db.Close()
		return nil, fmt.Errorf("database in %s: %w", dir, err)
	}
	return s, nil
}

// OpenForBackup opens an existing database without upgrading it, so that a
// backup can be made with a new version of the program before an update.
func OpenForBackup(dir string, masterKey []byte) (*Store, error) {
	if _, err := os.Stat(filepath.Join(dir, fileName)); err != nil {
		return nil, err
	}
	return open(dir, masterKey)
}

const fileName = "rahmen-chat.db"

func open(dir string, masterKey []byte) (*Store, error) {
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	file := filepath.Join(dir, fileName)
	// Create the file ourselves so that only our user can read it.
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	// synchronous=normal does not wait for the disk at every change, which can
	// take seconds on a busy machine. A power failure may cost the last few
	// messages, but does not damage the database.
	dsn := (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: file}).EscapedPath()}).String() +
		"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)&_pragma=journal_mode(wal)&_pragma=synchronous(normal)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, aead: aead}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error {
	var n int
	return s.db.QueryRowContext(ctx, `SELECT count(*) FROM teacher`).Scan(&n)
}

// Backup writes a consistent copy to file, which must not exist yet.
func (s *Store) Backup(ctx context.Context, file string) error {
	if _, err := os.Lstat(file); err == nil {
		return fmt.Errorf("%s already exists", file)
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	// VACUUM INTO accepts an existing empty file and keeps its permissions.
	_, err = s.db.ExecContext(ctx, `VACUUM INTO ?`, file)
	return err
}

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("written by a newer version of the program")
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err = tx.Exec(migrations[i]); err == nil {
			_, err = tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1))
		}
		if err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

type Teacher struct {
	ID         int64
	Email      string
	Provider   string // "anthropic" or "openai"
	BaseURL    string // only for "openai"
	HasKey     bool
	ChatModel  string
	CheckModel string
	KeepMonths int // chats are deleted after this time without activity
}

// EnsureTeacher returns the teacher with this e-mail, creating it if needed.
func (s *Store) EnsureTeacher(ctx context.Context, email string) (Teacher, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return Teacher{}, errors.New("empty e-mail address")
	}
	const query = `SELECT id, email, provider, base_url, api_key IS NOT NULL, chat_model, check_model, keep_months FROM teacher WHERE email = ?`
	var t Teacher
	scan := func() error {
		return s.db.QueryRowContext(ctx, query, email).Scan(&t.ID, &t.Email, &t.Provider, &t.BaseURL, &t.HasKey, &t.ChatModel, &t.CheckModel, &t.KeepMonths)
	}
	err := scan()
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO teacher (email, chat_model, created) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, email, defaultChatModel, time.Now().Unix()); err != nil {
			return t, err
		}
		err = scan()
	}
	return t, err
}

// SaveProvider stores the provider settings. An empty key keeps the present
// one, but only for the same provider and address: otherwise a saved key could
// be sent somewhere it was not meant for.
func (s *Store) SaveProvider(ctx context.Context, t Teacher, key string) error {
	var sealed []byte
	if key != "" {
		sealed = s.aead.Seal(nil, nil, []byte(key), keyContext(t.ID))
	}
	_, err := s.db.ExecContext(ctx, `UPDATE teacher SET
		api_key = CASE WHEN ?1 IS NOT NULL THEN ?1 WHEN provider = ?2 AND base_url = ?3 THEN api_key END,
		provider = ?2, base_url = ?3, chat_model = ?4, check_model = ?5 WHERE id = ?6`,
		nullBytes(sealed), t.Provider, t.BaseURL, t.ChatModel, t.CheckModel, t.ID)
	return err
}

// APIKey returns the teacher's key, or "" if none is stored.
func (s *Store) APIKey(ctx context.Context, teacherID int64) (string, error) {
	var sealed []byte
	if err := s.db.QueryRowContext(ctx, `SELECT api_key FROM teacher WHERE id = ?`, teacherID).Scan(&sealed); err != nil {
		return "", notFound(err)
	}
	if sealed == nil {
		return "", nil
	}
	key, err := s.aead.Open(nil, nil, sealed, keyContext(teacherID))
	if err != nil {
		return "", errors.New("the stored API key cannot be decrypted; was the master key replaced?")
	}
	return string(key), nil
}

// keyContext ties an encrypted key to its owner's row.
func keyContext(teacherID int64) []byte { return fmt.Appendf(nil, "teacher:%d", teacherID) }

func nullBytes(b []byte) any {
	if b == nil {
		return nil
	}
	return b
}

type Bot struct {
	ID int64 `json:"-"`
	prompt.Bot
	Voice       string `json:"voice"` // "female" or "male"
	Description string `json:"description"`
	Subject     string `json:"subject"`
	Avatar      string `json:"-"` // image ID or ""
	Thumbnail   string `json:"-"`
}

const botColumns = `id, title, instructions, rules, level, ai_name, welcome, language, voice, description, subject, coalesce(avatar, ''), coalesce(thumbnail, '')`

func (b *Bot) fields() []any {
	return []any{&b.ID, &b.Title, &b.Instructions, &b.Rules, &b.Level, &b.AIName, &b.Welcome, &b.Language, &b.Voice, &b.Description, &b.Subject, &b.Avatar, &b.Thumbnail}
}

func (s *Store) Bots(ctx context.Context, teacherID int64) ([]Bot, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+botColumns+` FROM bot WHERE teacher_id = ? ORDER BY created DESC, id DESC`, teacherID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bots []Bot
	for rows.Next() {
		var b Bot
		if err := rows.Scan(b.fields()...); err != nil {
			return nil, err
		}
		bots = append(bots, b)
	}
	return bots, rows.Err()
}

func (s *Store) Bot(ctx context.Context, teacherID, id int64) (Bot, error) {
	var b Bot
	err := s.db.QueryRowContext(ctx, `SELECT `+botColumns+` FROM bot WHERE id = ? AND teacher_id = ?`, id, teacherID).Scan(b.fields()...)
	return b, notFound(err)
}

// SaveBot stores b, as a new bot if b.ID is 0, and returns its ID. New images
// replace the present ones; nil keeps them.
func (s *Store) SaveBot(ctx context.Context, teacherID int64, b Bot, avatar, thumbnail *Image) (int64, error) {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		for _, i := range []struct {
			img *Image
			id  *string
		}{{avatar, &b.Avatar}, {thumbnail, &b.Thumbnail}} {
			if i.img == nil {
				continue
			}
			*i.id = Token()
			if _, err := tx.ExecContext(ctx, `INSERT INTO image (id, teacher_id, type, data) VALUES (?, ?, ?, ?)`, *i.id, teacherID, i.img.Type, i.img.Data); err != nil {
				return err
			}
		}
		if b.ID == 0 {
			res, err := tx.ExecContext(ctx, `INSERT INTO bot
				(teacher_id, title, instructions, rules, level, ai_name, welcome, language, voice, description, subject, avatar, thumbnail, created)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, nullif(?, ''), nullif(?, ''), ?)`,
				teacherID, b.Title, b.Instructions, b.Rules, b.Level, b.AIName, b.Welcome, b.Language, b.Voice, b.Description, b.Subject, b.Avatar, b.Thumbnail, time.Now().Unix())
			if err != nil {
				return err
			}
			b.ID, err = res.LastInsertId()
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE bot SET title = ?, instructions = ?, rules = ?, level = ?, ai_name = ?, welcome = ?, language = ?,
			voice = ?, description = ?, subject = ?, avatar = nullif(?, ''), thumbnail = nullif(?, '') WHERE id = ? AND teacher_id = ?`,
			b.Title, b.Instructions, b.Rules, b.Level, b.AIName, b.Welcome, b.Language, b.Voice, b.Description, b.Subject, b.Avatar, b.Thumbnail, b.ID, teacherID)
		if err := changedOne(res, err); err != nil {
			return err
		}
		return dropUnusedImages(ctx, tx, teacherID)
	})
	return b.ID, err
}

func (s *Store) DeleteBot(ctx context.Context, teacherID, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM bot WHERE id = ? AND teacher_id = ?`, id, teacherID)
		if err := changedOne(res, err); err != nil {
			return err
		}
		return dropUnusedImages(ctx, tx, teacherID)
	})
}

func dropUnusedImages(ctx context.Context, tx *sql.Tx, teacherID int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM image WHERE teacher_id = ?1 AND NOT EXISTS
		(SELECT 1 FROM bot WHERE bot.teacher_id = ?1 AND image.id IN (bot.avatar, bot.thumbnail))
		AND NOT EXISTS (SELECT 1 FROM session WHERE session.teacher_id = ?1 AND image.id IN (session.avatar, session.thumbnail))`, teacherID)
	return err
}

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func changedOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 0 {
		return err
	}
	return ErrNotFound
}

type Image struct {
	Type string
	Data []byte
}

func (s *Store) Image(ctx context.Context, teacherID int64, id string) (Image, error) {
	var img Image
	err := s.db.QueryRowContext(ctx, `SELECT type, data FROM image WHERE id = ? AND teacher_id = ?`, id, teacherID).Scan(&img.Type, &img.Data)
	return img, notFound(err)
}

// Token returns an unguessable identifier that is safe in URLs.
func Token() string {
	b := make([]byte, 18)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
