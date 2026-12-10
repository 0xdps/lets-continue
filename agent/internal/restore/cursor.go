package restore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
)

const blobPrefix = "agentKv:blob:"

// workspaceIdentifier is how Cursor tags a chat with its folder workspace.
func workspaceIdentifier(wsID, folder string) map[string]any {
	return map[string]any{
		"id": wsID,
		"uri": map[string]any{
			"$mid": 1, "fsPath": folder, "external": "file://" + folder, "path": folder, "scheme": "file",
		},
	}
}

func decodeObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep large integers exact
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func restoreCursor(ctx context.Context, r *artifact.Reader, o Options, m *Manifest, wsID string, now time.Time) (string, error) {
	oldID, newID := r.Meta().NativeID, m.NewNativeID
	ident := workspaceIdentifier(wsID, filepath.Clean(o.Folder))
	m.GlobalDB = filepath.Join(o.Target.UserDir, "globalStorage", "state.vscdb")

	db, err := openRW(m.GlobalDB)
	if err != nil {
		return "", err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var (
		title        string
		composerSeen bool
		headerSeen   bool
		composer     map[string]any
	)
	if o.ReplaceID != "" {
		if err := compareLocalChat(o.ReplaceChecksum, func(open artifact.Open) error {
			return artifact.ReadCursorTx(ctx, tx, o.Target.UserDir, o.ReplaceID, open)
		}); err != nil {
			return "", err
		}
		if err := requireClosed(o.Target); err != nil {
			return "", err
		}
		if err := clearCursorChat(ctx, tx, o.ReplaceID); err != nil {
			return "", err
		}
	}
	putKV := func(key string, value any) error {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO cursorDiskKV(key, value) VALUES(?, ?)`, key, value)
		return err
	}
	for {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		switch {
		case e.Kind == artifact.KindComposerHeader:
			if err := putCursorHeader(ctx, tx, e.Value, oldID, newID, wsID, ident, now); err != nil {
				return "", err
			}
			headerSeen = true
		case e.Kind == artifact.KindKV && strings.HasPrefix(e.Key, blobPrefix):
			// Content-addressed, so an existing row is already identical. A blob whose key is not
			// the hash of its value would sit under a key another chat may reference.
			if !artifact.CursorBlobOK(e.Key, e.Value) {
				return "", fmt.Errorf("%w: blob %s does not match its content", ErrUnexpectedContent, shortKey(e.Key))
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO cursorDiskKV(key, value) VALUES(?, ?)`, e.Key, e.Value); err != nil {
				return "", err
			}
		case e.Kind == artifact.KindKV:
			// Only this chat's own rows. Anything else would overwrite another chat, and undo would
			// then delete it.
			if !artifact.CursorChatKey(e.Key, oldID) {
				return "", fmt.Errorf("%w: row %s belongs to another chat", ErrUnexpectedContent, shortKey(e.Key))
			}
			key := strings.ReplaceAll(e.Key, oldID, newID)
			value := e.Value
			if key == "composerData:"+newID {
				composer, err = decodeObject(e.Value)
				if err != nil {
					return "", fmt.Errorf("composerData: %w", err)
				}
				composer["composerId"] = newID
				composer["workspaceIdentifier"] = ident
				if value, err = json.Marshal(composer); err != nil {
					return "", err
				}
				title, _ = composer["name"].(string)
				composerSeen = true
			}
			value = bytes.ReplaceAll(value, []byte(oldID), []byte(newID))
			var param any = value
			if e.Text {
				param = string(value)
			}
			if err := putKV(key, param); err != nil {
				return "", err
			}
			m.KVKeys = append(m.KVKeys, key)
		}
	}
	if !composerSeen {
		return "", errors.New("the artifact has no composerData row")
	}
	if !headerSeen {
		if err := putCursorHeader(ctx, tx, synthHeader(composer, newID), newID, newID, wsID, ident, now); err != nil {
			return "", err
		}
	}
	// Re-save the manifest with the keys added so far; the transaction commits last.
	if _, err := saveManifest(o.RestoresDir, m); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return title, nil
}

// synthHeader builds a list entry for a chat captured without one.
func synthHeader(composer map[string]any, id string) []byte {
	cols := map[string]any{
		"workspaceId": "", "subagentTypeName": "", "isArchived": 0, "isSubagent": 0,
		"createdAt": composer["createdAt"], "lastUpdatedAt": composer["lastUpdatedAt"],
	}
	value, _ := json.Marshal(map[string]any{
		"type": "head", "composerId": id, "name": composer["name"], "createdAt": composer["createdAt"],
		"lastUpdatedAt": composer["lastUpdatedAt"], "unifiedMode": composer["unifiedMode"], "forceMode": composer["forceMode"],
		"hasUnreadMessages": false, "isArchived": false, "isDraft": false,
	})
	cols["value"] = string(value)
	raw, _ := json.Marshal(cols)
	return raw
}

func putCursorHeader(ctx context.Context, tx *sql.Tx, raw []byte, oldID, newID, wsID string, ident map[string]any, now time.Time) error {
	cols, err := decodeObject(raw)
	if err != nil {
		return fmt.Errorf("composer header: %w", err)
	}
	valueText, _ := cols["value"].(string)
	value, err := decodeObject([]byte(valueText))
	if err != nil {
		return fmt.Errorf("composer header value: %w", err)
	}
	value["composerId"] = newID
	value["workspaceIdentifier"] = ident
	value["isArchived"] = false
	valueJSON, err := json.Marshal(value)
	if err != nil {
		return err
	}
	num := func(key string) any {
		if v, ok := cols[key].(json.Number); ok {
			if n, err := v.Int64(); err == nil {
				return n
			}
		}
		return int64(0)
	}
	var subagent any
	if s, _ := cols["subagentTypeName"].(string); s != "" {
		subagent = s
	}
	_, err = tx.ExecContext(ctx, `
INSERT OR REPLACE INTO composerHeaders(composerId, workspaceId, createdAt, lastUpdatedAt, isArchived, isSubagent, recency, checkpointAt, value, subagentTypeName)
VALUES(?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
		newID, wsID, num("createdAt"), num("lastUpdatedAt"), num("isSubagent"), now.UnixMilli(), num("checkpointAt"), string(valueJSON), subagent)
	return err
}

// clearCursorChat removes a chat's own rows before it is rewritten in place. Rows are found by
// the chat id in their key. Content-addressed blobs are shared between chats and stay.
func clearCursorChat(ctx context.Context, tx *sql.Tx, id string) error {
	if id == "" || strings.ContainsAny(id, "%_\\") {
		return fmt.Errorf("unexpected chat id %q", id)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cursorDiskKV WHERE key LIKE ? AND key NOT LIKE ?`, "%"+id+"%", blobPrefix+"%"); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM composerHeaders WHERE composerId = ?`, id)
	return err
}

func undoCursor(ctx context.Context, m *Manifest) error {
	db, err := openRW(m.GlobalDB)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, key := range m.KVKeys {
		// Manifests written before restores were limited to the chat's own rows may list others.
		if !artifact.CursorChatKey(key, m.NewNativeID) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cursorDiskKV WHERE key = ?`, key); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM composerHeaders WHERE composerId = ?`, m.NewNativeID); err != nil {
		return err
	}
	return tx.Commit()
}

// shortKey names a row in an error without printing a whole blob hash or a long key.
func shortKey(key string) string {
	if len(key) > 48 {
		return key[:48] + "…"
	}
	return key
}
