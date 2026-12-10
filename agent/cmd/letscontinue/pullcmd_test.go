package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/queue"
	"github.com/0xdps/lets-continue/agent/internal/restore"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

const okFormat = "cursor-composer/18"

func TestQueuedRestoreRespectsLetsContinueDeletion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	st, err := store.Open(filepath.Join(home, "store.db"), "dev_test")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	job := queue.Job{Editor: "cursor", Conversation: "cursor:deleted"}
	if err := st.TombstoneConversation(ctx, job.Conversation); err != nil {
		t.Fatal(err)
	}
	if _, _, err := applyRestore(ctx, home, st, io.Discard, job); !errors.Is(err, restore.ErrLocalChatDeleted) {
		t.Fatalf("expected the queued restore to be skipped as deleted, got %v", err)
	}
}

func ver(conv string, history ...string) store.ChatVersion {
	v := store.ChatVersion{Conversation: conv, History: history}
	last := history[len(history)-1]
	var n int
	var author string
	for i := 0; i < len(last); i++ {
		if last[i] == '@' {
			author = last[i+1:]
			break
		}
		n = n*10 + int(last[i]-'0')
	}
	v.Version, v.Author = n, author
	return v
}

func remote(native, device string, v store.ChatVersion, at time.Time) store.RemoteArtifact {
	return store.RemoteArtifact{Editor: "cursor", NativeID: native, DeviceID: device, FormatVersion: okFormat, Title: native,
		Conversation: v.Conversation, Version: v.Version, Author: v.Author, History: v.History, ActivityAt: at}
}

// pull runs incoming for machine A, holding one local chat "a1" (if local is non-nil).
func pull(local *store.ChatVersion, remotes ...store.RemoteArtifact) []pullItem {
	in := pullInputs{deviceID: "A", editors: map[string]bool{"cursor": true}, deleted: map[string]bool{}, remotes: remotes}
	if local != nil {
		in.locals = []store.ArtifactRow{{Editor: "cursor", NativeID: "a1"}}
	}
	in.versions = func(e, n string) store.ChatVersion {
		if local != nil && n == "a1" {
			return *local
		}
		return ver("cursor:"+n, "1@A")
	}
	return incoming(in)
}

func kinds(items []pullItem) string {
	s := ""
	for _, it := range items {
		s += it.Kind + ":" + it.Remote.NativeID + " "
	}
	return s
}

func TestIncomingComparesCopiesLikeGit(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	conv := "cursor:a1"
	mine := ver(conv, "1@A", "2@A", "3@A")

	cases := []struct {
		name  string
		local *store.ChatVersion
		r     []store.RemoteArtifact
		want  string
	}{
		{"a conversation that is not here is new", nil, []store.RemoteArtifact{remote("b1", "B", ver("cursor:b1", "1@B"), t0)}, "new:b1 "},
		{"they continued from my latest: update in place", &mine,
			[]store.RemoteArtifact{remote("b1", "B", ver(conv, "1@A", "2@A", "3@A", "4@B"), t0)}, "update:b1 "},
		{"same version: nothing", &mine, []store.RemoteArtifact{remote("b1", "B", ver(conv, "1@A", "2@A", "3@A"), t0)}, ""},
		{"they hold an older version of mine: nothing", &mine, []store.RemoteArtifact{remote("b1", "B", ver(conv, "1@A", "2@A"), t0)}, ""},
		{"both changed since 2@A: keep both", &mine,
			[]store.RemoteArtifact{remote("b1", "B", ver(conv, "1@A", "2@A", "3@B"), t0)}, "conflict:b1 "},
		{"my own uploads are never incoming", nil, []store.RemoteArtifact{remote("x", "A", ver("cursor:x", "1@A"), t0)}, ""},
		{"an editor that is not installed here", nil, []store.RemoteArtifact{func() store.RemoteArtifact {
			r := remote("v1", "B", ver("vscode:v1", "1@B"), t0)
			r.Editor, r.FormatVersion = "vscode", "vscode-session/3"
			return r
		}()}, ""},
		{"an untested format", nil, []store.RemoteArtifact{func() store.RemoteArtifact {
			r := remote("b1", "B", ver("cursor:b1", "1@B"), t0)
			r.FormatVersion = "cursor-composer/99"
			return r
		}()}, ""},
		{"of two copies, take the one that continued from the other", &mine, []store.RemoteArtifact{
			remote("b1", "B", ver(conv, "1@A", "2@A", "3@A", "4@B"), t0),
			remote("c1", "C", ver(conv, "1@A", "2@A", "3@A", "4@B", "5@C"), t0.Add(-time.Hour)),
		}, "update:c1 "},
		{"an upload from before versions is its own conversation", nil, []store.RemoteArtifact{
			{Editor: "cursor", NativeID: "old", DeviceID: "B", FormatVersion: okFormat, UpdatedAt: t0},
		}, "new:old "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := kinds(pull(c.local, c.r...)); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestDeletedConversationsStayDeleted(t *testing.T) {
	in := pullInputs{
		deviceID: "A", editors: map[string]bool{"cursor": true}, deleted: map[string]bool{"cursor:b1": true},
		remotes:  []store.RemoteArtifact{remote("b1", "B", ver("cursor:b1", "1@B"), time.Now())},
		versions: func(e, n string) store.ChatVersion { return ver(e+":"+n, "1@A") },
	}
	if got := incoming(in); len(got) != 0 {
		t.Fatalf("a deleted conversation came back: %v", kinds(got))
	}
}
