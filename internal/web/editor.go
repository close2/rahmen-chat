package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/prompt"
	"github.com/close2/rahmen-chat/internal/store"
)

// Longest texts, in characters. The editor and the check share them.
var limits = map[string]int{
	"title": 150, "ai_name": 80, "level": 60, "subject": 80,
	"instructions": 8000, "rules": 8000, "welcome": 1000, "description": 1500,
}

var (
	levels = []string{"6ème", "5ème", "4ème", "3ème", "Seconde", "Première", "Terminale", "Université",
		"CP", "CE1", "CE2", "CM1", "CM2"}
	subjects = []string{"Langues Étrangères", "Allemand", "Anglais", "Espagnol", "Histoire-Géographie", "Français", "Art", "Musique", "Sciences"}
	voices   = []string{"female", "male"}
)

func (s *Server) showBots(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	bots, err := s.store.Bots(r.Context(), t.ID)
	if err != nil {
		return err
	}
	counts, err := s.store.BotCounts(r.Context(), t.ID)
	if err != nil {
		return err
	}
	total := len(bots)
	query, sort := strings.TrimSpace(r.FormValue("q")), r.FormValue("sort")
	if query != "" {
		want := strings.ToLower(query)
		bots = slices.DeleteFunc(bots, func(b store.Bot) bool {
			return !strings.Contains(strings.ToLower(strings.Join([]string{b.Title, b.Description, b.Level, b.Subject, b.AIName}, "\n")), want)
		})
	}
	if sort == "title" {
		slices.SortStableFunc(bots, func(a, b store.Bot) int {
			return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		})
	}
	return s.render(w, http.StatusOK, "bots", map[string]any{"Title": "bots.title", "Teacher": t, "Bots": bots, "Counts": counts, "Total": total, "Query": query, "Sort": sort})
}

func (s *Server) newBot(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	return s.editor(w, http.StatusOK, t, store.Bot{Bot: prompt.Bot{Language: "de"}, Voice: "female"}, "")
}

func (s *Server) editBot(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	b, err := s.bot(r, t)
	if err != nil {
		return err
	}
	return s.editor(w, http.StatusOK, t, b, "")
}

func (s *Server) editor(w http.ResponseWriter, status int, t store.Teacher, b store.Bot, problem string) error {
	title := "editor.title"
	if b.ID == 0 {
		title = "editor.title_new"
	}
	return s.render(w, status, "editor", map[string]any{
		"Title": title, "Teacher": t, "Bot": b, "Problem": problem, "Limits": limits, "MaxMessage": maxMessage,
		"Levels": levels, "Subjects": subjects, "Voices": voices, "Languages": prompt.Languages(),
	})
}

func (s *Server) saveBot(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	var b store.Bot
	if r.PathValue("id") != "" {
		var err error
		if b, err = s.bot(r, t); err != nil {
			return err
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2*maxUpload+1<<20)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		return errBadRequest
	}
	defer r.MultipartForm.RemoveAll()
	field := func(name string) string {
		return strings.TrimSpace(strings.ReplaceAll(r.PostFormValue(name), "\r\n", "\n"))
	}
	b.Title, b.Instructions, b.Rules, b.Welcome = field("title"), field("instructions"), field("rules"), field("welcome")
	b.Level, b.AIName, b.Subject, b.Description = field("level"), field("ai_name"), field("subject"), field("description")
	b.Language, b.Voice = field("language"), field("voice")
	if key := checkBot(b); key != "" {
		return s.editor(w, http.StatusUnprocessableEntity, t, b, key)
	}
	var images [2]*store.Image
	for i, name := range []string{"avatar", "thumbnail"} {
		img, err := uploaded(r, name)
		if errors.Is(err, errImage) {
			return s.editor(w, http.StatusUnprocessableEntity, t, b, "editor.bad_image")
		}
		if err != nil {
			return err
		}
		images[i] = img
	}
	id, err := s.store.SaveBot(r.Context(), t.ID, b, images[0], images[1])
	if err != nil {
		return err
	}
	http.Redirect(w, r, "/bots/"+strconv.FormatInt(id, 10)+"/edit", http.StatusSeeOther)
	return nil
}

// checkBot returns the text key of the first problem, or "".
func checkBot(b store.Bot) string {
	switch {
	case b.Title == "":
		return "editor.no_title"
	case b.Instructions == "":
		return "editor.no_instructions"
	case b.AIName == "":
		return "editor.no_name"
	case tooLong(b):
		return "editor.too_long"
	case !prompt.KnownLanguage(b.Language) || !slices.Contains(voices, b.Voice):
		return "error.request"
	}
	return ""
}

func tooLong(b store.Bot) bool {
	for name, text := range map[string]string{
		"title": b.Title, "ai_name": b.AIName, "level": b.Level, "subject": b.Subject,
		"instructions": b.Instructions, "rules": b.Rules, "welcome": b.Welcome, "description": b.Description,
	} {
		if utf8.RuneCountInString(text) > limits[name] {
			return true
		}
	}
	return false
}

// uploaded returns the image in a form field, or nil if none was chosen.
func uploaded(r *http.Request, name string) (*store.Image, error) {
	f, head, err := r.FormFile(name)
	if errors.Is(err, http.ErrMissingFile) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if head.Size == 0 {
		return nil, nil
	}
	if head.Size > maxUpload {
		return nil, errImage
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	img, err := cleanImage(data)
	return &img, err
}

func (s *Server) duplicateBot(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	b, err := s.bot(r, t)
	if err != nil {
		return err
	}
	b.ID = 0
	b.Title += " " + s.texts["bots.copy_suffix"]
	id, err := s.store.SaveBot(r.Context(), t.ID, b, nil, nil)
	if err != nil {
		return err
	}
	http.Redirect(w, r, "/bots/"+strconv.FormatInt(id, 10)+"/edit", http.StatusSeeOther)
	return nil
}

func (s *Server) deleteBot(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	b, err := s.bot(r, t)
	if err != nil {
		return err
	}
	if err := s.store.DeleteBot(r.Context(), t.ID, b.ID); err != nil {
		return err
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return nil
}

// preview answers the last message of a conversation held by the browser,
// using the settings as they are in the editor. Nothing is stored.
func (s *Server) preview(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	var in struct {
		Bot      store.Bot     `json:"bot"`
		Messages []llm.Message `json:"messages"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
		return errBadRequest
	}
	if !validConversation(in.Messages) || tooLong(in.Bot) {
		return errBadRequest
	}
	return s.reply(w, r, t, in.Bot.Bot, in.Messages)
}
