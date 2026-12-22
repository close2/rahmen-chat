// Package llm talks to language model providers. The rest of the program only
// knows Client: a system prompt and messages go in, streamed text and token
// usage come out.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Role string

const (
	User      Role = "user"
	Assistant Role = "assistant"
)

type Message struct {
	Role Role   `json:"role"`
	Text string `json:"text"`
}

type Request struct {
	Model    string
	System   string
	Messages []Message
	// MaxTokens includes the model's hidden reasoning, so leave ample room.
	MaxTokens int
	// Effort is how much the model may think: "low", "medium" or "high".
	// Providers without such a setting ignore it.
	Effort string
	// Schema, if set, makes the reply a JSON document of this shape.
	Schema json.RawMessage
}

type Usage struct {
	Input      int // uncached input tokens
	CacheRead  int
	CacheWrite int
	Output     int
}

type Result struct {
	Text  string
	Usage Usage
	// Truncated reports that the reply hit MaxTokens.
	Truncated bool
}

type Client interface {
	// Stream calls onText for each piece of the reply, in order. If onText
	// returns an error, streaming stops with that error. onText may be nil.
	Stream(ctx context.Context, req Request, onText func(string) error) (Result, error)
}

// Kind classifies failures so the interface can explain them.
type Kind string

const (
	KindAuth        Kind = "auth"        // key missing, wrong or revoked
	KindBilling     Kind = "billing"     // no credit left
	KindModel       Kind = "model"       // unknown or retired model
	KindRateLimit   Kind = "rate_limit"  // too many requests
	KindRefused     Kind = "refused"     // the provider declined to answer
	KindRequest     Kind = "request"     // request not accepted
	KindUnavailable Kind = "unavailable" // provider down or unreachable
)

type Error struct {
	Kind   Kind
	Status int
	Detail string // from the provider; for the teacher, never for students
}

func (e *Error) Error() string {
	return fmt.Sprintf("llm: %s (status %d): %s", e.Kind, e.Status, e.Detail)
}

// KindOf returns the kind of err, or KindUnavailable if it is not an *Error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindUnavailable
}

// httpClient does not follow redirects: a redirect could carry the API key to
// a host that is not on the allowlist.
var httpClient = &http.Client{
	Timeout: 5 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

const attempts = 3

// post sends body and returns the successful response. Temporary failures are
// retried; nothing has been streamed at that point, so this is safe.
func post(ctx context.Context, url string, header http.Header, body any) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var last error
	for try := range attempts {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(try*try) * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		req.Header = header.Clone()
		req.Header.Set("Content-Type", "application/json")
		res, err := httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			last = &Error{Kind: KindUnavailable, Detail: err.Error()}
			continue
		}
		if res.StatusCode == http.StatusOK {
			return res, nil
		}
		text, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		e := classify(res.StatusCode, text)
		if e.Kind != KindRateLimit && e.Kind != KindUnavailable {
			return nil, e
		}
		last = e
	}
	return nil, last
}

func classify(status int, body []byte) *Error {
	var parsed struct {
		Error struct {
			Type    string `json:"type"`
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &parsed)
	e := &Error{Status: status, Detail: parsed.Error.Message}
	if e.Detail == "" {
		e.Detail = http.StatusText(status)
	}
	code := fmt.Sprint(parsed.Error.Type, " ", parsed.Error.Code, " ", strings.ToLower(e.Detail))
	switch {
	case status == http.StatusPaymentRequired,
		strings.Contains(code, "billing"),
		strings.Contains(code, "insufficient_quota"),
		strings.Contains(code, "credit balance"):
		e.Kind = KindBilling
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		e.Kind = KindAuth
	case status == http.StatusNotFound:
		e.Kind = KindModel
	case status == http.StatusTooManyRequests:
		e.Kind = KindRateLimit
	case status >= 500:
		e.Kind = KindUnavailable
	default:
		e.Kind = KindRequest
	}
	return e
}

// readEvents calls fn with the data of each server-sent event until the stream
// ends or fn returns an error.
func readEvents(r io.Reader, fn func(data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		data, ok := bytes.CutPrefix(sc.Bytes(), []byte("data:"))
		if !ok {
			continue
		}
		if err := fn(bytes.TrimSpace(data)); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return &Error{Kind: KindUnavailable, Detail: err.Error()}
	}
	return nil
}

var errDone = errors.New("done")
