---
title: Give the folder_grants table one owning service
date: 2026-12-08
scope: local-server
status: Accepted
---

# Give the folder_grants table one owning service

## Context

[A folder grant is its own row](2026-11-24-a-folder-grant-is-its-own-row-and-a-mode-and-a-rule-belong-to-a-cluster.md)
split `folder_grants` between two writers: `services/settings` wrote the rows whose `chat_id` is
NULL and `agent/chat` a chat's. Each had its own select, upsert and delete, and they shared the
encoding through exports (`FolderGrantColumns`, `FolderGrants(rows)`). There were two not-found
errors (`settings.ErrNoGrant`, translated to `chat.ErrGrantGone`) and two change keys
(`appdb.KeyPermissions`, `grants/<chatID>`), each shared with the permission rules. The chat
service fronted grants that belong to no chat: `GrantFolder(ctx, "", …)` forwarded to settings,
and the Bash tool's console and probe read the always folders through `chat.FoldersFor(ctx, "")`,
an edge from `tools` back to `agent`. A grant had three Go shapes: `settings.FolderGrant`,
`chat.FolderGrant` and `session.Folder`.

## Decision

`internal/services/foldergrants` is the one owner of `folder_grants`. This replaces the writer
split of the ADR above; the rest of it stands.

- **One set of statements**, keyed by the chat's id or, for the always grants, the empty string.
  The upsert inserts nothing for a chat that is gone (`EXISTS` on `chats` in the same statement),
  which is `ErrNotFound`, as an id the place does not hold is. The resolvers map it to
  `KUBETAIL_RECORD_NOT_FOUND`, as before.
- **One type**, `Grant`: an id, a `session.Folder` and a refusal.
- **One change key**, `appdb.FolderGrantsKey(chatID)`. `ListenForChanges(chatID)` hears the always
  grants and, with a chat, the chat's. The permission keys no longer carry grants.
- **`List`, `Grant`, `Revoke`, `ForRun` and `ListenForChanges` each take a `ChatID`**, where `""`
  is the always grants. `ForRun` is the one builder of a run's folders: the chat's, then the
  always ones, each checked now, none without a sandbox.
- **The check comes from `settings.Service`** as a `Checker` (`CheckFolder`, `CheckStoredFolder`),
  a constructor argument, since the `PATH` setting reads the same zones' snapshot.
- **A notice turn re-reads the grants inside its own transaction** through `StoredIn`, which
  reads on the chat service's transaction (`sqlstmt.Set.On`), as a producer inserts a notification. It
  reads `Stored` before the transaction, checks it with `Folders`, and compares the rows again
  inside; a difference reads them again (`errFoldersMoved`). Both the chat's and the always rows
  are now read inside the transaction.
- **`bash.Tool.SetAlwaysFolders` takes the service.** The tool is built before settings, which
  needs it, so the edge stays a setter at the end of `build`, but it reaches a service, not the
  chat service.

## Alternatives considered

- **Keep two writers over one encoding.** Every rule about a grant (the upsert on the folder, the
  not-found answer, the key a watch hears) was stated twice and kept in step by hand.
- **Move the zones' snapshot into the new package.** The `PATH` setting checks its typed folders
  against the same snapshot, and `SetShellPath` retakes it; two holders would drift.
- **Detect a gone chat from the foreign key's error.** It needs modernc's error codes in a
  service; the `EXISTS` answers in the statement that writes, with the key as the backstop.
- **One key for every grant.** A chat's watch would re-read on every other chat's grant.
- **Compare a version stamp in the notice turn instead of the rows.** Rows read in the
  transaction are exact and cost one indexed query; a stamp would be a column or a counter to keep.
- **Hand the Bash tool a closure over a field set later in `build`.** It hides the build order
  the setter states.

## Consequences

`settings` and `agent/chat` name no `folder_grants` statement; `chat.Service` loses `FoldersFor`,
`FolderGrants`, `GrantFolder` and `RevokeFolder`, and `chat.ErrGrantGone` is a rule id alone. The
resolvers and the chat service hold the grants service; `graph.Resolver.FolderGrants` must be
wired. `chat_id` stays a foreign key with `ON DELETE CASCADE`, so a chat's grants still go with
it and notify nothing. No persisted format changes.
