---
title: Read a cache's verdicts when asked
date: 2026-12-18
scope: local-server
status: Accepted
---

# Read a cache's verdicts when asked

## Context

kubesync answered two questions about a cache from stored copies. `commitDiscovery` copied the
sweep's verdict onto the session on every `OnPass`. Whether the connection reached another
server was known only as the reason a run last suspended under.

A stored verdict has a lifetime, and every lifecycle operation has to carry it across. A clear
(`RunWithCacheSyncStopped`) removes every run, so both copies went wrong across one. The refusal
was forgotten: the sweep came back reading `Discovering`, the health fold read `Connecting`, and
KubeQuery answered from the kinds that had listed. When the new file could not be made, the old
file stayed current with every kind the other server had filled it with. The supervisor also calls
`OnPass` outside its lock, so a pass begun before a clear could store the old sweep's verdict for
the new one.

A kind's verdict had neither problem: `GetKindState` reads the supervisor each time it is asked.

## Decision

**`GetDiscoveryState` stores no verdict.** It reads the sweep's answer off the discovery
supervisor and the identity off the session's lease, each time it is asked. A clear touches
neither, so there is nothing to carry across one.

- **The identity overrules the sweep.** When `Lease.IdentityFor` answers `ErrIdentityMismatch`,
  the cache reads `IdentityMismatch` whatever the sweep says, with no sweep armed too. Another
  UID and a conflicted connection refuse. A connection not identified yet is no evidence of
  another server, and every start and rebuild passes through it: `Lease.IdentityFor` answers by
  the kube-context's identity record, and while no connection has written to it,
  `ErrNotIdentified`, which refuses no cache. Such a connection still serves no work, since `ConnFor` asks it alone.
- **The pool answers for identity with no connection.** Each kube-context the pool tracks has one
  identity record, `identityRecord`, carried in every value from its first build and shared by
  every connection the pool builds for that kube-context. A stamp on a connection is reported to
  it, and the record keeps the stamp of the newest connection to write, whenever the write lands:
  a UID read over an outgoing connection after its replacement was built counts until the
  replacement answers. The record holds no connection, so a retired one's clients and credentials
  go, and it stays one value however often the kube-context's connection is rebuilt. A stamp is
  written to the connection and the record under the record's lock, so no read vouches once
  `ConnFor` refuses. `Lease.IdentityFor` answers from it in one locked read, and
  `ErrNoConnection` for a kube-context no connection was ever built for. `ConnFor` asks only the
  connection's own stamp. `State().ServerUID` cannot stand in for the record: it is the last UID
  a probe read, and a conflicted connection's probe commits the second UID it read.
- **The guarantee.** A cache reads `IdentityMismatch` from the moment the context's connection
  does not vouch for its server until a connection does, across a clear, a lost connection or
  both. It holds while the pool tracks the context and through everything one session lives
  through. A session holds its lease before it is visible: `arm` acquires it before it inserts
  the session, and releases it when `start` fails.
- **One read path wakes readers.** `session.readDiscovery` assembles every answer, under the
  session's `announceMu`. It wakes the cache when the reason moved since the last answer handed
  out, `publishedDiscovery`. `GetDiscoveryState`, the sweep's `OnPass` and each connection frame
  all call it. The baseline is the last answer handed out, not the last a pass or a frame saw:
  the lease is a level, so a reader can be handed a reason no frame was delivered for, and the one
  frame that arrives for that move and the move back must still wake it.
- **A read spanning a replacement starts again.** The sweep is read by a name the next session
  reuses, and a lease can outlive its session, so `readDiscovery` reports whether its session is
  still the cache's, and `GetDiscoveryState` retries until it is.
- **The fold answers `StoreFailed` and `IdentityMismatch` ahead of `Paused`.** A cache whose
  kinds are all paused is still armed, and `Paused` reads as trusted. This replaces the order
  [cache health fold](2026-09-02-cache-health-fold.md) set: `Paused`, then `StoreFailed`.

## Alternatives considered

- **A refusal record on the session, with a sweep number to refuse a late snapshot.** It works,
  but it is one more copy every lifecycle operation has to carry, and the next operation would
  need the next record.
- **A `Supervisor.Remove` that waits for the `OnPass` in flight.** It would deadlock the
  connection pool: `kubeconn.claim.Release` calls `Remove` under the lock the pool's own `OnPass`
  takes.
- **Read the identity off `State().ServerUID`.** It names the cache's own server after a
  conflict that no connection vouched through.

## Consequences

A reader can see `IdentityMismatch` before the news for it arrives; the news follows. A read
sends news, so a clear wakes the cache only when a read finds the reason moved. The guarantee
does not outlive the pool's tracking of the context or the session: a restart starts with
nothing known, and a session torn down for a changed context or a paused cache answers nothing,
where the cluster record decides.
