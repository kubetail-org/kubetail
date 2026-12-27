---
title: A tool call records the sandbox it ran in as one record
date: 2026-12-27
scope: cross-cutting
status: Accepted
---

# A tool call records the sandbox it ran in as one record

## Context

A chat, a run and a default each hold their sandbox as one record of a switch and its
capabilities. A tool call still held its sandbox as two sibling columns, `tool_calls.is_sandboxed`
and `tool_calls.network`, and held only part of it. `network` was set only when `is_sandboxed` was,
and no `CHECK` said so. It kept the switch's old name. The cloud platforms the gate fixed on
`tools.Approval` were not kept at all. A run's `sandbox_json` is overwritten in place by a set, so
after a change mid-run nothing said what an earlier call could reach. `tool_calls` is the record of
what touched the cluster and the cloud platforms.

The same flat shape ran through Go (`tools.Approval`, `tools.CommandAction`, `session.Sandbox`,
`session.Network`), GraphQL (`ToolCall.network`, `CommandAction.sandboxed`) and the webview.

## Decision

**A call holds one sandbox record: absent when no sandbox confined it, otherwise the capabilities
the call was authorized, and why.** `tool_calls.sandbox_json` is NULL or
`{"schemaVersion": 1, "fullNetwork": "approved", "aws": "setting"}`.

- **A key per capability, the sandbox record's keys** (`fullNetwork`, `aws`, `github`, `gcp`,
  `azure`). A key is present when the call was authorized the capability, and its value is why.
- **The value is `setting` or `approved`.** `setting` is the capability of the run's sandbox record.
  `approved` is the call's own request the user approved, which only `fullNetwork` can be today.
- **Three things have three names.** A chat's or a run's `sandbox_json` holds its *configured*
  capabilities. A call's holds its *authorized* ones: what its gate granted, which a later set of
  the run leaves. The *effective* ones, what the command had while it ran, are not stored: a
  platform's switch turned off after the gate takes away one the record names.
- **The gate fixes a call's cloud platforms**: those its run's sandbox allows whose Settings switch
  is on when the call is authorized, none the build lacks. The run mounts no other, and still
  leaves out one whose switch is off at its start.
- The record is written with the row's first write, with no capability. The row that marks the
  call running sets them, so a call that asked and was denied keeps none.
- It is stamped with the sandbox record's `schemaVersion`, and written and read in
  `sandboxsettings.go` beside the run's record, ranging over `sandboxCapabilities`. A record
  Kubetail cannot use reads as confined with no capability. A value that is neither source reads
  as a capability the call was not authorized.

**One name per concept, in SQL, Go, GraphQL and TypeScript.** Go holds the gate's decision as
`tools.Approval.Sandbox`, a `tools.CallSandbox` (`Confined`, `FullNetwork`, `Platforms`) that is
zero for a call outside the sandbox, and the record as `chat.ToolCallSandbox`, which the row
stores and the wire serves. GraphQL serves `ToolCall.sandbox: ToolCallSandbox`, each capability a
nullable `CapabilitySource`. Why a call was authorized a capability is `session.CapabilitySource` and the
enum `CapabilitySource`. `session.Sandbox` holds `Enabled` and `Capabilities`. A command's
`full_network` argument is `CommandAction.fullNetworkRequested`: what the call asked for, not what
it got. Whether a sandbox confined a call is read off its record, so `Reader.Action` takes no flag
for it.

This amends:

- in [the network switch is full network access](2026-12-23-the-network-switch-is-full-network-access.md),
  `tool_calls.network` and `ToolCall.network` keeping their names: both are gone, into
  `tool_calls.sandbox_json` and `ToolCall.sandbox`;
- in [a sandbox is one stored record of a switch and its capabilities](2026-12-22-a-sandbox-is-one-stored-record-of-a-switch-and-its-capabilities.md),
  the sandbox's holders: a call holds a record with the same capability keys and `schemaVersion`,
  no `enabled`, and a source where the setting has a boolean.

## Alternatives considered

- **Keep `network` as a sibling column, renamed.** Two columns would still say one thing, the
  platforms would need a third, and nothing would tie them together.
- **A `CHECK` tying `network` to `is_sandboxed`.** It fixes the invariant and leaves the platforms
  unrecorded.
- **Copy the run's whole `sandbox_json` onto the call.** It holds the setting, not what the call ran
  with: a platform whose build has none or whose switch is off, full network access the machine
  cannot give. And it has no place for `approved`.
- **The sandbox record's `capabilities`, a boolean per key, beside a `fullNetworkSource`.** One
  name would mean the configured capabilities on a chat and a run and the authorized ones on a call, and
  `fullNetwork` would repeat what its source says.
- **A `fullNetworkSource` and a list of `platforms`.** Two capabilities of one record spelled two
  ways, and no place for a platform a call is given by its own request.
- **A `{value, source}` pair per capability.** On a call the value is true exactly when there is a
  source, so the pair says one thing twice.
- **A source for a capability the call was not authorized** (its switch off, the machine without
  it). A reader of a past call needs what it was granted. Why it was granted no more is live state, for the model and
  the chat.
- **Record the platforms the run's sandbox allows, and filter by their switches only at the run.**
  Nearly every row would name every platform, whatever the call was authorized.

## Consequences

- A call's row says, for good, which cloud platforms and what network it was authorized, and why.
  A platform's switch turned off after the gate can still have stopped it, and the record does not
  say so.
- A platform's switch turned on while a call waits on the user does not reach that call.
- A capability added to `sandboxCapabilities` reaches the call's record with its `source` accessor.
- A cloud platform given to one call by its own request would be `approved`, with no change of
  shape.
- A call outside the sandbox, a tool that runs no command, a call that never reached the gate, a
  provider's call and a call in a sandbox that confines nothing all store NULL.
- `0001_init.sql` changed in place, since only development builds hold an `app.db`. A development
  `app.db` from before has the old columns and must be deleted.

## Revisit when

A call needs to record a platform's switch turned off after its gate.
