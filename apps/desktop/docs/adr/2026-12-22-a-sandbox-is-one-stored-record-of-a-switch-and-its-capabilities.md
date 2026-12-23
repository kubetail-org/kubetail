---
title: A sandbox is one stored record of a switch and its capabilities
date: 2026-12-22
scope: cross-cutting
status: Accepted
---

# A sandbox is one stored record of a switch and its capabilities

## Context

[A chat's sandbox is one live record](2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md)
on the wire, but it was stored as two columns, `is_sandbox_enabled` and `is_network_enabled`, and
served as two fields side by side. Network read as a second switch, though only a sandboxed command
has it. More of the same is coming: each cloud platform a command may reach, a run that holds a
record of its own, and a default a new chat starts from. Each would add a column to every table
that holds a sandbox.

## Decision

**A sandbox record is a switch and its capabilities.** A capability is what a sandboxed command
reaches beyond the sandbox itself. It is kept while the sandbox is off, and applied in it. Network
is the first.

**The type is `SandboxSettings`**, named for no holder, since a run and a default will hold it too.
On the wire it is `enabled` and `capabilities { network }`. Its patch has the same shape, and a
patch that names no field, an empty `capabilities` included, is refused.

**One column holds it.** `chats.sandbox_json` is
`{"schemaVersion": 1, "enabled": true, "capabilities": {"network": false}}`. A create and a set each
write it whole, and the column has no default.

**Each capability is declared once in Go**, with its key and its default. A record that lacks the
key reads as the default, so a capability a later build adds has a value in every chat. A value of
the wrong type is off, and a key the build lacks is ignored.

**The record carries its own version.** Every write stamps `schemaVersion`. It moves up when a
stored record would read differently: a key renamed, retyped or newly required. A capability added
with a default moves nothing. A build reads every version it has written.

**A record Kubetail cannot use is confined.** An `enabled` that is no boolean reads as on. A record
with no version, or one this build does not know, reads as in the sandbox with every capability off.
So every stored record reads whole, and a chat's list item never fails on it.

**A command's request is good while the chat is on the side it was made on.** Nothing counts the
changes of `enabled`. Opening a request and committing its approval each compare its side with the
chat's, and a set ends every waiting command of the other side. The chat's side is outside on a
machine with no sandbox, whatever `enabled` says, as Bash's gate has it.

This amends:

- in *A chat's sandbox is one live record*, `network` as a field of the record, and "option" as its
  word, and *A request is good for one generation*, with `chats.sandbox_generation`;
- in [each persisted format carries its own version stamp](2026-10-29-each-persisted-format-carries-its-own-version-stamp.md),
  the JSON columns riding `app.db`'s version: this one carries its own.

## Alternatives considered

- **A column per capability.** Each new one is a migration of every table that holds a record, and
  the record can never be copied as one value.
- **A row per capability.** A read of a chat then joins, and a set of two fields is several writes.
  Nothing queries chats by capability.
- **A map or a list of names on the wire.** A client could not tell an unknown capability from one
  that is off, and the schema would not type it. A struct also keeps `Chat` comparable by value,
  which the chat watch needs.
- **The JSON column on `app.db`'s version alone.** A migration rewrites the rows of one table. The
  record will sit in several, and one version read in one place covers them all.
- **Refuse a record of an unknown version.** One bad row would end the chat list's watch. Confined
  is the side that gives a command least.
- **Count the changes of `enabled`, and hold a request to one count.** It also ends a request whose
  chat left its side and came back before the withdrawal ran. That needs two sets inside the moment
  between a commit and its withdrawal, and the command still runs only where its request says, on the
  user's approval. A column on every holder of a record is too much for it.

## Consequences

- A chat that leaves a side and comes back, both before the first set's withdrawal runs, can keep a
  request made before. The late withdrawal can also end one made since, and the model asks again.
- A capability is a field, a declaration, a GraphQL field and its reader. No stored row changes.
- A set reads the record, changes it and writes it, in one transaction on the one writer.
- A build that meets a newer record confines the chat, and the user's next set overwrites it at this
  build's version.
- "Capability" is the kernel's word in `local-server/internal/run/sandbox`, and the record's
  everywhere else.

## Revisit when

A capability needs more than on or off, or something has to query chats by one.
