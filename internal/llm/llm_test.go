package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var ask = Request{Model: "m", System: "sys", MaxTokens: 100, Effort: "low",
	Messages: []Message{{User, "Hallo"}, {Assistant, "Guten Tag"}, {User, "Wer bist du?"}}}

func serve(t *testing.T, status int, body string, seen *map[string]any) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if seen != nil {
			if err := json.Unmarshal(data, seen); err != nil {
				t.Error(err)
			}
			(*seen)["path"] = r.URL.Path
			(*seen)["auth"] = r.Header.Get("Authorization") + r.Header.Get("X-Api-Key")
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s
}

const claudeReply = `event: message_start
data: {"type":"message_start","message":{"usage":{"input_tokens":10,"cache_read_input_tokens":7,"output_tokens":1}}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"secret"}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Ich bin "}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Paul."}}

data: {"type":"message_delta","delta":{"stop_reason":"STOP"},"usage":{"output_tokens":9}}

data: {"type":"message_stop"}

`

func TestAnthropic(t *testing.T) {
	seen := map[string]any{}
	s := serve(t, 200, strings.Replace(claudeReply, "STOP", "end_turn", 1), &seen)
	var parts []string
	got, err := Anthropic{Key: "k", BaseURL: s.URL}.Stream(context.Background(), ask, func(p string) error {
		parts = append(parts, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "Ich bin Paul." || strings.Join(parts, "|") != "Ich bin |Paul." {
		t.Errorf("text %q, parts %q", got.Text, parts)
	}
	if got.Usage != (Usage{Input: 10, CacheRead: 7, Output: 9}) {
		t.Errorf("usage %+v", got.Usage)
	}
	if seen["path"] != "/v1/messages" || seen["auth"] != "k" || seen["system"] != "sys" || len(seen["messages"].([]any)) != 3 {
		t.Errorf("request %v", seen)
	}
}

func TestAnthropicStops(t *testing.T) {
	s := serve(t, 200, strings.Replace(claudeReply, "STOP", "refusal", 1), nil)
	if _, err := (Anthropic{BaseURL: s.URL}).Stream(context.Background(), ask, nil); KindOf(err) != KindRefused {
		t.Errorf("refusal: %v", err)
	}
	s = serve(t, 200, strings.Split(claudeReply, `data: {"type":"message_delta"`)[0], nil)
	if _, err := (Anthropic{BaseURL: s.URL}).Stream(context.Background(), ask, nil); KindOf(err) != KindUnavailable {
		t.Errorf("cut off stream: %v", err)
	}
}

func TestOpenAICompatible(t *testing.T) {
	seen := map[string]any{}
	s := serve(t, 200, `data: {"choices":[{"delta":{"content":"Guten "}}]}

data: {"choices":[{"delta":{"content":"Tag"},"finish_reason":"stop"}]}

data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":5}}}

data: [DONE]

`, &seen)
	got, err := OpenAICompatible{Key: "k", BaseURL: s.URL + "/v1/"}.Stream(context.Background(), ask, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "Guten Tag" || got.Usage != (Usage{Input: 15, CacheRead: 5, Output: 3}) {
		t.Errorf("got %+v", got)
	}
	if seen["path"] != "/v1/chat/completions" || seen["auth"] != "Bearer k" || len(seen["messages"].([]any)) != 4 {
		t.Errorf("request %v", seen)
	}
}

func TestErrorKinds(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   Kind
	}{
		{401, `{"error":{"type":"authentication_error","message":"invalid x-api-key"}}`, KindAuth},
		{400, `{"error":{"type":"invalid_request_error","message":"Your credit balance is too low"}}`, KindBilling},
		{429, `{"error":{"code":"insufficient_quota","message":"quota"}}`, KindBilling},
		{404, `{"error":{"type":"not_found_error","message":"model: x"}}`, KindModel},
		{400, `not json`, KindRequest},
		{307, ``, KindRequest},
	} {
		s := serve(t, c.status, c.body, nil)
		_, err := Anthropic{BaseURL: s.URL}.Stream(context.Background(), ask, nil)
		if KindOf(err) != c.want {
			t.Errorf("%d %s: got %v, want %s", c.status, c.body, err, c.want)
		}
	}
}

func TestRetriesTemporaryFailure(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 1 {
			w.WriteHeader(529)
			return
		}
		io.WriteString(w, strings.Replace(claudeReply, "STOP", "end_turn", 1))
	}))
	defer s.Close()
	if _, err := (Anthropic{BaseURL: s.URL}).Stream(context.Background(), ask, nil); err != nil || calls != 2 {
		t.Errorf("calls %d, err %v", calls, err)
	}
}
