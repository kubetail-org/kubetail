# Step 17: Lifetime

Step 17 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user closes a log tab and opens it again a few seconds later, and it does not
start a second read of every container. They quit the app, and it exits at once.

Until now a syncer lived as long as one page or one tail held it. This step makes syncers shared,
makes them end on time, and makes everything shut down clean. It removes the last panic.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Syncer | `registry.go` | Sharing. The grace. The waits at a start and a stop. Close |
| Syncer | `syncer.go` | A syncer's end. A retired connection. A closed file |
| `logs` | `service.go` | A registry per log file, and `Service.Close` |

## Design

### 1. Sharing

- **A registry per log file** hands out syncers by stream row. Two callers of one row share one
  syncer, and so one queue and one follow.
- **A syncer holds its row** (`Store.Hold`) from its start until it ends, so the janitor cannot
  remove a row it may still write to.
- **A syncer ends** when it has no demand, no follow and no caller holding it.
- **A tail lets go of the row of an instance it has read to its end**, so a sweep can take a gone
  pod's while the tail runs.
- **Every hold on a chunk gives way to the file's budget**, a page's as a tail's, so a caller
  that stops taking frames cannot grow the file past it. A hold lasts from a write to its
  caller's walk, so what gives way is one demand's unread lines. A walk that finds them gone
  asks for them again once, then fails (`errNoProgress`): on a file whose budget is too small
  for what its open reads hold, a page or tail fails rather than grow the file past it. No
  setting is added:
  - A held chunk may be evicted once its stream is over `Retention.StreamShare`.
  - When the file is over `Retention.Bytes` and no unheld chunk is left to evict, held chunks
    go, oldest first.

### 2. The grace

- **A follow outlives its last holder by `TailGrace`.** A holder that comes back inside the grace
  finds it running, and reads nothing new from the kubelet.
- **A follow in its grace that ends is dropped**, and the next holder starts one afresh.
- **A follow in its grace that falls behind the file's writer ends**, where a held one would read
  again from now.
- **A follow in its grace still holds its row.**

### 3. A start and a stop

- **A caller that arrives while a follow starts** waits for that start and joins it.
- **A caller that arrives while a follow stops** waits for the stop, then starts a new one. A
  second follow beside a stopping one would race its chunk's close.
- **A caller whose context ends while it waits gives up.**
- **A start that cannot take its claims**, the cluster's or the file's, fails, drops the follow
  and gives back what it took.
- **A follow's start is read without the registry's lock.** A walk reads it while holding one of
  the file's reader connections, and a start reads the file while the registry holds its lock.

### 4. What ends a syncer from outside

- **A connection the cluster service retires** cuts a read with `kubelet.ErrRetired`. A read cut
  before its first line is tried again as a transient failure is. One cut after lines ends the
  page where it stopped. A follow whose GET is cut once it has answered reads on at once from
  the last line it handed over, with no failure reported; one cut before the answer is a
  failed try.
- **The file closing under a syncer**, as a cache's clear closes it, ends the syncer with an
  error, and every waiting demand gets it.
- **Closing the registry** cancels every read and waits for every goroutine. A read's writes
  outlive its demand by `Timing.WriteGrace`, so the wait is bounded only where every call
  under a write honors its context. Three do not yet:
  - `logstore` takes its chunk-hold lock without a context (`Store.WriteHeld`), so a write
    behind a sweep waits for the sweep. The lock must still take a write and its hold
    together.
  - The mirror's reopen in `Service.locate` (`kubestore`'s `claimLocked`) runs under
    `context.Background()`, and the last claim's release waits for its pools to close.
  - `Tail.Close` hands the writer its closing batch whatever its context says, so a follow
    settling behind a full writer queue holds the close, and its cluster claim, until the
    writer takes the batch. A `Close` that gave up instead would leave the chunk open until
    the file is next opened.
- **`Service.Close`** closes every registry, then the files.
- **`Service.Close` ends every page and tail.** The service counts each page it admits, and
  each tail until its stream has ended, and refuses one that arrives after the close. Closing
  cancels them, a tail blocked on a frame nobody takes included, and waits for them outside
  the service's lock. A tail's stream ends only after the goroutines of its watches have
  returned: the view's forwarders and the claim's watch of the cluster's record.

### 5. No panic is left

- Every `panic("not implemented")` is gone.
- The recover at the top of `Fetch` and `TailFromCursor`, and in the tail's goroutine, is
  removed.
- No file of the engine carries the skeleton's `//lint:file-ignore U1000`.
- No test calls `pending`, and no file carries `//go:build pending`.

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`.

1. **Sharing and the grace.** Status: Done.

   - The registry per log file, the shared syncer and its hold on its row came with the
     syncer. A follow holds its syncer from its start until it ends, so its row stays held
     through its grace. A `Following` holds the follow alone.
   - The last holder's release starts the grace, a timer (`follow.grace`) that stops the
     follow once it has gone `Timing.Grace` (`Retention.TailGrace`) with no holder. A join
     or the follow's end stops the timer, and the registry's close waits for one that has
     fired. A grace of zero or less ends the follow in the release.
     Either way `follow.stopUnheld` is the one place that stops it, under the follow's turn.
   - A follow in its grace whose writer falls behind or fails ends, in a try or in a
     backoff, where a held one reads again from now.
   - A tail's reader that reads its instance to its end releases its follow and its handle
     (`tail.stop`).
   - A sweep evicts unheld candidates first and held ones last, for an over-share stream
     and then for the file's budget. A test that shows a hold gives its file a budget of
     the held span, and an unheld chunk for the sweep to take.
   - Cases 1 to 3 and case 4's row run in `logsync` under `testing/synctest`. The writer
     falling behind in a grace runs on the real clock, since the lock that stalls it is
     SQLite's. Case 4's chunks are pinned in `logstore`.
2. **A start and a stop.** Status: Done.

   - Step 12 built most of it. The syncer's `followTurn` makes a follow's starts, and its
     end for want of a holder, one at a time. A start takes its claims and publishes the
     follow only at its end, and gives back what it took when it fails. `followSince` reads
     the follow with no lock.
   - A follow whose stop is decided is marked `ending` under the registry's lock. The lock
     section that finds it with no holder marks it (`follow.markEndingUnheld`), whether its grace
     ran out or its writer fell behind in the grace. So does a try that decides the end,
     before its GET closes, and a run as it returns, whatever ended it.
   - `joinFollow` joins no follow that is ending. The caller keeps its turn, waits for the
     follow's `done` under its ctx, then starts another. No caller joins a follow as its
     chunk closes, so none gets the ended follow of a running container.
   - The last release under a grace leaves the follow joinable. A holder that joins and
     releases between the grace's end and `stopUnheld` taking the turn starts a grace of
     its own: the follow runs on until that one ends.
   - Case 5 runs under `testing/synctest` with the claim held open. Case 6 does too, with
     the stopping follow's claim held back and a grace of zero, so the last release stops
     it. A follow in its grace whose writer fails is not joined as it ends, under
     `testing/synctest` with its GET's close held, and so is one whose instance moves under
     a hand-over. A follow that ends on its own is tested on the real clock, its writer
     held by SQLite's lock.
3. **Retirement, a closed file and shutdown.** Remove the recover. Status: Done.

   - A read the connection's retirement cuts past a line it wrote ends Cut there, its cause
     `kubelet.ErrRetired`: forward at the last line written, backward at the oldest line of
     the last window that completed. One cut before that is a failure, tried again.
   - The registry's context is a child of its file's: the file closing under it cancels
     every read in the same step, with `errFileClosed` (`Registry.Cause`), as `Close` does
     with `errClosing`. A demand cut so, or waiting on
     an ended syncer in the queue or at the follow, gets that cause, never its own
     context's error (`Registry.endedBy`). A refusal or a fatal failure its read met first
     stays its answer: a read that found another server still says so when a cache's clear
     cuts it, and a page says so though another of its readers failed first or its own
     deadline passed. A demand whose own context ended with the registry gets the
     registry's cause too. A syncer or a follow asked for after either is refused with that
     cause, and a closed file refuses one before the registry's context has ended, which
     ends as the file leaves its entry (`Manager.detachLocked`). A probe and a caller
     waiting to follow get that cause too.
   - A read that meets another server notes it on the page's or the tail's claim
     (`kubelet.ServerMove`). The page or the tail then ends by it, ahead of any ending but a
     tail's own cancel, whatever the read answers. →
     [ADR](../../../local-server/docs/adr/2026-12-31-a-server-move-a-read-met-ends-its-page-or-tail.md)
   - `Service.admit` counts each page and tail, the tail's goroutine included, and refuses
     one after `Close` with `logstore.ErrClosed`. `Close` cancels them, closes the
     registries, waits for them outside its lock, then closes the files. A tail the close
     ends fails with an error and no frame, as one whose file closes does: its stream reads
     only the caller's cancel as none. A tail is counted until its stream has recorded its
     error and closed its frames (`cluster.Stream.Done`), and one whose open panics is
     counted no longer.
   - The recover of an unbuilt panic, every `//lint:file-ignore U1000` and `pending` are
     gone, with the code they left unused. The `//go:build pending` tool tests run, their
     fixtures and one stale expectation brought up to the contract.
   - `LogsRead` prints a page's tokens whole. A result over `tools.InlineLimit`, counted
     as it prints, is read again with as many lines as fit, counted from the end the page
     read from (`FetchResponse.Dir`), and its `request:` line prints that `page_size`. A
     page of one line with no room for it beside its header is refused as `too-large`.
   - Case 9 is two tests: the registry's close waits for a Locate stalled past
     `WriteGrace`, then returns with no goroutine left, under `testing/synctest`; and
     `logstore` pins a held write waiting behind an eviction whatever its context. Case 10
     is two tests. One runs over the service's HTTP fixtures, outside `testing/synctest`:
     it checks that the page has answered and the tail's frames are closed once `Close`
     returns. The other runs the service under `testing/synctest`, its kubelet in memory,
     and has each watch of a tail take an hour to end: it checks that every watch has
     ended once `Close` returns, so no forwarder and no watch of the record is left.
   - A follow in its grace ends on the registry's close or its file's, as a held one
     does: its run reads under the registry's context, and its end stops the grace's
     timer. The close does not wait out the grace, under `testing/synctest`.
   - `Service.Close` closes the registries side by side, so their waits do not add up.
     `Service.Remove` drops the cache's entry.

## Acceptance cases

Each runs under `testing/synctest`, but for those a task above places on the real clock or
over the service's HTTP fixtures.

1. Two callers of one row get the same syncer.
2. A follow whose last holder leaves runs on for the grace, then ends. A holder that returns
   inside the grace sees no new GET.
3. A holder that returns after the grace starts a new follow.
4. A sweep while a syncer lives, or while its follow is in its grace, leaves its row.
   A sweep of a stream over its share evicts chunks a stalled tail holds, oldest first, and the
   file stays within its budget. (G46)
5. A caller that arrives while a follow starts joins that follow.
6. A caller that arrives while a follow stops gets a new one, after the stop.
7. A read the connection's retirement cut before its first line is read again.
8. The file closed under a waiting demand gives that demand an error.
9. Closing the registry ends every read and leaves no goroutine, with a write stalled behind
   a sweep and one stalled in a mirror's reopen.
10. `Service.Close` returns once an open page has answered and an open tail's stream has
    ended, with no goroutine of the engine left.
11. `grep -rn 'not implemented' local-server/internal/services/logs` finds nothing.
12. `grep -rn 'pending' --include=*_test.go local-server/internal` finds nothing of this work.
13. The seeded tests pass with everything turned on. (G18)

## What still panics

Nothing.
