package web

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/close2/rahmen-chat/internal/store"
)

// A hub tells open session pages that something has changed. The pages then
// fetch the new state themselves, so a missed message does no harm.
type hub struct {
	mu   sync.Mutex
	subs map[int64]map[chan struct{}]bool
}

func (h *hub) subscribe(session int64) (changed chan struct{}, cancel func()) {
	changed = make(chan struct{}, 1)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[int64]map[chan struct{}]bool{}
	}
	if h.subs[session] == nil {
		h.subs[session] = map[chan struct{}]bool{}
	}
	h.subs[session][changed] = true
	return changed, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.subs[session], changed)
		if len(h.subs[session]) == 0 {
			delete(h.subs, session)
		}
	}
}

func (h *hub) notify(session int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subs[session] {
		select {
		case c <- struct{}{}:
		default: // already has news to fetch
		}
	}
}

const heartbeat = 20 * time.Second

// changes is the live connection of a session page.
func (s *Server) changes(w http.ResponseWriter, r *http.Request, t store.Teacher) error {
	v, err := s.session(r, t)
	if err != nil {
		return err
	}
	changed, cancel := s.live.subscribe(v.ID)
	defer cancel()
	send := startEvents(w)
	// The tunnel drops connections that stay silent.
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	event := "hello"
	for {
		if send(event, "") != nil {
			return nil
		}
		select {
		case <-changed:
			event = "change"
		case <-beat.C:
			event = "beat"
		case <-r.Context().Done():
			return nil
		case <-s.stop:
			return nil
		}
	}
}

// turns makes sure that only one reply per student is written at a time.
type turns struct {
	mu   sync.Mutex
	busy map[int64]chan struct{}
}

// take waits for the student's turn. The caller must call release.
func (t *turns) take(ctx context.Context, student int64) (release func(), err error) {
	for {
		t.mu.Lock()
		if t.busy == nil {
			t.busy = map[int64]chan struct{}{}
		}
		other, taken := t.busy[student]
		if !taken {
			mine := make(chan struct{})
			t.busy[student] = mine
			t.mu.Unlock()
			return func() {
				t.mu.Lock()
				defer t.mu.Unlock()
				delete(t.busy, student)
				close(mine)
			}, nil
		}
		t.mu.Unlock()
		select {
		case <-other:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func clock(t time.Time) string { return t.Local().Format("15:04") }

// when gives the time, with the date unless it is today.
func when(t time.Time) string {
	if t = t.Local(); t.Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("02/01/2006 15:04")
}

func (s *Server) length(from, to time.Time) string {
	d := to.Sub(from)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h %02d", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d %s", int(d.Hours()/24), s.texts["time.days"])
}
