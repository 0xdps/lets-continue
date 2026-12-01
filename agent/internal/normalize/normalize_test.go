package normalize

import (
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/model"
)

func TestCursorPromptAndResponse(t *testing.T) {
	when := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	prompt := Events(Document{
		SpoolID:    "s1",
		ReceivedAt: when,
		Source:     model.SourceCursor,
		Payload: map[string]any{
			"hook_event_name": "beforeSubmitPrompt",
			"conversation_id": "conv-1",
			"generation_id":   "gen-1",
			"prompt":          "where is the sync code",
			"workspace_roots": []any{"/work/app"},
			"attachments":     []any{map[string]any{"type": "file", "file_path": "/work/app/main.go"}},
		},
	}, false, 100)
	if len(prompt) != 1 || prompt[0].Actor != model.ActorUser || prompt[0].Text != "where is the sync code" {
		t.Fatalf("prompt = %#v", prompt)
	}
	if prompt[0].Signal != model.SignalStart || prompt[0].Workspace != "/work/app" {
		t.Fatalf("prompt signal/workspace = %#v", prompt[0])
	}

	reply := Events(Document{
		ReceivedAt: when,
		Source:     model.SourceCursor,
		Payload: map[string]any{
			"hook_event_name": "afterAgentResponse",
			"conversation_id": "conv-1",
			"text":            "it lives in the agent",
		},
	}, false, 100)
	if len(reply) != 1 || reply[0].Kind != model.KindResponse || !reply[0].Capability.Assistant {
		t.Fatalf("reply = %#v", reply)
	}
}

func TestThoughtsAreOffByDefault(t *testing.T) {
	doc := Document{Source: model.SourceCursor, Payload: map[string]any{
		"hook_event_name": "afterAgentThought",
		"conversation_id": "conv-1",
		"text":            "private reasoning",
	}}
	if got := Events(doc, false, 100); len(got) != 0 {
		t.Fatalf("thoughts stored: %#v", got)
	}
	if got := Events(doc, true, 100); len(got) != 1 || got[0].Kind != model.KindThought {
		t.Fatalf("thought opt-in = %#v", got)
	}
}

func TestSessionEndSignals(t *testing.T) {
	cases := []struct {
		reason string
		signal string
	}{
		{"user_close", model.SignalFinalize},
		{"user_exit", model.SignalFinalize},
		{"window_close", model.SignalPause},
		{"completed", model.SignalAmbiguousEnd},
		{"complete", model.SignalAmbiguousEnd},
	}
	for _, tc := range cases {
		got := Events(Document{Source: model.SourceCursor, Payload: map[string]any{
			"hook_event_name": "sessionEnd",
			"session_id":      "conv-1",
			"reason":          tc.reason,
		}}, false, 100)
		if len(got) != 1 || got[0].Signal != tc.signal {
			t.Fatalf("%s signal = %#v", tc.reason, got)
		}
	}
}

func TestToolResultTruncates(t *testing.T) {
	got := Events(Document{Source: model.SourceCursor, Payload: map[string]any{
		"hook_event_name": "postToolUse",
		"conversation_id": "conv-1",
		"tool_name":       "Shell",
		"tool_output":     "abcdefghij",
	}}, false, 4)
	if len(got) != 1 || got[0].Text == "Shell\nabcdefghij" {
		t.Fatalf("truncate = %q", got[0].Text)
	}
	if !got[0].Capability.Tools {
		t.Fatal("expected tool capability")
	}
}

func TestVSCodePrompt(t *testing.T) {
	got := Events(Document{Source: model.SourceVSCode, Payload: map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      "vs-1",
		"cwd":             "/work/vscode",
		"prompt":          "explain the handler",
	}}, false, 100)
	if len(got) != 1 || got[0].SessionID != "vs-1" || got[0].Workspace != "/work/vscode" {
		t.Fatalf("vscode = %#v", got)
	}
}

func TestPreToolUseAllowsCursor(t *testing.T) {
	if Response(model.SourceCursor, "preToolUse") != `{"permission":"allow","continue":true}` {
		t.Fatal(Response(model.SourceCursor, "preToolUse"))
	}
	if Response(model.SourceVSCode, "PreToolUse") != `{"continue":true}` {
		t.Fatal(Response(model.SourceVSCode, "PreToolUse"))
	}
}

func TestTranscriptJSONL(t *testing.T) {
	raw := `{"type":"user.message","data":{"content":"hello"}}
{"type":"assistant.message","data":{"content":"hi"}}
`
	got := TranscriptEvents(model.Event{SessionID: "conv-1", SourceIDE: model.SourceVSCode}, raw)
	if len(got) != 2 || got[0].Text != "hello" || got[1].Text != "hi" {
		t.Fatalf("transcript = %#v", got)
	}
}

func TestEveryWorkspaceRootIsKept(t *testing.T) {
	events := Events(Document{SpoolID: "s1", Source: model.SourceCursor, Payload: map[string]any{
		"hook_event_name": "beforeSubmitPrompt", "conversation_id": "c", "prompt": "hi",
		"workspace_roots": []any{"/work/app", "/work/private"},
	}}, false, 100)
	if len(events) != 1 || events[0].Workspace != "/work/app" || len(events[0].Roots) != 2 || events[0].Roots[1] != "/work/private" {
		t.Fatalf("events = %#v", events)
	}
	cwdOnly := Events(Document{SpoolID: "s2", Source: model.SourceCursor, Payload: map[string]any{
		"hook_event_name": "beforeSubmitPrompt", "conversation_id": "c", "prompt": "hi", "cwd": "/work/app",
	}}, false, 100)
	if len(cwdOnly) != 1 || len(cwdOnly[0].Roots) != 1 || cwdOnly[0].Roots[0] != "/work/app" {
		t.Fatalf("cwd only = %#v", cwdOnly)
	}
}
