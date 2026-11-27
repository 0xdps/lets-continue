package store

import (
	"context"
	"slices"
	"testing"

	"github.com/0xdps/lets-continue/agent/internal/model"
)

func TestVersionsCountChangesMadeHereOnly(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	put := func(sum string) {
		t.Helper()
		if _, err := st.PutArtifact(ctx, ArtifactRow{Editor: "cursor", NativeID: "c1", SourceStamp: sum, Checksum: sum, UploadState: model.UploadEligible}); err != nil {
			t.Fatal(err)
		}
	}
	get := func() ChatVersion {
		t.Helper()
		v, err := st.ChatVersionOf(ctx, "cursor", "c1")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	put("a")
	if v := get(); v.Conversation != "cursor:c1" || v.ID() != "1@dev_a" {
		t.Fatalf("new chat = %+v", v)
	}
	put("a") // same content: no change
	put("b")
	if v := get(); v.ID() != "2@dev_a" || !slices.Equal(v.History, []string{"1@dev_a", "2@dev_a"}) {
		t.Fatalf("after a change = %+v", v)
	}

	// Another machine's copy is written in: the capture that records it is not a change made here.
	theirs := ChatVersion{Conversation: "vscode:origin", Version: 7, Author: "dev_b", History: []string{"6@dev_c", "7@dev_b"}, PendingApply: true}
	if err := st.SetChatVersion(ctx, "cursor", "c1", theirs); err != nil {
		t.Fatal(err)
	}
	put("c")
	if v := get(); v.ID() != "7@dev_b" || v.PendingApply || !v.Same(theirs) {
		t.Fatalf("after applying another machine's copy = %+v", v)
	}
	put("d")
	if v := get(); v.ID() != "8@dev_a" || v.Conversation != "vscode:origin" || !v.Descends(theirs) {
		t.Fatalf("after typing here = %+v", v)
	}
}

func TestRemoteCopiesFromBeforeVersionsReadAsTheirOwnConversation(t *testing.T) {
	r := RemoteArtifact{Editor: "cursor", NativeID: "x", DeviceID: "dev_b"}
	if v := r.ChatVersion(); v.Conversation != "cursor:x" || v.ID() != "1@dev_b" || !slices.Equal(v.History, []string{"1@dev_b"}) {
		t.Fatalf("legacy remote = %+v", v)
	}
}
