# Security record — the network switch is full network access, 23 December 2026

**Subject:** the words of the request for one command, of the two confirms and of what the model is
told, for the switch that gives a sandboxed command the internet and the local network. It updates
[network is the user's switch](2026-10-04-network-is-the-users-switch.md). The decision is [ADR: the
network switch is full network access](../adr/2026-12-23-the-network-switch-is-full-network-access.md).
The living model is [security-model.md](../security-model.md) (NET-3, NET-5, NET-14, NET-15).

## What changed

**The words, not what a command can reach.** The sandbox's policy, who may turn the switch on and
when a call asks are as they were.

- **The request for one command** asks *Run this command with full network access?*, or *Run this
  command in the background, with full network access?* It said *with network access*
  (`transcript.test.tsx`). What it draws under the heading, its buttons and how Approve arms are
  unchanged.
- **The chat's confirm and the new chats' confirm** say that commands can reach any server on the
  internet or the local network, but not services on this computer, and can send a server what they
  read. They named the internet alone (`full-network-switch.test.tsx`, `sandbox-new-chats.test.tsx`).
- **Off says what is still reached**: the cluster and the cloud platforms the user allows
  (`sandbox-popover/popover.test.tsx`).
- **The model** asks with `full_network`, and reads `fullNetwork` in the `## Sandbox` section. No
  result changes what a call may do.

## The old name

- **A record with the capability under its old name reads as off**
  (`TestAnyStoredSandboxRecordReadsWhole`).
- **A call that names `network` is refused** and runs nothing (`TestBashReadsFullNetwork`).

## Residuals

- **On Linux a service on an address of the computer other than its loopback and the one `pasta`
  copies is reachable** (NET-15), a Docker bridge's among them, though the words say services on this
  computer are not.
- **The Figma design of the request holds the old words** until it is synced.
