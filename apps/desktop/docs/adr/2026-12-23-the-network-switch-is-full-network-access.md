---
title: The network switch is full network access
date: 2026-12-23
scope: cross-cutting
status: Accepted
---

# The network switch is full network access

## Context

The sandbox's switch was called Network, so off read as no network. It is not: a sandboxed command
reaches the chat's cluster and each cloud platform that is on through Kubetail's proxies whatever
the switch says. On, it reaches every server on the internet and the local network directly.

The app said "network", "network access" and "the internet" for the one switch, and the API, the Go
code and the stored record said `network`, which is also why a call had access
(`tool_calls.network`) and everything a run can reach (the `sandbox` package's `Network`).

## Decision

**The switch is Full network access in the app and `fullNetwork` in the code**: the GraphQL sandbox
types, the Go capability structs, the stored record, the default
`sandbox.defaults.capabilities.fullNetwork` and the `## Sandbox` section the model reads. Bash's
argument is `full_network`, in that tool's own spelling.

**Each place that turns it on says how far it reaches**: any server on the internet or the local
network, and not the services on this computer.

**Nothing stored is converted.** The app has no users yet, so only a development build's data holds
the old name. A record or a default under `network` reads as off, and a Bash call that named
`network` shows no command.

`tool_calls.network`, `ToolCall.network` and the `sandbox` package's `Network` and `Internet` keep
their names: none of them is the switch.

This amends [network is the user's switch](2026-10-04-network-is-the-users-switch.md): the switch's
name and the argument's. What the switch does and who turns it on are unchanged.

## Alternatives considered

- **Internet access.** On also opens the local network, and Seatbelt on macOS can name only
  `localhost` or every host, so the switch cannot mean the internet alone there.
- **Keep Network and explain it under the switch.** The badge, the tooltip and the one-command
  request show the name with no line under it.
- **Accept both of Bash's spellings in new calls.** Two names for one permission could disagree in
  one call, and the approval request would have to pick.

## Consequences

- Off reads as limited, not as none.
- "Full" leaves out this computer's own services, so the line under the switch says so. On Linux a
  service on an address of the computer other than the loopback and the one `pasta` copies is still
  reachable.
- The model can copy `network` from an old call in its history. The call is refused as bad input
  and nothing runs.
- Web fetch and web search do not use the switch, so no text says that off keeps the AI from the
  internet.

## Revisit when

The switch splits into the internet and the local network.
