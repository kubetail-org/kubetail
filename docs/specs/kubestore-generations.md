# Give each cache clear a new file

Answers #2507. Closes #2499 when it lands.

It builds on `main`, which has #2498: two fixes to a cached-data watch's ending.

## Goal

A clear of one cluster cache delays no other use of the cache store. Today it blocks every read, write, open and release on every cache for as long as the old file takes to close.

The promise is that nobody waits for a cleared file to be closed and deleted, which is the slow part. It covers these calls, on any cache: a read or a write through a `Store`, `OpenExisting`, `OpenOrCreate`, `Release`, a subscribe, `Stats` and `Clears`.

One wait is left, on the cleared cache alone. Under a live claim, a clear creates, migrates and closes the new generation's file while it holds that cache's lock. An `OpenExisting` or a `Stats` of that same cache waits for it, under its context. That is normally a few milliseconds. If the fresh file's close runs out its budget, which needs a connection stuck on a file nothing has used, those two calls wait that long and can time out.

It does not cover the sync engine's own lock. `RunWithCacheSyncStopped` holds kubesync's `armMu` for the whole clear, so `TrackKind`, `TrackDiscovery` and the other arming calls, on any cache, still wait for it. Changing that is a different design and is out of scope.

All paths below are under `local-server/internal/services/cluster/` unless they start with `local-server/` or `docs/`.

## The problem, in one example

The user has two clusters. Cache 42 has 4,000 objects, and cache 43 is open in another window. The user clicks **Clear** on cache 42.

`kubestore.Manager.Clear` takes the manager's lock and keeps it while it:

1. closes `42.db`: it waits for every operation in flight on the file, with no limit, then up to 5 s (`sqlitepool.CloseBudget`) for the pools' connections to close,
2. deletes `42.db`, `42.db-wal` and `42.db-shm`,
3. creates a new `42.db` and runs the migrations.

While that runs:

- The pods table on cache 43 gets a change ping and re-reads. `Store.use` takes the manager's lock, so the read waits for cache 42's clear.
- The chat send reads the dashboard from cache 42 with a 2 s budget. If it has not opened the cache yet, it gives up on time (#2491) but fails where it could have answered. If it already holds its claim, `Store.use` waits for the lock with no deadline, and so does its `Release` on the way out.
- The stats watch calls `Manager.Stats`, which waits with no deadline (#2499).

The lock is held that long because the file is replaced **at the same path**. A reader that looked mid-clear would find no file, or a file with no tables. A connection left open on the old file would delete the new file's WAL when it closed, because SQLite deletes a WAL by path.

## The design, in one example

Each clear gets a new file name. The file is never replaced in place.

Cache 42 is at generation 7, in `42.g7.db`. The user clicks **Clear**:

1. The manager marks generation 7 as retired and makes generation 8 the current one, in `42.g8.db`. This takes the time of one file create and migrate, under a lock that only cache 42's opens wait for.
2. Every handle on generation 7 now answers `ErrCleared`. Its subscriptions end. Its holder ends or reopens.
3. The clear closes `42.g7.db` and deletes it, holding no lock. This is the slow step, and only the clear itself waits for it.
4. A read or write on any other handle, on any cache, takes no manager lock at all.

Cache 43 is never touched. A new reader of cache 42 opens generation 8 at once and finds it empty.

## Vocabulary

- **Cache**: one cluster cache, named by its id (`42`).
- **Generation**: one file in a cache's life. A clear ends one and starts the next. Numbered from 0.
- **Current generation**: the one new opens get.
- **Retired**: a generation that a clear, a remove or a shutdown has ended. It accepts no new operation.
- **Claim**: a `Store`. It is bound to one generation for life.

## On disk

| Generation | File |
| --- | --- |
| 0 | `<dir>/42.g0.db` |
| 7 | `<dir>/42.g7.db` |

Each has `-wal` and `-shm` sidecars beside it while it is open.

**No generation is ever given another generation's path.** That is what removes the WAL-by-path hazard for a clear and a remove: nothing will ever open the path a slow connection of a cleared file still holds. One generation's own path is closed and opened again while the cache is idle, which *An idle file that will not close* covers.

**The highest generation with a main file is the current one.** The first time the manager touches cache 42 in a process, it lists the cache's files and takes the highest generation with a main file as current. It deletes every path of a lower generation, and every sidecar whose main file is missing, whatever its generation. Lower ones are leftovers of a clear that a crash interrupted.

**A new generation is numbered above every generation seen on disk, sidecars included.** The load records the highest generation any path carried as `e.top`. With no main file on disk, the cache's current generation is `e.top + 1`, or 0 when the listing found nothing. A clear moves to `max(e.gen, e.top) + 1`.

Example: a clear of an idle cache deletes `42.g0.db`, fails to delete `42.g0.db-wal`, and the process restarts. The load finds only the WAL. It tries to delete it, and whether or not that works, the cache is at generation 1 with no file. The next open creates `42.g1.db`, never a fresh `42.g0.db` beside the old WAL.

A path that will not delete is logged with `slog.Warn` and left. It can never become current and its generation is never used again, and the next clear or remove tries it again.

**The listing matches three names per generation**: `42.g7.db`, `42.g7.db-wal` and `42.g7.db-shm`. Each match is a path of generation 7, and every delete below works on the matched paths one by one. A sidecar whose main file is already gone is still found and deleted, so a delete that failed halfway is finished by the next try.

Parse the names strictly: `42.g7.db` belongs to cache 42, `420.g7.db` and `42.g7.db.bak` do not.

**A clear is atomic across a restart.** A clear of a cache that had a file creates the new generation's file before it retires anything (step 2). Once that file is on disk it is the highest, so a restart serves the empty cache whatever happens next: a crash, or a close or delete that fails. A create that fails is a clear that never happened: the claims keep their file and the clear returns an error. A crash during the create leaves the half-made file as the highest, which opens empty, since its schema lands in a transaction.

### No migration: a maintainer's decision

Released builds (`desktop/v0.1.0` to `v0.1.2`) keep each cache at `<dir>/42.db`, and `apps/desktop/docs/persisted-data.md` lists that file as durable under the rule "an existing path keeps its name". **The maintainer has decided this work breaks that rule on purpose and ships no migration.** The releases have no users whose caches need keeping.

So:

- A `42.db` from a released build is not read, listed, renamed or deleted. It stays on disk, unused.
- Every cache starts empty at generation 0 after the upgrade, and the sync fills it again.
- A downgrade is not handled.

Do not add code, tests or a fallback for the old name. *When it lands* updates the register to the new path.

## Types

```go
// Manager: one entry per cache id it has touched. Entries are never deleted.
type Manager struct {
	mu      sync.Mutex        // guards entries only; never held across I/O
	entries map[int64]*entry
	closers sync.WaitGroup    // the closes a Release left running; Close waits for them
	// dir, retention, closeBudget, the two hubs, the seams, queryDriver, fingerprinter: as today
}

// entry is one cache: which generation is current, and the lock its lifecycle steps take.
type entry struct {
	mu      lock                  // the ctx-aware lock in lock.go
	loaded  bool                  // the disk has been listed; under mu
	gen     uint64                // the current generation's number; under mu
	top     uint64                // the highest generation the load saw on any path; under mu
	cur     atomic.Pointer[file]  // the current generation while open; written under mu
	retired []*file               // cleared or removed files whose pools are still open; under mu
	closing *file                 // the current generation's file whose idle close ran out of budget; under mu
	removed atomic.Bool           // Remove has run; set under mu, never unset
	clears  atomic.Uint64         // Clear calls in this process; raised under mu
}

// file gains what entry held for it.
type file struct {
	gen  uint64
	refs atomic.Int64   // claims; raised under entry.mu
	// retireMu guards cause. An operation registers under it, so it either counts in
	// inUse before the retire or answers cause.
	retireMu sync.Mutex
	cause    error      // nil while live; ErrCleared, ErrRemoved or ErrClosed once retired
	// the rest as today
}

type Store struct {
	m       *Manager
	cacheID int64
	e       *entry
	f       *file   // this claim's generation, for life
}
```

`Store.bound` goes: every store is bound. The `stale`, `removed` and `clears` maps go.

### Locks

There are three, and they nest in this order only:

1. `entry.mu`: one cache's lifecycle. Held across that cache's open and migrate, and across the close of its idle file. Never held across the close or delete of a retired file.
2. `Manager.mu`: the entries map. Held for a map lookup or insert.
3. `file.retireMu`: one flag. Held for a few instructions.

What takes which:

| Call | `entry.mu` | Waits under a context |
| --- | --- | --- |
| `OpenExisting(ctx, id)` | yes | yes, `LockContext(ctx)` |
| `OpenOrCreate(id)` | yes | no |
| `Stats(ctx, id)` | yes | yes, `LockContext(ctx)` |
| `Clear(id)`, `Remove(id)` | yes, for the switch only | no |
| `Store.Release` | only the last one, and only with `TryLock` | never waits |
| Any read or write on a `Store` | no | nothing to wait for |
| `Manager.Removed` | no | nothing to wait for |
| `Store.ListenForChanges`, `Manager.ListenForChanges` | no | nothing to wait for |
| `Manager.Clears` | no | nothing to wait for |

The longest hold of `entry.mu` in normal use is one open and migrate. An idle file's close runs under it too. No claim is left on an idle file, so its wait for operations is normally empty, and its pool close takes the full budget only when a connection is stuck: see *An idle file that will not close*.

## Errors

```go
var (
	ErrCleared = errors.New("cache store cleared") // new
	ErrRemoved = errors.New("cache store removed")
	ErrClosed  = errors.New("cache store is closed")
)
```

A `Store` answers its generation's cause: `ErrCleared` after a clear, `ErrRemoved` after a remove, `ErrClosed` after the manager closed. The claim is still the holder's to `Release`.

`cacheGone` in `cacheddata.go` accepts all three.

## The API after this work

```go
// Manager
func (m *Manager) OpenOrCreate(cacheID int64) (*Store, error)
func (m *Manager) OpenExisting(ctx context.Context, cacheID int64) (*Store, bool, error)
func (m *Manager) Clear(cacheID int64) error
func (m *Manager) Remove(cacheID int64) error
func (m *Manager) Stats(ctx context.Context, cacheID int64) (Stats, error)
func (m *Manager) Clears(cacheID int64) uint64
func (m *Manager) Removed(cacheID int64) bool
func (m *Manager) ListenForChanges(cacheID int64, keys ...string) (ChangeNotifications, bool)
func (m *Manager) ListenForCacheOpenChanges(cacheID int64) CacheOpenChangeNotifications
func (m *Manager) ListenForSizeLimitChanges() SizeLimitChangeNotifications
func (m *Manager) Close() error

// Store
func (s *Store) Release()
func (s *Store) Err() error                                        // new
func (s *Store) ListenForChanges(keys ...string) ChangeNotifications // no error
// every read and write: unchanged signatures
```

What changes for a caller:

- `Manager.Removed` stays, and answers without a lock. `OpenExisting` on a removed cache answers `nil, false, nil`, as today: the cache has no file. `OpenOrCreate` answers `ErrRemoved`, as today.
- `Store.ListenForChanges` returns no error. On a retired generation it returns a subscription that has already ended.
- `Store.Err` is new: `nil` while the generation is live, its cause after.
- A store from `OpenOrCreate` no longer follows a clear. It answers `ErrCleared`, as one from `OpenExisting` does.
- Inside the package, `Store.use()` keeps its signature and takes no manager lock. It waits for nothing.

`Clears` keeps its name and meaning: how many times `Clear` has run on this cache in this process. It is not the generation number, which also counts clears from earlier runs. A watch with no file uses it to tell that a clear came (`bindUncleared`, `overviewKey`).

## Each operation, step by step

`m.entry(id)` below is: lock `Manager.mu`, get or insert the entry, unlock.

`e.loadLocked()` is the disk listing from *On disk*. Every function that takes `entry.mu` calls it first. It runs once per entry.

**A listing that fails is retried.** A directory that does not exist is an empty listing. Any other failure to read it returns an error, leaves `e.loaded` false and changes nothing else, so the next call lists again. `OpenOrCreate`, `OpenExisting`, `Stats` and `Clear` return that error, wrapped, and do nothing more: none of them may guess a generation. `Remove` is the exception, below.

### An operation on a store

```go
func (s *Store) use() (f *file, done func(), err error) {
	s.f.retireMu.Lock()
	defer s.f.retireMu.Unlock()
	if s.f.cause != nil {
		return nil, nil, fmt.Errorf("cache %d: %w", s.cacheID, s.f.cause)
	}
	s.f.inUse.Add(1)
	return s.f, s.f.inUse.Done, nil
}
```

`Store.file()` is the same check without the count, and `fileLocked()` goes. `BeginReplace` calls `file()`.

`ReplaceSession.use` changes too. Today it compares the entry's file with its own under the manager's lock. It becomes the same body as `Store.use`, on `r.f`: check `cause` and count in `inUse` under `r.f.retireMu`.

### Retire

Two parts, so the slow part runs outside every lock.

```go
// retire ends f for new operations and subscribers. Cheap. Called under entry.mu.
func (f *file) retire(cause error) {
	f.retireMu.Lock()
	if f.cause == nil {
		f.cause = cause
	}
	f.retireMu.Unlock()
	f.cancelQueries()
	f.hub.Close()
}
```

`file.close()` stays as it is: cancel queries, wait for `inUse`, stop the janitor, close the hub, close the pools under the budget.

**The budget bounds one file's pool close, not the whole close.** The wait for `inUse` comes first and has no limit: it ends when the file's in-flight operations do. So this spec bounds no clear, remove or shutdown at 5 s. A clear that closes several retired files spends a budget on each. What the design promises is that other callers proceed while a retired file drains, however long that takes. `conflate.Hub.Close` returns at once on a closed hub, so the second close is safe.

### OpenOrCreate

1. `e := m.entry(id)`; `e.mu.Lock()`; `e.loadLocked()`.
2. If `m.closed`, return `ErrClosed`. If `e.removed`, return `ErrRemoved`.
3. If `e.cur` is nil: if `e.closing` is set, call its `closePools()` and fail the open if it still will not close, else set `e.closing` to nil. Then `m.openFile(id, e.gen)`, store it in `e.cur`, and send on `cacheOpenHub`.
4. `f.refs.Add(1)`; return `&Store{m, id, e, f}`.

### OpenExisting

As today, on `entry.mu`:

1. `e.mu.LockContext(ctx)`; on error return it and no claim.
2. If `m.closed`, return `ErrClosed`. `e.loadLocked()`. If `e.removed`, return `nil, false, nil`.
3. If `e.cur` is nil, stat the current generation's path. Not there: return `nil, false, nil`.
4. Claim as `OpenOrCreate` steps 3 and 4 do. The open and migrate run without `ctx`.
5. If `ctx` ended during the open, give the claim back with `releaseLocked` (see *Release*) and return its error. A failed open returns `errors.Join(err, ctx.Err())`.

### Release

```go
func (s *Store) Release() {
	if s.f.refs.Add(-1) > 0 {
		return
	}
	if s.e.mu.TryLock() {
		defer s.e.mu.Unlock()
		s.e.closeIdleLocked(s.m, s.f)
		return
	}
	s.m.goCloseIdle(s.e, s.f) // see Close: registered under Manager.mu, skipped once closed
}

// releaseLocked is Release, for a caller holding entry.mu.
func (s *Store) releaseLocked() {
	s.f.refs.Add(-1)
	s.e.closeIdleLocked(s.m, s.f)
}
```

`closeIdleLocked(m, f)` does nothing unless `f` is still `e.cur` and `f.refs` is zero. Then it sets `e.cur` to nil, calls `f.retire(ErrClosed)` and `m.closeFile(f)`. If the close answers `sqlitepool.ErrStillOpen`, it keeps the file in `e.closing`.

A retired file is not `e.cur`, so a release on it only counts down: the clear or remove that retired it closes it.

`goCloseIdle` runs `closeIdleLocked` under `entry.mu` on a goroutine that `m.closers` counts. `Manager.Close` waits for `closers` before it returns. A test that releases and then closes its manager finds every file closed, which a Windows `t.TempDir` cleanup needs.

### Clear

```go
func (m *Manager) Clear(cacheID int64) error
```

Under `entry.mu`:

1. `e.loadLocked()`. `gen := max(e.gen, e.top) + 1`.
2. If the current generation has a file (`e.cur` or `e.closing` is set, or its path is on disk) and the cache is not removed, create generation `gen`'s file: `m.openFile(id, gen)`. If that fails, set `e.top = gen` so the path is never used again, delete whatever the create left at it, unlock and return the error, wrapped `clear: create: …`. Nothing has been retired: the clear never happened.
3. `e.clears.Add(1)`. Retire `e.cur` with `ErrCleared`. Append it and `e.closing` to `e.retired`, and set `e.cur` and `e.closing` to nil. Copy `e.retired` as `pending`. The files stay in `e.retired` until their close succeeds.
4. `e.gen = gen`.
5. Close the file step 2 created, at once. `e.cur` stays nil. A close that answers `sqlitepool.ErrStillOpen` keeps the file in `e.closing`, as an idle close does, so the next open waits its pools out before it opens that path. A failed close is joined into the result.
6. Send on `cacheOpenHub`. Unlock.

Then, holding no lock:

7. For each file in `pending`: `m.closeFile(f)`, and join whatever error it answers. On `sqlitepool.ErrStillOpen` the file stays in `e.retired` and is not deleted. On any other error, or none, the pools are closed: take the file out of `e.retired`, under `entry.mu`, and let step 8 delete it. `TestClearRetiresTheEntryWhenTheFileWillNotClose` pins that difference today; keep it.
8. Under `entry.mu`, read `e.gen` and the paths of the files in `e.retired`, then unlock. List the cache's files on disk and delete every path below that generation, except the paths read. Join any failure.
9. Return the joined error, wrapped as today: `clear: close store: …`, `clear: delete files: …`, `clear: create: …`.

Step 8 lists the disk instead of remembering paths, so a retry finds what the first try left, whatever went wrong: a file that would not close, a delete that failed, or a leftover the load could not delete. A clear returns `nil` only when no file below `e.gen` is left.

**A file leaves `e.retired` only once its close has succeeded**, and no listing deletes a path in it. So a `Remove` or a second `Clear` running alongside never deletes a file this clear is still closing. Each closes the same files itself, which is safe, since closing a file twice is.

Clears of one cache do not overlap in practice: `cachesAPI.Clear` is the only caller, and it runs inside `RunWithCacheSyncStopped`, which holds kubesync's `armMu`. A `Remove` comes from the cache pass and can run alongside one. The rule above is what makes that safe, so nothing here depends on `armMu`.

A clear of a cache with no file still raises the generation. That costs nothing: the next open creates the file under the new number.

**Step 2 creates a file that step 5 closes at once.** Its purpose is that the new generation's file exists on disk before anything is retired or deleted, which is what makes a clear atomic across a restart. And the sync session reopens right after the clear, so `Stats` in between must not report "no cache" to the view that holds the Clear button. Nobody can hold a claim on the new generation yet, so an open file would be closed straight away. A cache with no file gets none, since there is nothing to bring back, and a removed cache gets none, since nothing would ever delete it.

A clear that returns an error after step 2 has still cleared the cache for every reader.

### Remove

Under `entry.mu`:

1. Set `e.removed` and send on `cacheOpenHub`, **before anything that can fail**. A removed cache stays removed whatever the cleanup answers, and a waiter is told.
2. `e.loadLocked()`. If the listing fails, remember the error and go on: there is nothing to list, and what is open in this process is still known.
3. `retire(ErrRemoved)` on the current file. Take `pending` as a clear's step 3 does. Unlock.

Then, holding no lock:

4. Close each pending file as a clear's step 7 does.
5. Read the paths of the files in `e.retired` under `entry.mu`, then list the cache's files on disk and delete every path, whatever its generation, except the paths read. A listing that fails is joined into the result.
6. Return the joined error.

The caller's retry does the same again. Example: the first `Remove` cannot read the directory and returns an error. Until the retry, `OpenOrCreate` answers `ErrRemoved` and `OpenExisting` answers "no file", so nothing brings the cache back. Once the directory reads again, the second `Remove` lists it and deletes the files.

### Stats

1. `e.mu.LockContext(ctx)`; on error return it wrapped (`stats: %w`).
2. `e.loadLocked()`. If `e.removed`, return `Stats{}`: the remove may still be closing and deleting the file, and a read-only open of it would report rows that are gone and hold the file open under the delete, which Windows refuses.
3. Measure the current generation's path. Not there: `Stats{}`.
4. Read the counts through `e.cur` if it is open, else through a read-only open, as `contentsLocked` and `contentsFromDiskLocked` do today.

### Manager.ListenForChanges

```go
e := m.entry(cacheID)
f := e.cur.Load()
if f == nil {
	return nil, false
}
return f.subscribe(keys...), true
```

No `entry.mu`. A file retired a moment later hands back an ended subscription, which the stats watch already handles by binding again.

### Clears

`m.entry(cacheID).clears.Load()`.

### Close

`Close` is final for opens: after it, `OpenOrCreate` and `OpenExisting` answer `ErrClosed`. `Remove`, `Clear`, `Stats` and `Release` still work, so a teardown after the shutdown can finish.

```go
type Manager struct {
	closed bool // under mu; set by Close
	// …
}
```

1. Send-close the two hubs, as today.
2. Under `Manager.mu`: set `m.closed`, and copy the entries map's values. Unlock.
3. For each entry, on its own goroutine, so the caches close side by side. One cache's files close one after another, each with its own wait and its own budget:
   - `e.mu.Lock()`, **held until this entry's files are closed**. An open or a release of this cache waits here, and finds the state settled when it gets the lock.
   - `retire(ErrClosed)` on `e.cur`; set `e.cur` to nil.
   - Close `e.cur`, `e.closing` and every file in `e.retired`.
   - A file from `e.retired` that closes is deleted, and leaves `e.retired`: a clear or a remove abandoned it. One that will not close stays there.
   - `e.cur` and `e.closing` are the cache's current data. They are closed and **never deleted**. One that will not close is kept in `e.closing`, never put back in `e.cur`: it is retired, and a claim on it would fail every call.
   - Unlock.
4. Wait for the goroutines, then for `m.closers`. Return the joined errors.

Holding `entry.mu` across a close is right here and nowhere else: nothing should open a cache during a shutdown, and the lock is what stops an open from reaching a path whose old writer is still closing.

**An open checks `m.closed` twice**, each time under `Manager.mu`. First in `m.entry`: an open that starts after `Close` has set the flag is refused at once with `ErrClosed`, and opens nothing. Second after it has taken `entry.mu`: an open that got its entry before the shutdown waits on `entry.mu` behind that cache's close, then looks again and is refused.

**A last release registers its background close under `Manager.mu`.** In `Release`'s fallback:

```go
s.m.mu.Lock()
if s.m.closed {
	s.m.mu.Unlock()
	return // Close's own pass closes this file
}
s.m.closers.Add(1)
s.m.mu.Unlock()
go func() { defer s.m.closers.Done(); /* lock entry.mu, closeIdleLocked */ }()
```

`Close` sets `m.closed` under the same lock before it waits, so no `Add` can race its `Wait`.

### An idle file that will not close

An idle cache's file is closed by its last release and opened again, at the same path, by the next claim. This is the one case where a path is opened twice.

When `closeIdleLocked`'s close answers `ErrStillOpen`, the file is kept in `e.closing`. It is the current generation, and its data must be kept.

- **The next open** finds it there and calls `f.closePools()` first, under `entry.mu`. If it still will not close, the open fails with that error, as today.
- **A clear or a remove** moves it to `e.retired`. From then on it is an abandoned file like any other: closed outside the lock, then deleted.
- **A shutdown** closes it again and leaves the file on disk.

`e.closing` and `e.retired` are kept apart because they end differently. `e.closing` is the live cache and is never deleted. `e.retired` is what a clear or a remove abandoned and is always deleted.

This replaces the manager-wide `stale` map and `closedLocked`/`closeStaleLocked`.

## How each long-lived caller handles a clear

### A cached-data watch: it ends

`cacheddatawatch.go`. The pods table holds a store on generation 7 and a subscription on its bus. The clear ends the subscription, the watch returns nil, the client reconnects, and the new watch snapshots generation 8.

It must not carry on into generation 8. It would diff its 300 known pods against an empty table and send 300 `Deleted` frames.

Changes:

- `bind`: `store.ListenForChanges` returns no error, so that branch goes. Its `stores.Removed` check stays.
- `bindUncleared`, `awaitOpen`, `watchEnd` and the `Clears` count stay as they are.

### The overview source: it ends

`cacheddataoverview.go`. Same as the watch: its subscription ends, `wait` returns `errStateWatchSourceClosed`, and the next join makes a loop under the new `Clears` count. No change beyond what `bind` gets.

### The sync session: it reopens

`internal/kubesync`. A session holds one store for as long as its cache syncs. Today the manager swaps the file under that store. With generations the session swaps its store.

```go
// liveStore answers the session's store, opening the current generation when the one it
// holds was retired.
func (sess *session) liveStore() (*kubestore.Store, error)
```

- It takes a session mutex, since many kind runs call it at once.
- If `sess.store.Err()` is nil, it returns `sess.store`.
- Otherwise it calls `sess.s.storeMgr.OpenOrCreate(sess.cacheID)`. On success it releases the old store, keeps the new one, and calls `sess.resubscribe()`. On failure it keeps the old store and returns the error.

```go
// resubscribe moves the sweep's wake to the session's store. Under the session mutex.
func (sess *session) resubscribe()
```

The session keeps its catalog subscription in a field. `resubscribe` closes the one it holds, which ends the goroutine reading it, then subscribes on `sess.store` to the CRD and APIService keys and starts `wakeDiscoverySweepOnCatalogChange` on the new one. Closing first means there is never more than one wake goroutine, even when the old subscription had not ended.

Callers:

- `kindSync.sync` (`kinds.go`) and the discovery sweep (`discovery.go`) call `sess.liveStore()` where they read `sess.store` today. A failed call fails the run, and the supervisor retries it under its backoff.
- `RunWithCacheSyncStopped` calls it after `fn` returns and before it re-arms the kinds and the sweep. Its error is logged, not returned: the next run tries again.
- `session.close` releases whichever store the session holds.

The second subscribe fixes a bug that exists today. `session.start` subscribes once, on the first file's bus. A clear closes that bus, `wakeDiscoverySweepOnCatalogChange` returns, and nothing subscribes again. After a clear, a new CRD waits for the sweep's next scheduled run.

`wakeLoops` must accept the new goroutine after `start` has returned. Check how `session.wait` closes it to new runs, and do not start one on a session that is closing.

### The stats watch: no change

`caches.go`, `WatchStatsState`. It holds no store. It borrows the bus through `Manager.ListenForChanges`, and when that ends it measures and binds again. That already does the right thing: after a clear it reads `Stats` for the current generation and sends "0 objects" on the same stream.

### One-shot callers: same results

These open with `OpenExisting`, do one thing and release. Each keeps the result it gives today. What changes is only the error's name when a clear lands mid-call: `ErrCleared` where it was `ErrClosed`.

| Caller | Cache has no file, or was removed | Cleared or removed while it holds its claim |
| --- | --- | --- |
| `CachedData().ListKinds`, `ListKindCatalog` (`readKinds`) and `ListObjects` | empty, no error | an open that fails with a `cacheGone` error reads as empty; a read that fails after the open returns its error, as today |
| `CachedData().ListedKinds`, `ReadOwn` and `Query` (through `openQueried`) | absent, no error | absent, no error: each checks `cacheGone` on the read's error too, at `cacheddata.go` lines 591, 614 to 620 and 635. Keep those checks; `cacheGone` now reads `ErrCleared` there as well |
| `cachesAPI`'s kind catalog read (`caches.go`, near line 762) | `nil, nil` | the error, wrapped, as today |
| The cache controller's catalog read (`caches.go`, near line 1288) | `nil, false, nil` | the error, wrapped; the pass fails and beehive retries it |
| `clearKindRows` (`cachedkinds.go`) | `nil`: there are no rows to clear | the error; the kind's pass fails and retries, and the retry succeeds on the new, empty file or on no file |

This work adds no `cacheGone` check and removes none.

**An operation cut short by a retire answers the file's cause.** Two places in `kubestore` name `ErrClosed` themselves once `f.queryCtx` has ended: `withFile` in `query.go`, for a query a close interrupted, and `writeBatches` in `store.go`, between two batches. Both return the file's `cause` instead, read under `retireMu`. A query that a clear interrupts then answers `ErrCleared`, and `Query` and `ReadOwn` report the cache as absent.

**Per-kind cleanup after its cache is removed must still succeed.** A removed cache's kinds are torn down after it, and `clearKindRows` is how each one finishes. `OpenExisting` answers "no file" for a removed cache, so it returns `nil`.

Tests:

- `TestClearingAKindOfARemovedCacheSucceeds`: `Remove` the cache, then `clearKindRows` returns nil.
- `TestClearingAKindOfAClearedCacheSucceeds`: an idle cache is cleared, so its file is empty; `clearKindRows` returns nil.
- `TestTheControllersCatalogReadOfARemovedCacheIsAbsent`.
- `TestAQueryInterruptedByAClearReadsAsAbsent`: a `CachedData().Query` in flight when its cache is cleared returns no error and not ok.
- In `kubestore`: `TestAQueryInterruptedByAClearAnswersErrCleared`, and `TestAKindClearInterruptedByARemoveAnswersErrRemoved` for `writeBatches`.

## Tasks

Build in this order. Each task is one PR into `wip/kubestore-generations`, green on its own.

### Task 1: the sync session reopens its store

Status: Planned

Files: `internal/kubestore/store.go`, `internal/kubesync/session.go`, `kinds.go`, `discovery.go`, `service.go`, and their tests.

1. Add `Store.Err()` on today's code: the error `s.file()` answers, or nil.
2. Add `session.liveStore()` and its callers, as described above.
3. Keep the catalog subscription on the session and add `session.resubscribe()`, which closes it before it subscribes again. `session.start` calls it for the first subscription.
4. Call `resubscribe` in `RunWithCacheSyncStopped` after `fn`, also when the store was not replaced: today's store follows the swap, but its subscription does not.

Tests, beside the files they cover:

- `TestACRDWrittenAfterAClearWakesTheDiscoverySweep`: start a session, clear inside `RunWithCacheSyncStopped`, write a CRD row, and wait for the sweep's wake. It fails before this task.
- `TestAClearThatClosesNothingLeavesOneWakeLoop`: run `RunWithCacheSyncStopped` with an `fn` that clears nothing, write one CRD row, and count one wake.
- `TestLiveStoreReopensARetiredStore`: the session's `storeMgr` is an interface, so a fake hands out the first store from one manager and the second from another. Closing the first manager makes the first store's `Err` non-nil, on today's code and after task 2.
- `TestLiveStoreKeepsItsStoreWhenTheReopenFails`: the session's `storeMgr` is an interface, so a fake fails the second `OpenOrCreate`.

### Task 2: generations in `kubestore`

Status: Planned

Files: everything under `internal/kubestore/`, plus the smallest caller edits that keep the build green.

1. Add the generation to the path: `path(cacheID, gen)`, `openStoreFile(cacheID, gen)`, the `withOpenFile` seam, and a helper that lists a cache's files on disk.
2. Replace `entry` and the `stale`, `removed` and `clears` maps with the types above. Add `lock.TryLock`, which takes the lock if it is free and never waits, with a test in `lock_test.go`.
3. Rewrite `OpenOrCreate`, `OpenExisting`, `Clear`, `Remove`, `Stats`, `ListenForChanges`, `Clears`, `Close` and `Release` to the steps above.
4. Move `Store` to its bound file: `use()`, `file()`, `ListenForChanges`, `Err`. The call sites of `use()` do not change.
5. Add `ErrCleared`. Add it to `cacheGone`.
6. Update `clustertest/store.go`. It names `1.db` in three places: the file `newStore` writes, the `path` field `SetBody` opens, and the `os.ReadFile` at the end of `emptyStore`. All three become generation 0's path, `1.g0.db`. Export nothing new for it: build the path in the helper, as it does now. Six packages use the helper (`kubequery`, `logsview`, `kubesignals`, `logs`, `logs/kubelet`, `logsinputtest`), so run their tests. `service_test.go` asserts `kube/1.db` exists (near line 84); that becomes `kube/1.g0.db`.
7. `Manager.Removed` reads `e.removed`. Keep `Store.ListenForChanges`'s error return for now, always nil. Task 3 removes it.
8. Rewrite the tests that pin the old behaviour. Keep each property that still holds and rename the test for what it now shows:

   | Today | After |
   | --- | --- |
   | `TestClearUnderLiveHandleReopensAndKeepsHandleWorking` | the old claim answers `ErrCleared`; a new claim reads the new, empty file |
   | `TestAClaimTakenBeforeAClearDoesNotFollowTheSwap` | covers `OpenOrCreate` and `OpenExisting` claims alike |
   | `TestStatsWaitsOutAClear` | `Stats` returns while a clear is closing the old file |
   | `TestOpenExistingEndsItsWaitForAClearWithItsContext` | holds `entry.mu` with a slow open (`withOpenFile`) instead of a clear |
   | `TestNothingTouchesThePathOfAFileStillClosing`, `TestTheLastReleaseKeepsAFileStillClosing` | the idle-close case only |
   | `TestRemoveWaitsOutAFileStillClosing`, `TestCloseKeepsAFileStillClosingForTheRemoveAfterIt`, `TestACountOnAStaleCacheReadsTheDisk` | the same properties, with the file in `e.retired` or `e.closing` |
   | `lock_test.go` | kept, plus `TryLock` |

9. Add `holdClear` to `testutil_test.go`, for the tests here and in the service package:

   ```go
   // holdClear starts a clear of cacheID and returns once it has switched generations. The
   // clear's close of the old file then waits until finish, behind a reading on held.
   func holdClear(t *testing.T, m *kubestore.Manager, held *kubestore.Store, cacheID int64) (finish func())
   ```

   It starts `held.ReadOwn` with a callback that blocks until `finish`, with `testutil.Timeout` as a failsafe. It subscribes with `ListenForCacheOpenChanges`, starts `m.Clear` on a goroutine, and returns when the clear's send arrives. `finish` lets the reading go and waits for the clear to return. Register `finish` with `t.Cleanup`. The `kubestore` package's own tests need the same helper in that package, or the `withCloseFile` seam.

New tests, named for the property:

- `TestAClearOfOneCacheDelaysNoReadOnAnother`
- `TestAClearDelaysNoNewClaimOnItsOwnCache`: with the old file's close held, `OpenExisting` and `OpenOrCreate` return a store on the new generation.
- `TestAStoreAnswersErrClearedAfterAClear`, `…ErrRemovedAfterARemove`, `…ErrClosedAfterTheManagerCloses`
- `TestASubscriptionEndsWhenItsGenerationIsCleared`, and one for a subscribe made after the clear.
- `TestAClearNeverReusesAPath`: three clears under a live claim leave only the current generation's file on disk, each under a new name.
- `TestAClearOfAnIdleCacheLeavesAnEmptyFile`
- `TestAClearThatCouldNotDeleteTheOldFileIsStillClearAfterARestart`
- `TestAClearOfARemovedCacheLeavesNoFile`
- `TestAClearWhoseCreateFailsClearsNothing`: the create fails; the claims keep working, `Clears` is unchanged, no half-made file is left, and the next clear uses a higher generation.
- `TestAClearOfACacheWithNoFileLeavesNoFile`
- `TestTheHighestGenerationOnDiskIsCurrent`: write `1.g1.db` and `1.g3.db` by hand, open, and find `1.g3.db` open and `1.g1.db` gone.
- `TestAnotherCachesFilesAreLeftAlone`: `10.g1.db` survives cache 1's listing.
- `TestAFailedClearIsFinishedByTheNextOne`: the first clear's close answers `ErrStillOpen`; the second deletes both old files.
- `TestAClearOfAnIdleCacheWhoseDeleteFailedIsFinishedByTheNextOne`: nobody holds the cache, the first clear's delete fails (`withDeleteFiles`) and it returns an error; the second returns nil and no file is left.
- `TestALoneWALNeverSharesItsPathWithANewFile`: only `1.g0.db-wal` is on disk and will not delete; the first open creates `1.g1.db`.
- `TestAClearNumbersAboveASidecarOnlyGeneration`: `1.g3.db` and `1.g5.db-wal` on disk; a clear under a claim creates `1.g6.db`.
- `TestARemoveThatCannotListStillRetiresTheCache`: the directory cannot be read (a `withListFiles` seam, added beside `withDeleteFiles`); `Remove` returns an error, `OpenOrCreate` answers `ErrRemoved`, a waiter on `ListenForCacheOpenChanges` is woken, and once the listing works a second `Remove` returns nil with no file left.
- `TestAnOpenReportsAListingThatFailsAndTheNextOneRetries`
- `TestStatsOfACacheBeingRemovedIsAbsent`: with `Remove` held in the old file's close (`withCloseFile`), `Stats` answers `Stats{}` and opens nothing.
- `TestAnOpenDuringCloseIsRefusedWithoutOpeningAFile`: with `Close` held inside `closeFile`, an `OpenOrCreate` of that cache returns `ErrClosed` at once, and `withOpenFile` records no call.
- `TestAnOpenThatBeatCloseToItsEntryIsRefusedAfterTheClose`: an `OpenExisting` waiting on `entry.mu` (held by a slow open, `withOpenFile`) when `Close` starts returns `ErrClosed` once it gets the lock, and opens nothing.
- `TestAnOpenAfterCloseIsRefused`
- `TestAReleaseDuringCloseLeavesNothingRunning`: run with `-race`.
- `TestAClearReportsACloseErrorAndStillDeletes`: a close error that is not `ErrStillOpen` is returned, and the old file is gone.
- `TestAStraySidecarOfAnOlderGenerationIsDeleted`: `1.g1.db-wal` alone, beside `1.g3.db`, is gone after the load, and after a clear whose first delete failed on it.
- `TestAClearKeepsANewFileThatWouldNotCloseForTheNextOpen`: step 5's close answers `ErrStillOpen`; the next open waits its pools out before it opens.
- `TestARemoveDuringAClearDeletesNoFileStillClosing`
- `TestCloseKeepsAnIdleFileThatWouldNotClose`: an idle close answers `ErrStillOpen`, then `Manager.Close` leaves the file on disk.
- `TestCloseDeletesAClearedFileThatWouldNotClose`
- `TestCloseWaitsForAReleasesClose`: a last release that found `entry.mu` held has closed its file by the time `Close` returns.
- `TestAnOlderFileThatWillNotDeleteIsLeftBelowTheCurrentOne`: the load's delete fails, the open still serves the highest generation.
- `TestAReplaceSessionAnswersErrClearedAfterAClear`
- `TestClearsAnswersWhileItsCachesLockIsHeld`
- `TestReleaseNeverWaitsForItsCachesLock`
- `TestAReleaseOnARetiredGenerationClosesNothing`

Run the package with `-race -count=20` before the PR: the retire and the idle close are the two places a race would hide.

### Task 3: move the callers to the new API

Status: Planned

Files: `shared.go`, `cacheddatawatch.go`, `cacheddataoverview.go`, `internal/kubesync/session.go`, `internal/kubestore/manager.go`, `store.go`, and their tests and fakes.

1. Drop the error from `Store.ListenForChanges` and from its two callers, `bind` and `session`.
2. Update the doc comments that describe a swap: `kubestoreManager` and `kubesyncService` in `shared.go`, `RunWithCacheSyncStopped` in `kubesync/service.go`, `cachesAPI.Clear` in `caches.go` and the comment inside it about the manager reopening a fresh file, the package comment in `kubestore/manager.go`.
3. Grep for `ErrClosed` across `local-server/` and check each comparison still means what its caller wants now that a clear answers `ErrCleared`.

Tests: the existing watch and overview tests, updated, and the per-caller tests listed under *One-shot callers*.

### Task 4: land

Status: Planned

See *When it lands*.

## Acceptance

All of these hold on `wip/kubestore-generations` before it merges:

- With a clear of cache 1 held at the old file's close (`holdClear`), each of these returns without waiting: a read on cache 2, a write on cache 2, `OpenExisting` on cache 1, `Stats` on cache 1, `Release` of a claim on cache 1, `Clears(1)`, and a subscribe on a claim taken before the clear. A slow close of the new file is not covered: see *Goal*.
- A dashboard read (`CachedData().ReadOwn`) started during that clear answers from the new generation instead of failing.
- No function in `kubestore` holds `Manager.mu` across a file open, close, delete, stat or query. A reviewer can check this by reading. It is taken in four places, each for a few instructions: `m.entry`, `Close`'s copy of the entries, a last release's registration of its close, and an open's second look at `m.closed`.
- After a clear under a running sync session, a CRD written to the cache wakes the discovery sweep.
- A process that starts with `1.g1.db` and `1.g3.db` on disk serves `1.g3.db` and deletes `1.g1.db`.
- `make lint-local-server vet-local-server test-local-server cover-local-server` pass, and `make test-local-server FULL=1` passes on Windows in CI.

## Not in scope

- kubesync's `armMu`. Arming or forgetting a kind or a cache still waits for a clear in progress.
- Migration of a `<id>.db` cache file from a released build, and any handling of a downgrade. See *No migration: a maintainer's decision*.
- `local-server/internal/services/logs/logstore`, the log file store. It has a manager of its own with the same in-place clear.
- The SQLite schema, and anything a GraphQL client sees.
- A context on `Clear`, `Remove` or `OpenOrCreate`. Their callers are the user's own clear and the cache pass, which wait today.

## When it lands

The `wip/kubestore-generations` PR into `main`:

- **`local-server/internal/services/cluster/CLAUDE.md`**: replace the bullet *A file whose close ran out of `sqlitepool.CloseBudget` is kept as stale* with what is true now: a store is bound to one generation; a clear starts a new file and never reuses a path; `entry.mu` is held across no retired file's close; an idle file that will not close blocks only the next open of its own cache. Update the `RunWithCacheSyncStopped` bullet: the session reopens its store after a clear. Keep the guide inside its budget in `.github/ci-config/claude-md-budgets.yml`.
- **A new ADR** in `local-server/docs/adr/`: *Give each clear a new file*. It records why a path is never reused, that the maintainer chose to ship no migration from `<id>.db`, why the highest generation on disk wins with no pointer file, and why a writer's store stopped following a clear.
- **`local-server/docs/adr/2026-08-26-cache-store-per-cache.md`**: its decision that a `Store` "resolves the file per call" and that `Clear` is "close the claims' file, delete it, reopen" changes. Set its status to `Superseded by` the new ADR, in its frontmatter and in the index of `local-server/docs/adr/README.md`, and repoint every guide and code comment that links it.
- **`local-server/docs/adr/2026-08-26-cached-data-read-loop.md`** names `ErrRemoved` and `ErrClosed` as the endings a watch degrades on. It is an append-only record: leave it, and name `ErrCleared` in the new ADR.
- **`apps/desktop/docs/persisted-data.md`**: the *Cluster cache* row's path becomes `<cache>/server/kube/<cache id>.g<generation>.db`. Say in the PR that the old `<cache id>.db` is abandoned by the maintainer's decision, since the register's rule is that an existing path keeps its name.
- Delete this spec. Close #2507 and #2499.
