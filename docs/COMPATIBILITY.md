# Versions and compatibility

A person's computers update at different times, so one may run an older agent than another for days. The server is a store-and-forward pipe: it reads routing fields (chat key, batch and upload ids, chunk count, size) and stores everything else sealed, so it is not part of this. The compatibility that matters is **agent to agent, through the server**.

Everything an agent reads from another machine carries a version:

| What | Version | Where |
|---|---|---|
| Sealed envelope | byte after `LC` | `agent/internal/crypt` (`envelopeV1`) |
| Event batch payload | `v` | `agent/internal/syncer` (`eventsFormat`) |
| Chat metadata | `v` | `agent/internal/syncer` (`metaFormat`) |
| Native chat payload | `formatVersion` of the editor's store | `agent/internal/artifact` (restore only into tested versions) |

Rules:

- A reader accepts its own versions and older ones it still supports. Anything **newer** is held back, never treated as damaged: the chat is left out of the list and the `↓` count, and event pulling stops at that batch without moving the cursor. Both are counted in the state `sync_held_for_update`, which `letscontinue api state` reports as `sync.heldForUpdate`. The extension then shows **Update Needed**. After the update, the held-back data comes in.
- Bump a version only for a change older readers would get wrong: a field whose meaning changes, a required new field, new encryption. Adding a field older readers can ignore is not a change.
- The `LC` prefix makes the check reliable: damaged or foreign data is never mistaken for a newer version.
- An account whose key check was written by a newer agent asks for an update instead of calling the recovery key wrong.

Between the extension and the agent, `letscontinue api` reports `api` (see `apiVersion` in `apicmd.go`) and the helper's version. They are installed and updated separately (the extension from the marketplace, the helper from signed GitHub releases), so the extension checks both against `API_VERSION` and `MIN_HELPER_VERSION` in `compat.ts` and asks for the right update (helper or extension) instead of misreading it. Between the agent and the server, the rule is that `/v1` only gains routes and fields; a breaking change would be `/v2`, with `/v1` kept until old agents are gone, and the server is deployed before an agent that needs its change.
