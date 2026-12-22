# Step 1: the server's model

Ref #2732. Tasks 1 to 4 of its build order, as five tasks here.

## Goal

A tail reads each instance through one reader with one watermark. Whether a request asks for
the current log or the previous one is worked out when the request is made. `tail.go` has no
mode for "reading the previous log of a stream that was current".

A view that leads to one instance twice reads it once, on a page as on a tail.

All of it is in `local-server/internal/services/logs`. No wire type, schema or cursor format
changes in this step.

## Today

`cursorTail.streams` maps a `logline.StreamKey` to a `tracked`. The key holds `Previous`, so
"`app`, current" and "`app`, previous" are two entries with two watermarks, though after a
restart both lead to one file row. Three things follow:

- A view with both sources sends the old instance's lines on both streams.
- `recoverPrevious` and the `recovering`, `restarted` and `fillDone.recovering` fields switch
  a current stream to the previous log part way through.
- An instance the tail never held an entry for, the middle one of two restarts, is not read.

A page has a smaller form of the first. While a container waits to restart, a current source
and a previous source both resolve to its last instance. `streamsOf` keeps both, since their
`StreamKey`s differ, and the page walks one row twice.

## The idea in one page

Read this first. The rest of the design is detail on top of it.

### Every instance has an id, and we already know it

Each time a container starts, the container runtime gives that instance an id. A pod's status
reports two of them for each container:

- the id of the instance running now, and
- the id of the instance before the last restart.

The mirror stores both (`container_id` and `last_container_id`), and every resolve reads them.
The log file already files lines under the id: one row is one instance.

### The kubelet cannot be asked by id

The log endpoint takes two kinds of request:

- a plain request, which returns the log of the instance running now, and
- a request with `previous=true`, which returns the log of the instance before it.

There is no request for "the log of instance `abc`". So the labels cannot go away. What
changes is where they live.

### The tail tracks ids, and looks the label up for each request

- **The tail keeps one reader per id.** A reader holds the id and a bookmark of how far it
  has read. It holds no label.
- **Before each request, the reader looks at the pod's status as the latest resolve read
  it,** and compares its own id with the two ids there:

  | The reader's id is | The reader sends |
  | --- | --- |
  | the one running now | a plain request |
  | the one before the last restart | a request with `previous=true` |
  | neither | nothing: the cluster no longer has this log |

- **The answer is used for that one request and kept nowhere.** The tail has no table of
  labels to keep up to date. The pod's status is the table, and it is read again each time.

That last point is the fix. Today a stream's label is part of its name for the tail's whole
life, so a restart makes the name wrong and a special mode has to correct it. With nothing
kept, a restart only means the next resolve reports different ids, and each reader's next
request follows from them.

### Example: one restart

`app` starts as instance `abc`. The tail has one reader.

| Moment | Pod status says | Reader `abc` | Reader `def` |
| --- | --- | --- | --- |
| Before the restart | now `abc`, before none | plain request, bookmark at `line 1` | does not exist |
| After the restart | now `def`, before `abc` | request with `previous=true`, from the same bookmark | plain request |

Reader `abc` is the same reader before and after. Its bookmark did not move, so it goes on
from `line 1` and sends nothing twice. It did not switch mode: it asked the same question as
always, "which of the two ids am I?", and the answer was different.

### Example: two sources, one instance

After that restart, a view asks for both the current and the previous log of `app`. The
resolve hands out two streams: the current source leads to `def`, the previous source to
`abc`. The tail makes one reader for each id.

Had the view been open before the restart, reader `abc` would exist already, made for the
current source. After the restart the previous source leads to `abc` too, finds that reader,
and shares it. One reader, one bookmark, each line once.

### Example: two restarts

The tail is reading `abc` and loses its connection. `app` restarts twice.

| Pod status says | Reader `abc` | Reader `def` | Reader `ghi` |
| --- | --- | --- | --- |
| now `ghi`, before `def` | neither id: no request, ends with a gap | request with `previous=true`, from its start | plain request |

The tail never read `def`. It makes a reader for it because it was reading an earlier
instance of `app` and the pod's status names `def` as the one before `ghi`.

### When the pod's status is out of date

The mirror hears of a restart a moment after it happens. A reader can then send a plain
request for `abc` and get `def`'s log back. Two checks that exist today narrow this:

- Before a fill writes lines, it asks the mirror again whether the pod still shows the
  reader's id in the place it asked for (`reading.serves`). If not, nothing is written.
- When the mirror reports the restart, lines filed under `abc` past its end are cut
  (`FinishStreams`).

They do not close it. Both checks read the same mirror, which may still be behind. The cut is
at a whole second, and it cannot take back a line already sent. This step keeps both checks
and adds none: it ends the repeat that two readers of one instance cause, and does not
promise that a line filed during a restart the mirror has not reported is filed under the
right id.

## Design

### Who owns what

| Part | Owns |
| --- | --- |
| The resolve | Each container's two ids, which sources lead to which instance, and so the ask |
| A reader, one per instance | The row, the watermark, the tailer, the fill, and how it ended |
| A container | The order of its instances, the gap waiting for its next line, and which reader may send |

These need not be three types. Each rule below belongs to one of them.

### The resolve hands out both ids

Today a resolved stream does not carry enough. A previous source's stream holds the last id
as `gen.instance` and drops the current one. So does a current source's stream while the
container waits. `target.current` is filled for Pod sources alone.

Every resolved stream carries its container's two ids as the mirror holds them, whatever the
source's kind or `Previous`: the one running now, empty while the container waits, and the
one before the last restart.

**`streamsOf` hands out each instance once.** When two sources lead to one instance, the
first source's stream stands. Each source still gets its own `SourceState`. `MaxStreams`
counts what is handed out, so a container asked for twice through one instance counts once.
This is what stops a page walking one row twice, and it needs no change to the page engine
or the page cursor.

**A stream says whether a current source leads to it**, whichever source's stream stood.
Three rules read that, where they read `key.Previous` today:

- A waiting container has a log to come only when a current source reads it, so only then
  does it keep the tail open (`bring`).
- A clean end is held for a backoff only on such a stream (`failed`).
- Rule 3 of *Which instances a tail reads* applies only to such a container.

### One reader per instance

`tracked` becomes the reader of one instance, and the tail keys its readers by file row id,
which names one instance of one pod's container. A reader holds what `tracked` holds now,
less `restarted` and `recovering`.

A reader ends in one of two ways, and they are kept apart.

**Done: its instance is finished and the tail has read all it can of it.** The log read to
its end, or its end marked as missed. A finished instance's log never changes, so a done
reader is done for the tail's life, whatever the container does next and whether or not the
view let its pod go in between. It keeps its row id and nothing else: it lets go of its
tailer, its fill, its hold on the row and its place in the tail's pings.

**Stopped: the cluster answered for this log, and the answer may change.** The cluster
denied it, the read ended on an error, the pod is gone, or the container is waiting to
start. A stopped reader is read again once the view sees its instance at another
`generation`, as a stream is today. It keeps what that needs: its watermark, so it goes on
from where it stopped and repeats nothing; the generation it stopped at; the cluster's
refusal, which `stopped` reports when every reader has ended; and the generation it last
sent a notice for. It lets go of its tailer and its fill.

An instance is finished when its ask is `previous=true` or none, or when its ask is plain
and its container is terminated or waiting (`stream.finished`). Take instance A with a
previous source, read to its end while its container waits. B starts, then B terminates. A's
resolved state moved twice and its log did not: A is done, and is not opened again.

### Which instances a tail reads

After each resolve, for each container the view wants:

1. **Each instance a resolved stream leads to.** Such a reader is **asked for**.
2. **Each instance it already has a reader for that has not ended**, while the view still
   holds the container's pod by UID. This is the old instance after a restart.
3. **The instance before the current one**, when a current source reads the container, the
   tail holds a reader of an earlier instance of it, and it holds none of this one. This is
   the middle instance of two restarts. It starts at the tail's start, as any stream joining
   late does (`keyFor`).

A reader under rule 2 or 3 alone is **carried**: no source asks for its instance now, and
the tail reads it only to finish what it began. Whether a reader is asked for or carried is
read off the latest resolve, as its ask is. A reader that is both is asked for.

A reader whose container left the view lets go of its tailer and any fill, as a stream that
leaves the view does today.

### How a reader asks

The ask is the lookup *The idea in one page* describes: the reader's id against the two ids
the latest resolve read, made when a tailer attaches or a fill starts, and stored nowhere.

| The instance is | Ask | Read by |
| --- | --- | --- |
| What a plain request serves: the one running now, a terminated one that no instance has followed, or the last one while the container waits | plain | A tailer while it runs, else fills to its end |
| The last instance, and another is running or terminated | `previous=true` | Fills to its end |
| Neither | none | The file alone |

`kubelet.Log` gains `Previous`, which the reader's query reads in place of `Key.Previous`.
The filler's check before each write (`reading.serves`) reads the same field.

A fill answers for the ask it started with. When the reader's ask has moved by the time the
fill ends, the fill is thrown away and the next walk starts one with the new ask. This is
the rule `fillDone.recovering` states today, without the field.

A tailer that is running when its container restarts runs on until its log ends or the
reader is retired (*Order*). Its reader then reads on from its watermark with the ask the
resolve gives it. A clean end is held for a backoff only when the reader's instance is still
the one running.

### When a read fails

A failed read is classified by `kubelet.FailureKind`, as today. What follows depends on
whether the reader is asked for or carried.

| The read | Asked for | Carried |
| --- | --- | --- |
| Refused credentials (fatal) | Ends the tail | Ends the tail |
| Transient | Held for its backoff and read again | Gives up |
| Denied, or ended on an error | Stopped, with a `stream-skipped` notice once a generation | Gives up; no notice |
| Too loud a second (limit) | Stopped, with the notice | Gives up; no notice |
| The pod is gone | Stopped; no notice | Gives up; no notice |
| Ended on an error while the container waits to start | Stopped; no notice; the tail stays open for the log to come | cannot happen: no instance yet |
| Brought no line | Done: the log's end | Done: the log's end |
| Came back without the last line the reader sent (`rotated`, an empty answer included) | Gives up | Gives up |
| No request serves the instance | cannot happen: a stream leads to it | Gives up, without asking |

The asked-for column is what `failed` does today, row for row. So a previous log the user
asked for and the cluster refused says so. Only a carried reader fails quietly, and it
leaves a gap.

**A reader gives up on the cluster in one way**, whatever led to it:

1. It marks the missed end at its watermark, unless it never sent a line.
2. It walks what the file holds of its row past the stretch no read served. A line found
   there carries the gap. `reach` steps over that one stretch; it is the new case #2727
   names.
3. It is done.

### The missed end is the container's

A missed end becomes a `Gap` on the container's next record: the reader's own next line from
the file, or, with none, the first line of the container's next instance. The container
holds the mark, so it outlives the reader that set it.

### Order

**A container's instances are sent in restart order, one after another.** A reader sends no
line while an earlier instance of its container has a reader that is neither done nor
stopped.

**The container never goes back.** Once a reader has sent a line, no earlier instance of its
container sends again. So just before a reader sends its first line, each earlier reader of
its container that is stopped gives up on the cluster, and is done. A stopped reader is read
again only while no later instance has sent a line.

Take a view with both sources, A previous and B running. A's read is denied: A is stopped,
with its notice. B's lines are sent, so A gives up first and is done. B then terminates,
which moves A's generation. A is done, and stays so. Without this rule A's older lines could
arrive after B's, and the caller's `seen` entry would move back to A.

**Restart order comes from what the pod's status said, never from a clock or a row id.**
Each resolve states one fact per container: the instance before the last restart comes
before the one running now. The container keeps its instances as a list and adds to it from
those facts:

- An instance the status names as running now goes last.
- An instance the status names as the one before goes just before it.
- An instance already in the list keeps its place.

Start times have whole seconds and can be missing, and a row's id is the order rows were
filed in, so neither can order two quick restarts.

**A send never mixes two instances of one container.** `flush` sorts a batch by line order,
which would put a later instance's line first when its stamp is earlier. The tail flushes
what it holds of a container before it walks that container's next instance.

The running instance's tailer attaches when its reader is made, so nothing rotates away
while the earlier instance is read. Its walk waits. When the earlier reader ends, the walk
starts at the reader's watermark and fills the gap before the tailer's start, as a stream
attached late does today.

**A restart ends a backoff.** When a later instance first gets a reader, an earlier reader
held for a backoff is let out of it and reads at once, with the ask the resolve now gives
it. The backoff was for the old ask, and it can be longer than `instanceWait`.

**A reader that holds up a later instance is retired when it stops making progress.** A
reader's clock starts once both hold: a later instance of its container has a reader, and
no earlier one is still being read. So the clock runs only for the reader whose turn it is:
with A, B and C in line, B's starts when A ends. It starts again on each progress after
that: a line sent, or a fill that came back with lines. When
`Service.instanceWait` passes with none, the reader is retired. A follow that stays open and
silent, a fill that stalls and a reader held for a backoff all run out of it. The time a
reader ran before the restart counts for nothing: an instance silent for an hour has the
whole wait to read its previous log.

On retirement the reader:

1. lets go of its tailer and cancels its fill, whose answer is thrown away,
2. walks what the file holds up to the first stretch no read served, so every line its
   tailer committed is sent, then
3. gives up on the cluster, as *When a read fails* says. An asked-for reader whose last read
   failed sends its `stream-skipped` notice first.

`instanceWait` is a field of `Service`, so a test sets it. Its default is 30 seconds: room
for four tries of a transient failure under the backoff (2, 4, 8 and 16 seconds, from
`tailRetry`), and short enough that a restart does not hide the new instance for long.

Across containers nothing changes. Lines are ordered per container only.

### `seen`

`seen` stays one line per container. It works with several instances because of the order
rule: a caller that holds a line of instance B was sent everything the tail could send of A
first. Each reader starts at `start.keyFor(row)`, which already compares a line of another
instance of the same container by time, then ordinal.

The viewer relies on the same order: it keeps the last line it received of each container as
that container's newest (`noteNewest`).

A clock set back between two instances can stamp the later one's lines before the earlier
one's last. A reopened tail then starts the later instance past the entry and skips them.
This is true today and does not change.

### Pages

A page resolves its scope on every call and keeps no reader between calls. Its one repeat is
the waiting container in *Today*, which the resolve's rule above ends. `fileOnlyStreams`
already adds each instance once, and a page cursor's entries are per container. Nothing else
of `Fetch` changes in this step.

### The instances only the file holds

`readOnly` still reads them once at open, through the page engine. It reads no instance a
resolved stream leads to, and rule 3 adds only an instance newer than one the tail reads, so
no reader repeats what `readOnly` sent.

### Limits and the view's end

A fill's share of the query limits is counted over the readers that have not ended
(`FollowLimits`). The view ends when no reader runs, none is held, filling or waiting on an
earlier instance, and no container is starting. A view with no reader at all, a workload
with no pods yet, waits for one, as today (`TestATailOfAnEmptyViewWaitsForItsPods`).

## Tasks

Each is a pull request into `wip/tail-by-instance`.

| # | Task | Status | PR |
| --- | --- | --- | --- |
| 1 | Hand out both ids, and each instance once | Planned | |
| 2 | Key the readers by instance | Planned | |
| 3 | Order a container's instances, and remove the `recovering` mode | Planned | |
| 4 | Read the middle instance after two restarts | Planned | |
| 5 | Send saved lines past a stretch the previous log could not serve | Planned | |

1. **Hand out both ids, and each instance once.** *The resolve hands out both ids*. It ends
   the page's repeat on its own.
2. **Key the readers by instance.** The readers map is keyed by row. `kubelet.Log.Previous`
   carries the ask, worked out per request. `recoverPrevious` still runs: `recovering` now
   only says the reader was current when it was made.
3. **Order a container's instances, and remove the `recovering` mode.** The two endings,
   the container's list, the flush between instances, the mark's hand-over, retirement and
   the failure table replace `recoverPrevious`, `recovering`, `restarted`, `fillDone.recovering` and the
   `recovering` cases of `filledGap`. A restart adds a reader, and the old instance's reader
   reads on with a `previous=true` ask. An ended reader lets go of what it held. A reader
   that gives up marks its missed end and is done: the walk past the unread stretch, step 2
   of giving up, is task 5.
4. **Read the middle instance.** Rule 3 of *Which instances a tail reads*, and the row with
   no ask.
5. **Send saved lines past a stretch no read served.** Step 2 of giving up, and the new case
   in `reach`. It applies to a failed read and to retirement alike.

## Acceptance

Tests named here are in `tail_test.go` and `fetch_test.go`. Where a named test builds a
`tracked` or a `fillDone` by hand, its fixture changes with the fields. What it asserts
stays.

**Task 1**

- A container waiting to restart, in a scope with its current and its previous source: a
  page holds one copy of each line, and so do two pages joined by `Next`.
- The same scope counts the container once toward `MaxStreams`, and each source reports its
  own `SourceState`.
- A previous-only workload source's streams carry the id running now.
- The same waiting container, tailed with the previous source first and then with the
  current source first: either way the tail stays open and receives the next instance.
- A waiting container's stream carries an empty id running now and its last id.

**Task 2**

- A view with the current and the previous source of one container, opened after a restart,
  receives each line of the old instance once from a tail.
- The tests of #2681 and #2726 keep what they assert, but for the one below.
- `TestARestartDuringBackoffIsRecoveredBesideAPreviousSource` changes: the old instance's
  lines arrive once, not on both streams.

**Task 3**

- These keep what they assert: `TestRestartDuringBackoff`,
  `TestARestartDuringBackoffReadsALongPreviousLogWhole`,
  `TestPreviousLogFillPropagatesCredentialFailure`,
  `TestPreviousLogFillThatFailsOutOfTheViewIsSpent`,
  `TestAnEmptyPreviousLogOfAnUnreadInstanceIsNoGap`,
  `TestAPreviousLogRotatedUpToAChunkIsAGapBeforeIt` and
  `TestAForwardReadWithNoLineTellsRotation`.
- `TestAFillFromBeforeARecoveryIsThrownAway` keeps what it asserts, renamed for the rule it
  pins: a fill whose reader's ask moved is thrown away.
- #2737's example: the pod leaves the view while the previous log is being read, the answer
  is empty, the pod comes back. The previous log is requested once.
- Order, each with instance A before B: A and B start in the same second; neither has a
  start time; B's row was filed before A's. A's lines arrive first in all three.
- B's line is stamped before A's last and both are ready at once: A's still arrives first.
- B's first line is not sent before A's last, though B's tailer wrote it first.
- A's follow stays open and silent after B starts and writes. After `instanceWait`, B's
  lines arrive, the first with a `Gap` from A's last line sent.
- A was silent for longer than `instanceWait` before it restarted, and its previous log is
  there: A's last lines arrive, then B's, with no `Gap`.
- A previous source's instance A, read to its end while the container waits: B starts, then
  B terminates. A is not requested again and none of its lines is sent again.
- A previous source whose log the cluster denies sends a `stream-skipped` notice. When the
  view sees another generation it is read again from its watermark.
- A previous source that fails with a 503 is read again after its backoff.
- A view with both sources, A previous and B running: A's read is denied, B's lines arrive,
  then B terminates. A is not requested again, and no line of A arrives after B's first.
- A is held for a backoff longer than `instanceWait` when B starts: A's previous log is
  requested at once.
- A, B and C in line, with A slow to end: B is not retired while A is read, and its lines
  arrive before C's.
- A carried reader whose previous log is denied sends no notice and leaves a `Gap`.
- `TestADeniedTailerEndsItsStreamAlone` keeps what it asserts, and so do the tests of a gone
  pod and of a container waiting to start.
- A done reader holds no row: the janitor can take the row of a gone pod while the tail
  runs.
- A late answer changes nothing: a backoff's timer that fires after the restart let its
  reader out, a cancelled fill that ends after its reader was retired, and an old tailer
  that ends after a later instance has sent a line.
- `grep -n 'recovering\|recoverPrevious' tail.go` prints nothing.

**Task 4**

- #2729's example: the tail shows A up to 10:00 and drops; B writes from 10:05 to 10:09; C
  writes at 10:15. B's lines arrive before C's, B's first carries a `Gap` starting at 10:00,
  and C's first carries none.
- The same when B starts while A's previous log is being read and C starts before that read
  ends.

**Task 5**

- #2727's example: the tail shows `app` up to 10:00; another reader saves the 10:30 line; the
  previous log answers 404. The 10:30 line arrives with a `Gap` starting at 10:00, before the
  new instance's lines, which carry none.
- The previous log is requested once.
- A's fill stalls, and another reader has saved a later line of A. After `instanceWait` that
  line arrives with a `Gap` from A's last line sent, then B's lines with none.

**Every task** answers to `TestPagesJoinWithoutLossOrRepeat` and
`TestTheFileKeepsItsInvariant`, and ends on:

```sh
make lint-local-server vet-local-server test-local-server cover-local-server
```

## When it lands

- `local-server/internal/services/logs/CLAUDE.md`, *The service*: a resolve hands out each
  instance once, with both ids. *Tails*: the readers are keyed by instance; the ask is
  worked out per request; a container's instances are sent in restart order; a reader that
  holds up a later one is retired; an asked-for reader fails as a stream does and a carried
  one leaves a gap; a done reader stays done and a stopped one keeps its watermark; once a later instance
  has sent a line no earlier one sends; the
  bullet on `recoverPrevious` goes; the bullet on the instances only
  the file holds no longer says a tail's streams are keyed by `StreamKey`. Raise the guide's
  budget in `.github/ci-config/claude-md-budgets.yml` only if it is needed, and say why in
  the commit.
- `local-server/internal/services/logs/README.md`: a scope reads each instance once; in
  *Tail*, lines are ordered per container, an earlier instance's before a later one's.
- The doc comments of `TailFromCursor`, `cursorTail`, the reader and `streamsOf`.
- A new ADR in `local-server/docs/adr/`: a tail reads by instance and sends a container's
  instances in restart order. It records why `seen` stays one line per container, why order
  comes from the pod's status, and what a restart the mirror has not reported can still
  misfile.
- #2727 closes with task 5. #2737 closes when this spec is accepted.
