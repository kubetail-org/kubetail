# Step 13: The tail

Step 13 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user opens a log and watches lines stream in. `LogsWatch` does the same for
the model.

`Service.TailFromCursor` opens, sends the lines stamped before it opened in time order, and then
sends each new line as it is saved. This step builds a tail over a view that does not change and
containers that do not fail. Steps 14 to 16 add the rest.

Every example uses two containers:

| Container | Lines at |
| --- | --- |
| `web-1` | 10:00:00, 10:00:05 |
| `web-2` | 10:00:03, 10:00:12 |

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Tail | `tail.go` | Open, the start cursor, catching up, the loop, sending |
| Reader | `reader.go` | A reader a tail keeps: it wakes on a commit and walks on |
| Tail | `view.go` | Opening the watches. Their frames wait for step 14 |
| Syncer | `syncer.go` | A tail's demand: every second whole. An instance's edge |

## Design

### 1. A tail is a reader that goes on

A page runs one reader per stream until it has its lines. A tail runs the same readers and does
not stop:

- It holds each stream's follow, so new lines keep reaching the file.
- **A reader listens before it reads.** It opens `Store.ListenForStreamChanges` for its row, and
  only then walks. A commit that lands between the two costs one more walk, never a lost line.
- Each reader walks to the live end and stops Live. The file's bus wakes it on the next
  commit.
- A tail has no walk, no retry loop and no kubelet read of its own.

**The tail is one loop.** It takes one event at a time: a commit's ping, a demand's answer, a
timer. It shares no state with another goroutine.

### 2. Open

**Either start is one page cursor.**

- With no cursor, the tail builds a first page's cursor from `Since`, or from now.
- With a page's `Next` or `Follow`, it takes that cursor, drops its `Until` and its padding since
  a tail does not stop, and merges in the request's `Seen`, the newer line of a container
  standing.

**Refused before it opens**: a start that does not go together (`Seen` alone, a `Prev` cursor),
more than 100 containers, a label filter with no nodes to apply it over, a grep that does not
compile, a log file that is closed.

The response echoes the request as it ran, and `ResolvedAt`: the cursor's first page's clock, or
now.

**A resumed tail is a tail from the same start with `Seen`**, and needs nothing of its own.

- A `Seen` entry older than the start still applies: its instance reads past that line. A page
  reads such an entry from the window's edge (step 10), and a tail does not.
- A tail from now resumes with its `ResolvedAt` as `Since`. That is approximate for an instance
  that sent nothing: the first tail read it from its edge, which the caller does not hold.
- **A tail takes `Seen` beside a cursor whose window has a counted `After`**, which a page
  refuses ([step 10](10-padding-and-seen.md)). The tail drops the padding before it checks
  `Seen`, so every tail it opens can be resumed.

### 3. Catch up

A tail has two parts.

**Part 1: catching up.** The tail reads each instance's lines up to a position fixed for that
instance when the tail opens, as pages, and sends them in time order.

**Part 2: live.** It sends each line past that position as it becomes available.

**The line between the two is drawn in the cluster's own timestamps, one per instance.** When
the tail opens, it asks each instance's syncer for the instance's **edge**: the newest finished
line its log holds right now (`Handle.ProbeEdge`). The edge is that line's position, not its
timestamp alone, found in small reads ([step 2](2-skeleton.md#8-continuity)): `tailLines` gives
the newest finished line's timestamp T, and a read from the second before T's up to T numbers
T's lines. The edge is the last line it returns. A message still being written is live.
When the read returns no line, the edge is the moment T alone: the newest message was written
over more than a second, or the log rotated between the two reads.

- **Each edge is an observation, made on its own.** The instances are asked one after another,
  so their edges are fixed at slightly different moments. Nothing takes one snapshot of the
  whole cluster, and nothing needs to: a line is either up to its own instance's edge or past it.
- **Catching up reads each instance from its position up to its edge**, edge included. An edge
  that is a moment alone is not included: catching up reads up to just before T, and the live
  part takes every line from T on.
- **The follow of each instance starts at the later of its edge and the newest saved line**: its
  GET goes from that place's second (`sinceTime`) and joins that place. The edge stays the
  tail's delivery boundary: the tail sends every line past the edge live, and none up to it. A
  line stamped with the edge's time after the probe lies past it by its ordinal.
- **A follow that does not join has lost continuity.** A rotation took the line from the
  cluster, or moved it to another ordinal, before the follow opened. The follow then cannot tell
  which lines at that timestamp were delivered, so it saves them all and the tail sends them,
  the first with a hole (G21, G47).
- **A follow past an edge that is a moment alone cannot join it.** Its first live line always
  carries a hole, with or without a rotation (G21, G37). The tail gives the instance's reader
  that hole when it starts it, and the first line that passes the grep carries it.
- **An instance with an empty log has no edge.** It has nothing to catch up on, and its follow
  starts from the log's beginning. Its reader stands where catching up left it, its place in the
  cursor or the window's start, or on a tail from now past the newest line the file holds of
  it, so the live part sends no line the file holds before it. Any
  other reader stands at the later of its edge and that place, so a tail never sends a line
  stamped before `Since`.
- **The desktop's clock plays no part.** A node whose clock is an hour ahead or an hour behind
  changes nothing: its instance's edge is in its own time.

In the code this is `Fetch`'s page, run over the tail's start cursor, with a far bound per
instance in place of the window's one `Until`.

| The tail starts from | Catching up |
| --- | --- |
| Now | None. Each follow starts past its edge |
| `Since` in the past | From `Since` to each edge |
| A page's `Next` | From the cursor's positions to each edge |
| A page's `Follow`, with or without `Seen` | From the cursor's positions to each edge. Usually a few lines or none |

**When catching up is complete.** A page says, for each instance, how its reader stopped. An
instance is caught up when its reader reached its edge, or its log's end, or it was excluded.
Catching up is complete when every instance is.

- **A short page proves nothing.** A page can be short because its bytes ran out, its download
  budget ran out, or a grep matched little. Its readers then stopped Cut or Full, not at their
  edges, and the tail asks for the next page.
- **Catching up always ends.** Each edge is fixed when the tail opens and each page moves every
  instance on ([step 9](9-limits.md#2-a-cut)). A container that writes without a pause, on a
  node whose clock is behind, cannot move its edge.
- **Nothing is skipped or repeated where the two parts meet.** Catch-up reads up to the edge and,
  joined, the follow sends only what lies past it. A rotation between the probe and the follow
  is a hole, with the lines at the edge's timestamp sent again, never a silent loss.
- **An instance that joins the view later** ([step 14](14-the-view-moves.md)) gets its own edge
  when it joins. It catches up alone and then goes live, while the others stay live.
- **A failure while catching up is a page's failure.** After a page's tries the instance is
  excluded, the tail says so, and catching up goes on with the others. The live part starts no
  reader for it.
- **A failed read of an edge is a failed read**: tried again, then the instance is excluded.
- **A tail opens with the view's exclusions**, from its cursor and from `TailRequest.Excluded`.
- **The grep applies to every line a tail sends, padding included.** A page shows its padding
  whatever the grep says. A tail does not.
- **Catching up stamps nothing**, as a tail's own walk stamps nothing.
- **Nothing in the frames marks where catching up ends.**

**What is not promised.** An instance whose clock goes backward is outside the guarantees
([step 11](11-previous-instances.md#5-a-clock-that-goes-backward)). A rotation between two lines
with one timestamp can lose one of them (G48).

### 4. The live part

- **Each line goes out as it is saved.** Lines of one container are in order. Lines of different
  containers are not sorted against each other.
- **A line is sent once.** A line a page writes below a reader's place is never sent.
- **A backlog is sent in batches**, and a batch is shared: one stream with a long backlog does
  not hold up the others.
- **A gap in a reader's path is demanded like any gap.** The demand runs on its own goroutine, so
  a slow one holds up no other stream. Its answer comes back to the loop as an event.
- **A tail's demand reads every second whole** (`kubelet.FollowLimits`) and is cut only at a
  second's end. Each live demand reads under limits of its own, as a page's does. Its write is
  held, not stamped, until the walk returns.
- **`MaxMessageBytes` and `ForModel` cut each message as a page's do.**
- **A hole rides on the next line sent** ([step 11](11-previous-instances.md#4-holes)).
- **A caller that stops taking frames delays only its own tail.** Its readers stop walking, and
  nothing else waits for them: other tails, pages and the follow go on. The lines wait in the
  file, held within its budget ([step 17](17-lifetime.md#1-sharing)). Past it they may be evicted,
  and the reader's next walk demands them again, or crosses a lost gap and marks the hole.
- **A hole with no later line to ride on is a `stream-skipped` notice**, sent before the tail
  ends.
- **A line whose delivery cannot be established is sent**, with a hole on it (G47).
- **A cancelled tail ends clean**, with no `Ended` frame and no error.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **Open.** The start cursor, the refusals, the response. Status: Done.

   - `tailStartCursor` builds the start: a first page's cursor from `Since`, or from now with
     no `Since` echoed, or the decoded cursor with its `Until`, both paddings and their counts
     dropped. An instance with no position starts at the window's `Since` (G39). `Seen` merges
     in with no window check (`mergeSeen`, which a page's `withSeen` shares), so an entry older
     than the start positions its instance. `TailRequest.Excluded` is new, decoded and merged
     with the cursor's as a page's. The viewer sends it from step 16.
   - Refused before anything is read: a cursor beside `Since` or a scope, and `Seen` with no
     start, as `conflicting-parameters`; a `Prev`, with `Seen` or without, as `cursor-invalid`;
     a negative message cap as `bad-page`; a grep, a scope, a `Seen` entry or an exclusion a
     page would refuse. The resolve refuses more than 100 containers, `TailFromCursor` a label
     filter with no nodes before it claims the cluster, and the registry a closed log file.
   - The echoed request has the cursor's scope on a cursor start and the message cap filled.
   - `close` gives back the claim, so a tail that does not open holds nothing.
   - Cases 1 to 4 are tested at `tailStartCursor` and through `TailFromCursor`'s refusals; its
     response needs the open that task 2 builds. Cases 5 to 7 send lines: task 2 tests 6 and
     7, and task 3 tests 5, which needs the live part.
2. **Catch up.** Moves the edge cases of `kubelet/continuity_test.go` onto `Handle.ProbeEdge` and
   the tail, and deletes the file. Status: Done.

   - `tail.open` opens the mirror's watches (`tail.watch`: the pods, each workload kind, the
     nodes where a filter names a label; their frames wait for step 14), then files each
     instance's row, takes its handle (task 4 gives it its limits) and probes its edge. It
     probes no instance the start excludes. `close` gives back the handles, the watches and
     the claim, though `open` fails. `run` catches up, then panics until task 3.
   - The probe's GETs are `kubelet.ProbeEdge`, over the reader's own GET, so each keeps the
     caller's `AnswerWait` and `StallWait`. `Handle.ProbeEdge` locates the instance, tries a
     transient failure again under the caller's `Tries`, and turns the line into a position:
     a moment edge's `At` is the place before the moment.
   - `tail.probe` excludes an instance whose probe failed after its tries: `denied` where the
     cluster refused it, else `read-failed`. That takes in a pod that is gone, a container
     that has not started and an instance no request serves, until steps 15 and 16 build
     their endings. A fatal failure fails the tail. Catching up names each such exclusion
     first.
   - `tail.catchUp` runs `pageQuery` pages over the start cursor. Each page reads each
     instance still behind over the tail's handle, with the instance's edge as its far bound
     and the grep alone as its keep. An instance is caught up when its reader stopped
     `Far` or `End` with every line it read on the page. A reader stopped `Replaced` panics
     until step 15.
   - A reader that stops `Live` is short of its edge: a follow another tail started has yet
     to save lines that may sort before another instance's. The page is then not sent, and
     is read again after a commit on that reader's row. A reader whose stop excludes its
     instance is not asked again: its result is kept for the page's next read. After
     `edgeWait` with no commit the page is sent as it is, and the reader is caught up where
     the follow stands (`tailReader.short`): it stands there, not at its edge, and the live
     part sends what the follow saves later.
   - An instance that is caught up owes every hole its reader passed, one past the page's
     cut too.
   - `Handle.ProbeEdge` locates the instance again after its GETs, and probes again when
     the log moved between them.
   - Once caught up, each reader stands at its edge (`standAtEdge`): at the edge's line, or
     before a moment, owing its first live line a hole over the moment; with no edge, where
     catching up left it, its place in the cursor or the window's start; and at that place
     when it is past the edge. It still owes a hole catching up crossed and gave to no line.
     A tail from now catches up nothing, and each reader stands at its edge, in its node's
     own time, or with no edge past the newest line the file held of it before its probe,
     at the log's beginning where it held none: a clock behind the desktop's holds back no
     line.
   - The edge cases are `kubelet/probe_test.go` (every GET of the probe) and
     `logsync/edge_test.go` (the probe, a demand up to the edge and the follow from it). The
     cases where a rest opens with a timestamp are in `kubelet/read_test.go`. Tail tests over
     an opened tail cover cases 8, 12, 13, 15 and 18, and through `TailFromCursor` 6, 7 and
     16. Cases 5, 9 to 11, 14 at the tail, 17, 19 and 20 need the live part.
3. **The live part.** Status: Done.

   - `tail.live` runs it over the readers that open and catching up leave in
     `tail.containers`. `run` is `catchUp`, then `tail.startFollows`, then `live`.
   - The handover: `standAtEdge` leaves each reader ready to walk, with no far bound, so the
     edge ends catching up and not the reader. `tail.startFollows` then holds each reading
     instance's follow from its edge (`Handle.Follow`), or from the log's beginning with
     none, so a tail's own follow never runs while it catches up. `live` listens on every
     reading reader, whether it has a walk to make at once or not.
   - Each reader listens to its row before its first walk. A walk (`reader.walkOn`) sends up
     to `tail.batch` lines and reads up to `tail.batchBytes` of the file, kept or not, so a
     grep that matches little bounds a turn too. Each line read spends `lineCost` besides its
     message, so empty lines bound it as well. A reader with more goes to the back of the
     queue.
   - A reader at the live end wakes on its row's next commit, or on its follow reading from
     a new place (`Following.ReadReplaced`): the follow leaves the lines before it to a
     demand and may commit nothing. A listen the log file closed fails the tail.
   - A gap's demand runs on its own goroutine (`tail.demand`) and its answer comes back to
     the loop (`tail.answered`). Covered and Cut walk again. Live waits for the row's next
     commit, or walks at once where one came while the demand ran.
   - A demand at the place where the last one ended Covered or Cut is sent once more, as a
     page's is. A third fails the tail.
   - A reader that reaches its instance's end is done, and a hole it owes is a
     `stream-skipped` notice.
   - `live` cancels and waits for its goroutines and closes its listens, so `tail.close` has
     only the follows, the handles, the watches and the claim to release. Each live reader
     goes through the service's `covering`, as a page's does, a seam for tests alone.
   - A restart (step 15) and a failed or ended demand (step 16) still panic.
   - Cases 22 to 28 and 30 run over a hand-built tail, and 21 and 27 over the registry's
     follow. Case 29's ending waits for step 16; its notice is tested at the reader's end.
     Through `TailFromCursor`: cases 5, 8 to 11, 14, 17, 19, 21, 25 and 26, and
     `TestTailKeepsItsGuarantees` (case 20), over seeded worlds whose containers neither
     restart nor fail.
4. **A tail's demand.** Held writes and whole seconds, at the syncer. Status: Done.
   `logsync.Caller.DemandLimits` builds each demand's limits, which its tries share. A tail
   sets it to `tail.demandLimits` where `open` takes its handles: one set of limits for the
   handle would be spent after its first demands. The limits are `kubelet.FollowLimits`.
   Catching up, an instance's demands of one page spend one set, a share of a query among
   the instances behind that demand on the page. Live, each demand has its own, a share
   among the instances still read. Catching up reads over the tail's handles, and takes
   none of its own a page. A page keeps one `Caller.Limits` for all its demands. Every
   caller's writes are held and unstamped.

## Acceptance cases

**Open**

1. A tail opened with `Seen` and no start is refused. So is one from a `Prev` cursor. (G36)
2. A tail of more than 100 containers is refused before any is read. (G34, G36)
3. A tail from a page's `Follow` takes the cursor's scope and positions, and ignores its `Until`.
   (G36)
4. The response echoes the request as it ran and its `ResolvedAt`. (G36)
5. `web-1`'s node clock is five minutes behind. A tail from now sends one of its lines and
   drops. A tail opened with the first's `ResolvedAt` as `Since` and that line as `Seen` sends
   `web-1`'s next line. (G43)
6. A tail from a `Follow` whose window has a counted `After` sends lines and drops. A tail from
   the same cursor with `Seen` is not refused, and sends the next line. (G36, G43)
7. A tail drops while it catches up, after a line of `web-1`'s instance B and before any of
   instance A, whose lines are stamped later. A tail opened from the same start with B's line as
   `Seen` sends A's lines. (G14, G43)

**Catch up**

8. A tail opened at 10:00:20 from 10:00:00 sends 10:00:00, 10:00:03, 10:00:05, 10:00:12, and then
   new lines as they arrive. (G37)
9. `web-2` writes without a pause while a tail catches up from an hour ago. The tail reaches its
   live part, and sends no line twice. (G37, G38)
10. `web-2`'s node clock is an hour behind and it writes without a pause. The tail reaches its
   live part as fast as with a right clock. (G37)
11. `web-1`'s node clock is five minutes ahead. Its lines are caught up in time order with the
   rest, up to its edge, and sent once. (G13, G37)
12. A catch-up page comes back short because its byte cap ran out, with `web-1` not at its edge.
   The tail reads another page before it goes live. (G37)
13. A grep matches one line in an hour of 100 logs. Catching up reads on until every instance
    is at its edge, however short its pages. (G37)
14. A line is written between the read of `web-1`'s edge and the start of its follow. It is sent
    once, live. (G37, G38)
15. `web-1`'s log is empty when the tail opens. No catch-up read is made for it, and its first
    line is sent live. (G37)
16. A tail from a page's `Next` with two pages left sends those lines in time order, then goes
    live. (G37)
17. A tail from a page's `Follow` with `Seen`, opened two minutes after the last one ended, sends
    the lines written in between in time order, repeats none, and goes live. (G43)
18. `web-1` fails three times while a tail catches up. The tail sends a `stream-excluded` notice
    for `web-1`, the rest of the old lines in time order, and goes live with
    `web-2`. (G40)
19. A tail with a grep, from a cursor whose page had padding, sends only the lines that match. (G38)
20. `TestTailKeepsItsGuarantees` passes. (G15, G37)

**The live part**

21. Two tails of `web-1` open at once. The kubelet sees one follow, and each tail gets every
    line. (G38)
22. A page writes lines below a tail's place. The tail sends none of them. (G38)
23. A tail that meets a gap sends the gap's lines before the lines past it. (G15)
24. A demand for `web-1`'s gap is held open. `web-2`'s lines go on. (G15)
25. A tail's walk stamps nothing, and neither does its catching up.
26. A cancelled tail ends with no `Ended` frame and no error. (G42)
27. One tail's caller stops taking frames. A second tail of the same container gets every line
    with no delay, and the follow keeps saving. (G46)
28. The caller takes frames again after the file evicted held lines and the node rotated them
    away. It gets the lines still readable, and a hole on the first line past the loss. (G46)
29. The same, with a container that then finished: no later line comes, and the tail sends a
    `stream-skipped` notice for the loss before it ends. (G21, G46)
30. The file evicted a reader's last saved lines and the node rotated the log. The reader sends
    the first line the kubelet still holds, with a hole, though the caller may already have it.
    (G47)

**The syncer**

31. A tail's demand leaves its chunks unstamped and held until `Handle.Walked` is called.
32. A tail's demand reads a second larger than the loud limit whole.

**The edge**

The cases of `kubelet/continuity_test.go` move here, onto `Handle.ProbeEdge`. Every GET the probe
makes is held to the same list.

33. Each GET of the probe that fails before its body, fails part way, ends in a late failure,
    or is cancelled fails the probe. None reads as an empty log or an older edge. (G22, G37)
34. Each GET of the probe meets a rotation, a message over 16 KiB split across it, a message
    still being written, and a message whose text opens with a timestamp. Each line is sent
    once, or the loss is one the contract names. (G37, G38, G48 to G51)
35. Two finished lines and a message still being written share one timestamp. The edge is the
    last finished line, and the message is sent live once it is finished. (G37, G38)

## What still panics

- A mirror event: a pod that joins or leaves (step 14).
- A container with more than one instance (step 15).
- A follow that reports a failure, and every ending but a cancel (step 16).

A follow ends with its last holder, whatever `TailGrace`, until
[step 17](17-lifetime.md#2-the-grace) keeps the grace.
