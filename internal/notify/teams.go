// Package notify sends personal messages to Teams through a Teams Workflows webhook
// ("When a Teams webhook request is received" → "Post card in a chat or channel" as the Flow bot).
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Message is one personal chat message.
type Message struct {
	To         string   // work email of the recipient
	Title      string   // bold first line
	Lines      []string // paragraphs
	ButtonText string
	ButtonURL  string
}

// Teams posts messages to a Workflows webhook URL.
type Teams struct {
	url    string
	client *http.Client
}

func NewTeams(url string) *Teams {
	return &Teams{url: url, client: &http.Client{Timeout: 10 * time.Second}}
}

// Send hands the message to the workflow. The workflow posts it as a chat from the Workflows
// bot; whether that succeeded shows only in the workflow's run history.
func (t *Teams) Send(ctx context.Context, m Message) error {
	body, err := json.Marshal(payload(m))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("teams webhook: %w", redact(err, t.url))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("teams webhook: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return nil
}

// redact keeps the webhook URL (which works like a password) out of error messages.
func redact(err error, url string) error {
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), url, "<webhook>"))
}

// payload is the request body: the recipient, a plain-text version, and an Adaptive Card in
// the same "attachments" shape that Teams' own webhook templates use.
func payload(m Message) map[string]any {
	body := []map[string]any{{
		"type": "TextBlock", "text": m.Title, "weight": "Bolder", "size": "Medium", "wrap": true,
	}}
	for _, l := range m.Lines {
		body = append(body, map[string]any{"type": "TextBlock", "text": l, "wrap": true, "spacing": "Small"})
	}
	card := map[string]any{
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
		"type":    "AdaptiveCard",
		"version": "1.4",
		"body":    body,
	}
	if m.ButtonURL != "" {
		card["actions"] = []map[string]any{{"type": "Action.OpenUrl", "title": m.ButtonText, "url": m.ButtonURL}}
	}
	text := m.Title
	for _, l := range m.Lines {
		text += "\n\n" + l
	}
	if m.ButtonURL != "" {
		text += "\n\n" + m.ButtonText + ": " + m.ButtonURL
	}
	return map[string]any{
		"recipient": m.To,
		"text":      text,
		"type":      "message",
		"attachments": []map[string]any{{
			"contentType": "application/vnd.microsoft.card.adaptive",
			"contentUrl":  nil,
			"content":     card,
		}},
	}
}
