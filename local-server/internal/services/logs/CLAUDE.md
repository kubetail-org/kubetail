# internal/services/logs — the log cache, its pages and tails

The service reads container logs through the cluster's connection, keeps them in a file per cache
(`logstore`), and answers pages and tails over the file. `README.md` is the Fetch and Tail
contract; the exact rules are the doc comments of `Fetch` and `TailFromCursor`. **A line reaches
the model only through `logline.ForModel`**: `LogsRead`, a `LogsWatch` notice and the View section.
→ [ADR: a rich view is a tool call's
action](../../../../apps/desktop/docs/adr/2026-10-18-a-rich-view-is-a-tool-calls-action.md).

A **tail** is the cursor tail a caller opens (`TailFromCursor`, `cursorTail`,
[`docs/read-contracts/go.md`](../../../../apps/desktop/docs/read-contracts/go.md)). A **tailer** is one
stream's following read beneath it, shared by every tail of that stream.

Each sub-package is a leaf beneath `logs`; none imports it. The root `.gitignore` ignores `logs`
folders, so this package has its own exception there.

## The file (`logstore`)

One owner-only SQLite file per cluster cache, `<cache>/server/logs/<cache id>.db`. → [ADR: the log
cache](../../../docs/adr/2026-10-17-the-log-cache.md).

- **`Manager` hands out refcounted `Store`s by cache id.** An open, close or delete runs outside
  its lock, one at a time per cache. Every operation goes through `Store.use`, and a close waits
  for them. `Clear` deletes the file; `Remove` also refuses the id for the manager's life; both
  work after `Close`.
- **A delete removes `-wal` and `-shm` first**, or a fresh database would replay the old WAL.
- **A file whose close ran out of `sqlitepool.CloseBudget` is kept as stale**, and nothing deletes
  or creates its path until a retry has waited its pools out: SQLite's close of a file's last
  connection deletes the WAL by path, which would be a fresh file's.
- Every knob is in `Retention`. Ids never come back (`AUTOINCREMENT`).
- **Only the page engine stamps a chunk's `read_at`**; tailers and a tail's walks stamp
  nothing. `Store.WriteHeld` holds a tail's gap fill from commit until its walk returns.
- **The janitor** keeps open and recently read chunks, evicts held ones last, over-share streams
  first, never-read before read, then drops chunkless streams whose pod is gone by `PodsGone` (at
  most `sweepPods` pods a sweep, round robin). Lines no view reads go by eviction alone. → [ADR:
  saved logs leave the file only through the byte
  budget](../../../docs/adr/2026-12-22-saved-logs-leave-the-file-only-through-the-byte-budget.md).
- **Coverage is a pure function** (`CoverageOf`). **A `Fill` is one read of one gap.** **The trim**
  cuts a finished stream at the end of `finished_at`'s second (container times are whole seconds).
  A next instance started in or before it, once known, drops the chunks from its start second
  (`dropUnproven`). →
  [ADR](../../../docs/adr/2026-12-22-drop-what-a-restart-leaves-unproven.md),
  [ADR](../../../docs/adr/2027-01-01-drop-from-the-next-runs-start-when-the-clock-was-set-back.md).
- **The kubelet is the one backend**: no tier, no grep, `pattern` is `''`. →
  [ADR: read logs through the kubelet alone](../../../docs/adr/2027-01-01-read-logs-through-the-kubelet-alone.md).

## The line (`logline`)

- **Every `Record` carries its own cursor.** A line cursor is versioned JSON in base64url; one with
  no runtime id is a moment. → [ADR: a log read is a window over a
  range](../../../../apps/desktop/docs/adr/2026-10-23-a-log-read-is-a-window-over-a-range.md).
- **`Stream.Previous` names nothing.** It says a plain request serves another instance by the
  line's resolve (`stream.previous`).
- **Every message goes through `KeepColor` before the file and the wire**: every control dropped
  but SGR sequences. Grep and `ForModel` read a stored line through `StripControl`, which drops
  those too; a refusal's message goes through `StripControl` alone.
- **`ForModel` strips again, then redacts, at read time.** The file and the viewer's wire keep the
  line unredacted.

## Refusals (`refusal`)

**Every refusal and notice carries a `Code`** from the one block in `refusal.go`, built through
`refusal.New`. The wire and the tools pass it through and read it through `refusal.As`; no layer
derives one from an error's identity. `Refusal` is a value, so no caller can change a sentinel's
words. The sentinels a scope raises (`ErrNoCache`, `ErrSyncing`, `ErrTooMany`) live in
`resolve.go`.

## The kubelet reader (`kubelet`)

- **A container's log is read over a `Claim`** for the server the resolve read: one raw `GET` of
  the `log` path through the connection `ConnFor` hands out. `FetchRequest.ServerUID` names the one
  server a page may read: a record naming another, before its cache is read, or a stream whose
  connection reaches another, refuses the page. A cut body answers its reason, never a bare
  cancel. A tail's claim also watches the record and revokes on disable or delete.
- **A read that meets another server notes it on the claim** (`Claim.Move`). The page or tail
  then ends by it, ahead of any ending but a tail's own cancel, whatever the read answers. →
  [ADR](../../../docs/adr/2026-12-31-a-server-move-a-read-met-ends-its-page-or-tail.md)
- **A backend writes every line it reads.** The page's test of a line (`pageQuery.keep`: the grep
  inside the range, every line in the padding) only counts what fills a page and decides what a
  walk passes. Only the forward read and the first `tailLines` window read as kubetail's own
  reader does.
- **`reader.lines` is the one place a bound is applied.** The walk applies the far bound beside
  the near one, and the filler passes the range to the read through `kubelet.Options`.
- **`FailureKind` is the one classification of a failed read**: fatal (401, revoked, another
  server) fails the page or tail; denied (403) and gone (pod NotFound) end one instance, ended
  (other <500) fails it; transient (5xx, 408, 429, no answer, any error with no status) is tried
  again (`logsync.Tries`); limit (`LoudSecond`, checked first) stops at a too-loud second.
- **A backward read sizes its windows from nearby rates** (`sizing.go`) and **a page reads within
  limits** (`limits.go`): the numbers and the reasoning are the ADR's. → [ADR: backward log reads
  assume normal logs](../../../docs/adr/2026-10-18-backward-reads-assume-normal-logs.md).
  - A window counts each line as the body carried it, before cleaning; a rate from the file
    estimates that (`WireBytes`).
  - A reservation is charged, not enforced. A fill reads no gap past its stream's bytes or GETs,
    and gives back what it holds when it ends (`Limits.Ended`).
  - A backward read checks its limits only between windows; a window begun or replaced past them
    is the one-second window. A forward read is cut inside its GET, never before its first line in
    range.
  - **Every cut has an edge**: a line, an empty window's start or a loud second's end or start.
  - A second past 1 MiB is a `LoudSecond`. The page is cut at that second, names the stream in a
    `stream-skipped` notice, and is never refused for it. Going older it reads none of it. A cut's
    edge past the far bound is the bound (`reader.cutEdge`).
  - A tail reads under `FollowLimits`, one a live demand and one an instance's catch-up
    page: every second whole, cut only at its end.

## The service (`logs`)

**`Scope`'s JSON is stored in the three log tools' calls** (`tools.LogsScopeInput`), so a tag
change in `scope.go` bumps each tool's contract. "View" is the panel the user looks at. `Service`
owns the log store and is the cluster service's `CacheFileOwner`.

- **A scope resolves inside one `ReadActive`**, which hands out each instance once with its
  container's two ids; workloads walk down controller references. With no container named, each
  pod's default: the `default-container` annotation, else the first, never an init container. A
  source with a `UID` reads that object alone (`boundTo`): one recreated under its name is
  `Missing`. A source with nothing now is not refused: it carries a `SourceState`. Refused:
  `Unmirrored`, `NoNodes`, more than `MaxStreams` containers, or a reading cut at its row or byte
  cap.
- **`ForModel` redacts each message before `capMessage` cuts it**, so a cut never leaves a fragment
  of a secret.
- **A page cursor holds everything a continuation needs and nothing of the file**: deflated,
  versioned JSON in base64url, never expiring. The service keeps nothing. Each instance goes on
  from its last line passed within the cut; one read older past it, from the cut (`atCut`).
- **A source reads each container's previous and current instances of the pods the mirror holds,
  and nothing else the file has**: an older instance or a deleted pod can have a hole nobody could
  see. A cursor's entries position streams and add none. **A previous log that cannot be read is always
  named in a `stream-skipped` notice.** One the server answers it does not serve
  (`reader.unserved`, by status alone, often at the end of a 200's body, `reader.lateFailure`)
  is served from the file. A page is past a previous instance that finished before the stretch
  it reads (`pageQuery.past`): its failure is no news, and it counts toward no refusal. →
  [ADR: show the previous and current runs of living
  pods](../../../docs/adr/2026-12-22-show-the-previous-and-current-runs-of-living-pods.md).
- **A read is written a batch at a time as it arrives**, each batch checked against the mirror
  first and stamped.
  - A forward read is one window: its first batch links down, its last links up only when it read
    its range whole, and is cancelled once the stream holds the page.
  - A backward read's windows arrive newest first. A window links up, and counts toward the page,
    only when it completes; one cut part way is an island linked to nothing. The read's link down
    is written once it ends. `AtEnd` goes only on a completed first window. A backward read stops
    between windows (`Options.More`), never inside one.
  - A first page reads newer first; the older links up to its first line
    (`logsync.Demand.Up`) where Seen placed no line.
- **A page never passes lines a stream did not read**: a Cut or Replaced stop becomes the cut,
  and a Cut with no edge fails the page (`errCutWithNoEdge`). A read that fails part way on a
  transient failure is such a stop, and the page names its stream.
- **A change to a read path answers to `TestServicePagesJoinWithoutLossOrRepeat`,
  `TestTheFileKeepsItsInvariant` and `TestChangingHistoryIsReported`** (seeded, over `built`), a
  tail's to `TestATailSendsEveryLineAcrossRestarts`.
- **A read that reaches its backend's beginning never links**: it writes an `at_beginning` chunk
  with no link, so the hole is a lost gap. →
  [ADR: a head read never links](../../../docs/adr/2026-10-17-a-head-read-never-links.md).
- **A record carries the hole before it** (`Record.Gap`, `holes.go`): every lost gap between it and
  its stream's last line the view passes, and one past a tailer's start once the tailer has
  committed past it. A walk gives a hole between two records to the later. Its older edge's
  record, and a tail's first line on a stream, look back past the edge under
  `Retention.LookBytes`.
- **A timestamp a read replaced** (`is_replaced`) is given again, its oldest line with a hole
  (G47).

### Tails (`tail*.go`)

- **Either start is one page cursor** (`tailStartCursor`): a first page from `Since` or now, or
  the cursor with its `Until` and padding cleared. `Seen` merges in past the window too.
  Every stream, at open or joining later, starts at its `keyFor`.
- **A tail asks for no previous log that finished before its start.** `NoNodes` refuses its open.
- **A tail has one reader per instance** (`reader.go`). The request that serves it (`stream.ask`) is
  worked out from the latest resolve, never kept.
- **A container's instances are sent in restart order**, which only the pod's status tells. No
  line is dropped to keep it.
- **A done reader stays done.**
- **A later instance, excluded or not, waits until each earlier stops.**
- A reader ended by an error sends one `stream-skipped` notice a generation, unless
  waiting to start or gone. An unserved previous log is named when found
  (`nameUnserved`); the file's lines are still sent.
- **A tail walks the file from a watermark per reader.** One tailer per stream is shared through
  the registry and outlives its last tail by `TailGrace`. Tailers hand lines to the file's writer
  (`logstore/writer.go`) in batches; a tailer the writer cannot take from within `WriteWait`
  closes its chunk and reads from now, or ends with no tail. A commit or a tailer's end pings the
  bus. A walk crosses a tailer's gap only up to `Tail.Committed`. From now a tailer reads from
  `sinceTime`, never `tailLines=0`.
- **A live reader listens to its row before it walks**, a batch a turn (`reader.walkOn`). Its
  demand runs on a goroutine of its own and answers the loop (`tail.answered`); until then it
  waits at the gap.
- **Once a tail is live, only `tail.reconcile` (`view.go`) starts or stops a reader**, after
  watch pings settle. A joiner reads from `startOf` under `add`, taking its follow off the
  loop. A leaver gives back its follow and handle and keeps its place (`readerLeft`) until its
  pod is deleted, which drains it; its demand's late answer is dropped.
- **An ending the user can read is an `Ended` frame, not an error** (any `Refusal`), sent
  once `tail.end` drains; `viewEnding` ends a spent view. Others set `Err`, a cancel none.
- **A tail reads every failed read through `failureOf`**, and excludes a reader only through
  `tailReader.exclude`, live through `tail.exclude`. Both keep its hole. `viewEnding` reads
  a reader by its `prospect`.

## Test fixtures (`logstest`)

`logstest.Server` is the fake read tests trust. `server_test.go` pins each parameter, and
**`testdata/kubelet.json` is how a real kubelet answers**, run on both fakes and on kind
(`_kind_test.go`); change those first. A `kubelet` test sets `Refused` to a `StatusError`.
`breakFile` fails a log file's statements from under the service (a raising trigger fails a write,
a dropped table every read of it); `logstore`'s tests do the same with `refuse`, `refuseClose` and
`alter`.
