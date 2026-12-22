package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// OpenAICompatible talks to any server offering OpenAI's chat completions
// interface: OpenAI, Mistral, OpenRouter, Ollama and others.
type OpenAICompatible struct {
	Key     string
	BaseURL string // up to and including the version, such as https://api.openai.com/v1
}

func (o OpenAICompatible) Stream(ctx context.Context, req Request, onText func(string) error) (Result, error) {
	type message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	messages := []message{{"system", req.System}}
	for _, m := range req.Messages {
		messages = append(messages, message{string(m.Role), m.Text})
	}
	body := map[string]any{
		"model":          req.Model,
		"messages":       messages,
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	// OpenAI renamed this field; most compatible servers kept the old name.
	if strings.HasPrefix(o.BaseURL, "https://api.openai.com/") {
		body["max_completion_tokens"] = req.MaxTokens
	} else {
		body["max_tokens"] = req.MaxTokens
	}
	if req.Schema != nil {
		body["response_format"] = map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "reply", "strict": true, "schema": req.Schema},
		}
	}
	header := http.Header{}
	if o.Key != "" {
		header.Set("Authorization", "Bearer "+o.Key)
	}
	res, err := post(ctx, strings.TrimRight(o.BaseURL, "/")+"/chat/completions", header, body)
	if err != nil {
		return Result{}, err
	}
	defer res.Body.Close()

	var out Result
	var text strings.Builder
	var finish string
	err = readEvents(res.Body, func(data []byte) error {
		if string(data) == "[DONE]" {
			return errDone
		}
		var ev struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				Prompt     int `json:"prompt_tokens"`
				Completion int `json:"completion_tokens"`
				Details    struct {
					Cached int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return &Error{Kind: KindUnavailable, Detail: "unreadable event: " + err.Error()}
		}
		if ev.Error != nil {
			return &Error{Kind: KindUnavailable, Detail: ev.Error.Message}
		}
		if u := ev.Usage; u != nil {
			out.Usage = Usage{Input: u.Prompt - u.Details.Cached, CacheRead: u.Details.Cached, Output: u.Completion}
		}
		for _, c := range ev.Choices {
			if c.FinishReason != "" {
				finish = c.FinishReason
			}
			if c.Delta.Content == "" {
				continue
			}
			text.WriteString(c.Delta.Content)
			if onText != nil {
				if err := onText(c.Delta.Content); err != nil {
					return err
				}
			}
		}
		return nil
	})
	out.Text = text.String()
	if err != nil && err != errDone {
		return out, err
	}
	switch finish {
	case "":
		return out, &Error{Kind: KindUnavailable, Detail: "the stream ended early"}
	case "content_filter":
		return out, &Error{Kind: KindRefused, Status: http.StatusOK, Detail: "the provider declined to answer"}
	}
	out.Truncated = finish == "length"
	return out, nil
}
