package normalize

import (
	"os"
	"strings"

	"github.com/0xdps/lets-continue/agent/internal/model"
)

// ReadTranscript reads a hook-provided transcript file. The format is not a
// stable API, so failure becomes a gap string and an empty body.
func ReadTranscript(path string, maxBytes int) (body, gap string) {
	if path == "" {
		return "", ""
	}
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "transcript unreadable"
	}
	defer f.Close()
	buf := make([]byte, maxBytes+1)
	n, readErr := f.Read(buf)
	if readErr != nil && n == 0 {
		return "", "transcript unreadable"
	}
	raw := string(buf[:min(n, maxBytes)])
	if n > maxBytes {
		raw += "\n…[truncated]"
	}
	return raw, ""
}

// TranscriptEvents parses JSONL transcript lines into user and assistant events.
// Lines that are not recognized are skipped.
func TranscriptEvents(base model.Event, raw string) []model.Event {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	doc := Document{
		Source:     base.SourceIDE,
		ReceivedAt: base.OccurredAt,
		Payload: map[string]any{
			"hook_event_name": "stop",
			"conversation_id": base.SessionID,
			"__transcript":    raw,
		},
	}
	var out []model.Event
	for _, ev := range Events(doc, false, 2048) {
		if ev.Metadata["fromTranscript"] != true {
			continue
		}
		ev.Workspace = base.Workspace
		ev.GenerationID = base.GenerationID
		ev.Metadata["spoolId"] = base.Metadata["spoolId"]
		out = append(out, ev)
	}
	return out
}
