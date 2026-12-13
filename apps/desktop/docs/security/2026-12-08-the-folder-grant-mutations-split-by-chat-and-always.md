# Security record — The folder grant mutations split by chat and always, 8 December 2026

**Subject:** the two folder grant mutations, each of which took an optional `chatID` and a
`duration` that could disagree, become four: `folderGrant(path, access)` and `folderRevoke(id)`
write the always grants alone, and `chatFolderGrant(chatID: ChatID!, path, access)` and
`chatFolderRevoke(chatID: ChatID!, id)` a chat's. Access is a `FolderAccess` enum (`Read`,
`Write`). A grant answers the grant it wrote, a revoke `true`. No way to grant is added, and what a
grant opens does not change. The living model is [security-model.md](../security-model.md)
(SBX-42, SBX-43).

## What changes

- **The schema names a grant's place.** A chat's mutation refuses a missing or null `chatID`
  before it runs, and an always mutation takes no chat, so nothing reconciles two arguments.
- **An empty `chatID` is refused** `KUBETAIL_RECORD_NOT_FOUND` by the chat mutations, since
  `services/foldergrants` reads `""` as the always grants: a chat's grant never widens to every
  chat, and an always grant is never revoked through a chat
  (`TestAChatsFolderGrantNeverWidensToEveryChat`).
- **No folder mutation reads the zones' lists** after its write. The watch carries the grants.

## What holds it

- The approval request is still the one way the model's turn reaches a grant: no tool calls the
  service, and the four mutations are the user's, sent from `FolderGrantForm` and the Remove
  buttons.
- A revoke still names its place in `services/foldergrants` (`TestAGrantIsRevokedOnlyInItsPlace`).

## What narrows

A caller that sent a chat's grant with no chat was refused by the resolver; the schema refuses it
now.

## Residuals

None new.
