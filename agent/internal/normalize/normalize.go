package normalize

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xdps/lets-continue/agent/internal/model"
)

// Document is one hook delivery written by the spool.
type Document struct {
	SpoolID        string
	ReceivedAt     time.Time
	Source         string
	AdapterVersion string
	Payload        map[string]any
}

// Events converts one hook payload into zero or more normalized events.
// Thoughts are dropped unless includeThoughts is set. Tool bodies are truncated.
func Events(doc Document, includeThoughts bool, toolMax int) []model.Event {
	if toolMax <= 0 {
		toolMax = 2048
	}
	payload := doc.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	eventName := canonical(firstString(payload, "hook_event_name", "hookEventName"))
	sessionID := firstString(payload, "conversation_id", "conversationId", "session_id", "sessionId")
	if sessionID == "" {
		sessionID = "unscoped:" + doc.SpoolID
	}
	workspace := workspaceOf(payload)
	occurred := timeOf(payload, doc.ReceivedAt)
	generation := firstString(payload, "generation_id", "generationId")
	base := model.Event{
		SessionID:    sessionID,
		SourceIDE:    doc.Source,
		OccurredAt:   occurred,
		Workspace:    workspace,
		Roots:        rootsOf(payload),
		GenerationID: generation,
		Metadata: map[string]any{
			"hook":           eventName,
			"adapterVersion": doc.AdapterVersion,
			"spoolId":        doc.SpoolID,
			"model":          firstString(payload, "model"),
		},
	}
	if base.Metadata["model"] == "" {
		delete(base.Metadata, "model")
	}

	switch eventName {
	case "sessionstart":
		ev := cloneEvent(base)
		ev.Actor = model.ActorSystem
		ev.Kind = model.KindSessionNote
		ev.Signal = model.SignalStart
		mode := firstString(payload, "composer_mode", "composerMode")
		ev.Text = "session started"
		if mode != "" {
			ev.Text = "session started (" + mode + ")"
			ev.Metadata["mode"] = mode
		}
		return []model.Event{ev}
	case "beforesubmitprompt", "userpromptsubmit", "userpromptsubmitted":
		text := firstString(payload, "prompt")
		ev := cloneEvent(base)
		ev.Actor = model.ActorUser
		ev.Kind = model.KindPrompt
		ev.Signal = model.SignalStart
		ev.Text = text
		ev.Capability.User = true
		if paths := attachmentPaths(payload); len(paths) > 0 {
			ev.Metadata["attachments"] = paths
		}
		return []model.Event{ev}
	case "afteragentresponse":
		ev := cloneEvent(base)
		ev.Actor = model.ActorAssistant
		ev.Kind = model.KindResponse
		ev.Text = firstString(payload, "text")
		ev.Capability.Assistant = true
		return []model.Event{ev}
	case "afteragentthought":
		if !includeThoughts {
			return nil
		}
		ev := cloneEvent(base)
		ev.Actor = model.ActorAssistant
		ev.Kind = model.KindThought
		ev.Text = firstString(payload, "text")
		ev.Capability.Thoughts = true
		return []model.Event{ev}
	case "pretooluse":
		return []model.Event{toolEvent(base, model.KindToolUse, payload, toolMax)}
	case "posttooluse", "posttoolusefailure":
		ev := toolEvent(base, model.KindToolResult, payload, toolMax)
		if eventName == "posttoolusefailure" {
			ev.Metadata["failure"] = firstString(payload, "failure_type", "failureType", "error_message", "error")
		}
		return []model.Event{ev}
	case "stop", "agentstop":
		ev := cloneEvent(base)
		ev.Actor = model.ActorSystem
		ev.Kind = model.KindSessionNote
		status := firstString(payload, "status", "stop_reason", "stopReason")
		if status == "" {
			status = "end_turn"
		}
		ev.Text = "turn stopped (" + status + ")"
		ev.Metadata["stopStatus"] = status
		events := []model.Event{ev}
		events = append(events, transcriptEvents(ev, payload)...)
		return events
	case "sessionend":
		ev := cloneEvent(base)
		ev.Actor = model.ActorSystem
		ev.Kind = model.KindSessionNote
		reason := strings.ToLower(firstString(payload, "reason"))
		if reason == "" {
			reason = "unknown"
		}
		ev.Text = "session end (" + reason + ")"
		ev.Metadata["reason"] = reason
		ev.Signal = endSignal(reason)
		events := []model.Event{ev}
		events = append(events, transcriptEvents(ev, payload)...)
		return events
	case "subagentstart", "subagentstop", "precompact":
		ev := cloneEvent(base)
		ev.Actor = model.ActorSystem
		ev.Kind = model.KindSessionNote
		ev.Text = strings.ReplaceAll(eventName, "subagent", "subagent ")
		return []model.Event{ev}
	default:
		ev := cloneEvent(base)
		ev.Actor = model.ActorSystem
		ev.Kind = model.KindSessionNote
		if eventName == "" {
			ev.Text = "unrecognized hook payload"
		} else {
			ev.Text = "unrecognized hook " + eventName
		}
		ev.Metadata["gap"] = true
		return []model.Event{ev}
	}
}

func endSignal(reason string) string {
	switch reason {
	case "user_close", "user_exit":
		return model.SignalFinalize
	case "window_close", "aborted", "abort", "error":
		return model.SignalPause
	default:
		// "completed" and "complete" are ambiguous across Cursor and Copilot.
		return model.SignalAmbiguousEnd
	}
}

func cloneEvent(base model.Event) model.Event {
	ev := base
	ev.Metadata = copyMeta(base.Metadata)
	ev.Capability = model.Capability{}
	return ev
}

func toolEvent(base model.Event, kind string, payload map[string]any, toolMax int) model.Event {
	ev := cloneEvent(base)
	ev.Actor = model.ActorTool
	ev.Kind = kind
	name := firstString(payload, "tool_name", "toolName")
	if name == "" {
		name = "tool"
	}
	ev.Metadata["tool"] = name
	if id := firstString(payload, "tool_use_id", "toolUseId", "toolCallId"); id != "" {
		ev.Metadata["toolUseId"] = id
	}
	var body string
	if kind == model.KindToolUse {
		body = truncate(compactJSON(payload["tool_input"], payload["toolInput"], payload["toolArgs"]), toolMax)
	} else {
		body = truncate(firstBody(payload, "tool_output", "toolOutput", "result", "output", "error_message", "error"), toolMax)
	}
	ev.Text = name
	if body != "" {
		ev.Text = name + "\n" + body
	}
	ev.Capability.Tools = true
	return ev
}

func transcriptEvents(base model.Event, payload map[string]any) []model.Event {
	if raw, ok := payload["__transcript"].(string); ok && strings.TrimSpace(raw) != "" {
		return parseTranscript(base, raw)
	}
	path := firstString(payload, "transcript_path", "transcriptPath")
	if path == "" {
		return nil
	}
	base.Metadata["transcriptPath"] = path
	return nil
}

func parseTranscript(base model.Event, raw string) []model.Event {
	var events []model.Event
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var item map[string]any
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			continue
		}
		typ := canonical(firstString(item, "type"))
		data, _ := item["data"].(map[string]any)
		if data == nil {
			data = item
		}
		text := firstString(data, "content", "text", "message")
		ev := base
		ev.Signal = model.SignalNone
		ev.Capability = model.Capability{Transcript: true}
		switch typ {
		case "user.message", "user":
			if text == "" {
				continue
			}
			ev.Actor = model.ActorUser
			ev.Kind = model.KindPrompt
			ev.Text = text
			ev.Capability.User = true
			ev.Metadata = copyMeta(base.Metadata)
			ev.Metadata["fromTranscript"] = true
		case "assistant.message", "assistant":
			if text == "" {
				continue
			}
			ev.Actor = model.ActorAssistant
			ev.Kind = model.KindResponse
			ev.Text = text
			ev.Capability.Assistant = true
			ev.Metadata = copyMeta(base.Metadata)
			ev.Metadata["fromTranscript"] = true
		default:
			continue
		}
		events = append(events, ev)
	}
	return events
}

func copyMeta(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func canonical(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	replacer := strings.NewReplacer("_", "", "-", "", " ", "")
	return replacer.Replace(name)
}

func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		v, ok := m[key]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case string:
			if strings.TrimSpace(t) != "" {
				return t
			}
		}
	}
	return ""
}

// rootsOf returns every workspace root a hook reported, or the working directory.
func rootsOf(m map[string]any) []string {
	var out []string
	for _, key := range []string{"workspace_roots", "workspaceRoots"} {
		roots, _ := m[key].([]any)
		for _, r := range roots {
			if s, ok := r.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if cwd := firstString(m, "cwd"); cwd != "" {
		return []string{cwd}
	}
	return nil
}

func workspaceOf(m map[string]any) string {
	if roots, ok := m["workspace_roots"].([]any); ok && len(roots) > 0 {
		if s, ok := roots[0].(string); ok {
			return s
		}
	}
	if roots, ok := m["workspaceRoots"].([]any); ok && len(roots) > 0 {
		if s, ok := roots[0].(string); ok {
			return s
		}
	}
	return firstString(m, "cwd")
}

func timeOf(m map[string]any, fallback time.Time) time.Time {
	if s := firstString(m, "timestamp"); s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC()
		}
	}
	if n, ok := m["timestamp"].(float64); ok && n > 0 {
		if n > 1e12 {
			return time.UnixMilli(int64(n)).UTC()
		}
		return time.Unix(int64(n), 0).UTC()
	}
	if fallback.IsZero() {
		return time.Now().UTC()
	}
	return fallback.UTC()
}

func attachmentPaths(m map[string]any) []string {
	raw, ok := m["attachments"].([]any)
	if !ok {
		return nil
	}
	var paths []string
	for _, item := range raw {
		switch t := item.(type) {
		case string:
			paths = append(paths, t)
		case map[string]any:
			if p := firstString(t, "file_path", "filePath", "path"); p != "" {
				paths = append(paths, p)
			}
		}
	}
	return paths
}

func firstBody(m map[string]any, keys ...string) string {
	for _, key := range keys {
		v, ok := m[key]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case string:
			if strings.TrimSpace(t) != "" {
				return t
			}
		default:
			if s := compactJSON(t); s != "" && s != "null" {
				return s
			}
		}
	}
	return ""
}

func compactJSON(values ...any) string {
	for _, v := range values {
		if v == nil {
			continue
		}
		raw, err := json.Marshal(v)
		if err != nil {
			continue
		}
		s := string(raw)
		if s != "" && s != "null" {
			return s
		}
	}
	return ""
}

func truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n…[truncated]"
}

// Response is the JSON a hook must print. preToolUse allows the tool call.
func Response(source, eventName string) string {
	if canonical(eventName) == "pretooluse" && source == model.SourceCursor {
		return `{"permission":"allow","continue":true}`
	}
	return `{"continue":true}`
}
