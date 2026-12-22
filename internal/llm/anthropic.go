package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

const (
	anthropicURL     = "https://api.anthropic.com"
	anthropicVersion = "2026-10-21"
)

// Anthropic calls Claude directly over HTTP. There is an official Go SDK; this
// one call does not justify the extra dependency.
type Anthropic struct {
	Key     string
	BaseURL string // empty means the real API
}

func (a Anthropic) Stream(ctx context.Context, req Request, onText func(string) error) (Result, error) {
	type message struct {
		Role    Role   `json:"role"`
		Content string `json:"content"`
	}
	type output struct {
		Effort string `json:"effort,omitempty"`
		Format any    `json:"format,omitempty"`
	}
	body := struct {
		Model        string    `json:"model"`
		MaxTokens    int       `json:"max_tokens"`
		Stream       bool      `json:"stream"`
		System       string    `json:"system,omitempty"`
		Messages     []message `json:"messages"`
		OutputConfig *output   `json:"output_config,omitempty"`
		// The conversation so far is reused from the provider's cache.
		CacheControl any `json:"cache_control,omitempty"`
	}{
		Model: req.Model, MaxTokens: req.MaxTokens, Stream: true, System: req.System,
		CacheControl: map[string]string{"type": "ephemeral"},
	}
	for _, m := range req.Messages {
		body.Messages = append(body.Messages, message{m.Role, m.Text})
	}
	if req.Effort != "" || req.Schema != nil {
		body.OutputConfig = &output{Effort: req.Effort}
		if req.Schema != nil {
			body.OutputConfig.Format = map[string]any{"type": "json_schema", "schema": req.Schema}
		}
	}

	base := a.BaseURL
	if base == "" {
		base = anthropicURL
	}
	res, err := post(ctx, base+"/v1/messages", http.Header{
		"X-Api-Key":         {a.Key},
		"Anthropic-Version": {anthropicVersion},
	}, body)
	if err != nil {
		return Result{}, err
	}
	defer res.Body.Close()

	var out Result
	var text strings.Builder
	var stop string
	finished := false
	err = readEvents(res.Body, func(data []byte) error {
		var ev struct {
			Type    string `json:"type"`
			Message struct {
				Usage anthropicUsage `json:"usage"`
			} `json:"message"`
			Delta struct {
				Type       string `json:"type"`
				Text       string `json:"text"`
				StopReason string `json:"stop_reason"`
			} `json:"delta"`
			Usage anthropicUsage `json:"usage"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return &Error{Kind: KindUnavailable, Detail: "unreadable event: " + err.Error()}
		}
		switch ev.Type {
		case "message_start":
			u := ev.Message.Usage
			out.Usage = Usage{Input: u.Input, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Output: u.Output}
		case "content_block_delta":
			// Other delta types carry the model's reasoning.
			if ev.Delta.Type != "text_delta" {
				return nil
			}
			text.WriteString(ev.Delta.Text)
			if onText != nil {
				return onText(ev.Delta.Text)
			}
		case "message_delta":
			stop = ev.Delta.StopReason
			out.Usage.Output = ev.Usage.Output
		case "message_stop":
			finished = true
		case "error":
			return &Error{Kind: KindUnavailable, Detail: ev.Error.Type + ": " + ev.Error.Message}
		}
		return nil
	})
	out.Text = text.String()
	if err != nil {
		return out, err
	}
	switch {
	case !finished:
		return out, &Error{Kind: KindUnavailable, Detail: "the stream ended early"}
	case stop == "refusal":
		return out, &Error{Kind: KindRefused, Status: http.StatusOK, Detail: "the model declined to answer"}
	}
	out.Truncated = stop == "max_tokens"
	return out, nil
}

type anthropicUsage struct {
	Input      int `json:"input_tokens"`
	CacheRead  int `json:"cache_read_input_tokens"`
	CacheWrite int `json:"cache_creation_input_tokens"`
	Output     int `json:"output_tokens"`
}
