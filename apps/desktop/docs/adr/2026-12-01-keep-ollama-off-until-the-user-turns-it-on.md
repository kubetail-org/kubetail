---
title: Keep Ollama off until the user turns it on, and dial it where OLLAMA_HOST says
date: 2026-12-01
scope: local-server
status: Accepted
---

# Keep Ollama off until the user turns it on, and dial it where OLLAMA_HOST says

## Context

[Ollama is local, and OLLAMA_HOST says where](2026-10-17-ollama-is-local-and-ollama-host-says-where.md)
made the Ollama entry always present, its models read at every launch. Built, that reads a daemon
most users do not run: a request at every start and every retry, and a warning each time it fails.
Every other provider needs the user to act before its catalog is read: an API key or a connector's
sign-in. Ollama takes no credential, so it had no such act. Ollama can also serve cloud-backed
models, which run on Ollama's servers.

## Decision

**Ollama is off until the user turns it on.** It uses every provider's switch, the
`providers.<id>.enabled` setting that `providercredentials.SetEnabled` writes, with one difference:
a provider with a `Host` starts off, so it is off until a row turns it on (`OffProviders`'
`startOff`). It takes no credential and nothing signs it. While it is on, its credential
generation is `disabledGen + 1`: each disable moves `disabledGen`, so each turn-on is a new value,
and `catalogsync` reads its catalog again. While it is off the Local Server sends the daemon nothing new.
As for every provider, turning it off stops new turns; a turn already running finishes on the
model it started with. The Providers pane draws it as any disabled provider, with Enable in its
menu, and names the host on its row.

**The row is last of the table** (`catalog/ollama.go`), and its base URL is the daemon's address:
`http://127.0.0.1:11434` unless `OLLAMA_HOST` says otherwise. `catalog.OllamaBaseURL` reads the
variable the way Ollama's own client does: a host or `host:port`, or an http(s) URL with its path
kept; no scheme is http on 11434, and a scheme with no port is its default port. A wildcard host
(`0.0.0.0`, `::`) dials loopback. A value it cannot use warns at launch, naming the variable and
never the value. Only a scheme of `http` or `https`, a host, a port and a path are used; any other
value is refused whole for the default address, so a credential in its authority, a query or a
fragment is never dialed or shown. Setting `OLLAMA_HOST` does not turn Ollama on.

**The catalog is the daemon's pulled models**: `GET /api/tags`, then `POST /api/show` for a model
listed without its capabilities. A model is listed when it completes, and served on the
OpenAI-compatible endpoint under the address; one the daemon will not describe is left out.
Models are described a few at a time, so a slow daemon with many is read within the read's
deadline. A read that fails names its kind of failure, never the endpoint. No
context window is stated, since the daemon serves the context of its own setting, not the model's
trained length. **A cloud-backed model is never listed** (a model
with a `remote_host`). A user who wants a cloud model sets that vendor's key.

## Alternatives considered

- **Always on, as before, quiet when the daemon is down.** It still dials a host the user never
  asked for at every launch, and a remote `OLLAMA_HOST` set for other tools would receive it.
- **On when `OLLAMA_HOST` is set.** Most Ollama users never set it, since the daemon's default is
  loopback, and the same variable sets the daemon's bind address.
- **A Kubetail variable or setting for the daemon's address.** It could disagree with the one
  `ollama` reads. A host setting can follow on its own.
- **The switch in the keyring.** It is not a secret.
- **Listing cloud-backed models.** They leave the machine through a provider the user has not keyed.

## Consequences

A user who never runs Ollama sees no request and no warning, unless `OLLAMA_HOST` holds a value
neither Kubetail nor Ollama can use. Once on, a daemon that is down warns and is retried, as any
provider's failed read is. A model pulled later is listed on a poke, the six-hour refresh, or
turning Ollama off and on. A send that outgrows the daemon's context is refused by the daemon, not
ahead of it. Ollama on a remote host sends chats off the machine, which its row says by naming
the host.
