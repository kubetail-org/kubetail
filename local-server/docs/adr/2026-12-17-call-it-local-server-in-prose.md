---
title: Call it Local-Server in prose
date: 2026-12-17
scope: local-server
status: Accepted
---

# Call it Local-Server in prose

## Context

[Give Local-Server a top-level folder](../../../docs/adr/2026-12-14-give-the-local-server-a-top-level-folder.md) named the component `local-server` in its folder, its Go module, its commit scope and its make areas. The guides, docs, comments and schema descriptions called it by a second name, a capitalized generic phrase, about 2,000 times.

That phrase read as a name only through its capitals, which a sentence start or a title loses. It also fit another component: `kubetail serve` runs the Dashboard on the user's machine, which is a local server too. A sentence saying the local server refused a request could mean either.

The other components' names are specific enough that their capitals are only convention: nothing else in the repo is a Cluster API. This name is generic, so its spelling has to mark it as a name wherever it stands.

## Decision

**Prose calls the component Local-Server.** Its path, module, commit scope and make areas stay `local-server`. It is written plainly, without an article ("Local-Server refuses the request"). An article stays where a noun or adjective follows or precedes it ("the Local-Server binary", "the signed Local-Server").

The root `CLAUDE.md` states the rule. The ADRs and dated security records take the name in place, as they took the last rename, so the record keeps one name.

A string a user reads names neither: a user knows Kubetail, not its parts. Such a string says what happened ("The decision did not go through") or names Kubetail.

A shipped migration keeps the old phrase in its comments: `TestAShippedMigrationIsNeverEdited` pins each file's bytes.

The names on the user's machine keep theirs: the binary `kubetail-server`, its `server` folders and sockets, and the `KUBETAIL_SERVER_*` variables. So do stored values such as `tool_calls.runs_on`'s `'local_server'`, and the `desktop-server` make areas and CI jobs.

## Alternatives considered

**Keep the capitalized phrase.** It is ambiguous with the Dashboard run locally, and loses its capitals at a sentence start.

**Write it lowercase, local-server, as its path is.** Prose and identifiers would share one spelling, as with `kube-apiserver`. But a lowercase hyphenated phrase before a noun reads as an ordinary compound modifier: "a local-server setup" or "the local-server binary" can mean any server running locally. A sentence would also start lowercase.

**Write it in code formatting, `local-server`, everywhere.** Code formatting marks a path or an identifier; the folder already reads that way.

**Leave the ADRs and security records as written.** The record would then hold two names for one component, and a search for one would miss half of it.

## Consequences

Prose and identifiers differ in case, so a search for both is `git grep -i local-server`.

`git grep -i "local server"` finds only the two shipped `0001_init.sql` migrations and shell code that declares a variable named `server`. A new comment or guide that uses the old phrase, or the lowercase name as prose, is caught by review alone: no lint checks for it.

The GraphQL schema's descriptions changed, so the generated Go and TypeScript changed with them.
