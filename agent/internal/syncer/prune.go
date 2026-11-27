package syncer

import (
	"context"
	"errors"
	"fmt"

	"github.com/0xdps/lets-continue/agent/internal/cloud"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

// The cloud keeps one backup per conversation, not one per machine. A machine's copy is redundant
// when another machine's copy holds the same version or continued from it: everything in it is
// in that other copy too. Only the machine that uploaded a copy removes it, and only while its own
// chat is still exactly that version, so a copy that is changing is never removed under it.

// coveredBy reports whether other makes mine redundant in the cloud. For two copies of the same
// version exactly one is kept: the author's, or else the one from the smaller device id, so two
// machines never both step back.
func coveredBy(mine store.ChatVersion, me string, other store.RemoteArtifact) bool {
	ov := other.ChatVersion()
	if ov.Conversation != mine.Conversation || other.DeviceID == me {
		return false
	}
	if ov.Same(mine) {
		switch {
		case other.DeviceID == mine.Author:
			return true
		case me == mine.Author:
			return false
		}
		return other.DeviceID < me
	}
	return ov.Descends(mine)
}

// redundant reports whether the cloud already holds this version of the chat from another machine.
func (e *Engine) redundant(mine store.ChatVersion, remotes []store.RemoteArtifact) bool {
	for _, r := range remotes {
		if coveredBy(mine, e.DeviceID, r) {
			return true
		}
	}
	return false
}

// PruneCopies removes this machine's cloud copies that another machine's copy covers. The chats
// on this machine stay; if one changes again it is uploaded again.
func (e *Engine) PruneCopies(ctx context.Context, rep *Report) error {
	remotes, err := e.Store.RemoteArtifacts(ctx)
	if err != nil {
		return err
	}
	versions, err := e.Store.ChatVersions(ctx)
	if err != nil {
		return err
	}
	for _, own := range remotes {
		if own.DeviceID != e.DeviceID {
			continue
		}
		local := e.Store.VersionOrDefault(versions, own.Editor, own.NativeID)
		// Only a copy this machine's chat still matches, and that is not being rewritten.
		if local.PendingApply || !local.Same(own.ChatVersion()) || !e.redundant(local, remotes) {
			continue
		}
		if err := e.Client.DeleteChat(ctx, own.ChatKey); err != nil {
			if errors.Is(err, cloud.ErrUnauthorized) {
				return err
			}
			rep.fail(fmt.Errorf("remove redundant copy of %s: %w", shortID(own.NativeID), err))
			continue
		}
		if err := e.Store.DeleteRemoteArtifact(ctx, own.ChatKey); err != nil {
			return err
		}
		rep.ArtifactsPruned++
		e.logf("removed the cloud copy of %s: another machine's copy has it all", shortID(own.NativeID))
	}
	return nil
}
