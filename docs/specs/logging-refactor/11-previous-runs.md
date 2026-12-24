# Step 11: Previous runs

Step 11 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user opens the logs of a pod that crashed and restarted. They see the crashed
run's last lines, then the new run's, and a mark where part of a log was lost.

A container that restarts has more than one **run**. This step makes a page right about them:
which runs a view reads, what happens when a restart lands in the middle of a read, and what a
page shows when a node has thrown part of a log away.

The kubelet makes this hard. Its log endpoint names no run. It serves "the current log" and "the
previous log", and which run that is can change between two requests.

Every example uses one container, `web-1`, that ran A, then B, and runs C now.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Fetch | `fetch.go` | Which runs a view reads. The notice for a previous log. A run the page is past |
| Reader | `reader.go` | Crossing a lost gap |
| Reader | `holes.go` | The hole a record carries |
| Syncer | `syncer.go` | `Serves` before every write. The stop at a restart |
| Syncer | `forward.go`, `backward.go` | A rotated log: the at-beginning chunk that links to nothing |

## Design

### 1. Which runs a view reads

- **A view reads each container's previous run and its current one**, of the pods the mirror
  holds. With `Previous`, the previous alone.
- **It reads no older run and no deleted pod**, though the file may hold some of them. An older
  run can have a hole nobody could see.
- **A run read as the current one and, after a restart, as the previous one is one row** with one
  copy of each line.
- **A pod of a deleted pod's name with another UID is another pod.**
- **A cursor whose last line is of a run no longer read** goes on with the runs in scope now.
- **A record's `Previous`** says whether a plain request would serve its run, as of the resolve
  the line was read under.

Example: a page of `web-1` has B's and C's lines. It has no line of A.

### 2. A restart in the middle of a read

- **`Serves` is asked before every write.** A run the mirror no longer shows writes nothing. The
  read stops, and what was written before it stays.
- **A backward read stops at a restart between two windows**, after the window's write.
- **A restart one read of a first page finds runs both its reads again.**
- **A restart the mirror reports late** files the new run's first lines under the old run. Once
  the old run's finish time is known, the trim cuts the old run at the end of that second, and
  `dropUnproven` drops the chunks that start in it. `logstore` already does both. The page that
  first learns of the restart trims, then reads both runs.
- **A line the new run wrote in the second the old run finished in** arrives once, under its own
  run.

### 3. A rotated log

A node keeps only so much of a log. What it throws away cannot be read again.

- **A forward read that went on from a saved line, and whose GET began past that line's second,**
  proves the line is gone. It writes a chunk marked at-beginning, linked to nothing.
- **A backward read that reaches the kubelet's first line above the chunk below its gap** does
  the same.
- **A read that reaches a log's beginning never links.** The stretch below is a **lost gap**.
- **A finished run read to its last line** marks its newest chunk at-end. No page reads past it
  again.

Example: the file holds 10:00:00 to 10:00:09. The node rotates the log, and the kubelet now
serves from 10:00:40. A demand going newer from 10:00:09 gets 10:00:40 first. The file then holds
two spans with a lost gap between them.

### 4. Holes

A **hole** is a stretch of a container's log that nobody can read any more. The file records it
as a lost gap.

- **A reader crosses a lost gap** as it crosses a link, with no demand.
- **A record carries the hole before it** (`Record.Gap`): every lost gap between it and the line
  of its stream before it that the caller was given.
- **A hole between two lines goes to the later one**, whichever way the walk reads.
- **A reader's first line looks back** past where the reader started, for a hole just before it.
  The look reads at most `Retention.LookBytes`, and stops at a live gap.
- **A hole the grep hides rides on the next line that passes.**

### 5. A clock that goes backward

Inside one instance, a line can be stamped before the line above it in the log: the node's clock
was set back. The engine assumes this does not happen
([the README](README.md#6-one-order-in-the-file)). When it does:

- **The lines are saved and shown by timestamp**, by a page and by a tail.
- **A line stamped behind a place a read has passed can be missed.** A reload reads the instance
  from its start and shows it.
- **Nothing detects it or tells the user.** Supporting it is a
  [next step](next-steps.md#4-a-clock-that-goes-backward).

This step builds nothing for it. This is not skew between nodes, which loses nothing
([the guarantees](README.md#two-kinds-of-wrong-clock)).

### 6. A previous log the cluster no longer serves

After two restarts the node has removed B's log, or the kubelet answers an error for it.

- **The page serves what the file holds of B**, and names it in a `stream-skipped` notice. This
  is an answer, not a failure: a retry will not bring the log back.
- **A previous log that breaks off after some lines were read** is named on the page that read
  them.
- **A page that is past a previous run ignores its failure.** A run that finished before the
  page's start has nothing for the page. A 503 on its log is no news, and it excludes
  nothing.
- **A view of a previous run alone that the user may not read is `unauthorized`.**

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **Which runs a view reads.** Status: Planned.
2. **A previous log the cluster no longer serves.** Status: Planned.
3. **Lost gaps and holes**, in the reader. Status: Planned.
4. **`Serves`, the stop at a restart, and a rotated log**, in the syncer. Status: Planned.

## Acceptance cases

**The page**

1. A page shows B's and C's lines and none of A's, though the file holds some of A.
2. With `Previous`, a page shows B's lines alone.
3. A deleted pod's lines are on no page, though the file holds them.
4. `web-1` restarts between two pages. The second page shows each line once, and B's lines are
   marked previous.
5. B's log is gone from the node, and the file holds half of it. The page shows that half and
   C's lines, with a notice that names `web-1`'s previous log.
6. A page from a moment after B finished ignores a 503 on B's log.
7. A view of 100 containers, one of them restarted, pages through all 101 runs.
8. `TestTheFileKeepsItsInvariant` passes with rotations and restarts.

**The reader**

9. Over 10:00:00 to 10:00:09, a lost gap and 10:00:40 on, the record for 10:00:40 carries a gap
   from 10:00:09 to 10:00:40, read either way.
10. A reader that starts at 10:00:40 carries the same gap on its first line.
11. Under a test that rejects 10:00:40, the gap is on 10:00:41.
12. A look back that runs out of bytes, or meets a live gap, returns what it found and stops.

**The syncer**

13. `Serves` turns false between two batches: the first is saved, the second is not, and the
    demand ends Ended.
14. The file holds up to 10:00:09 and the kubelet now serves from 10:00:40: a demand going newer
    leaves a lost gap between 10:00:09 and 10:00:40.
15. A finished run read to its last line has its newest chunk at-end. A second demand past it
    sends no request.
16. A line the new run wrote in the second the old run finished in, filed under the old run, is
    gone from the old run after the trim and present once under the new.

17. `TestChangingHistoryIsReported` passes with rotations and restarts.

## What still panics

- A tail's readers in restart order (step 15).
