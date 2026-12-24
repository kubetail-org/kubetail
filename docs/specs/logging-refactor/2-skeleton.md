# Step 2: The skeleton

Step 2 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

After this step the whole engine exists as code that compiles and does nothing. Every type is
declared, every function has its signature and its doc comment, and the layers call each other
for real. Each body that does work is `panic("not implemented: step N")`.

A person can then read the design top to bottom, in the editor, before any of it is built.

## Design

### 1. What is real and what panics

- **Real**: type declarations, struct fields, constructors, and the calls from one layer to the
  next. `Fetch` really calls `newReader`, and a reader really calls `Syncer.Cover`.
- **Panics**: every function that reads, writes, decides or computes.
- **The doc comment is the contract.** It says what the function promises once built: what it
  takes, what it returns, and the rule it holds. It is written now and stays.
- **N is the step that builds the function.** A function several steps add to names the first.

### 2. The files

In `local-server/internal/services/logs`:

| File | What it holds |
| --- | --- |
| `api.go` | The request and response types, from step 0. |
| `fetch.go` | `Service.Fetch`, and `page`: one page being answered |
| `tail.go` | `Service.TailFromCursor`, and `tail`: one tail's loop |
| `view.go` | A tail's view of the mirror: its watches, and `reconcile` |
| `instances.go` | A tail's readers for one container, in restart order |
| `outage.go` | A tail's clock for one failing container |
| `reader.go` | `reader`: the walk over one stream's saved lines |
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
| `registry.go` | `Registry`: one log file's syncers, by stream row |
| `syncer.go` | `Syncer`, its queue and its loop |
| `demand.go` | `Demand`, `Outcome` and `Proved` |
| `forward.go` | One forward read of one gap |
| `backward.go` | One backward read of one gap, in windows |
| `tries.go` | The tries after a failed read |
| `follow.go` | The follow, and `Following`: what it has received and what it has saved |

`logsync` imports `logstore`, `kubelet` and `logline`, and not `logs`, as every sub-package there
does.

### 3. The signatures

These are the ones the layers meet at. The pull request holds the rest.

```go
// Fetch answers one page of q's lines.
func (s *Service) Fetch(ctx context.Context, id cluster.ClusterID, q FetchRequest) (FetchResponse, error)

// TailFromCursor streams q's lines as they are written.
func (s *Service) TailFromCursor(ctx context.Context, id cluster.ClusterID, q TailRequest) (TailResponse, error)
```

```go
// A reader hands out one stream's saved lines from a place, newer or older. It reads
// the file and never writes it.
type reader struct {
	file   fileReader     // Read and ListenForStreamChanges alone
	syncer *logsync.Syncer
	at     logstore.Pos
	dir    logline.Direction
	far    *logstore.Pos
	keep   func(ts int64, message string) bool
}

// next is up to n lines the caller's test keeps, and why the walk stopped.
func (r *reader) next(ctx context.Context, n int) ([]logline.Record, stop, error)
```

```go
package logsync

// Syncer returns row's syncer, starting it if none runs. The caller owes release.
func (r *Registry) Syncer(row int64, inst Instance) (s *Syncer, release func())

// Cover reads what d asks for and answers how it ended. Only a failure of the file, a
// fatal answer or ctx's end is an error.
func (s *Syncer) Cover(ctx context.Context, d Demand) (Outcome, error)

// ProbeEdge asks the kubelet for the newest line the instance's log holds now.
func (s *Syncer) ProbeEdge(ctx context.Context, b kubelet.Backend) (logstore.Pos, bool, error)

// Follow holds the instance's live read open until the caller releases it.
func (s *Syncer) Follow(ctx context.Context, from logstore.Pos, b kubelet.Backend) (*Following, error)
```

`Demand` and `Outcome` are as the [README](README.md#2-a-demand) describes them. A `stop` is one
of:

| Stop | Meaning |
| --- | --- |
| Full | The reader has the n lines |
| Far | It reached the caller's far bound |
| End | The stream gives no more this way |
| Cut | The syncer could read no further for this caller. It carries the edge |
| Failed | The syncer's tries are spent. It carries the edge and the failure |
| Waiting | A tail only: nothing newer is saved yet, and the follow holds nothing unsaved |

### 4. A request, from the viewer down

The path a page takes, with the file each hop is in:

| Hop | Where | Built |
| --- | --- | --- |
| The user scrolls | `apps/desktop/src/components/logs/` | Exists |
| `Client.fetch` | `apps/desktop/src/lib/logs-client.ts` | Exists |
| `logsFetch` | `local-server/graph/schema.resolvers.go` | Exists |
| `Service.Fetch` | `logs/fetch.go` | This skeleton |
| `reader.next` | `logs/reader.go` | This skeleton |
| `Syncer.Cover` | `logs/logsync/syncer.go` | This skeleton |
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

Each of the nine is one call to a function that panics.

### 6. The mirror check is a function

The syncer does not read the cluster mirror. `Instance` carries one function, `Serves`, that says
whether the mirror still shows the instance the syncer reads. `logs` supplies it from `resolve.go`.

### 7. A panic in the running app

`Fetch` and `TailFromCursor` recover a "not implemented" panic at their top and return it as an
error. So a request that reaches unbuilt code shows an error in the viewer, and Local-Server
stays up. The recover is removed in step 17, when no such panic is left.

This replaces step 0's stubs and `errRebuilding`.

### Names

The methods follow [the read contracts in Go](../../../apps/desktop/docs/read-contracts/go.md).

| Method | Why it has that name |
| --- | --- |
| `Service.Fetch`, `Service.TailFromCursor` | The Fetch and the cursor tail of logs. Each drops the noun, since logs are its receiver's subject |
| `Syncer.ProbeEdge` | It sends a request to produce its answer, so it is not a Get |
| `Syncer.Cover`, `Syncer.Follow` | Neither is a read. `Follow` keeps the kubelet's own word |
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
   the three guarantees are changed. Status: Planned.
2. **The skeleton.** Positions, exclusions, syncers and readers are keyed by container instance
   ([the README](README.md#5-a-container-instance)). Status: Planned.

## Acceptance cases

1. `go build ./...` and `go vet ./...` pass in `local-server`.
2. Every function in the files above has a doc comment that states its contract.
3. `grep -rn 'panic("not implemented: step' local-server/internal/services/logs` lists each
   unbuilt function, and every N is a step of this spec.
4. No function returns a zero value in place of doing its work.
5. `Fetch` on any request returns an error that names the unbuilt step, and does not crash the
   process.
6. The reader's `file` field is an interface with no method that writes.
7. `TestInternalFoldersAreLayers` passes with `logsync` in place.

## What still panics

Everything.
