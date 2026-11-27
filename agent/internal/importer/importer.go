package importer

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/model"
)

// File reads a VS Code chat export or a simple messages JSON file.
func File(path, sessionID string) ([]model.Event, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw, sessionID, time.Now().UTC())
}

// Parse accepts {"messages":[...]}, {"requests":[...]}, or a top-level array.
func Parse(raw []byte, sessionID string, occurred time.Time) ([]model.Event, error) {
	if sessionID == "" {
		sessionID = "import:" + occurred.UTC().Format("20060102T150405.000000000")
	}
	var top any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("import: %w", err)
	}
	var events []model.Event
	switch doc := top.(type) {
	case []any:
		events = fromMessages(doc, sessionID, occurred)
	case map[string]any:
		if messages, ok := doc["messages"].([]any); ok {
			events = fromMessages(messages, sessionID, occurred)
		} else if requests, ok := doc["requests"].([]any); ok {
			events = fromRequests(requests, sessionID, occurred)
		} else {
			return nil, fmt.Errorf("import: unrecognized object keys %s", strings.Join(keys(doc), ", "))
		}
	default:
		return nil, fmt.Errorf("import: unrecognized JSON")
	}
	if len(events) == 0 {
		return nil, fmt.Errorf("import: no messages found")
	}
	return events, nil
}

func fromMessages(messages []any, sessionID string, occurred time.Time) []model.Event {
	var events []model.Event
	for _, item := range messages {
		msg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role := strings.ToLower(stringField(msg, "role", "actor", "kind"))
		text := stringField(msg, "text", "content", "message", "value")
		if text == "" {
			continue
		}
		ev := base(sessionID, occurred)
		switch role {
		case "user", "human", "prompt":
			ev.Actor = model.ActorUser
			ev.Kind = model.KindPrompt
			ev.Capability.User = true
			ev.Signal = model.SignalStart
		case "assistant", "bot", "model", "response":
			ev.Actor = model.ActorAssistant
			ev.Kind = model.KindResponse
			ev.Capability.Assistant = true
		default:
			ev.Actor = model.ActorAssistant
			ev.Kind = model.KindResponse
			ev.Capability.Assistant = true
		}
		ev.Text = text
		events = append(events, ev)
	}
	return events
}

func fromRequests(requests []any, sessionID string, occurred time.Time) []model.Event {
	var events []model.Event
	for _, item := range requests {
		req, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if message, ok := req["message"].(map[string]any); ok {
			text := stringField(message, "text", "content", "value")
			if text != "" {
				ev := base(sessionID, occurred)
				ev.Actor = model.ActorUser
				ev.Kind = model.KindPrompt
				ev.Text = text
				ev.Signal = model.SignalStart
				ev.Capability.User = true
				events = append(events, ev)
			}
		}
		if text := responseText(req["response"]); text != "" {
			ev := base(sessionID, occurred)
			ev.Actor = model.ActorAssistant
			ev.Kind = model.KindResponse
			ev.Text = text
			ev.Capability.Assistant = true
			events = append(events, ev)
		}
	}
	return events
}

func responseText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var parts []string
		for _, item := range t {
			switch part := item.(type) {
			case string:
				parts = append(parts, part)
			case map[string]any:
				if text := stringField(part, "value", "text", "content", "message"); text != "" {
					parts = append(parts, text)
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n\n"))
	case map[string]any:
		return stringField(t, "value", "text", "content")
	default:
		return ""
	}
}

func base(sessionID string, occurred time.Time) model.Event {
	return model.Event{
		SessionID:  sessionID,
		SourceIDE:  model.SourceImport,
		OccurredAt: occurred,
		Metadata:   map[string]any{"import": true},
	}
}

func stringField(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
