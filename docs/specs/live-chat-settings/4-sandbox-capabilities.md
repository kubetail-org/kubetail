# Step 4: Store a chat's sandbox as one record, with network its first capability

## Goal

A sandbox record is a switch and its capabilities, and network is the first capability. Nothing stores or serves network as a field beside the switch, and the record is one stored value. It builds on step 3. The model it builds is in the [README](README.md).

Today `chats.is_network_enabled` sits beside `is_sandbox_enabled`, and `ChatSandbox.network` beside `enabled`. Each reads as a second switch, where network is something only a sandboxed command has. Steps 5 and 6 give a run the same record, and step 7 adds the cloud platforms to it and starts a new chat's from a default. So the record's type is `SandboxSettings`, named for no one holder.

## The rule

**A capability is what a sandboxed command reaches beyond the sandbox itself.** It is kept while the sandbox is off, and applied in it.

This step changes how the record is named and stored, and nothing a command gets.

## Design

### The record

```graphql
type SandboxSettings {
  enabled: Boolean!
  "What the sandboxed commands reach beyond the sandbox. Stored whatever `enabled` says; it applies only in the sandbox."
  capabilities: SandboxCapabilities!
}

type SandboxCapabilities {
  "The internet."
  network: Boolean!
}

input SandboxSettingsInput { enabled: Boolean!, capabilities: SandboxCapabilitiesInput! }
input SandboxCapabilitiesInput { network: Boolean! }

input SandboxSettingsPatch { enabled: Boolean, capabilities: SandboxCapabilitiesPatch }
"A field left out keeps its value."
input SandboxCapabilitiesPatch { network: Boolean }
```

- `ChatSandbox`, `ChatSandboxInput` and `ChatSandboxPatch` take these names, and their `network` fields go. `Chat.sandbox` and `chatSandboxSet` keep theirs.
- `chatSandboxSet` writes the fields its patch names and leaves the rest, in one transaction that moves `revision` once. A patch naming no field, a `capabilities` naming none included, is the empty patch, refused as today.
- A create names the record whole, as today.
- `network: true` is refused where network is unavailable, as today.

### Storage

`chats.is_sandbox_enabled` and `is_network_enabled` go. One column holds the record, shaped as `SandboxSettings` is:

```sql
sandbox_json  TEXT  NOT NULL
              CHECK (json_valid(sandbox_json) AND json_type(sandbox_json) = 'object'),
```

```json
{"schemaVersion": 1, "enabled": true, "capabilities": {"network": false}}
```

- **A create and a set write the record whole.** The column has no default.
- **Each capability is declared once in Go**, with its key and its default. Network's is off. A key the record lacks reads as its capability's default, so a capability a later build adds has a value in every chat. A value of the wrong type reads as off, and a key the build lacks is ignored.
- **An `enabled` Kubetail cannot use reads as on**, the confined side, as a mode it cannot use reads as `ReadOnly`. So every stored record reads as a whole value, and a chat's item in the chat list never fails on its sandbox.
- **`Chat` stays comparable by value**, as the chat watch needs: the Go record is a struct with a field per capability, never a map.
- **The record carries its version in `schemaVersion`**, as `settings.json` does. Every write stamps the build's version, which starts at 1.
- **A change that would read a stored record differently moves `schemaVersion` up**: a key renamed, retyped or newly required. A capability added with a default does not. A build reads every version it has written.
- **A record with no `schemaVersion`, or one this build does not know, reads as in the sandbox with every capability off.** A set then writes it whole at the build's version.

### A request stays good for one generation

**`chats.sandbox_generation` stays a column**, beside the record and outside it: it counts the changes of `enabled`, and is no setting. The set that writes the record moves it in the same statement, when `enabled` changes and never for a capability.

A command's request is checked against it where it is today: as the request opens, as an approving answer commits, and by the set's withdrawal. So a chat that leaves a request's side and comes back still withdraws it, and a withdrawal that runs late ends no request opened since.

### What keeps its name

- **The `## Sandbox` section's `network` key**, which the model reads beside `cloud`.
- **A command's own `network: true` request**, which asks the user.
- **`tool_calls.network` and `ToolCallNetwork`.** They say why one call reached the internet, not what a record holds.
- **The machine's network** (`sandboxStateGet`), a limit and not a capability.
- **Linux capabilities** in `local-server/internal/run/sandbox`. There the word is the kernel's; everywhere else it is the record's.

### Read contracts

No contract changes, and no read is added.

`Chat.sandbox` is an item field of the chat list's collection watch (family Collection, kind items, a subscription):

| Surface | The read |
| --- | --- |
| Go | The chat service's `WatchCollection` |
| GraphQL | `chatCollectionWatch` |
| The webview | `ChatCollectionWatch`, folded by `collectionWatchReducer` and read through `useChats` |

- **The item stays whole.** `capabilities` and each of its fields are plain fields of the stored record, with no resolver that can fail (`TestCollectionWatchItemsStayWhole`).
- **`chatSandboxSet` returns the chat as the watch then delivers it**, as today.

### The webview

Nothing a user sees changes.

- `useChatSandboxSwitch` sends network in its patch's `capabilities`, and reads it from the record's.
- A new chat's outbox entry holds its `sandbox` record with `capabilities`, and its create names them.

## Not in scope

- **A run's capabilities.** That is step 5.
- **A cloud platform as a capability, and where a capability starts.** That is step 7. Network still starts off.

## Tasks

**A task that changes the wire carries the webview's change with it.** `make generate-desktop` checks the webview's GraphQL documents against the schema, and its types feed the webview's build, so a field removed in one task and its reader in the next leaves the first red.

1. **Planned.** Local-Server, with no change to the wire: `sandbox_json` and the capability's declaration, on the record, a create and the set, with the gate's read from it and the generation moved by the set that writes the record; `is_sandbox_enabled` and `is_network_enabled` removed.
2. **Planned.** The wire and the webview together: `SandboxSettings` and its inputs for `ChatSandbox` and its, `SandboxCapabilities` and its inputs, and the `network` fields removed; `make generate-desktop`; the webview's documents, the switch's patch and the outbox entry's record over `capabilities`.

## Acceptance cases

Each is a test named for its property, in Local-Server unless it says the webview. Step 3's cases hold with `capabilities.network` for network.

- **A set of network reaches the chat's next sandboxed command**, on and off.
- **One set, one revision.** A patch naming `enabled` and `network` writes both and moves `revision` once.
- **A patch naming `enabled` alone leaves the capabilities alone.**
- **A patch naming no field is refused**, a `capabilities` naming none included, and writes nothing.
- **A create stores its record**, with network on and with network off.
- **`network: true` is refused where network is unavailable**, on a set and on a create; `false` is accepted.
- **A missing key is the capability's default.** A record with no `network` gives its chat none.
- **A value of the wrong type is off**, and a key the build lacks changes nothing.
- **Every write stamps `schemaVersion`**, a create's and a set's.
- **A record of an unknown `schemaVersion` is confined.** With no `schemaVersion`, and with one past the build's, its chat's command runs in the sandbox with no network, and a set writes the build's.
- **A record with no usable `enabled` is in the sandbox.** Its chat's command runs confined, and its item in the chat list is whole.
- **A request never outlives its generation.** Step 3's cases hold over the record: a request opened or approved after its chat's `enabled` changed is refused or withdrawn, and a set of `enabled` withdraws the waiting commands.
- **A chat back on a request's side still withdraws it.** `enabled` changes twice before the first set's withdrawal runs, and the request's approval is claimed in between: it ends `Withdrawn` and the command does not run.
- **A late withdrawal ends no newer request.** A request opened after the second change still waits once the first set's withdrawal has run.
- **Only `enabled` moves the generation.** A set of network, and a set of `enabled` to the value it has, leave it.
- **A set of network withdraws nothing.**
- **The switch sends network as a capability** (webview), and Send waits for its commit, as today.
- **A new chat's create names its capabilities** (webview), a change made before the first send included.

## When it lands

- **A desktop ADR**, *A sandbox is one stored record of a switch and its capabilities*. It records why network is a capability and not a switch beside the sandbox's, why the record is one versioned JSON value with declared defaults and not columns or rows, and why the wire is a struct. It amends [a chat's sandbox is one live record](../../../apps/desktop/docs/adr/2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md): `network` as a field of the record, and "option" as its word. It also amends [each persisted format carries its own version stamp](../../../apps/desktop/docs/adr/2026-10-29-each-persisted-format-carries-its-own-version-stamp.md): a JSON column that carries a version of its own.
- **A security record** for the same, updating [a chat's sandbox is one live record](../../../apps/desktop/docs/security/2026-12-22-a-chats-sandbox-is-one-live-record.md). It states the record that reads as confined and the generation the record's set moves, and names the tests that pin each.
- **The security model**: `security-model/sandbox-network.md` and wherever a row names the columns or the field, each with its tests.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (the record's column, a capability's declaration) and `apps/desktop/src/components/chat/CLAUDE.md` (the switch's patch, the outbox entry's record), each saying "capability" where it says "option" of the sandbox.
- **`apps/desktop/docs/persisted-data.md`** for the column, its `schemaVersion` and the two columns it replaces, and for a JSON column that carries its own version in *How a change ships*; `local-server/CLAUDE.md`'s *Persisted formats* says the same, and the schema's docs for `SandboxCapabilities` and `SandboxSettings`.
