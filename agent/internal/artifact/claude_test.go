package artifact

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeCaptureWaitsForOutstandingToolResult(t *testing.T) {
	const id = "7e8a8afe-7276-436c-8190-74c8be242ab6"
	path := filepath.Join(t.TempDir(), id+".jsonl")
	const toolCall = `{"type":"assistant","sessionId":"` + id + `","message":{"role":"assistant","content":[{"type":"tool_use","id":"tool-fixture"}]}}`
	const result = `{"type":"user","sessionId":"` + id + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-fixture","content":"fixture result"}]}}`

	read := func(t *testing.T, data string) (string, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return ReadChecksum(func(open Open) error {
			return ReadClaude(context.Background(), ClaudeRef{ID: id, Path: path, Size: info.Size(), ModTime: info.ModTime()}, open)
		})
	}

	for _, unfinished := range []string{toolCall, toolCall + "\n"} {
		if _, err := read(t, unfinished); !errors.Is(err, ErrSkip) {
			t.Fatalf("unfinished transcript error = %v", err)
		}
	}
	if checksum, err := read(t, toolCall+"\n"+result+"\n"); err != nil || !ValidChecksum(checksum) {
		t.Fatalf("completed transcript = %q, %v", checksum, err)
	}
}
