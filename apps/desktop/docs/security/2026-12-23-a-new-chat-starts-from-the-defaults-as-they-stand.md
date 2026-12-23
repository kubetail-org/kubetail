# Security record — a new chat starts from the defaults as they stand, 23 December 2026

**Subject:** the sandbox defaults a new chat's create starts from. It updates [new-chat defaults and
a message's override](2026-11-27-new-chat-defaults-and-a-messages-override.md) and [a sandbox's
capabilities start at their scope's
default](2026-12-22-a-sandboxs-capabilities-start-at-their-scopes-default.md). The decision is [ADR:
refuse a create from sandbox defaults that have
changed](../adr/2026-12-23-refuse-a-create-from-sandbox-defaults-that-have-changed.md). The living model is
[security-model.md](../security-model.md) (CMD-4).

## What changed

A create names the sandbox its composer shows, and Local-Server stores it whole. The composer reads
the defaults from a watch, which can still show the old ones for a moment after a write. A chat
created then started with a default the user had just changed, such as full network access they had
turned off.

- **The defaults carry one revision**, `sandbox.defaults.revision`, which each set and clear raises
  in its transaction, in any scope (`TestEachSandboxDefaultsWriteRaisesTheRevision`).
- **A create names the revision its sandbox started from, and is refused, writing nothing, when the
  stored one is newer** (`TestACreateFromChangedSandboxDefaultsIsRefused`), whichever window wrote
  it. A create naming none is refused (`TestSend_CreateRefusesItsSandbox`), and one that cannot read
  the revision is an error (`TestACreateThatCannotReadTheSandboxDefaultsIsRefused`). A replay of a
  create that committed answers as it did.
- **The composer says so and keeps the draft**, and holds Send until its watch shows defaults
  newer than the ones refused (`composer.test.tsx`).
- **A change this window made to any scope's defaults holds Send until the composer's watch shows
  its revision**, so that window is not refused (`sandbox-defaults.test.tsx`).

## Residuals

- **A write of any scope's defaults refuses a create on every cluster**, one whose defaults it left
  alone included. The user sends again.
