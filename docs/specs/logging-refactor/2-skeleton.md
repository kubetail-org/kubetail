# Step 2: The skeleton

Step 2 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

After this step the whole engine exists as code that compiles and does nothing. Every type is
declared, every function a request's path names has its signature and its doc comment, and the
layers call each other for real. Each body that does work is `panic("not implemented: step N")`.

A person can then read the design top to bottom, in the editor, before any of it is built.

## Design

### 1. What is real and what panics

- **Real**: type declarations, struct fields, constructors, and the calls from one layer to the
  next. `Fetch` really builds each `reader`, and a page really releases each `Handle`.
- **Panics**: every function that reads, writes, decides or computes.
- **The doc comment is the contract.** It says what the function promises once built: what it
  takes, what it returns, and the rule it holds. It is written now and stays.
- **N is the step that builds the function.** A function several steps add to names the first.
- **A helper that only its own file would call is not declared.** The step that builds it writes
  it. Its rule is in the doc comment of the function it serves.
- **A layer meets the one below through an interface of its own**: a page reads a `lineReader`, a
  reader asks a `coverer` and walks a `logsync.File`. A test scripts each.

### 2. The files

In `local-server/internal/services/logs`:

| File | What it holds |
| --- | --- |
| `api.go` | The request and response types, from step 0. |
| `fetch.go` | `Service.Fetch`, and `pageQuery`: one page being answered |
| `tail.go` | `Service.TailFromCursor`, and `tail`: one tail's loop |
| `view.go` | A tail's view of the mirror: its watches, and `reconcile` |
| `instances.go` | A tail's readers for one container, in restart order |
| `outage.go` | A tail's clock for one failing container |
| `reader.go` | `reader`: the walk over one stream's saved lines. `lineReader` and `coverer` |
| `holes.go` | The hole a record carries |
| `cursor.go` | The page cursor and its encoding |
| `window.go` | The window, its bounds and its padding |
| `position.go` | Where each container goes on from after a page |
| `exclusions.go` | The instances a view has stopped reading ([step 8](8-failures.md)) |
| `merge.go` | The merge of several containers' lines by time |
| `caps.go` | The cut of a message and of a page by bytes |

In a new package, `local-server/internal/services/logs/logsync`:

| File | What it holds |
| --- | --- |
| `registry.go` | `Registry`: one log file's syncers, by stream row, and its writes. `File`, the read side |
| `syncer.go` | The syncer, its queue and its loop. `Handle`, `Caller`, `Instance`, `Locate` and `Edge` |
| `demand.go` | `Demand`, `Outcome` and `Proved` |
| `forward.go` | One forward read of one gap |
| `backward.go` | One backward read of one gap, in windows |
| `tries.go` | `Tries`, and the tries after a failed read |
| `follow.go` | The follow, and `Following`: a tail's hold on it |

`logsync` imports `logstore`, `kubelet` and `logline`, and not `logs`, as every sub-package there
does.

### 3. The signatures

These are the ones the layers meet at. The pull request holds the rest.

```go
// Fetch answers one page of req's lines.
func (s *Service) Fetch(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error)

// TailFromCursor streams req's lines as they are written.
func (s *Service) TailFromCursor(ctx context.Context, id cluster.ClusterID, req TailRequest) (TailResponse, error)
```

```go
// A reader hands out one stream's saved lines from a place, newer or older. It reads
// the file and never writes it.
type reader struct {
	file   logsync.File // Read and ListenForStreamChanges alone
	syncer coverer      // a *logsync.Handle
	at     logstore.Pos
	dir    logline.Direction
	far    *logstore.Pos
	keep   func(ts int64, message string) bool
}

// next is up to n lines the caller's test keeps, and why the walk stopped.
func (r *reader) next(ctx context.Context, n int) (readerResult, error)
```

```go
package logsync

// Syncer is caller's handle on the syncer of inst, filed at row. The caller owes Release.
func (r *Registry) Syncer(row int64, inst Instance, caller Caller) (*Handle, error)

// Cover reads what d asks for and answers how it ended. Only a failure of the file, a
// fatal answer or ctx's end is an error.
func (h *Handle) Cover(ctx context.Context, d Demand) (Outcome, error)

// ProbeEdge asks the kubelet for the newest line the instance's log holds now.
func (h *Handle) ProbeEdge(ctx context.Context, get kubelet.Getter) (Edge, bool, error)

// Follow holds the instance's live read open until the caller releases it.
func (h *Handle) Follow(ctx context.Context, from *Edge) (*Following, error)
```

**A demand is the question, and a caller is who asks.** A `Demand` says what to read: the place,
the direction, the far bound, and how many kept lines are wanted. A `Caller` says who pays and
how: the backend over its claim, its limits and its tries. A caller is
bound once, when it takes its `Handle`, so a reader never sees a backend or a limit.

**A handle holds what its caller's reads wrote.** Every demand is written held, so the janitor
leaves lines no walk has read yet. The reader calls `Handle.Walked` after each walk, which lets
go of them. `Handle.Release` lets go of what is left. A request names its handle, so a write is
the handle's even when the caller left before the answer.

**A syncer finds its own instance.** A caller names the instance (`Instance`: the pod, the
container and the runtime's id), which never changes. How the kubelet serves it does change: a
restart turns a plain request into `previous=true`. So the registry carries one function,
`Locate`, and the syncer asks it before each GET and again before each write
([section 6](#6-the-mirror-check-is-a-function)).

**A follow claims the cluster for itself**, through the registry's `OpenBackend`, and holds the
claim for its whole life, its grace included. A caller's claim ends with the caller, and a shared
follow outlives its first holder. A demand still reads over its caller's backend, since the
caller that causes a read pays for it.

**A reader asks the syncer one way.** At a live gap and at the follow's stretch alike, it calls
`Cover`. The syncer knows what its follow has received and saved, so it answers: Live when the
follow is connected and holds nothing unsaved, Covered once it has saved what it held, Failed
when it cannot. A follow that is not connected proves nothing: a page's demand waits for it
within the page's tries, then ends Failed. A page's reader never starts a follow. A tail holds
one (`Following`), reads its state from it, and judges an outage itself.

**The edge is a type of its own**, `logsync.Edge`: a position, the line's message, and whether
it is a moment alone ([Continuity](#8-continuity)). A position cannot say the last two, and the
follow needs both to join the edge. `Follow` takes nil for an empty log, which it reads from the
beginning.

`Demand` and `Outcome` are as the [README](README.md#2-a-demand) describes them. A `stop` is one
of:

| Stop | Meaning |
| --- | --- |
| Full | The reader has the n lines |
| Far | It reached the caller's far bound |
| End | The stream gives no more this way |
| Cut | The syncer could read no further for this caller. It carries the edge |
| Failed | The syncer's tries are spent. It carries the edge and the failure |
| Replaced | The mirror no longer shows the instance where the read asked for it. It carries the edge |
| Live | The follow has saved every line it received. A page ends there, and a tail waits |

### 4. A request, from the viewer down

The path a page takes, with the file each hop is in:

| Hop | Where | Built |
| --- | --- | --- |
| The user scrolls | `apps/desktop/src/components/logs/` | Exists |
| `Client.fetch` | `apps/desktop/src/lib/logs-client.ts` | Exists |
| `logsFetch` | `local-server/graph/schema.resolvers.go` | Exists |
| `Service.Fetch` | `logs/fetch.go` | This skeleton |
| `reader.next` | `logs/reader.go` | This skeleton |
| `Handle.Cover` | `logs/logsync/syncer.go` | This skeleton |
| One GET | `logs/kubelet/read.go` | Exists |
| One write | `logs/logstore/fill.go` | Exists |

A tail takes the same path through `Client.tail`, `logsTail` and `Service.TailFromCursor`. The
agent's tools, `LogsRead` and `LogsWatch`, call `Service` directly.

The pull request's description walks this path once, naming the function at each hop, so the
skeleton can be read in the order a request runs.

### 5. A page, as the skeleton spells it

`Fetch`'s body is real down to the calls, so the steps of a page can be read in it:

1. Check the request.
2. Decode or build the cursor.
3. Resolve the scope inside one reading of the mirror. This gives the streams.
4. Take a claim on the cluster, pinned to the page's server.
5. File the streams' rows and take each one's syncer.
6. Run one reader per stream, side by side, each from its own place in the cursor.
7. Merge the readers' lines by time and cut the page.
8. Work out the next cursors from where each reader stopped.
9. Answer.

Each of the nine is a call to a function that panics.

### 6. The mirror check is a function

The syncer does not read the cluster mirror. Its registry carries one function, `Locate`, which
`logs` supplies from `resolve.go` (`Service.locate`). It answers how the kubelet serves an
instance now: its log, or that no request serves it.

- **The syncer locates before each GET**, so it asks for the log the instance has now.
- **It locates again before each write.** The kubelet names no instance. A read whose log moved
  between the two writes nothing, and its demand ends `Replaced`.

### 7. A panic in the running app

`Fetch` and `TailFromCursor` recover a "not implemented" panic at their top and return it as an
error. So a request that reaches unbuilt code shows an error in the viewer, and Local-Server
stays up. The recover is removed in step 17, when no such panic is left.

This replaces step 0's stubs and `errRebuilding`.

### 8. Continuity

Task 1 found this mechanism, and the limits it is known to have. `kubelet/continuity_test.go`
checks it over `logstest.Server`, with `probeEdge` and `joinAt` as test helpers until the engine
builds them. The tests cover the cases found so far, not every log a node can write: step 13's
edge cases are the checklist the engine's probe is held to.

**What the kubelet does.** Measured against a kind cluster, Kubernetes 1.35 with containerd 2.2.
The kubelet table of [step 3](3-test-ground.md#5-the-kubelet-checked-on-a-real-cluster) holds
each row, and checks it again on a kind cluster of any release:

| Request | What it returns |
| --- | --- |
| `sinceTime` with nanoseconds | Cut to the whole second |
| Any read but a follow | The current log file alone. After a rotation, the older lines are gone from the API |
| A follow | Every line, straight through each rotation. Before 1.29 (measured on 1.21), it can stay on the file it opened and give nothing past a rotation, or go on with the new file (G50). From the kubelet's source, not measured: it reopens the log by path when it sees a new file, so a rotation it sees late or twice can leave it on the old file, skip a file, or read one twice (G50) |
| A burst of 200,000 lines in one write | 200,000 timestamps, all different, about 1 µs apart |
| A message over 16 KiB, containerd's default split size | One line, stamped with its first part's time. The runtime splits it into parts, each with a time of its own. Before 1.26, 1.25.4, 1.24.8 and 1.23.14 (measured on 1.21, 1.25.3 and 1.25.16), each part is stamped, its time inside the line (G51). A file that opens with later parts gives them as a line at the first of their times, and a message of the other stream between two parts is merged into it (G51) |
| `sinceTime` inside a split message | The message's rest with no timestamp. It is not a record unless it begins with text shaped like a timestamp (G49) |
| `tailLines` that begins inside a split message | The message's rest as a line, stamped with that part's own time. `tailLines` counts parts |
| A message still being written | Its parts so far, with no final newline. containerd 2.2 holds the last 16 KiB or less until more comes: a message of 20,000 bytes shows nothing before its newline, one of 40,000 two parts |
| A rotation while the runtime writes a message | The runtime ends the old file with a part of what it holds, and the new file opens with the rest, however short the message (G51) |
| A previous log the kubelet cannot read | A 200 whose body is the failure (`reader.lateFailure`) |
| The previous log of a container that has not restarted | A 400: `previous terminated container "…" in pod "…" not found` |

**A position** is a line's instance, its timestamp, and its ordinal: its index among the lines at
that timestamp, counted from the first. A read numbers a moment right when it reads the moment
from its first line, and reads no line the cluster did not write. A split message's rest that
opens with a timestamp breaks the second: the read takes it for a line
(`TestARestThatOpensWithATimestampReadsAsALine`, G49). The kubelet writes its own timestamps
with nine digits of nanoseconds, so a reader that accepts only that shape would narrow G49 to
application text written the same way.

- Every read the engine numbers starts at a second's top (`sinceTime`) or at the log's beginning,
  so it reads each moment from its first line.
- A `tailLines` window can begin inside a moment, or inside a split message. Its first moment is
  never numbered: `kubelet.reader.window` drops it already, and a split message's rest has a time
  no other line has.
- A file can begin inside a moment only when the node rotates the log between two lines with one
  timestamp. A Linux node does not stamp two lines alike. Where one does, positions can shift by
  the lines the rotation dropped (G48).
- A file can begin inside a message, when the node rotates the log between its parts. Any
  message the runtime is writing at a rotation has parts. A follow gives the message at its
  first part's time, a later read the parts the new file holds at the first of their times: one
  occurrence at two positions (G51).
- Positions are of the lines the kubelet serves. Where it serves a log other than the container
  wrote it (G50, G51), the mechanism numbers what it is given, and cannot tell.

**The join.** A read B that goes on from a delivered line P is sent from P's second. B **joins**
the read before it when B returns a line at P's position with P's message. Where the file no
longer holds P's message, the position alone joins. Joined, B delivers its lines past P.

- **Not joined, B delivers every line it returned at P's timestamp and later**, and the first
  carries a hole. B cannot tell which of its lines at P's timestamp were delivered, so it
  delivers them (G47). Its lines at a later timestamp lie past P and repeat nothing.
- **The engine must join wherever the cluster still serves P at P's position, with P's
  message.** The reference model ([step 3](3-test-ground.md)) fails an engine that reports a
  hole there.
- **B does not join when the cluster no longer serves P there.** A rotation took P, or took a
  line before it at P's timestamp and moved P to a lower ordinal, or the pod was created again
  under its name (G25). A hole is then reported, where nothing may be missing.
- **A join by position alone can lose a line** (G48). When the file no longer holds P's message
  and a rotation inside P's timestamp moved a later line to P's position, B takes that line for
  P and never delivers it. `TestARotationInsideATimestampLosesALineTheFileNoLongerHolds` pins
  it. [Next steps](next-steps.md#6-count-a-timestamps-lines-to-narrow-g48) narrows it.
- **Two reads of stable history always join** (G18): every line stays readable, so B returns P.
  When the file evicted both of two identical lines and the cluster still holds them, B joins by
  position alone.

**The edge** is the newest finished line. `Handle.ProbeEdge` sends its GETs to the instance
asked for, the previous one included. A failure of any fails the probe, as any read fails
(`TestAFailedProbeIsNoEdge`, `TestALateFailureOfAPreviousLogFailsTheProbe`): a read that failed
before its first line is no edge with no line, one that failed part way is no older edge, and a
late failure, alone or after finished lines, is no empty log and no edge.

1. `tailLines=1` gives the newest line's timestamp T. It cannot number the line, and when the
   newest message is split, T is its last part's time, which no other read gives a line. An
   empty body means an empty log, which has no edge.
   - **When the newest message is still being written**, the body is its parts so far with no
     newline. The reader drops such a line, and the message belongs to the live part. The probe
     asks again for twice as many lines, since `tailLines` counts parts, until the body holds a
     finished line: T is the newest one's time. A read from the log's start, up to its first
     newline, tells whether the log holds a finished line at all. When its body ends first,
     the log is the unfinished message alone, however long, and has no edge. Neither a time
     nor a prefix can tell: a finished line before the message can share its timestamp and
     open with its text (`TestAnUnfinishedNewestMessageIsLive`). That read checks for a late
     failure too (`TestALateFailureOfTheLogsStartFailsTheProbe`).
2. A read from the second before T's, cut at T. **The edge is the last line it returns**: a
   position. It numbers T's lines from the first, and returns whole a split message that began
   in either second, at its first part's time.

- **Catching up reads each instance up to its edge**, edge included. Its lines come from the
  file or from demands, as a page's do.
- **The follow starts at the later of the edge and the newest saved line**, from that place's
  second (`sinceTime`), so it numbers the moment as the probe did. Joined, it sends none of the
  lines up to the edge, which are catching up's. A line past the edge is live. That includes a
  line stamped with the edge's time after the probe, whose ordinal is past the edge's.
- **The follow joins its start as a page joins a line.** A rotation between the probe and the
  follow can take the line from the cluster or move it. The follow then does not join: it sends
  every line it returned at that timestamp, the first with a hole (G47).
- **An empty log has no edge.** The follow starts at the log's beginning, and every line is live.
- **A second tail's probe agrees with a follow already running.** Both read T's moment from its
  first line, so a line the follow saved has the position the probe gives it.
- **The probe's read can return no line.** A rotation between the two GETs took the newest
  lines, or the newest message's parts were stamped more than a second apart, so it began
  before the read's second and reaches the read as a rest with no timestamp. A writer that sends
  over 64 KiB of one line slowly causes the second. The edge is then the moment T, with no line:
  catching up takes every line before T, and the live part every line from T on, so a line
  stamped T after the probe is sent once (`TestALineAtAnEdgeWithNoLineIsLiveOnce`). The follow
  cannot join a moment, so its first live line carries a hole. `TestAnEdgeWithNoLine` covers
  both causes.

**Where the tests go.** `continuity_test.go` runs in CI until the engine builds what its
helpers stand in for. Each case then moves onto the engine's own code, so it keeps running
against what ships: the joins to step 6, task 3, the holes where a read cannot join to step 11,
task 3, and the edge to step 13, task 2, which deletes the file. A copy of the mechanism left
beside the engine would drift from it, and pass while the engine fails.

### Names

The methods follow [the read contracts in Go](../../../apps/desktop/docs/read-contracts/go.md).

| Method | Why it has that name |
| --- | --- |
| `Service.Fetch`, `Service.TailFromCursor` | The Fetch and the cursor tail of logs. Each drops the noun, since logs are its receiver's subject |
| `Handle.ProbeEdge` | It sends a request to produce its answer, so it is not a Get |
| `Handle.Cover`, `Handle.Follow` | Neither is a read. `Follow` keeps the kubelet's own word |
| `Store.ListenForStreamChanges` | A change notification, kept from `logstore` |

- **No method of the engine opens with `Get`, `List`, `Fetch`, `Watch`, `Tail`, `Listen` or
  `Subscribe` unless it has that verb's contract.**
- **`TailFromCursor` returns its frames as a `*cluster.Stream[TailFrame]`**, as every tail whose
  source can fail does. A failure before the first frame is the method's own error.
- **A `TailFrame` has exactly one field set.**

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`.

1. **The continuity spike.** Before any type is fixed, prove against `logstest.Server` and a
   real kubelet when two reads of one instance's log can agree on a line's position, for a page
   and for a tail. It answers four questions:
   1. What names one line across two reads? Two lines can share a timestamp and a message.
   2. When can the service establish that two reads join with no line between them?
   3. What does the service do when it cannot? The rule is the contract's principle: deliver
      the line, since a repeat is preferred to a silent loss, and report a hole.
   4. Which guarantees hold when it cannot, and which need the condition stated? The contract
      already marks those that need continuous history, and G47 states the repeat. The spike
      confirms each mark or moves it.
   5. Can two reads of stable history always be joined? The contract defines stable history as
      continuous, and G18 rests on it. The case that decides it: two identical lines at one
      timestamp, a page size of 1, and the file evicting them between pages while the kubelet
      still holds both.

   Continuity is not declared lost because joining two reads is costly. The spike lists the
   situations in which the engine must establish it, and the reference model
   ([step 3](3-test-ground.md)) fails an engine that reports a hole in one of them.

   For a tail, it proves that a tail can fix one position in an instance's log when it opens,
   and split the log into "up to that position" and "past it", with every line in exactly one
   part ([step 13](13-tail.md#3-catch-up)). The pull request holds a test, and no engine code,
   that covers:
   - several lines that share the last line's timestamp, so the last line's ordinal is not known
     from one read;
   - a line written at the edge's own timestamp after the edge was read;
   - lines written while catch-up reads;
   - the handover to a follow that starts at the edge, given that `sinceTime` is whole seconds;
   - an empty log, and a log whose only lines share one timestamp;
   - the node rotating the log after the edge is fixed and before the follow opens;
   - a second tail opening while a follow of the instance already runs, whose edge falls inside
     what that follow has written;
   - two identical lines at one timestamp, with a third written between the two reads;
   - for a page, the node rotating the log between two pages, and a read that goes on from a
     saved line the kubelet no longer holds;
   - a pod deleted and created again under its name between the resolve and the read.

   It ends with the mechanism written down: what a position is, what the edge is (a position, a
   timestamp, a count of lines at a timestamp), which read finds it, and where the follow starts.
   The contract's definition of a position is provisional until then. If no mechanism gives
   exactly-once, the pull request says what the nearest one loses, and step 13 and [the
   contract](../../../local-server/internal/services/logs/README.md) are changed to say so.

   G37, G38 and G43 rest on this mechanism. No test cites one of them, and the skeleton fixes no
   type of the edge, until this task has landed and the contract's note under G37 is removed or
   the three guarantees are changed. Status: Done ([#2832](https://github.com/kubetail-org/kubetail/pull/2832)). The mechanism is
   [Continuity](#8-continuity).
   Outside its known limits it sends each line once at the edge. Where it can lose a line, the
   contract says so (G48 to G51).
2. **The skeleton.** Positions, exclusions, syncers and readers are keyed by container instance
   ([the README](README.md#5-a-container-instance)). Status: Done ([#2835](https://github.com/kubetail-org/kubetail/pull/2835)).

   - `Exclusion.Stream` is a `logline.StreamKey` until step 8 adds `refusal.Stream`.
   - Every write to the file goes through the registry: the rows (`Registry.PutStreams`), the
     lines, and the stamp (`Registry.Stamp`). A reader gets `Registry.File`, which cannot write.
   - `Service.locate`, in `resolve.go`, is the registry's `Locate`. Step 4 builds it, since a
     syncer needs it to send any GET.
   - The tail's goroutine recovers a "not implemented" panic too, and ends its stream with it.
   - A page's grep comes with its cursor (`pageSpecOf`), as a tail's does (`tailStartCursor`): a
     continuation's scope is the cursor's.
   - Each skeleton file carries `//lint:file-ignore U1000`: staticcheck reports as unused what
     only a body not built yet calls. Step 17 removes the lines.
   - A registry owns its log file's claim. `Service.Clear`, `Remove` and `Close` close the
     file's registry before the file, so no syncer writes into a file as it goes. Step 4 builds
     `Registry.Close`: the step that starts syncers must end them.
   - Closing a file's registry and retiring the file is one step under that cache's own lock
     (`cacheFile`), so a clear of one cache holds up no other's reads. A closed service, and a
     closing registry, refuse.
   - Going older, the cursor keeps one position per instance: the page's cut, ordered as the
     merge orders, or the position it came with where that is stricter (G33).
     `logline.StreamPos` ranks the ordinal before the instance, so it would disagree with G11 at
     a timestamp two instances of one container share.
   - A reader stopped Cut or Failed goes on from its stop's edge though it passed no line, so a
     page that spent its budget on empty windows still moves (G19). No reader goes on from past
     the page's cut, which `pageQuery.cut` returns and `nextCursors` takes.
   - A join takes the saved line's message as optional: an empty message is a message.
   - `pageQuery` knows nothing of a tail. A tail's catch-up builds its pages its own way
     (`tail.catchUp`): each stream's far bound is its edge, its syncers read under a page's
     tries and `kubelet.FollowLimits`, so a loud second is read whole, and its grep holds in the
     padding too. It stamps nothing.
   - A page that a restart cut is cut there, a first page too (G20). A restart before the
     first write leaves no edge: the page is cut at that reader's start.
   - A page resolves again after its reads (`Service.viewMoved`). A syncer reads a restarted
     instance's log to its end without a word, and the instance that took its place has no
     reader. Where the instances changed, or a reader stopped Replaced, the page hands on a
     cursor even at the window's end. The cursor counts such pages (`pageCursor.moves`), so it
     is never the one the page was given (G19).
   - A reader finds a read that did not join by itself: it keeps the position and the checksum
     of the line it goes on from (`logsync.PassedLine`), and a cursor keeps both (`position`).
     So the check holds for a later page, for a tail the file's bus woke, and for two tails of
     one follow. A read that does not join marks its chunk as replaced, which is what the
     reader looks for: a missing line alone may only have been evicted.
   - A demand carries the line its reader goes on from (`Demand.From`), so a read joins by the
     reader's checksum where the file has dropped the line.
   - A reader's result reports each record's line as the file stores it
     (`readerResult.passed`), since a page may cap or redact the record. One that gave a
     replaced timestamp again says so (`readerResult.replaced`), and its lines stand in place
     of the position it came with.
   - Whether a checksum is known is a field of its own (`HasSum`): zero is a checksum.
   - A hole that no kept line has carried travels: in `readerResult`, in the cursor's `position`,
     and on a tail's reader. The cursor keeps the reader's state at the page's cut: a hole on a
     line the cut left out is kept for the next page, and one past the cut is not. A tail whose edge is a moment gives its reader that hole to start
     with.
   - Every write is held until its caller has walked. `Caller` therefore does not say whether it
     is a tail. Each write's hold goes to its handle as it commits (`Handle.hold`), so a read
     that fails after two batches still hands both over. One that commits after the handle's
     release is let go at once.
   - A syncer counts its handles under the registry's lock, and a `Following` releases once.
   - `Fetch` calls `pageQuery.stamp` and the reader calls `Handle.Walked` on every page, so step 4
     builds both, and `Registry.Stamp`. Step 6 builds `cutAtStops`, step 13 opens the tail's
     watches, and step 14 builds the first endings of `tail.end`.
   - A restart turns a row's plain request into `previous=true` at the syncer's next `Locate`.
     A read begun on the old request ends `Replaced`, not `Ended`: the page is cut at its edge
     so the next resolves both instances (G20).
   - `ProbeEdge` sends its own GETs through a `kubelet.Getter`: it needs the raw body.
   - A follow owns only what it holds past `Committed`. A gap the janitor leaves below it is
     demanded as any gap.
   - Liveness is the cursor's (`pageCursor.live`): a counted `After` lives in `padLeft`.
   - A reader takes `Retention.LookBytes`, and a syncer's `Timing.Flush` is
     `Retention.WriteTick`.
   - A page stamps after its cut (`pageQuery.stamp`), from the chunks its readers report, so a
     line read past the cut stamps nothing.
   - A backward read locates before every GET its backend sends. Step 7 gives
     `kubelet.Options` the check each GET runs.
   - A syncer reaches the registry's `OpenBackend` for its follow. A follow starts at the later
     of the tail's edge and the newest saved line; the edge stays the tail's delivery boundary.

## Acceptance cases

1. `go build ./...` and `go vet ./...` pass in `local-server`.
2. Every function in the files above has a doc comment that states its contract.
3. `grep -rn 'panic("not implemented: step' local-server/internal/services/logs` lists each
   unbuilt function, and every N is a step of this spec.
4. No function returns a zero value in place of doing its work.
5. `Fetch` on any request returns an error that names the unbuilt step, and does not crash the
   process.
6. The reader's `file` field is an interface with no method that writes, and so is every way a
   page or a tail reaches the file.
7. `TestInternalFoldersAreLayers` passes with `logsync` in place.

## What still panics

Everything.
