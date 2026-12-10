package artifact

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const claudeFormat = "claude-code-transcript/1"

// ClaudeRef describes one top-level transcript. Subagent transcripts and configuration do not
// share this layout and are outside the capture scope.
type ClaudeRef struct {
	ID, Path string
	Size     int64
	ModTime  time.Time
}

func (r ClaudeRef) Stamp() string { return fmt.Sprintf("%d:%d", r.ModTime.UnixNano(), r.Size) }

func ClaudeChats(configDir string) ([]ClaudeRef, error) {
	root := filepath.Join(configDir, "projects")
	projects, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var refs []ClaudeRef
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		dir := filepath.Join(root, project.Name())
		files, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			id, ok := strings.CutSuffix(file.Name(), ".jsonl")
			if !ok || !ValidNativeID(id) || !file.Type().IsRegular() {
				continue
			}
			info, err := file.Info()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			refs = append(refs, ClaudeRef{ID: id, Path: filepath.Join(dir, file.Name()), Size: info.Size(), ModTime: info.ModTime()})
		}
	}
	return refs, nil
}

type claudeRecord struct {
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	SessionID   string `json:"sessionId"`
	Cwd         string `json:"cwd"`
	Directory   string `json:"directory"`
	CustomTitle string `json:"customTitle"`
	IsSidechain bool   `json:"isSidechain"`
	IsMeta      bool   `json:"isMeta"`
	Message     struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func (r claudeRecord) portable() bool {
	if r.IsSidechain {
		return false
	}
	switch r.Type {
	case "user", "assistant":
		return r.Message.Role == r.Type && len(r.Message.Content) > 0
	case "system":
		return r.Subtype == "compact_boundary"
	case "summary", "custom-title":
		return true
	}
	return false
}

// ReadClaude inspects all working directories before handing any record to the project's policy
// and secret scanner. It makes two streaming passes and abandons a snapshot if the file changes.
func ReadClaude(ctx context.Context, ref ClaudeRef, open Open) error {
	listed, err := os.Lstat(ref.Path)
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !listed.Mode().IsRegular() {
		return ErrNotFound
	}
	f, err := os.Open(ref.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, listed) || before.Size() != ref.Size || !before.ModTime().Equal(ref.ModTime) {
		return ErrSkip
	}
	if ref.Size == 0 {
		return ErrEmpty
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], ref.Size-1); err != nil || last[0] != '\n' {
		return ErrSkip
	}

	meta := Meta{Editor: EditorClaudeCode, NativeID: ref.ID, FormatVersion: claudeFormat, Supported: true, UpdatedAt: ref.ModTime}
	hasMessages := false
	pendingTools := map[string]bool{}
	err = walkClaude(ctx, io.LimitReader(f, ref.Size), ref.ID, func(record claudeRecord, _ []byte) error {
		for _, folder := range []string{record.Cwd, record.Directory} {
			if folder != "" && !slices.Contains(meta.Folders, folder) {
				meta.Folders = append(meta.Folders, folder)
			}
		}
		if meta.Workspace == "" && filepath.IsAbs(record.Cwd) && record.portable() {
			meta.Workspace = record.Cwd
		}
		if record.portable() && (record.Type == "user" || record.Type == "assistant") {
			hasMessages = true
		}
		if record.portable() {
			record.updatePendingTools(pendingTools)
		}
		if record.Type == "custom-title" && record.CustomTitle != "" {
			meta.Title = record.CustomTitle
		}
		if meta.Title == "" && record.Type == "user" && !record.IsMeta {
			var prompt string
			if json.Unmarshal(record.Message.Content, &prompt) == nil {
				label := []rune(strings.Join(strings.Fields(prompt), " "))
				meta.Title = string(label[:min(len(label), 100)])
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !hasMessages {
		return ErrEmpty
	}
	if len(pendingTools) > 0 {
		return ErrSkip
	}
	if meta.Title == "" {
		meta.Title = "Claude Code session"
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	sink, err := open(meta)
	if err != nil {
		return err
	}
	if err := walkClaude(ctx, io.LimitReader(f, ref.Size), ref.ID, func(record claudeRecord, line []byte) error {
		if !record.portable() {
			return nil
		}
		fields, err := claudePortableFields(line)
		if err != nil {
			return err
		}
		clean, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		return sink.Add(Entry{Kind: KindClaudeRecord, Key: record.Type, Value: clean, Text: true})
	}); err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil {
		return err
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return ErrSkip
	}
	return nil
}

func (r claudeRecord) updatePendingTools(pending map[string]bool) {
	if r.Type == "system" && r.Subtype == "compact_boundary" {
		clear(pending)
		return
	}
	if content := r.Message.Content; len(content) == 0 || content[0] != '[' {
		return
	}
	var blocks []struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		ToolUseID string `json:"tool_use_id"`
	}
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Type == "tool_use" && r.Type == "assistant" && b.ID != "" {
			pending[b.ID] = true
		}
		if b.Type == "tool_result" && r.Type == "user" {
			delete(pending, b.ToolUseID)
		}
	}
}

func walkClaude(ctx context.Context, src io.Reader, id string, visit func(claudeRecord, []byte) error) error {
	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var record claudeRecord
		if err := json.Unmarshal(line, &record); err != nil {
			return fmt.Errorf("invalid Claude Code transcript record: %w", err)
		}
		if record.SessionID != "" && record.SessionID != id {
			return fmt.Errorf("Claude Code transcript contains records from another session")
		}
		if err := visit(record, line); err != nil {
			return err
		}
	}
	return scanner.Err()
}

// RebaseClaudeRecord checks the portable artifact contract and moves its working-directory
// metadata to the destination. Historical message and tool output text stays as written.
func RebaseClaudeRecord(entry Entry, id, source, destination string) ([]byte, error) {
	var record claudeRecord
	if entry.Kind != KindClaudeRecord || json.Unmarshal(entry.Value, &record) != nil || !record.portable() ||
		(record.SessionID != "" && record.SessionID != id) || entry.Key != record.Type {
		return nil, ErrCorrupt
	}
	fields, err := claudePortableFields(entry.Value)
	if err != nil {
		return nil, err
	}
	if record.Cwd != "" {
		folder := destination
		if filepath.IsAbs(source) && filepath.IsAbs(record.Cwd) {
			if rel, err := filepath.Rel(source, record.Cwd); err == nil && filepath.IsLocal(rel) {
				folder = filepath.Join(destination, rel)
			}
		}
		fields["cwd"], _ = json.Marshal(folder)
	}
	return json.Marshal(fields)
}

func claudePortableFields(line []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		return nil, err
	}
	for _, field := range []string{"permissionMode", "accountUuid", "organizationUuid"} {
		delete(fields, field)
	}
	return fields, nil
}
