---
title: Open every Local Server connection with a challenge the host echoes
date: 2026-12-11
scope: cross-cutting
status: Accepted
---

# Open every Local Server connection with a challenge the host echoes

## Context

A signed macOS Local Server checks the peer's code signature at accept, by audit token, and pins the
connection to the pid that passed ([ADR: a macOS credential is bound to the signed
Local Server](../../../../local-server/docs/adr/2026-12-10-a-macos-credential-is-bound-to-the-signed-local-server.md)). macOS resolves the
peer's pid and audit token from the process that last used the peer's socket, and a pid survives
`execve`. So a process of the user could start the signed Local Server naming itself the host, stop it,
connect and queue GraphQL requests, fork a child that keeps the socket, exec the host under the
same pid and resume the Local Server. Every check would then see the host, the keyring would open, the
queued requests would run against the user's credentials and the child would read the answers
([#2237](https://github.com/kubetail-org/kubetail/issues/2237)).

A nonce passed on the Local Server's stdin or in its `READY` line does not help: that process started
the Local Server, so it reads both.

## Decision

Every connection the Local Server accepts opens with a challenge, on every platform. Once a peer
passes the uid, pid and signature checks, `ipc.Authenticated` wraps its connection in
`challengedConn`. On the server's first read or write, it writes 32 random bytes and reads 32
back. Unless they are the challenge, it closes the connection and serves nothing. On a pinned
connection the echo is read through the pin, so it must come from the pid that passed. Only a
peer that echoes it closes `Policy.Verified`, which opens the keyring.

Bytes queued before the exec cannot hold a challenge that did not exist yet. After the exec only
the genuine host writes as that pid, and it answers only a Local Server it dialed itself.

The host answers in `Target::connect_with_budget` (`src-tauri/src/services/server/ipc.rs`), after
its own peer check and before it hands the stream to hyper or tonic, within the dial's budget. Every query, subscription and
gRPC channel dials through it.

## Alternatives considered

- **Challenge only on macOS, or only where the Local Server checks a signature.** Only there does the
  attack open anything the pid check does not. But the host would have to know whether to expect a
  challenge, which an unsigned macOS build answers differently from a signed one, and the
  handshake would run in CI on one OS alone. One protocol everywhere costs one round trip per
  dial, and every platform's tests exercise it.
- **A nonce on stdin or in the `READY` line.** The process that starts the Local Server reads both.
- **Running the challenge inside `Accept`.** Accept is serial, so a peer that never answered would
  hold up every other connection. The challenge runs on the connection's own goroutine, its
  write under a deadline of its own (a named pipe holds a write until the peer reads) and its
  echo under the server's `ReadHeaderTimeout`.

## Consequences

- A client of the Local Server's socket must answer the challenge before it speaks HTTP: `curl
  --unix-socket` is refused. The Local Server's own tests dial through `ipc.AnswerChallenge`, and the
  host's fake Local Servers accept through `accept_host`.
- `Policy.Verified`, and so the keyring, opens on the first echo, not the first accept.
- The challenge length is written twice, in `challenge.go` and `ipc.rs`; changing one alone breaks
  every dial.
- Code injected into the host still speaks as the host (H-3 in `TODO.md`).
