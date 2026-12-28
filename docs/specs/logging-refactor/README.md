# The logging refactor

Answers [#2827](https://github.com/kubetail-org/kubetail/issues/2827).

Local-Server's log service reads container logs, saves them in a file, and answers pages and
tails from it. Review of that code keeps finding bugs. This work deletes the part that answers
pages and tails, with its tests, and builds it again in small steps.

It is built **top down**, from the callers to the kubelet. Step 1 wrote down what the system
promises, in [the contract](../../../local-server/internal/services/logs/README.md). Step 2 writes
the whole engine as a skeleton: every type and every function, wired together, each body `panic("not
implemented")`. Each later step starts from something a person does in the app and fills in the
panics along that one path, from the caller down, so one more behaviour works from end to end.

Every step shares `wip/logging-refactor`. A step is built after the steps before it have landed
there.

| Step | Spec | What works after it |
| --- | --- | --- |
| 2 | [The skeleton](2-skeleton.md) | Nothing. The whole design can be read as code |
| 3 | [The test ground](3-test-ground.md) | The seeded tests and the reference model exist, and wait for the engine |
| 4 | [A first page](4-first-page.md) | A first page of one container, read forward into an empty file |
| 5 | [Several containers](5-several-containers.md) | Several containers merged by time, and `Next` |
| 6 | [Saved lines](6-saved-lines.md) | A page over a file that already holds part of its range |
| 7 | [Backward](7-backward.md) | A page from the end, and `Prev` |
| 8 | [Failures and exclusions](8-failures.md) | A container that cannot be read is excluded from the view, and the viewer says so. Tries, notices and refusals |
| 9 | [Limits](9-limits.md) | A read that stops at a limit or at a loud second |
| 10 | [Padding and Seen](10-padding-and-seen.md) | Lines around a range, and a start from lines the caller holds |
| 11 | [Previous instances](11-previous-instances.md) | Restarts, rotated logs and the holes they leave |
| 12 | [Follow](12-follow.md) | A poll of a live window, and the syncer's live read |
| 13 | [The tail](13-tail.md) | A tail that opens, catches up and goes live |
| 14 | [The view moves](14-the-view-moves.md) | A tail whose pods come and go |
| 15 | [Restart order](15-restart-order.md) | A tail over a container that restarts |
| 16 | [The outage](16-the-outage.md) | A tail that tries a failing container, then excludes it and goes on |
| 17 | [Lifetime](17-lifetime.md) | Syncers that are shared, end on time and shut down clean |
| 18 | [The audit](18-audit.md) | A last check against the old tests, and the landing |

[Next steps](next-steps.md) lists what this work leaves for later, with what was already
decided about each. This work is the core: lines in order, every known omission reported, and
a failed container that does not hide the others.

**The tests are built from scratch**, from [the
contract](../../../local-server/internal/services/logs/README.md). The old tests are read twice and
copied never: once to write the contract, so every case they cover is in it, and once at the end, as
a check ([step 18](18-audit.md)).

## The problem

In `local-server/internal/services/logs` today:

- **Two parts of the code download a log and save it.** A page's `filler` (`fetch.go`) reads the
  stretches the file lacks. A stream's `tailer` (`tail.go`) follows the live log. A tail also runs
  a filler of its own. All three write one stream's rows at the same time. They keep out of each
  other's way through rules spread over both files.
- **Two engines answer from the file.** `fetch.go` answers pages. `tail.go` and `reader.go` answer
  tails, with their own walk, their own retries and their own rules for an outage. A rule such as
  "what a failed container does to the read" is written twice.
- **A read tells its walk things the file does not hold.** A filler hands its page five flags
  (`fromKey`, `toEnd`, `toFar`, `stop`, `up`) that say which gaps the walk may cross. A walk that
  reads them wrong skips lines.

[#2824](https://github.com/kubetail-org/kubetail/issues/2824) is one bug this causes: a page skips
lines that a running tailer has read but not saved yet.

## The goal

1. **One syncer per container instance.** It is the only code that asks the kubelet for the
   instance's log, and the only code that writes its rows.
2. **One reader.** A page and a tail walk the file the same way. A tail is a reader that goes on
   at the live end.
3. **A failed container never hides the others.** It is tried again within a budget, then
   excluded from the view, and every response says so. This replaces the rule of
   [#2813](https://github.com/kubetail-org/kubetail/pull/2813), a page is complete or an error.
4. **The rest of the contracts stay.** What else `Fetch` and `TailFromCursor` promise does not
   change.

## The guarantees

They are [the contract](../../../local-server/internal/services/logs/README.md), written in step 1:
numbered guarantees, each with an example, and what is not promised. A test cites a guarantee by its
number, and a step's acceptance case names the one it checks ("G26").

- **A guarantee's number does not change once a test cites one.** A dropped guarantee keeps its
  number, marked withdrawn. A new one takes the next number.
- **A step that finds the contract wrong or unclear fixes it in its own pull request**, and says
  so. The code is never bent to a sentence nobody meant.
- **A guarantee marked "continuous history" holds only where two reads can be joined.** G47 is
  the limit where they cannot: a line may be repeated, never lost in silence.
- **G37, G38 and G43 rest on the continuity spike's mechanism** ([step
  2](2-skeleton.md#8-continuity)). It added G48 to G51, the places it is known to lose or repeat a
  line.
- **The contract sorts its guarantees into core and best effort** ([*The
  core*](../../../local-server/internal/services/logs/README.md#the-core)). A step's acceptance
  cases and the seeded tests answer to the core. A best-effort guarantee that would take a
  mechanism of its own is narrowed to a limit instead.
- **The contract names no type, function or file of the engine.** How the engine works is the
  package's `CLAUDE.md`, so the contract does not change when the internals do.

**The numbers are first targets, not guarantees**: 10 seconds for a page ([step
8](8-failures.md#2-the-tries)), two minutes for a tail, 30 seconds for an instance that holds up the
next, and the byte and request limits of [step 9](9-limits.md#1-the-limits). The contract states the
bound and the target. Both are settled against a real cluster ([next
steps](next-steps.md#other-things-noted-with-no-decision)).

## What is kept, and what is built again

| Part | What happens |
| --- | --- |
| `fetch.go`, `tail.go`, `reader.go`, `gaps.go` and their tests | Deleted in step 0, built again from step 2 |
| `logline`, `refusal`, `iso8601` | Kept |
| `kubelet` (the claim, the reads, the limits, the window sizing) | Kept. Step 8 adds to it what #2813 adds |
| `logstore` (the file, coverage, the janitor) | Kept. Only the syncer calls its write path |
| `scope.go`, `resolve.go` | Kept |
| `logstest` and the fake cluster service in `testutil_test.go` | Kept |
| The file's schema | May change where a guarantee needs it. The file is a cache: a migration may drop its lines |
| The page cursor's encoding | May change where a guarantee needs it. A cursor of an older encoding is `cursor-invalid`, and the viewer reloads |

**The old code stays readable.** `main` holds the old engine. The branch `ordered-log-reads-1`
holds it with #2813's changes. A task may copy code from either, a piece at a time, once the
piece has a test of its own.

## The reads this changes

Both reads keep their names and their read contracts.

| Read | Family | Kind | Contract | Go | GraphQL | Webview |
| --- | --- | --- | --- | --- | --- | --- |
| A page of log lines | Sequence | Entries | Fetch, a query | `logs.Service.Fetch` | `logsFetch` | `Client.fetch` |
| A tail of log lines | Sequence | Entries | Cursor tail, a subscription | `logs.Service.TailFromCursor` | `logsTail` | `Client.tail` |

## Design

[Step 2](2-skeleton.md) holds the design as code: the files, the types and each function's
contract. This section holds the ideas behind it.

### 1. The layers

```
the log viewer, LogsRead   the webview's Client.fetch and Client.tail; the agent's log tools
        |
     GraphQL               logsFetch and logsTail, in local-server/graph
        |
Fetch, TailFromCursor      resolve the scope, run one reader per stream, merge, cut, hand out cursors
        |
     reader                walks one stream's saved lines; at a gap it asks the syncer and waits
        |
     syncer                one per container instance; asks the kubelet, writes the file
        |
kubelet, logstore          one GET; one SQLite file
```

The top two layers exist and keep working: the contract they call does not change. Steps 8 and
16 change them, for exclusions.

- **Only the syncer writes lines and chunks.** The reader gets a handle to the store that can
  only read, so the compiler holds the rule.
- **Only the syncer asks the kubelet.** A page or a tail never holds a `kubelet.Read`.
- **A walk reads coverage and lines in one read transaction.** It sees one state of the file. A
  line evicted under it becomes a gap on the next walk, never a silent hole.

### 2. A demand

A reader that meets a gap sends the syncer a **demand**: "read this gap, from here, this way."

A demand carries:

- **The place and the direction**: the position in the gap the reader stands at, and newer or
  older.
- **The far bound**, when the reader's range ends inside the gap.
- **How much it wants**: the number of kept lines the reader still needs, and its test of a line
  (the grep inside the range). A backward read sizes its windows from this.
- **Its context.**

It is sent for a **caller**, the page or the tail the reader reads for, which the reader's handle
on the syncer carries:

- **Its limits**: the caller's `kubelet.Limits`.
- **Its backend**: the `kubelet.Backend` over the caller's claim on the cluster.
- **Its tries.**

A demand ends with one **outcome**:

| Outcome | Meaning | Example |
| --- | --- | --- |
| Covered | The file now holds the gap up to an edge. The reader walks again | The read returned 200 lines |
| Live | The demand stands at the live end: the follow has saved every line it received | A quiet container that a tail follows |
| Cut | The read stopped at an edge it reports, and will not go on for this demand | A limit ran out, or a second was too loud |
| Ended | The instance gives no more this way, and the reason is an answer | The pod is gone, a 403, a previous log the node removed |
| Failed | The read failed and the tries are spent | Three 503s |
| Replaced | The mirror no longer shows the instance where the read asked for it. What was written stays, and the page is cut there | The container restarted between two batches |

Only a failure of the file, a fatal answer (a 401, a revoked claim) or the context's end is a Go
error.

**An outcome also says what the read proved and the file cannot hold.** Example: a read of
10:00:00 to 10:00:10 returns no line. No chunk can record that, since a chunk starts and ends at a
line. So the outcome carries the range the read proved empty, and the reader's walk crosses it
this once. This is the one piece of state that passes from a read to a walk. It is one value,
`Proved`, in place of the old engine's five flags.

**A read that could not join passes nothing: the reader finds it in the file.** Such a read
replaces every line the file holds at the timestamp where it met the saved lines, and marks the
chunk it writes as replaced. A reader remembers the line it goes on from: its position, and a
checksum of its message. Before each walk it looks for that line. If a replaced chunk begins at
the line's timestamp, and the file holds no such line at its position, the reader gives all of
that timestamp's lines again, and the oldest carries a hole (G47).

- **The check does not depend on whose read replaced the lines**: the reader's own demand,
  another page's, or a follow's.
- **A cursor carries the checksum**, so a later page makes the same check.
- **A demand carries the line too** (`Demand.From`). Where the file no longer holds the line,
  the read joins by the reader's checksum, not by position alone.
- **A page that gave a timestamp again goes on from those lines**, not from the position it
  came with, which names a line that is gone. So no page gives them twice (G19).

### 3. One instance, one queue

A syncer handles its demands one at a time.

- **Before each read it looks at the file again.** A demand that waited behind another often
  finds its gap already filled, and ends Covered with no request.
- **The follow is the one read that runs beside the queue.** It owns the stretch past what it has
  committed. A demand never reads there. A demand that stands in that stretch waits for the
  follow to save past the place it needs.

Example: two pages ask for the same hour of `web-1` at once. The first demand reads it. The second
finds it in the file.

Two pages that want different stretches of one instance wait for each other. That costs time and
never correctness. A later change may run them side by side.

### 4. The questions #2827 asks

**Who is charged for a read?** The demand that caused it. Its `kubelet.Limits` are the ones the
GET spends. A demand that finds its gap filled by another's read spends nothing.

**What keeps the janitor from evicting lines before they are read?** Two rules the file already
has, moved into the syncer:

- Every read is written held (`Store.WriteHeld`), and the hold is released when its caller's
  walk has returned (`Handle.Walked`).
- A page then stamps the chunks the lines it shows came from, and the janitor leaves recently
  read chunks. A chunk read past the page's cut is neither held nor stamped. A tail stamps
  nothing.

If a chunk is evicted anyway, the reader's next walk meets a gap and demands it again. Nothing is
skipped.

**When does a demand's read stop?** When its context ends, or when it has what it asked for.

- A forward read stops at the batch it is in. What it read is written, and the rest of the gap
  stays a gap.
- A backward read stops between two windows. A window cut part way is written as an island: a
  chunk linked to nothing.

The next demand starts a new read from the file's new edge. A read is never handed from one
demand to the next.

**How long does a syncer live?** From its first demand until it has no demand, no follow and no
reader holding it. A follow outlives its last tail by `TailGrace`, as a tailer does today. A
syncer holds its stream's row (`Store.Hold`) for as long as it lives.

**What goes, and what stays?**

| Today | After |
| --- | --- |
| Chunk links (`Prev`, `Next`, `Merge`) | Stay. They are how the file records that nothing lies between two reads |
| Islands | Stay, as a fact of the file: a window cut part way proves nothing about its newer end |
| `Store.WriteHeld` | Stays, called by the syncer alone |
| `Tail.Committed` and the `Tailed` gap | Stay, as the follow's own state. Pages now wait at it too, which fixes #2824 |
| The `serves` check before a write | Stays, in the syncer alone, as `Locate`. The kubelet names no container instance, so a write must check the mirror still shows the instance where it asked for it |
| The filler's five flags | Go. `Proved` replaces them |
| `cursorTail.walk` and the tail's own filler | Go. The reader replaces them |
| The `registry`, the `tailer` and its `handle` | Go. The syncer and its registry replace them |
| Backend tiers and chunk patterns | Go, in step 0 ([#2825](https://github.com/kubetail-org/kubetail/issues/2825)) |

### 5. A container instance

Three things were keyed differently in the old engine: a file row by instance, a cursor's
position by container, a syncer by instance. Here every one is keyed by the instance.

- **A container instance is one start of one container.** Its identity is the pod's UID, the
  container's name and the runtime's id of the instance.
- **A file row, a syncer, a reader, a position and an exclusion each belong to one instance.**
- **A cursor holds one position per instance**, not one per container. So does `Seen`: a line
  cursor already names its instance.
- **A record names its instance on the wire.** `LogStream` gains `instance`, an opaque string
  that a restart changes. A caller keys on it. The log viewer keys a container by namespace, pod
  and container today (`containerKey` in `lib/log-viewer/lines.ts`), which cannot tell two instances
  apart: it would keep one `Seen` entry for both, and could not drop a late line of an excluded
  instance.

Why a position per container is not enough: a page sorts by timestamp, so when a node's clock is set
back between two instances, the page is part way through both instances at once. One position cannot
say where each stands. A tail then reads the instances in restart order, one reader each, and each
reader needs its own start.

- **An instance with no position starts from the view's own start**: the window's edge, or the
  place the first page started from.
- **A position of an instance the view no longer reads is dropped** from the next cursor.

The cursor's encoding changes for this ([step 5](5-several-containers.md)).

### 6. One order in the file

The file keys a line by its instance, its timestamp, and its ordinal among the instance's lines
at that timestamp. A page and a tail both walk an instance's lines in that order.

**The engine assumes that timestamps do not go backward within one container instance.** Under
that assumption timestamp order is log order, so one walk serves both a page, which promises
timestamp order, and a tail, which promises log order.

- **Skew between instances is supported.** Each instance has its own position.
- **Regression within an instance is outside the guarantees.** The contract says so, under what
  is not promised.
- **The file's schema does not change for it.** A column that records log order, and the walk
  that would use it, are a [next step](next-steps.md#4-a-clock-that-goes-backward).

### 7. Time is a parameter

Every wait in the engine is a field a test can set: the waits between a page's tries, the
backoff, the outage limit, the grace. Tests of waits run under `testing/synctest`, over a
scripted in-memory `kubelet.Backend`, so a two-minute outage takes no real time.

## How a step is built

The rules of [*Working a numbered spec*](../README.md#working-a-numbered-spec) hold. These are
this work's own.

**Code**

- **A task is one pull request into `wip/logging-refactor`.**
- **A step starts from the caller.** Its spec opens with what a person does in the app, and its
  acceptance cases start at the page or the tail.
- **A step fills in panics along one path.** It touches every layer the path crosses, and no code
  the path does not reach.
- **Inside a step the tasks go top down**: the viewer where it changes, then the page or the
  tail, then the reader, then the syncer. A task's tests stay `pending` until the task that
  removes the last panic on their path.
- **A layer built before the one below it is tested over a fake of that one**: a page over
  readers a test scripts, a reader over files a test writes.
- **Code that is not built yet is `panic("not implemented: step N")`**, with the step that will
  build it. A step never leaves a silent stub: a function either does its job or panics.
- **A step builds for the common case.** A case that only a scripted reader or a hand-written
  file can reach gets no mechanism. The contract states it as a limit, and [next
  steps](next-steps.md#7-the-limits-left-to-the-cluster-agent) lists it.
- **A boundary is still reported**: a cut, a notice or a hole. A loss in silence is a bug, not
  a boundary.
- **A step may change the skeleton.** A signature that turns out wrong is fixed in the step that
  finds it, and the pull request says so.
- **Each step's spec lists what still panics** after it, so a reader knows where the edge is.
- **`fetch.go`, `tail.go` and `reader.go` are frozen on `main`** until the branch lands. A change
  to them there conflicts with the branch.

**Tests**

- **A test is written from the contract.** It does not copy an old test. Each expected value is
  worked out from `local-server/internal/services/logs/README.md` or from this spec.
- **A test of behaviour not built yet starts with `pending(t, N)`**, where N is the step that
  will build it. `pending` skips the test. A panic would end the whole test binary and hide every
  other result.
- **A step removes every `pending(t, N)` of its own number.** The count of those left is the
  progress.
- **A pull request is green with skips.** No test fails, and no test reaches a panic.
- **A test file sits beside the file it covers**, one topic a file. Cases of one shape are one
  table. Logic over values is tested without SQLite, a server or a mirror.
- **Each read is tested as its contract asks.** A page: its result and its empty result. A
  tail: its first delivery, one later delivery and its ending, each in a test of its own.
- **Each layer keeps tests of its own.** A step that fills in part of the syncer tests that part
  at the syncer, and again through `Fetch` only for what the page adds.
- **A test cites the guarantee it checks**, by its number in the contract. A case the contract
  does not cover is added to the contract first.
- **A step that changes a read path runs the seeded tests of step 3.** They generate only what is
  built so far.
- **A step that proves again what a security-model row marked Pending rebuild states** cites
  its new tests in the row's evidence, in place of the old names, and gives the row back its old
  status. The model marks each such row Pending rebuild.
- **A test file outside the engine that reads a page or a tail carries `//go:build pending`**
  until the engine serves it. From step 4 on, each step runs the tagged files and removes the
  line from every file that passes. Step 17 removes the last.
- **The coverage gate reports the panic lines as uncovered.** It does not block, and the panics
  are not marked.

**The running app**

- **Logs work on the branch from step 4**, for what is built. A request that reaches unbuilt code
  is an error in the viewer, and Local-Server stays up.
- **Nothing ships from the branch.**

## Not in scope

- Exclusions the service remembers. They travel with the view.
- Compiling SQL statements on first use.
- The Dashboard's and the CLI's log readers in `libs/go-common/logs`.
- The Cluster Agent as a second backend.

## When it lands

The pull request from `wip/logging-refactor` into `main` is squash-merged. It does these in the
same change:

- **`local-server/internal/services/logs/CLAUDE.md`**: rewrite *The service* and *Tails* for the
  syncer and the reader. Drop the lines about tiers and patterns under *The file*.
- **`local-server/internal/services/logs/README.md`**: remove the line that says it describes
  the engine being built. Check each guarantee against the test that cites it.
- **The doc comments of `Fetch` and `TailFromCursor`.**
- **A new ADR** in `local-server/docs/adr/`: one syncer per container instance, and one reader
  for pages and tails. It records why a read is serialized per instance and why a reader cannot
  write.
- **A new ADR**: a view excludes a container instance it cannot read, and goes on. It records
  why availability comes first, why an exclusion is never undone inside a view, and why it
  travels with the view. It names the rule of #2813 as the one rejected.
- **`2026-10-17-the-log-cache.md`**: mark it amended by a new ADR that removes the tiers and the
  pattern.
- **`2026-12-22-a-tail-reads-by-instance-in-restart-order.md`** and
  **`2026-12-22-show-the-previous-and-current-runs-of-living-pods.md`**: update or supersede what
  each says about a tailer, a skipped instance and a reader's retries.
- **`apps/desktop/docs/read-contracts/README.md`**, *Cursor tail*: a resume names one cursor
  per container instance, and the view's exclusions.
- **`apps/desktop/src/lib/log-viewer/README.md`** and
  **`apps/desktop/src/components/logs/CLAUDE.md`**: the order of a follow's lines, the view's
  exclusions and the warning.
- **Open one issue for each item of [`next-steps.md`](next-steps.md)**, and copy into it what
  the item records. Label one that needs a spec `needs-spec`.
- Delete `docs/specs/logging-refactor/`, once those issues hold what it recorded.
- Close #2827 and #2824. Close #2813 and #2825 as superseded, each with a link to the landing
  pull request.
