---
title: Keep each server's contract in the server's folder
date: 2026-12-14
scope: repo
status: Accepted
---

# Keep each server's contract in the server's folder

## Context

[Keep one folder per component](2026-11-17-one-folder-per-component.md) put the contracts in `libs/`: `libs/proto/` held the gRPC contract between the Cluster API and the Cluster Agent, and `libs/graphql/<server>/` each GraphQL server's schema. The rule was that `libs/` holds what more than one component reads, and every contract has two readers: the server that serves it and a client that calls it.

The Local Server then got a top-level folder ([Give the Local Server a top-level folder](2026-12-14-give-the-local-server-a-top-level-folder.md)) and kept its GraphQL schema there, in `local-server/graph/`. Its gRPC contract with the desktop host was in `apps/desktop/proto/`, inside its client. Moving that contract out raised the question of where every contract belongs.

## Decision

**A server's contract lives in the server's own folder**: its GraphQL schema in `<server>/graph/schema.graphqls`, its gRPC protos in `<server>/proto/`. A client reads them across from there.

The Local Server's are the first: `local-server/graph/schema.graphqls` and `local-server/proto/`, which the desktop host's `build.rs` and the webview's codegen read. The Dashboard's, the Cluster API's and the Cluster Agent's contracts move by [#2376](https://github.com/kubetail-org/kubetail/issues/2376), and `libs/proto/` and `libs/graphql/` go with them. `libs/` then holds shared code alone.

This replaces the `libs/proto/` and `libs/graphql/` parts of [Keep one folder per component](2026-11-17-one-folder-per-component.md).

## Alternatives considered

**Keep every contract in `libs/`**, the Local Server's in `libs/proto/local-server/` and `libs/graphql/local-server/`. Each contract does have two readers. But a server's contract changes with the server, and in `libs/` the two sit apart: the folder no longer holds all of the component, and its packaging, path filters and guides each reach into `libs/` for it.

**Put the contract with the client.** A server has one contract but may have several clients, like the Dashboard's schema, which the web app and any future app read.

## Consequences

A server's folder holds everything that changes when the server's API does, so its path filter, release filter and vendored source cover the contract with no extra path. A client reaches into the server's folder instead, as the desktop host does into `local-server/proto/`, and its own path filter lists that folder.

Until #2376 is done the repo holds both layouts. A new contract goes in its server's folder.
