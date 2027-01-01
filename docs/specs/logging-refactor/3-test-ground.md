# Step 3: The test ground

Step 3 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

Before any of the skeleton is filled in, the branch has:

1. Test setup that is fast enough to run the suite after every change, and `pending`, the mark
   for a test of behaviour not built yet.
2. A **reference model**: a few lines of Go that say what a page should hold, with no file and no
   kubelet.
3. The seeded test of stable history, written against the model and waiting for an engine to
   run.

## Design

### 1. One shared mirror

A test of the old engine built its own cluster mirror, a SQLite file, in `newMirror`. On
`ordered-log-reads-1` the `logs` package took 65 to 90 seconds, and about half of the CPU time
was that setup. Most tests use the same fixture, `webMirror`, and never change it.

- `sharedMirror(t)` returns one read-only `webMirror` for the whole test binary, built on first
  use.
- A test that changes the mirror (a pod added, a restart) still builds its own with `newMirror`.
- The shared mirror refuses a write, so a test that should have built its own fails at once.

### 2. `pending`

```go
// pending skips a test of behaviour that step builds.
func pending(t testing.TB, step int)
```

A test that would reach a `panic("not implemented: step N")` starts with `pending(t, N)`. A panic
ends the whole test binary, so one unmarked test would hide every other result.

Step N removes every `pending(t, N)`. `grep -c 'pending(t, ' *_test.go` is the work left.

### 3. A scripted backend

Tests of waits need a kubelet they can script without a socket, so they can run under
`testing/synctest`.

`logstest.Backend` is one container's log in memory, which answers the kubelet's GETs with no
socket. `kubelet.New(b.Get)` is the `kubelet.Backend` over it, so a test reads it through the
real read code. It cannot be a `kubelet.Backend` itself: `kubelet`'s own tests import `logstest`,
so `logstest` cannot import `kubelet`. A test gives it the log and a script:

- The log is a list of lines. A test can append to it, rotate away its oldest lines, or end it.
- The script says how each request is answered: with the lines, with a status, cut after N lines,
  or held until the test lets it go.
- It records every request, so a test can check that the file was read and the kubelet was not.

It answers each parameter the way `logstest.Server` does, through the same code. One table test
(`TestTheBackendAnswersAsTheServerDoes`) reads both through `kubelet.New` with the same requests
and compares the lines, how each read ended and the requests it sent, so the two fakes cannot
drift apart.

**Both fakes answer as the kubelet answered the continuity spike** ([step
2](2-skeleton.md#8-continuity)). `logstest.Server` does not yet in two ways, and this task fixes
both, with a case in `server_test.go` each. `logstest.Split` writes a message in parts, each
with a time of its own:

- A message over 16 KiB is parts, each with a time of its own. `tailLines` that begins inside
  one returns its rest stamped with that part's time. `sinceTime` inside one returns its rest
  with no timestamp.
- A follow runs straight through a rotation. Today it counts lines from the log's start, so a
  `Rotate` under it skips as many lines as the rotation dropped.

**The first task proves `testing/synctest` works with a `logstore.Store` opened inside the
bubble.** If it does not, the syncer takes its clock and its timers as fields, and its tests set
them by hand. Record which in this spec before step 8, the first with a wait.

It works. A store opened inside a bubble, with its janitor and writer running, waits on the
bubble's clock: `TestAStoreRunsOnASynctestClock` writes a line after a one-hour timer in
milliseconds. The syncer's tests run under `testing/synctest`.

### 4. The reference model

The model says what the contract promises, in the simplest code that can say it:

```go
// A world is every line each container instance has written, and what the kubelet
// still serves of it.
type world struct{ instances []instance }

// page is the lines a request must return: every readable line of the view inside the
// window, merged by time, cut to the page; with the cursor that goes on, whether more
// lines lie that way and whether the window is live.
func (w world) page(req FetchRequest, cur worldCursor, now time.Time) worldPage
```

It holds each rule once:

- Which instances a view reads: the previous and the current instance of each container of a living
  pod.
- Which lines are readable: those the kubelet serves, or the file was given earlier.
- Which instances a view has excluded, and that an excluded one gives no more lines.
- One position in the traversal, as a stable world needs.
- The order: by timestamp, then namespace, pod, container, restart count and place in the log.
- The window, the padding and the grep, as guarantees 1 to 6 of [the
  contract](../../../local-server/internal/services/logs/README.md) say.
- The cut: the page size and the byte cap.
- Where a hole may be. A lost gap the file records is reported as G21 says, whatever read
  meets it. A read that goes on from a delivered line adds a hole only where it cannot join
  that line: the kubelet no longer serves it at the position it was delivered at, with its
  message ([step 2](2-skeleton.md#8-continuity)), or a rotation moved it to a lower ordinal
  (G47). A tail's first live line past an edge with no line carries one too, as nothing
  anchors it. The model fails an engine that adds a hole at a read that joins.

The model knows nothing of chunks, gaps, windows of time or limits. Those are how the engine gets
the lines, not which lines it owes.

The model has tests of its own, as small tables: one rule, a handful of lines, the expected page.

`model_test.go` models a stable world, where nothing changes while a traversal runs. The window's
lines form one list in G11's order. A cursor is a place in that list and the view's exclusions.
Each record's hole comes from the list, so it is the same from either end and at every page size.
Where history changes, the contract promises properties, not pages (G12, G17,
G47), and the model gives `TestChangingHistoryIsReported` the facts it checks them against: the
readable lines, the instances the view reads, where a hole is, and where a read can join (`joins`).

The model's pages are logical. An engine's page may stop sooner, when its download budget runs out
(G24), so the stable test compares the records of a whole traversal, not page by page. One case
stays out of the exact comparison: the generator keeps every second of a container under 1 MiB, and
G23's too-loud seconds are a property of their own. Where an instance's clock goes back, a grep may pass a
hole on by write order or by timestamp (G17), so the comparison accepts either.

A world holds the view's containers alone: which pods a scope resolves to is `resolve.go`'s, with
its own tests. A lost line is one neither the kubelet nor the file holds, and the file records
every loss that has a readable line before it. The kubelet serves a suffix of each instance's log,
and the model refuses a world where a line it does not serve follows one it does. A saved line
keeps the ordinal it was stored at, even after an earlier line of its moment is lost. A container
that waits to start again has no current instance, and its last is read. Fixture instances each have an id of their own. A page
says whether its window is live (G5). The byte cap counts each message as the page gives it, after
`ForModel`. `MaxMessageBytes`, notices, `Seen` and G48 to G51 are left to the steps and the seeded
tests that need them.

### 5. The kubelet, checked on a real cluster

Both fakes, the reference model and [step 2's mechanism](2-skeleton.md#8-continuity) rest on how
the kubelet answers. Step 2 measured that once, by hand. This task makes it a table that the
fakes are held to on every test run, and a test that holds real kubelets to it.

- **One table of kubelet behaviour**: each row a request and the answer expected. `sinceTime`
  rounds down to the second. A read that does not follow serves the current file alone. A follow
  runs through a rotation. A message over 16 KiB is parts: `tailLines` inside one returns a
  stamped rest, `sinceTime` inside one a rest with no timestamp. A message still being written
  ends with no newline. A previous log the kubelet cannot read answers a 200 whose body is the
  failure. A file that opens inside a message gives the parts it holds as a line, at the first
  of their times (G51).
- **G51's mixed streams and a file that opens inside a message run on kind**: a container can
  write part of a message, a line on the other stream, then the rest, and the filler that forces
  a rotation can go on with an unfinished message. G50's follow, which a rotation must reach at
  the wrong moment, is marked by hand.
- **The same table drives both fakes and a real cluster.**
  `logstest/testdata/kubelet.json` is the table, and `logstest/kubelet_table_test.go` runs it
  against `Server` and `Backend` and says what each step and template means.
  `logstest/kubelet_table_kind_test.go` runs the same steps on real kubelets
  (`make test-local-server-kubelets`): a kind cluster per Kubernetes release, with a pod per row
  read through the raw log endpoint. One interpreter reads the table for all three. It reads it
  strictly: an unknown key, or a row no run could follow, fails every test of the table.
- **No check of a change runs it on kind.** What the kubelet answers changes with Kubernetes and
  the runtime, not with Kubetail's code, and a check is complete only over many releases, patches
  included. It is run by hand or by dispatching the `check-kubelet-table` workflow, a job per
  release: before a release, for a new Kubernetes version and for a new row. The workflow also
  runs monthly on kind's newest release, and opens an issue when that fails.
- **A row the real cluster fails is a finding**: the table, the fake and step 2's mechanism are
  changed together. A step's `before` is keyed by the releases that changed the answer, one per
  minor version for a backport, and holds what an older kubelet gives instead, or a list of the
  answers it may give. The fakes answer as the newest.
- **The fakes changed to match the table.** Both fakes write each time with nine fractional
  digits, as the kubelet does, and so does `logstest.Stamped`; `kubelet.WireBytes` counts that
  width too. Both refuse the previous log of a container that has not restarted with the
  kubelet's 400. `AddPart` writes a part of a message still being written, and a follow
  remembers whether its last record ended a line.
- **What kind showed** (1.21.14, 1.25.3, 1.25.16, 1.28.15, 1.29.14 and 1.35.0):
  - A rotation cuts the message the runtime is writing, however short: the old file ends with a
    part, the new one opens with the rest (G51).
  - containerd holds up to the last 16 KiB of an unfinished message, and when it writes that as a
    part depends on how the bytes arrive. A row expects any number of those bytes (`<x...>`).
  - Before 1.29 a follow can stay on the file it opened and give nothing past a rotation, or go
    on with the new file: 1.21 gave both answers to one row (G50). Before 1.26, 1.25.4, 1.24.8
    and 1.23.14, the kubelet stamps each part, so a split message carries its later parts' times
    inside its text (G51), and a read that starts inside one gets a stamped rest (G49).
- **What it cannot cover**: kind runs containerd alone. Whether CRI-O or a Windows node gives two
  lines one timestamp, which G48 rests on, stays a check by hand.
- A new edge case anyone suspects is a new row.

### 6. The seeded tests

Both generate a random world from a seed, run a random sequence of actions, and check the result
against the model. Both run fewer seeds under `-short`.

The [guarantees](../../../local-server/internal/services/logs/README.md#guarantees) differ for
stable history and changing history, so the tests do too.

**`TestPagesJoinWithoutLossOrRepeat`** is the test of **stable history**. Nothing is written,
rotated or broken while it pages. It pages through a window from either end and checks that the
pages together hold exactly the model's lines, once each, in order.

**`TestChangingHistoryIsReported`** is the test of **changing history**. The world changes
between and during its pages, and it checks the weaker promises that still hold.

**This step writes the first, as far as steps 4 to 7 build.** It generates several containers on
clocks that disagree, silent ones, small page sizes and byte caps, and a grep, paged from either
end. Its checks compare each traversal with the model's exact answer and allow nothing else.

**The rest is written by the step that builds it**, against that step's engine: saved and lost
lines and their holes (step 6), `TestChangingHistoryIsReported` and exclusions (step 8), budgets and
message caps (step 9), padding (step 10), previous instances and restarts (step 11), the tail
(steps 12 and 13). A rule about what a page may do, where the contract leaves the engine a choice,
is settled there with a real read to judge it by. The lists below are what the tests hold once
those steps land.

What the first generates:

- Several containers, with ties at one moment, sub-second stamps and long lines.
- Clocks that disagree between nodes, fixed before paging starts.
- Containers that are silent.
- Small limits and a grep, so pages are cut in every way.
- Restarts, so a container has a previous and a current instance.
- Requests that fail for a moment and work on a later try: a 503, a body cut part way.
- A tail open on one container while pages are read. This is the case of #2824.

What it checks, on every page:

- No line is repeated and none is skipped along one direction, except a line a read loses or
  invents inside a split message whose rest opens with a timestamp (G49). The model knows
  when that holds, and fails any other.
- Lines are in order, across the whole sequence.
- Nothing is excluded and no notice is sent.

What the second adds to the world:

- Lines that arrive late: a slow clock on one node, writing while pages are read.
- Restarts and rotations between pages.
- Requests that fail past their tries, and 403s, so instances are excluded.
- Pages in both directions after an exclusion, from cursors made before and after it.
- Reloads: a fresh first page with no exclusions.
- Two pages and a tail at once over the same containers.

What it checks:

- Each page is in order.
- No line is given twice along one direction, except where the contract allows it: the lines
  at the meeting timestamp of a read that cannot join (G47), a file a follow read twice (G50),
  and the parts of a message a rotation split (G51). The model knows when each of those holds,
  and fails a repeat anywhere else.
- An excluded instance gives no line on any later page or tail of the view, from any cursor,
  until a reload. Every response lists it in `Excluded`.
- A new instance of an excluded container is read.
- Every line the model holds and the caller was not given is accounted for: by an exclusion, a
  hole on a record, or a notice that names its container. Or by a limit the contract names,
  where its conditions hold: a join by position after a rotation (G48), a long message's rest
  that opens with a timestamp (G49), a line of a file a follow skipped or stayed behind that the
  log file was not given by another read (G50), a message merged into a split one (G51). The model fails a silent loss anywhere else.
- A late line is on a later forward page, once.
- A page is an error only when the model says no instance could be read.

**`TestTailKeepsItsGuarantees`** opens a tail over a changing world. It is turned on in
[step 13](13-tail.md). It checks that catching up is in time order, that the live part keeps each
instance's log order, that no line is sent twice, and that every line not sent is accounted
for, each with the same exceptions as above.

**`TestTheFileKeepsItsInvariant`** runs pages, appends, rotations, restarts, evictions and broken
reads, then checks the file:

- Every line inside a chunk's range is a line the kubelet served for that instance.
- No line the kubelet served inside a chunk's range is missing.
- A link between two chunks is true: the kubelet held nothing between them when it was written.

**The generator makes the hard cases on purpose.** Each of these is a world the model and the
seeded tests must produce, with the guarantees it tests. This step makes the identical lines and
the grep over 100 containers; the step that builds what a world needs adds it:

| World | Guarantees |
| --- | --- |
| 500 identical lines at one timestamp, with a page size of 1 | G11, G18, G33 |
| A rotation between two pages | G18, G21 |
| A rotation between the read of an edge and the start of its follow | G37, G38 |
| A pod created again under its name during a read | G20, G25 |
| A node clock set back inside one instance | G17 |
| The file evicting lines the kubelet no longer holds, during a traversal | G18, G21 |
| A grep that matches nothing over 100 containers | G19, G24 |
| A tail whose caller stops taking frames | G46 |
| Two restarts within one second | G15, G25, G45 |
| A cursor with padding and a grep, opened as a tail | G6, G36, G38 |

A world that breaks stable history is generated by `TestChangingHistoryIsReported` alone.

**The checks are properties**, each true of every generated world it applies to. This step
checks page order, traversal completeness, both directions and cursor progress:

| Property | What is checked |
| --- | --- |
| Page order | Every two adjacent records are in G11's order |
| Traversal completeness | A stable traversal equals the model's result, at every page size and byte cap (G18) |
| Both directions | A forward and a backward traversal of stable history give the same lines, but those of a second a notice names (G23) |
| Cursor progress | Every `Prev` and `Next` page moves the traversal, and none hands back its cursor (G19) |
| Exclusion | An exclusion a request carries gives no line, from the kubelet or the file (G29) |
| Tail continuity | Over continuous history, a tail sends each line once (G38) |
| Lost continuity | Where two reads cannot be joined, the line is sent and a hole reported, never dropped (G47) |
| Required continuity | Where the model says two reads can be joined, no hole is reported and no line repeated (G18) |
| Progress past a loss | With continuity lost before every page, no line is given on more than two pages running (G19) |
| Caller isolation | A tail whose caller has stopped holds up no other tail or page (G46) |

**They grow with the engine.** Each is written against a small interface:

```go
type pager interface {
	Fetch(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error)
}
```

In this step each runs against a `pager` built from the model itself, which proves the generator
and the checks.

From step 5, which builds `Next`, each also runs against `Service`. The generator takes a list
of what is built (`features`): one container read forward, then step 5 several containers, step 7 pages
from the end, and so on. A step that builds a behaviour adds it to the list. So the seeded tests never reach a
panic, and each step is checked by them as far as it goes.

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`.

1. **The shared mirror**, `pending`, and the proof that `testing/synctest` works with the store.
   Status: Done ([#2839](https://github.com/kubetail-org/kubetail/pull/2839)).
2. **The scripted backend** in `logstest`, with the table that compares it to `logstest.Server`.
   Status: Done ([#2841](https://github.com/kubetail-org/kubetail/pull/2841)).
3. **The reference model** and its table tests. Status: Done ([#2842](https://github.com/kubetail-org/kubetail/pull/2842)).
4. **The seeded test of stable history** and the file check, running against the model. Status:
   Done ([#2843](https://github.com/kubetail-org/kubetail/pull/2843)).
5. **The kubelet table**, against `logstest.Server` and `logstest.Backend` in `logstest` and against kind clusters by
   `kubelet_table_kind_test.go`.
   Status: Done ([#2850](https://github.com/kubetail-org/kubetail/pull/2850)).

## Acceptance cases

1. Two tests that call `sharedMirror` get the same mirror. A write to it fails the test.
2. The scripted backend and `logstest.Server` give the same lines for the same request: forward
   from a second, forward with an upper bound, the last N lines, and a request for a previous
   log.
3. A test under `testing/synctest` opens a store, writes a line after a one-hour timer, and
   finishes in milliseconds.
4. The model, given `web-1` (10:00:00, 10:00:05) and `web-2` (10:00:03, 10:00:12) and a page size
   of 3, returns 10:00:00, 10:00:03, 10:00:05 from the start, and 10:00:03, 10:00:05, 10:00:12
   from the end. (G11, G18)
5. The model leaves out the lines of a deleted pod and of an instance older than the previous one.
   (G20)
6. `TestPagesJoinWithoutLossOrRepeat` passes against the model. It fails when the model's pager
   is changed to drop one line, to repeat one, or to swap two. (G18)
7. `TestTheFileKeepsItsInvariant`'s check fails on a file given a chunk that claims a line the
   kubelet never served, and on one with a line missing inside a chunk.

8. The kubelet table passes against `logstest.Server` and `logstest.Backend`, and against kind on the
   oldest and the latest Kubernetes Kubetail supports. A row changed to expect `sinceTime` in
   nanoseconds fails on both.

Cases 6 and 7 matter most: a seeded test that cannot fail checks nothing.

## When it lands

Nothing outside the branch.
