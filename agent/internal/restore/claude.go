package restore

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
)

func CheckClaudeFolder(folder string) error {
	info, err := os.Stat(folder)
	if err != nil {
		return fmt.Errorf("Claude Code destination: %w", err)
	}
	if !info.IsDir() || !filepath.IsAbs(folder) {
		return errors.New("Claude Code needs an existing absolute destination folder")
	}
	return nil
}

func claudeTranscriptPath(restoresDir, restoreID string) string {
	return filepath.Join(restoresDir, restoreID+".jsonl")
}

// stageClaude keeps a transcript in LetsContinue's own private folder. Only Claude Code writes
// the fork into its session store when the user runs the printed resume command.
func stageClaude(ctx context.Context, r *artifact.Reader, source, destination, path string) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".claude-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	writer := bufio.NewWriter(file)
	hasMessages := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		line, err := artifact.RebaseClaudeRecord(entry, r.Meta().NativeID, source, destination)
		if err != nil {
			return err
		}
		if entry.Key == "user" || entry.Key == "assistant" {
			hasMessages = true
		}
		if _, err := writer.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	if !hasMessages {
		return artifact.ErrEmpty
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
