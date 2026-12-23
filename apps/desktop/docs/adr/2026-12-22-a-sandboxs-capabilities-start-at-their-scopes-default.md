---
title: A sandbox's capabilities start at their scope's default
date: 2026-12-22
scope: cross-cutting
status: Accepted
---

# A sandbox's capabilities start at their scope's default

## Context

A sandbox record is a switch and its capabilities, and network was the only one. Each cloud platform
had one switch for the whole app, read live by every run, so a chat could not leave AWS out, and no
cluster could start its chats without it. Network always started off, so a user who wanted it on
one cluster turned it on in every chat.

A chat's settings are its own and a run holds the ones it started with ([ADR](2026-12-22-a-run-holds-the-settings-it-started-with.md)).
Every cluster and a cluster are the two scopes above the chat, and the sandbox switch already
started at theirs.

## Decision

**Each cloud platform is a capability of the sandbox record**, `aws`, `github`, `gcp` and `azure`,
declared, stored, set and copied into a run as network is. A record that lacks a platform's key has
it on, since every chat had it. A create that leaves one out stores it off, and a platform the build
lacks is refused.

**Each capability, and the sandbox switch, starts at its scope's default**: the cluster's own value,
else every cluster's, else the declared one, which is network off and each platform on. A default is
a `settings` row, `sandbox.defaults.enabled` or `sandbox.defaults.capabilities.<key>`. The new-chat
composer starts from the defaults and its create names every capability. Local-Server reads none for
a chat.

**Two limits stay live and cap every run**: the machine's network, and each platform's switch in
Settings. Neither starts anything. A capability is kept while its limit holds it.

**A command's platforms are fixed with its approval**, as its side and network are. It mounts the
ones its approval names whose switch in Settings is on.

**A clear names the value it expects to land on**, for each default it clears. One that lands
elsewhere is refused and writes nothing, since that value decided whether the user was asked to
confirm.

This amends:

- in [network is the user's switch](2026-10-04-network-is-the-users-switch.md), a new chat's network
  always starting off;
- in [a new chat starts where its switch says](2026-12-19-a-new-chat-starts-where-its-switch-says.md),
  the switch as the one thing a cluster's default starts: the capabilities start beside it.

## Alternatives considered

**Live layers: a cluster's value caps or grants its chats' as each command runs.** One change would
then reach every chat and run on the cluster, running work included, which is what a chat's own
settings ended. Folder grants keep their live scopes because a grant only adds.

**The platforms' switches as the every-cluster default.** Turning one off would leave every running
agent reaching the platform, and the user would have no way to stop one everywhere at once.

**A platform off until a chat turns it on.** It breaks every chat that has it, and
[every cloud platform is on until the user turns it off](../../../../local-server/docs/adr/2026-11-18-every-cloud-platform-is-on-until-the-user-turns-it-off.md)
settled the default.

**Refusing a platform whose switch in Settings is off.** The chat would lose its choice whenever the
switch moved, and a set would race it.

## Consequences

- A chat can start with network on with no dialog of its own. The dialog that set the default says
  so, and the composer's badge shows it before the first send.
- Two places turn a platform off. The composer's row says when Settings holds it.
- A platform turned off in a chat stays with its running work. Its switch in Settings stops both.
- Each new capability is one declaration, one default entry and one row in the composer and
  Settings.

## Revisit when

The platforms' switches in Settings start chats and runs as the other settings do, which needs
another way to stop a platform everywhere at once.
