# Read a cache's verdicts when asked

Answers #2529, and #2520 with it.

## Goal

The sync engine (`local-server/internal/services/cluster/internal/kubesync`) answers two questions about a cache from stored copies:

- **The sweep's verdict.** `commitDiscovery` copies it onto `session.discoveryState` on every `OnPass`.
- **Whether the connection reaches another server.** Known only as the reason a run last suspended under.

A cache clear (`RunWithCacheSyncStopped`) removes every run, so both go wrong across one: the refusal is forgotten, and a late `OnPass` can store the old sweep's verdict for the new sweep.

After this work, `GetDiscoveryState` holds no copy. It reads the sweep's verdict from the supervisor and the identity from the lease, each time it is asked. A clear touches neither source, so there is nothing to carry across it.

**The guarantee.** A cache reads `IdentityMismatch` from the moment the context's connection does not vouch for the cache's server until a connection does. A clear, a lost connection, or both do not lift it. Two scopes bound it:

- **The pool remembers identity for as long as it tracks the context.** A restart starts with nothing known.
- **`GetDiscoveryState` reads it only through a visible session**, and a session holds its lease from before any reader can reach it until it closes. So the refusal is continuous through everything a session lives through, a clear included. It is not continuous through a session's replacement or teardown: `tearDown` takes the session out of the map before it closes it, and a read in that gap gets no answer, whatever the pool knows. That is not a requirement here. A cache's `ServerUID` never changes, so a replacement means its context name changed, and a teardown means the cache is paused or no longer active.

Past that, the cluster record decides (`CacheIsActive`): once the cluster's pass has seen the new UID, the cache is not active and its sync is forgotten.

All paths below are under `local-server/internal/services/cluster/`.

## What stays the same

- `syncService` (`shared.go`) and every signature on it. `GetDiscoveryState(cacheID) (kubesync.DiscoveryState, bool)` keeps its shape and its vocabulary.
- `DiscoveryState`, `discoveryStateOf`, `discoveryVerdict` (`internal/kubesync/discovery.go`, `state.go`).
- The gate every run passes (`session.connFor`), the `waiting` map and `needsWake`'s rules. A run with no connection still suspends under `NoConnection`.
- `GetKindState`, `publishKind`, `recordKindReason`: the kind side already reads the supervisor when asked.
- The per-kind refusal in the fold (`anyKindRefused`, `offenderSeverity`) and in `clustercard`. It is a second guard.
- `internal/lib/supervisor`: no change. `Supervisor.Remove` waits for the runs in flight and not for an `OnPass` callback in flight, and it has to stay so: `kubeconn.claim.Release` calls it under the lock `kubeconn.Service.publish`, the pool's `OnPass`, takes.
- In `internal/kubeconn`: `Conn`, `ConnFor`, `State` and what each answers. The one addition is design 2's.
- No GraphQL, proto or schema change. No desktop read is added or changed.

## Design

### 1. The sweep's verdict is read from the supervisor

Add to `internal/kubesync/session.go`:

```go
// sweepState is the sweep's own answer, read off the supervisor: false while the sweep is
// not armed, which is the inside of a clear.
func (sess *session) sweepState() (DiscoveryState, bool) {
	snap, ok := sess.s.discoverySupervisor.Read(sess.discoverySubject())
	if !ok {
		return DiscoveryState{}, false
	}
	partial, message := sess.lastSweep()
	return discoveryStateOf(snap, partial, message), true
}
```

`discoveryReason()` keeps its name and its meaning (the sweep's own verdict, with no identity overlay, empty when there is none) and is rewritten over `sweepState`. `needsWake` keeps calling it.

Remove from `session`: `discoveryState`, `hasDiscoveryState`. Remove `Service.commitDiscovery`.

Call `Supervisor.Read` outside `Service.mu`, as `GetKindState` does.

A sweep that is armed and has run nothing reads `Discovering, true`. Today that is also what the first pass after `Add` stores, so no consumer sees a new value.

### 2. The pool answers for identity, with or without a connection

A connection carries its own identity (`Connection.IdentityFor`): it vouches for one UID, or for none because nothing has identified it yet, or for none because a second UID was read over it. `Lease.ConnFor` asks it. When the context has no connection, `ConnFor` answers `ErrNoConnection`, and what the last connection vouched for is lost.

`State().ServerUID` does not hold that fact. It is the last UID a probe read, not what a connection vouched for. Example, for a cache of server B:

1. The connection vouches for A. The cache is refused.
2. The UID probe reads B over the same connection. The connection is now conflicted and vouches for neither. The probe still commits B to `State().ServerUID`.
3. The conflict makes the connection probe rebuild, and the build fails. The context has no connection.
4. `State().ServerUID` says B, the cache's own UID, though no connection has vouched for B.

So the pool keeps the connection it gave up, for its identity alone.

**In `internal/kubeconn/probe.go`**, `connInfo` gains one field:

```go
// last is the connection the context had before it lost it, kept for its identity alone: what
// the context last vouched for. Nil while conn is set.
last *Connection
```

`connectionProbe.Run` sets it on the two paths that leave the context with no connection, and nowhere else:

- a departure (`next = connInfo{departed: true}`),
- a rebuild whose `NewConnection` fails.

On each, `last` is the previous value's `conn`, or its `last` when it had no `conn`. A build that succeeds leaves `last` nil: the new connection answers for itself. `connInfo` stays comparable. `Discard` and the pool's `record` are unchanged: the connection is retired as it is now, and a retired connection still answers `IdentityFor`. A UID probe still in flight over it stamps it as it would have.

**In `internal/kubeconn/service.go`**, `Lease` gains one method, implemented on `claim`:

```go
// IdentityFor reports whether the context vouches for serverUID: by its connection, or while
// it has none, by the last one it had. ErrNoConnection for a context that has had none.
IdentityFor(serverUID string) error
```

It reads the claim's snapshot as `Conn` does, and answers `conn.IdentityFor(serverUID)`, else `last.IdentityFor(serverUID)`, else `ErrNoConnection`. It never dials and never waits. `ConnFor` keeps answering `ErrNoConnection` with no connection: a run cannot dial over a connection that is gone.

**In `internal/kubesync/session.go`**:

```go
// identityRefusal reports that the context does not vouch for this cache's server, and with
// what message.
func (sess *session) identityRefusal() (string, bool)
```

It calls `sess.lease.IdentityFor(sess.params.ServerUID)`, outside `Service.mu`. It returns `err.Error(), true` only when `errors.Is(err, kubeconn.ErrIdentityMismatch)`.

What follows from the rule:

- A cache whose connection vouched for its server and then went away is not refused. It reads `NoConnection` and its rows stay readable as last-known.
- A context that has never had a connection is not refused. It reads `NoConnection`.
- `ErrIdentityMismatch` covers three answers: another UID, a connection not identified yet, and a conflicted one. All three refuse, for a connection that is gone as for one that is there. Do not narrow the check to a different UID.

**A session holds its lease before it is visible.** `Service.arm` puts the session in `s.sessions` and then calls `session.start`, which opens the store and only then acquires the lease. A reader in between finds the session with no sweep and no lease, and gets no answer, though the cluster's own claim may be tracking a connection that refuses this cache. So the lease moves ahead of the map:

1. `arm` builds the session and sets `sess.lease = s.connSvc.Acquire(p.ContextName)`, before it takes `Service.mu`. `Acquire` never fails or waits. The field is written once, here, and read with no lock after.
2. Under `Service.mu`: if the service has stopped, unlock, release the lease, cancel the session's context and return. Otherwise insert the session, as now.
3. `session.start` opens the store, takes the connection watch on the lease it already holds, and arms the sweep. It acquires nothing.
4. If `start` fails, `arm` removes the session from the map and records the store failure, as now, and then releases the lease. `arm` is the one owner of a lease whose session never started; `session.close` releases every other.

A reader that finds the session during step 3 reads the lease's answer. One that holds the session across step 4 fails design 3's recheck and reads `StoreFailed` on its retry.

A released lease still answers while another holder keeps the context's entry, and the cluster's own claim does. So a read on a session that has been replaced can return a confident answer about the wrong server. Design 3's recheck is what discards it.

### 3. Every read goes through one section, which also wakes

One method assembles the answer, and is the only code that does. It runs under a mutex of the session's own, `session.announceMu`:

```go
// readDiscovery is this cache's discovery answer, and it wakes the cache when the reason has
// moved since the last answer anyone was handed. current is false for a session that has been
// replaced or torn down, whose answer the caller drops.
func (sess *session) readDiscovery() (state DiscoveryState, ok, current bool)
```

1. Lock `sess.announceMu`, held to the end.
2. `state, ok = sess.sweepState()`.
3. If `sess.identityRefusal()` refuses: set `state.Reason = ReasonIdentityMismatch`, `state.Message` to its message, and `ok = true`. This holds with no sweep armed, so it holds inside a clear.
4. Lock `Service.mu`. If `s.sessions[sess.cacheID] != sess`, return with `current` false and touch nothing.
5. Compare the reason (empty when `ok` is false) with `sess.publishedDiscovery`. If it moved, store it and send on `discoveryHub`, under `Service.mu` as `publishKind` does.

`publishedDiscovery Reason` is a new session field guarded by `Service.mu`: the reason of the last answer handed out. It is a baseline for the wake and is never served.

`GetDiscoveryState` loops until the session it read is still the cache's:

```go
func (s *Service) GetDiscoveryState(cacheID int64) (DiscoveryState, bool) {
	for {
		s.mu.Lock()
		sess, armed := s.sessions[cacheID]
		message, storeFailed := s.storeFailures[cacheID]
		s.mu.Unlock()
		if !armed {
			if storeFailed {
				return DiscoveryState{Reason: ReasonStoreFailed, Message: message}, true
			}
			return DiscoveryState{}, false
		}
		if state, ok, current := sess.readDiscovery(); current {
			return state, ok
		}
	}
}
```

The loop matters because the sweep is read by a name the next session reuses, and the lease may outlive its session. Without the check in step 4, a read that spans `TrackDiscovery` replacing the session can join the new session's sweep with the old session's lease and `ServerUID`.

Two more callers, which read and drop the answer, so that a move is seen without a reader asking:

- **`publishDiscovery`** (the discovery supervisor's `OnPass`): parse the subject, find the session, call `readDiscovery`. It ignores its `snap` argument, which may be a removed subject's. Say so in its comment.
- **`wakeOnConnectionChange`**: call `readDiscovery` on every frame, before the `needsWake` check. The loop then asks the lease again for `needsWake`. Each read is the lease's answer at that moment, so the two may differ; each caller acts on its own.

`commitDiscovery` goes. `session.announce()` (the unconditional wake a changed catalog sends) is unchanged.

### 4. The wake contract

**While a session lasts, a reader that it handed reason R hears discovery news once any read finds a reason other than R**, and a read follows every sweep pass and every connection frame.

The contract is one session's. `GetDiscoveryState`'s two answers with no session, `StoreFailed` and no answer, go through no baseline and send nothing, and neither does arming or tearing down a session. That is as it is today: the caller that armed, re-armed or forgot the cache reads for itself.

The baseline is the last reason handed out, not the last reason a pass or a frame saw. That difference is the contract. The lease is a level, so a reader can be handed a reason no frame was delivered for:

1. The cache reads `Discovered`. The baseline is `Discovered`.
2. The connection answers as another server. A reader asks and is handed `IdentityMismatch`. The read moves the baseline to `IdentityMismatch`.
3. The connection answers as the cache's server again. The connection watch keeps only the latest state, so the loop gets one frame for both moves.
4. That frame's read finds `Discovered`, which differs from the baseline, and sends the news. The reader asks again and is handed `Discovered`.

With a baseline only the two callers above wrote, step 4 would compare `Discovered` with `Discovered` and the reader would stay on `IdentityMismatch`.

`announceMu` makes the read, the comparison and the send one step. Without it, a caller that read an older reason can store it after a caller that read a newer one, and the baseline then names a reason nobody was left on.

The lock order is `announceMu`, then `Supervisor.Read` and `Lease.IdentityFor`, then `Service.mu`. Nothing takes `announceMu` while holding `Service.mu`. `GetDiscoveryState`'s callers hold neither.

### 5. A cache-wide refusal outranks `Paused` in the fold

In `readCacheHealth` (`caches.go`), move the `StoreFailed` arm and the `IdentityMismatch` arm above the `Paused` arm, below `SizeLimit`. A cache whose kinds are all paused is still armed (`armSync` tracks discovery whatever the kinds say), and `Paused` reads as `Trusted()`. Update the arms' comments: the note that sits above `StoreFailed` ("The cache's own verdicts, above the per-kind fold…") moves with them, and the `Paused` comment no longer says it is ahead of every arm below the size limit.

## Tasks

Build in this order. **Tasks 2 and 3 land in one PR**: with task 2 alone, a clear reads no answer and then `Discovering`, which drops a refusal sooner than the stored copy does. Task 4 is independent.

| # | Task | Status |
| --- | --- | --- |
| 1 | The pool answers for identity with no connection: `connInfo.last`, `Lease.IdentityFor` (design 2, the `kubeconn` part) | Planned |
| 2 | Read the sweep's verdict from the supervisor, through `readDiscovery` (design 1, 3, 4 without the identity step) | Planned |
| 3 | Read the identity refusal from the lease (design 2's `kubesync` part, and step 3 of design 3) | Planned |
| 4 | Put the cache-wide refusals above `Paused` in the fold (design 5) | Planned |
| 5 | Land: guides, ADR, delete this spec | Planned |

### Task 1

Files: `internal/kubeconn/probe.go`, `service.go`, and their tests. `Lease` is an interface with two fakes, and both gain the method in this change so the tests compile: the one in `internal/kubesync/testutil_test.go` (see task 3 for what it answers), and the one the cluster package's `fakeKubeconn.Acquire` returns (`testutil_test.go`), which answers as its `ConnFor` does for identity.

### Task 2

Files: `internal/kubesync/session.go`, `service.go`, and their tests.

Existing tests that change:

- `TestAStoppedSessionsAnswerIsDropped` (`service_test.go`) calls `commitDiscovery`. Rewrite it for the property: after a sweep has read `Discovered`, `ForgetDiscovery` then `TrackDiscovery` reads `Discovering`, never the earlier session's answer.
- `TestAPassPublishesNothingForASubjectThatIsNotACache` still holds; keep it.
- `TestACRDWrittenAfterAClearWakesTheDiscoverySweep` has a comment about the session's verdict predating the clear. Correct the comment; the test should pass as is.
- `TestALostConnectionReportedOnceIsNotWokenAgain` (`session_test.go`) writes `sess.discoveryState` and `hasDiscoveryState` on a session that was never started. `needsWake` now reads the supervisor, so set it up with an armed cache whose sweep has settled on `NoConnection` (`TrackDiscovery`, `awaitReason(…, ReasonNoConnection)`, then `svc.sessionOf(1)`), and make the same assertions.
- Any other test that reads or writes `sess.discoveryState` or `sess.hasDiscoveryState` goes through `svc.GetDiscoveryState` or a real sweep instead.

### Task 3

Files: `internal/kubesync/session.go`, `service.go`, and their tests.

The fake lease (`testutil_test.go`) answers `ConnFor` from a UID the test set. Make its `IdentityFor` follow the pool's rule, not a remembered UID:

- with a connection: what `ConnFor` would answer for identity;
- after `drop()`: what it answered just before the drop;
- never handed a connection: `ErrNoConnection`.

Add a way to mark the fake's connection conflicted, so both `ConnFor` and `IdentityFor` answer `ErrIdentityMismatch` whatever UID is asked for. The lease now moves in `arm`. `TestACacheWhoseStoreWillNotOpenArmsNothing` and `TestAStoppedServiceArmsNothing` assert `held() == 0`, which still holds once `arm` has released; correct their messages ("the context is claimed only once the file is open"). `session.start`'s comment that there is nothing to unwind goes with the move.

An existing test that connects as another UID, drops the connection and expects `NoConnection` from `GetDiscoveryState` now reads `IdentityMismatch`; the kind's own reason is still `NoConnection`.

### Task 4

Files: `caches.go`, `caches_test.go`. The cluster package's tests fake kubesync (`syncFake(d).setDiscoveryState`).

### Task 5

See *When it lands*.

## Acceptance cases

Each is a test named for its property. Wait on the unit's own signal (`awaitReason`, the news channel), never a sleep.

In `internal/kubesync` (session or service tests, beside the code they cover):

1. **`TestAnIdentityRefusalHoldsAcrossAClear`** (security boundary). Lease connected as `uid-other`, cache tracked with `testParams` and one kind. Await `IdentityMismatch`. Inside `RunWithCacheSyncStopped`'s `fn`, `GetDiscoveryState` reads `IdentityMismatch, true`. After it returns, it still does, with no wait.
2. **`TestAnIdentityRefusalHoldsAcrossAClearThatClearedNothing`** (security boundary). This is the failure #2520 reports: the new file cannot be made, so `Manager.Clear` fails before it switches generation, and the old file with its listed kinds stays current (`TestAClearWhoseCreateFailsClearsNothing` in `kubestore` pins that half). From this package it is a clear whose `fn` returns an error and retires nothing. Sync a kind while the lease vouches, so the file holds a cookie for it. Repoint the lease at `uid-other` and await `IdentityMismatch`. Run `RunWithCacheSyncStopped` with an `fn` that returns an error: the call returns that error. Then the store still lists the kind (`Store.ListedKinds`), which is what makes the case dangerous, and `GetDiscoveryState` reads `IdentityMismatch` with no wait.
3. **`TestAnIdentityRefusalHoldsAcrossALostConnectionAndAClear`** (security boundary). Lease connected as `uid-other`; await `IdentityMismatch`. `drop()` the connection: still `IdentityMismatch`. Run a clear: `IdentityMismatch` inside `fn` and after it.
4. **`TestAConflictedConnectionThatWentAwayStillRefusesItsCache`** (security boundary). Design 2's example. The cache is for `uid-1`. Connect as `uid-other` and await `IdentityMismatch`. Mark the connection conflicted, then `drop()` it. `GetDiscoveryState` reads `IdentityMismatch`. Run a clear: `IdentityMismatch` inside `fn` and after it. Then `connect(t, cluster, "uid-1")`, a fresh connection that vouches: the discovery news fires and the reason leaves `IdentityMismatch`.
5. **`TestAnIdentityRefusalLiftsWhenTheConnectionVouchesAgain`**. From case 3's end state, `pool.lease("prod").connect(t, cluster, "uid-1")`. The discovery news fires and the reason leaves `IdentityMismatch`.
6. **`TestAnIdentityRefusalIsReadWithoutARunReachingTheGate`**. A cache that reads `Discovered`. `setQuietly` the lease to another UID and send nothing. `GetDiscoveryState` reads `IdentityMismatch` at once.
7. **`TestACacheThatLostAVouchingConnectionIsNotRefused`**. No connection has ever been handed to the lease: the reason is `NoConnection`. And a cache whose lease vouched for `uid-1` and then dropped reads `NoConnection`, not `IdentityMismatch`.
8. **`TestASnapshotFromBeforeAClearChangesNothingAfterIt`**. A cache that reads `Discovered`. Take `svc.discoverySupervisor.Read(discoverySubject(1))`. Then `pool.lease("prod").drop()` and await `NoConnection`, so the next sweep cannot settle. Run a clear. Call `svc.publishDiscovery(discoverySubject(1), snap)` with the old snapshot. `GetDiscoveryState` does not read `Discovered`.
9. **`TestAReadSpanningASessionReplacementAnswersForTheNewSession`**. One `GetDiscoveryState` call that starts on the old session and returns the new one's answer, which only the retry can produce.
   - The first params name the `ServerUID` the lease vouches for. The second name the same context and a `ServerUID` it does not vouch for.
   - Give the fake lease a hook field its `IdentityFor` calls. The test arms it to park one caller: it signals that it is inside, then waits for a release.
   - Call `GetDiscoveryState(1)` on a goroutine and wait for the signal. It is now holding the first session, past the sweep read.
   - Call `TrackDiscovery(1, second)` and let it return. Release the hook.
   - The parked call returns `IdentityMismatch, true`. Without the retry it returns the first session's answer, which is not a refusal.
   - `session.close` joins the session's frame loop, and that loop waits on `announceMu` if a frame arrives while the read is parked. So the service is not started, and the lease sends no frame between arming the hook and the release: wait for the frame loop's first read before arming it.
10. **`TestTheDiscoveryNewsFiresOncePerMove`**. Several frames with the same lease answer send one wake, not one per frame.
11. **`TestAReaderHandedATransientRefusalHearsItLift`**. The sequence of design 4: a cache that reads `Discovered`, with the news quiet (`awaitNewsQuiet`). `setQuietly` to another UID; `GetDiscoveryState` reads `IdentityMismatch`; drain the news that read sent. `setQuietly` back to `uid-1`; `publish()` one frame. The news fires, and `GetDiscoveryState` reads `Discovered`.

12. **`TestACacheBeingArmedIsAlreadyRefused`** (security boundary). The lease is connected as `uid-other` before anything is tracked. The store manager is a wrapper (`newTestServiceOverStore`) whose `OpenOrCreate` signals that it was entered and then waits on a channel. Call `TrackDiscovery(1, testParams)` on a goroutine and wait for the signal: arming is paused with the session visible. `GetDiscoveryState(1)` reads `IdentityMismatch, true`. Release the channel and let `TrackDiscovery` return: still `IdentityMismatch`.
13. **`TestAnArmThatFailsGivesItsLeaseBack`**. The same wrapper, released with an error. After `TrackDiscovery` returns, `pool.lease("prod").held()` is 0 and `GetDiscoveryState(1)` reads `StoreFailed`.

In `internal/kubeconn` (beside `probe.go` and `service.go`), over the real probes and a real `Connection`:

14. **`TestAContextVouchesByItsLastConnectionOnceItHasNone`** (security boundary). Each row ends with the context losing its connection, by the kubeconfig no longer naming it; `Lease.ConnFor` then answers `ErrNoConnection`, and `Lease.IdentityFor` answers:

    | The connection, before it went | `IdentityFor("B")` |
    | --- | --- |
    | vouched for B | nil |
    | vouched for A | `ErrIdentityMismatch` |
    | vouched for A, then read B (conflicted) | `ErrIdentityMismatch`, though `State().ServerUID` reads B |
    | never identified | `ErrIdentityMismatch` |
    | (the context never had one) | `ErrNoConnection` |

15. **`TestARebuildThatFailsKeepsTheLastConnectionsIdentity`** (security boundary). A conflicted connection whose rebuild fails: `IdentityFor` refuses both UIDs. When a later build succeeds and the UID probe stamps B, `IdentityFor("B")` is nil.
16. **`TestAFreshConnectionAnswersForItself`**. After a context comes back with a new connection, `IdentityFor` is that connection's answer, not the last one's: unidentified refuses, then the stamp decides.

In the cluster package (`caches_test.go`):

17. **`TestCachesWatchHealthKeyedStateLetsARefusalOutrankPaused`** (security boundary). Every kind paused, discovery state `IdentityMismatch`: the health reads `IdentityMismatch` and `Trusted()` is false. The same with `StoreFailed`.
18. `TestCachesWatchHealthKeyedStateReadsAFullyPausedCacheAsPaused` still passes.

The session struct has no `discoveryState`, `hasDiscoveryState`, or identity-refusal field when the work is done.

## Checks

From the repo root, in the Linux sandbox after `scripts/setup-sandbox-dev.sh`:

```sh
make vet-local-server test-local-server                                  # while working
make lint-local-server vet-local-server test-local-server cover-local-server   # before a push
make lint-repo-md                                                        # task 5
```

Every changed line is covered. The race run matters here: `GetDiscoveryState` now reads the session's lease from another goroutine.

Commits are `refactor(local-server): …` or `fix(local-server): …`, signed off, with the attribution trailer.

## Things to watch

- **Lock order.** `session.announceMu`, then `Supervisor.Read` and `Lease.IdentityFor`, then `Service.mu`. Never hold `Service.mu` across those reads. `announceMu` is held from the read through the send. No test pins the ordering of two concurrent reads, so the code comment on `announceMu` states it.
- **Only `readDiscovery` assembles the answer.** A second path that joins the sweep and the lease skips the baseline, and a reader it hands a reason to may never hear it lift.
- **Never read identity off `State().ServerUID`.** It is the last UID a probe read, which a conflicted connection also writes.
- **No session is visible without its lease.** A new path that inserts into `s.sessions` acquires first, and whoever takes a session back out before `start` succeeded releases.
- **`connInfo.last` is set only where `conn` becomes nil.** Set on a successful rebuild, it would let the old connection answer for the new one.
- **`needsWake` reads the sweep's own reason**, not the reader's. With the overlay it would stop waking a sweep whose own verdict is stale.
- **The frame loop must stay cheap.** `readDiscovery` is one supervisor read and one lease read for each session's frame; it must not walk the kinds.
- **A read sends news.** A reader woken by it reads the same reason and sends nothing, so there is no loop. A clear sends news only when a read finds the reason moved: a cache that reads `Discovered` may send one wake as a read finds no answer inside the clear and one as the sweep comes back, and a cache that reads `IdentityMismatch` throughout sends none.
- **Describe the present** in comments: no "used to", "no longer" or mention of the copy that was removed.

## When it lands

- `local-server/internal/services/cluster/CLAUDE.md`. The guide is at 18,033 of its 18,432 bytes, so the three edits are these and no longer:
  - *The sync engine*: after "Nothing syncs into a cache whose connection does not vouch for its `ServerUID`." add "**`GetDiscoveryState` stores no verdict**: it reads the sweep off the supervisor and the identity off the lease, through `readDiscovery` alone. → [ADR](…)".
  - *Streams and watches*, the `Under Connecting…` item: "are the cache's verdict ahead of the per-kind fold" becomes "are the cache's verdict ahead of `Paused` and the per-kind fold".
  - *Identity*: after "which never waits;" the sentence gains "`Lease.IdentityFor` answers with no connection too, by the last one;".
  - If `make lint-repo-md` reports the budget, shorten the added sentence before anything else in the guide. Raise the budget only as a last step, with the reason in the commit body.
- New ADR `local-server/docs/adr/<date>-read-a-caches-verdicts-when-asked.md`, linked from the guide line above and listed in `local-server/docs/adr/README.md`. It records: a stored verdict has a lifetime every lifecycle operation must carry; the rejected alternatives (a refusal record on the session with a sweep number; a `Remove` that waits for the `OnPass` in flight, which deadlocks `kubeconn`); that the pool keeps the last connection for its identity while a context has none, why `State().ServerUID` cannot stand in for it, and how long the guarantee lasts; the wake contract of design 4; and that the fold answers `StoreFailed` and `IdentityMismatch` ahead of `Paused`.
- **Amend, do not supersede, `local-server/docs/adr/2026-09-02-cache-health-fold.md`.** Its decision "`Paused` when every mirrored kind is paused …, then `StoreFailed`" is the one part design 5 replaces; the rest holds and the guide links it. As [`docs/adr/README.md`](../adr/README.md) says for a part replaced: the new ADR names that part, and the old one keeps `Accepted` and gains an `amended_by` pointer to the new one.
- `local-server/docs/adr/2026-09-02-discovery-sweep-rules.md` states nothing this changes. Leave it.
- Close #2529 and #2520.
- Delete this spec.
