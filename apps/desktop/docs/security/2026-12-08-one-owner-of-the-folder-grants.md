# Security record — One owner of the folder grants, 8 December 2026

**Subject:** `folder_grants` moves from two writers, `services/settings` for the always grants and
`agent/chat` for a chat's, to one service, `services/foldergrants`. Every grant, revoke, list and
run read goes through it; the folder check stays `settings.Service`'s, over the same zones'
snapshot. The decision is [ADR: give the folder_grants table one owning
service](../../../../local-server/docs/adr/2026-12-08-give-the-folder-grants-table-one-owning-service.md). The wire, the
schema and what a grant opens do not change. The living model is
[security-model.md](../security-model.md) (SBX-37 to SBX-43, KUBE-36).

## What changes

- **One upsert, one select, one delete**, each keyed by the grant's place: a chat's id, or the
  empty string for the always grants. A revoke names its place, so a chat's grant is never removed
  as an always one, nor through another chat (`TestAGrantIsRevokedOnlyInItsPlace`).
- **A grant for a chat that is gone writes nothing.** The upsert's `EXISTS` on `chats` and the
  write are one statement, where the chat service read the chat and wrote in one transaction; the
  foreign key stays the backstop (`TestAGrantForAChatThatIsGoneIsRefused`).
- **The check runs before every write and on every read**, as before
  (`TestAGrantThatFailsItsCheckIsNotWritten`, `TestARunTakesNoGrantThatFailsItsCheckNow`). A read
  that fails, a check's included, is an error, never an empty list
  (`TestAReadThatFailsIsAnError`, `TestAFoldersReadThatFailsIsAnError`).
- **No grant applies without a sandbox.** The service is told at build whether a sandbox confines
  a run, and lists and gives none otherwise (`TestNoGrantAppliesWithoutASandbox`).
- **A notice turn reads both the chat's and the always rows inside its transaction**, where it
  read the always rows outside it. A grant made between its first read and its transaction still
  reaches its context (`TestANoticeTurnListsAGrantMadeAsItStarts`).
- **The console and the executable probe read the always grants from the service**, not through
  the chat service (`TestARunWithNoChatReadsTheAlwaysFolders`).

## What holds it

- The approval request is still the one way the model's turn reaches a grant: no tool calls the
  service, and the mutations are the user's (`folderGrant`, `folderRevoke`).
- `TestInternalFoldersAreLayers` keeps the service below `tools` and `agent`.

## What narrows

Nothing a model or a cluster controls. A watch of a chat's folders no longer re-reads on a mode or
rule write, and never on another chat's grant.

## Residuals

None new.
