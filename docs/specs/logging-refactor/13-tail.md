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
| Syncer | `syncer.go` | A tail's demand: held, not stamped, every second whole. An instance's edge |

## Design

### 1. A tail is a reader that goes on

A page runs one reader per stream until it has its lines. A tail runs the same readers and does
not stop:

- It holds each stream's follow, so new lines keep reaching the file.
- **A reader listens before it reads.** It opens `Store.ListenForStreamChanges` for its row, and
  only then walks. A commit that lands between the two costs one more walk, never a lost line.
- Each reader walks to the live end and stops Waiting. The file's bus wakes it on the next
  commit.
- A tail has no walk, no retry loop and no kubelet read of its own.

**The tail is one loop.** It takes one event at a time: a commit's ping, a demand's answer, a
timer. It shares no state with another goroutine.

### 2. Open

**Either start is one page cursor.**

- With no cursor, the tail builds a first page's cursor from `Since`, or from now.
- With a page's `Next` or `Follow`, it takes that cursor, clears its `Until` and `After` since a
  tail does not stop, and merges in the request's `Seen`, the newer line of a container standing.

**Refused before it opens**: a start that does not go together (`Seen` alone, a `Prev` cursor),
more than 100 containers, a label filter with no nodes to apply it over, a grep that does not
compile, a log file that is closed.

The response echoes the request as it ran, and `ResolvedAt`: the cursor's first page's clock, or
now.

### 3. Catch up

A tail has two parts.

**Part 1: catching up.** The tail reads each instance's lines up to a position fixed for that
instance when the tail opens, as pages, and sends them in time order.

**Part 2: live.** It sends each line past that position as it becomes available.

**The line between the two is drawn in the cluster's own timestamps, one per instance.** When
the tail opens, it asks each instance's syncer for the instance's **edge**: the newest line its
log holds right now (`Syncer.ProbeEdge`). That is one small read, the log's last line.

- **Each edge is an observation, made on its own.** The instances are asked one after another,
  so their edges are fixed at slightly different moments. Nothing takes one snapshot of the
  whole cluster, and nothing needs to: a line is either up to its own instance's edge or past it.
- **Catching up reads each instance from its position up to its edge**, edge included.
- **The follow of each instance starts just past its edge.** What it reads is live.
- **An instance with an empty log has no edge.** It has nothing to catch up on, and its follow
  starts from the log's beginning.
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
- **Nothing is skipped or repeated where the two parts meet.** Catch-up reads up to the edge and
  the follow starts past it.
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

**The edge is proved before it is built on** ([step 2](2-skeleton.md), task 1). Reading a log's
last line gives its timestamp, not its place among lines that share that timestamp, and the
kubelet takes `sinceTime` in whole seconds. So "up to the edge" and "just past the edge" need a
mechanism that puts every line in exactly one of the two parts. This section states what the
mechanism must do. The spike says how, and this section is rewritten to match.

**What is not promised.** An instance whose clock goes backward is outside the guarantees
([step 11](11-previous-runs.md#5-a-clock-that-goes-backward)).

### 4. The live part

- **Each line goes out as it is saved.** Lines of one container are in order. Lines of different
  containers are not sorted against each other.
- **A line is sent once.** A line a page writes below a reader's place is never sent.
- **A backlog is sent in batches**, and a batch is shared: one stream with a long backlog does
  not hold up the others.
- **A gap in a reader's path is demanded like any gap.** The demand runs on its own goroutine, so
  a slow one holds up no other stream. Its answer comes back to the loop as an event.
- **A tail's demand reads every second whole** (`kubelet.FollowLimits`) and is cut only at a
  second's end. Its write is held, not stamped, until the walk returns.
- **`MaxMessageBytes` and `ForModel` cut each message as a page's do.**
- **A hole rides on the next line sent** ([step 11](11-previous-runs.md#4-holes)).
- **A cancelled tail ends clean**, with no `Ended` frame and no error.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **Open.** The start cursor, the refusals, the response. Status: Planned.
2. **Catch up.** Status: Planned.
3. **The live part.** Status: Planned.
4. **A tail's demand.** Held writes and whole seconds, at the syncer. Status: Planned.

## Acceptance cases

**Open**

1. A tail opened with `Seen` and no start is refused. So is one from a `Prev` cursor.
2. A tail of more than 100 containers is refused before any is read.
3. A tail from a page's `Follow` takes the cursor's scope and positions, and ignores its `Until`.
4. The response echoes the request as it ran and its `ResolvedAt`.

**Catch up**

5. A tail opened at 10:00:20 from 10:00:00 sends 10:00:00, 10:00:03, 10:00:05, 10:00:12, and then
   new lines as they arrive.
6. `web-2` writes without a pause while a tail catches up from an hour ago. The tail reaches its
   live part, and sends no line twice.
7. `web-2`'s node clock is an hour behind and it writes without a pause. The tail reaches its
   live part as fast as with a right clock.
8. `web-1`'s node clock is five minutes ahead. Its lines are caught up in time order with the
   rest, up to its edge, and sent once.
9. A catch-up page comes back short because its byte cap ran out, with `web-1` not at its edge.
   The tail reads another page before it goes live.
10. A grep matches one line in an hour of 100 logs. Catching up reads on until every instance
    is at its edge, however short its pages.
11. A line is written between the read of `web-1`'s edge and the start of its follow. It is sent
    once, live.
12. `web-1`'s log is empty when the tail opens. No catch-up read is made for it, and its first
    line is sent live.
13. A tail from a page's `Next` with two pages left sends those lines in time order, then goes
    live.
14. A tail from a page's `Follow` with `Seen`, opened two minutes after the last one ended, sends
    the lines written in between in time order, repeats none, and goes live.
15. `web-1` fails three times while a tail catches up. The tail sends a `stream-excluded` notice
    for `web-1`, the rest of the old lines in time order, and goes live with
    `web-2`.
16. A tail with a grep, from a cursor whose page had padding, sends only the lines that match.
17. `TestTailKeepsItsGuarantees` passes.

**The live part**

18. Two tails of `web-1` open at once. The kubelet sees one follow, and each tail gets every
    line.
19. A page writes lines below a tail's place. The tail sends none of them.
20. A tail that meets a gap sends the gap's lines before the lines past it.
21. A demand for `web-1`'s gap is held open. `web-2`'s lines go on.
22. A tail's walk stamps nothing, and neither does its catching up.
23. A cancelled tail ends with no `Ended` frame and no error.

**The syncer**

24. A tail's demand leaves its chunks unstamped and held until its release is called.
25. A tail's demand reads a second larger than the loud limit whole.

## What still panics

- A mirror event: a pod that joins or leaves (step 14).
- A container with more than one run (step 15).
- A follow that reports a failure, and every ending but a cancel (step 16).
