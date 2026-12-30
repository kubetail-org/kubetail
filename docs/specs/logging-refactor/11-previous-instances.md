# Step 11: Previous instances

Step 11 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user opens the logs of a pod that crashed and restarted. They see the crashed
instance's last lines, then the new instance's, and a mark where part of a log was lost.

A container that restarts has more than one **instance**. This step makes a page right about them:
which instances a view reads, what happens when a restart lands in the middle of a read, and what a
page shows when a node has thrown part of a log away.

The kubelet makes this hard. Its log endpoint names no instance. It serves "the current log" and
"the previous log", and which instance that is can change between two requests.

Every example uses one container, `web-1`, that ran A, then B, and runs C now.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Fetch | `fetch.go` | Which instances a view reads. The notice for a previous log. An instance the page is past |
| Reader | `reader.go` | Crossing a lost gap |
| Reader | `holes.go` | The hole a record carries |
| Webview | `apps/desktop/src/lib/log-viewer/lines.ts` | A line given again in a held line's place |
| `logstore` | `fill.go` | The write that replaces a timestamp, and its mark on the chunk |
| Syncer | `syncer.go` | A log that moved between the two locates. The stop at a restart |
| Syncer | `forward.go`, `backward.go` | A rotated log: the at-beginning chunk that links to nothing |

## Design

### 1. Which instances a view reads

- **A view reads each container's previous instance and its current one**, of the pods the mirror
  holds. With `Previous`, the previous alone.
- **It reads no older instance and no deleted pod**, though the file may hold some of them. An older
  instance can have a hole nobody could see.
- **An instance read as the current one and, after a restart, as the previous one is one row** with
  one copy of each line.
- **A pod of a deleted pod's name with another UID is another pod.**
- **A cursor whose last line is of an instance no longer read** goes on with the instances in scope
  now.
- **A record's `Previous`** says whether a plain request would serve its instance, as of the resolve
  the line was read under.

Example: a page of `web-1` has B's and C's lines. It has no line of A.

### 2. A restart in the middle of a read

- **The syncer checks the mirror before every GET and every write.** A read whose instance the
  mirror no longer shows where the GET asked for it writes nothing. The read stops, and what was
  written before it stays. The demand ends Replaced, not Ended, and the page is cut at what was
  written, so the next page resolves both instances.
- **A backward read stops at a restart between two windows**, after the window's write.
- **A first page is cut the same way.**
- **A restart before a read's first write leaves no edge.** The page is cut at that reader's
  start, and hands on a cursor that is not the one it was given.
- **A restart before the read cuts nothing, and still moves the view.** The syncer locates the
  old instance as the previous one and reads it to its end. The new instance has no reader. So
  a page resolves again after its reads, and hands on a cursor when the instances changed.
- **A write checks the restart again inside its transaction.** A page's batch can commit after
  another page filed the restart and dropped the unproven chunks. `logstore` then refuses the
  fill, as the follow's writer already does, and the demand ends Replaced.
- **A restart the mirror reports late** files the new instance's first lines under the old instance.
  Once the old instance's finish time is known, the trim cuts the old instance at the end of that
  second, and `dropUnproven` drops the chunks that start in it. `logstore` already does both. The
  page that first learns of the restart trims, then reads both instances.
- **A line the new instance wrote in the second the old instance finished in** arrives once, under
  its own instance.
- **A restart can drop a span a demand holds.** A demand whose gap another read filled holds that
  span until its caller walks, but a hold keeps chunks from the janitor alone: `dropUnproven`
  still drops them. The caller's next walk meets the gap again, and sends its demand once more,
  which reads the previous log or ends Replaced. Only a second demand that moves the reader
  nowhere is `errNoProgress`.

### 3. A rotated log

A node keeps only so much of a log. What it throws away cannot be read again.

- **A forward read that went on from a saved line, and whose GET began past that line's
  timestamp,** proves the line is gone. It writes a chunk marked at-beginning, linked to nothing.
- **A backward read that reaches the kubelet's first line above the chunk below its gap** does
  the same. One that finds no line down to that chunk reads newer from its last line, up to where
  it started: a first line there is marked the same way, and with none the range is proved lost.
  It reads nothing past where it started, which a closed window's bound can be.
- **A read that reaches a log's beginning never links.** The stretch below is a **lost gap**.
- **A read that does not join writes over the file.** A rotation inside a timestamp can move
  another line to a saved line's position. The read writes what it returned at that timestamp
  over what the file holds at those positions, and drops the old chunk's link there. A plain
  write keeps the line stored first at a position (`INSERT OR IGNORE`), so this step adds a
  `logstore` write that replaces. It replaces every line the file holds at that
  timestamp, and marks its chunk as replaced. A reader that went on from one of those lines
  finds the mark and no longer finds its line, by position and checksum. It gives the
  timestamp's lines again, and the oldest carries a hole (G47).
- **The mark is what tells a replacement from an eviction.** A replacement can hold fewer lines
  than the timestamp had, so the reader's position may lie past its last line, as it would
  after an eviction.
- **A page that gave a timestamp again goes on from those lines.** The position it came with
  names a line that is gone, so the rule that a position is never loosened does not hold it.
- **The viewer keeps a line given again.** It drops a record whose line cursor it already holds
  (`Lines.fresh`), and a replacement can reuse held cursors. A record that carries a hole is
  never dropped: it takes the held line's place, and so does each other record of its instance at
  its timestamp on that page. Nothing is remembered across pages: where a page boundary splits
  the timestamp, its lines on the other page keep their held versions until the view is read
  again.
- **A finished instance read to its last line** marks its newest chunk at-end. No page reads past it
  again.

Example: the file holds 10:00:00 to 10:00:09. The node rotates the log, and the kubelet now
serves from 10:00:40. A demand going newer from 10:00:09 gets 10:00:40 first. The file then holds
two spans with a lost gap between them.

### 4. Holes

A **hole** is a stretch of a container's log that nobody can read any more. The file records it
as a lost gap.

- **A reader crosses a lost gap** as it crosses a link, with no demand. A lost gap with no span
  past it ends the reader, which step 6 built.
- **A record carries the hole before it** (`Record.Gap`): every lost gap between it and the line
  of its stream before it that the caller was given.
- **A hole between two lines goes to the later one**, whichever way the walk reads.
- **A reader's first line looks back** past where the reader started, for a hole just before it.
  The look reads at most `Retention.LookBytes`, and stops at a live gap.
- **A hole the grep hides rides on the next line that passes.** With none before the window's
  end, the page that reaches the end names the instance in a `stream-skipped` notice. Until
  then the hole travels: a reader's result reports it, and the cursor keeps it for the next page.

### 5. A clock that goes backward

Inside one instance, a line can be stamped before the line above it in the log: the node's clock
was set back. The engine assumes this does not happen
([the README](README.md#6-one-order-in-the-file)). When it does:

- **The lines are saved and shown by timestamp**, by a page and by a tail.
- **A line stamped behind a place a read has passed can be missed.** A reload reads the instance
  from its start and shows it.
- **Nothing detects it or tells the user.** Supporting it is a
  [next step](next-steps.md#4-a-clock-that-goes-backward).

This step builds nothing for it. This is not skew between nodes, which loses nothing ([the
contract](../../../local-server/internal/services/logs/README.md#order), guarantees 13 and 17).

### 6. A previous log the cluster no longer serves

After two restarts the node has removed B's log, or the kubelet answers an error for it.

- **The page serves what the file holds of B**, and names it in a `stream-skipped` notice. This
  is an answer, not a failure: a retry will not bring the log back.
- **A previous log that breaks off after some lines were read** is named on the page that read
  them.
- **A page that is past a previous instance ignores its failure.** An instance that finished before
  the page's start has nothing for the page. A 503 on its log is no news, and it excludes nothing.
- **A view of a previous instance alone that the user may not read is `unauthorized`.**

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`. What tasks 2 and 4 say
of a first page's own read of its padding, and of `padding-short`, is withdrawn
([step 10](10-padding-and-seen.md)): one read takes the range and its padding.

1. **Which instances a view reads.** Status: Done.

   - The resolve and the page engine already read each container's previous and current
     instance, of the pods the mirror holds. The task adds no product code: it pins them.
   - Service tests cover acceptance cases 1 to 4 and 7.
   - A cursor whose last line is of an instance a second restart made older goes on with the
     previous instance past that line, and with the new instance from its first line. The new
     instance's lines behind the cursor are late lines (G12).
   - The seeded tests generate restarts (`features.restarts`): a container that restarted once
     or twice, one waiting to start again, a source of the previous instance alone, and a
     deleted pod of a name of its own or of a living pod's. They are drawn from a random
     stream of their own, so a seed makes the world it made before but for them.
   - `servicePager` serves each container's last two instances, and files the lines of every
     instance the view does not read. A generated request excludes only instances the view
     reads.
   - `TestTheFileKeepsItsInvariant` runs with restarts. Rotations come with task 4.
2. **A previous log the cluster no longer serves.** Status: Done.

   - A previous log whose answer `FailureKind` reads as ended, a late failure included, ends
     its demand Ended as `stream-skipped`, in one try.
   - The reader then sends no other demand: it walks on over what the file holds, every gap
     lost, and its result says where the log broke off.
   - The page that shows a line the reader read past that place names the instance, and so
     does one that shows every line of a reader that read to its end. A first page whose
     padding read met the log names it too.
   - The cursor keeps no mark, so a later page whose reader meets the log's end again, with no
     line of the instance left to show, names it again.
   - A reader whose instance is past the page (`pageQuery.past`) ends at End with no cause
     wherever a demand ends Ended or Failed: going newer, the instance finished before the
     reader's start or a place the pages passed of a later instance the request's `Seen`
     does not name; going older, before the far bound. Its unserved log is walked over the
     file all the same, and named in no notice. It counts toward no refusal: a view whose
     other instances are all excluded is refused, and one of past instances alone is an
     empty page. A first page is past an instance only where its range's read and its
     padding's both are.
   - Service tests cover acceptance cases 5 and 6, a log that breaks off after lines, pages
     going older, a padding, and a view of the previous instance alone that the user may not
     read.
   - A gap with lines on both sides, which the walk then meets, is a hole: task 3's.
3. **Lost gaps and holes**, in the reader. Moves the cases of `kubelet/continuity_test.go` where
   a read cannot join onto the engine's own reads. Status: Done.

   - A walk crosses a lost gap with no demand and gives its hole to the later of the two lines
     (`passHole`): going newer the reader owes it to its next kept line, and going older it
     lands on the last line the call kept. Two holes join into one, from the older edge to the
     newer (`joinHoles`).
   - A reader going newer looks back from its start (`lookBack`), its position's line included
     (`readerStart.lookFrom`): a line a page gave stops the look. A
     Seen line, which the caller holds with its hole, starts no look. A later page's look
     does not know the Seen line, so where the grep rejects it, the look passes it and gives
     its hole again, as G21 states. A reader going older looks back from where its walk
     stopped below its last line. The look reads through lines the test rejects, up to
     `Retention.LookBytes`, and stops at a kept line or a live gap.
     Once the cluster no longer serves a previous log, the look, as the walk, takes each of its
     gaps as lost, and a call that looked from its start before its walk found that looks
     again.
   - A hole a reader passed that no line carried rides in the cursor (`position.hole`), and a
     page with no cursor ahead names it in a `stream-skipped` notice (`holesLeft`), as does a
     page that reads its instance no more: it left the view or is excluded. Neither names one
     that lies wholly behind the window's start, where only a look back finds it. A page turned
     back gives a line again with its hole, which its look from its start finds.
   - `holeOf` and `joinHoles` take the place of the skeleton's `holeBefore`, since a walk finds
     a hole a gap at a time.
   - The cases where a rotation or a recreated pod leaves a lost gap run through `Fetch` over a
     file built as the read leaves it, since the read that writes it is task 4's.
   - The replaced timestamp (G47), its mark and the `Replaced` ending are task 4's, and still
     panic.
   - Not built: paging older, a hole with no kept line above it in the window is on no record
     and in no notice.
4. **`Locate`, the stop at a restart, and a rotated log**, in the syncer. Status: Done.

   - A read locates before each GET and write. A log that moved ends it Replaced at the last
     line it wrote going newer, or the oldest going older, with no edge when it wrote none.
   - A write of the plain log is refused where its chunk starts in a filed restart's second
     (`logstore.ErrRestarted`).
   - The reader cuts the page at a Replaced edge, and where it began when there is none. A
     first page's padding that a restart cuts says `padding-short` with its container.
   - A forward read tells a rotation from a line that moved by the timestamp of its GET's first
     line, in range or not.
   - A read that does not join reads the timestamp again with a GET of its own, under no limit,
     and writes it with `Fill.Replace`, which marks the chunk `is_replaced`.
     A chunk the replacement moves off the timestamp drops its mark.
   - A demand standing in a lost gap ends Covered with nothing proved.
   - A reader that went on from a line at a replaced timestamp, and finds no line at its
     position with its sum, gives the timestamp's lines again from its far side, the oldest
     with the hole (`findFrom`). The page goes on from those lines. A reader that walks into a
     replaced timestamp from outside it owes the same hole (`meetReplaced`): going newer, to
     its first line at or past the timestamp, though one chunk runs across it
     (`reachReplaced`). A look back crosses the timestamp's lines the test rejects with its
     hole (`lookBack`).
   - Built from task 3's gap: going older, a hole a reader crosses before its call keeps a
     line rides in the cursor (`position.hole`), whatever an earlier page gave above it. The
     oldest kept line at or past its newer edge carries it (`giveOwed`, `settleOwed`); with
     none, the window's last page names it, or the page where its instance leaves the view or
     is excluded. A hole is never lost, but may be reported more
     than once: a line an earlier page gave may have carried it, and a replaced timestamp's
     hole can ride on more than one line (G21).
   - A backward read that wrote no line and never met the chunk below its gap reads newer
     from that chunk's last line up to where it started, and marks the kubelet's first line
     there at-beginning (`firstAbove`). A forward read whose line is gone, with no line up to
     its far bound, or none up to another line at the next chunk's place, proves that range
     lost (`Proved.Lost`), which the walk crosses with a hole either way. One that reaches the
     next chunk's own line marks that chunk at-beginning. A lost gap past a line the file no
     longer holds is a hole from that line.
   - The viewer never drops a record that carries a hole: it takes the held line's place and
     keeps its key, and so does each other record of its instance at its timestamp in the same
     batch (`Lines.fresh`). Nothing is remembered across batches. Acceptance case 27 is in
     `lines.test.ts`.
   - The seeded tests generate rotations (`features.rotations`), from a stream of their own:
     before the first page, with a run an earlier view saved or not, often inside a timestamp,
     and between pages. `servicePager` serves what the kubelet still holds and files the
     saved runs. `TestTheFileKeepsItsInvariant` checks each chunk and link against one state
     of the log, and `TestChangingHistoryIsReported` checks that every line not given is
     reported and that a line repeats only at a split timestamp.
   - Two restarts with a served previous log, paged with a padding, give each line
     once.
   - Acceptance cases 23 to 25 run through `Fetch`. No step-11 panic is left.

## Acceptance cases

**The page**

1. A page shows B's and C's lines and none of A's, though the file holds some of A. (G20)
2. With `Previous`, a page shows B's lines alone. (G20)
3. A deleted pod's lines are on no page, though the file holds them. (G20)
4. `web-1` restarts between two pages. The second page shows each line once, and B's lines are
   marked previous. (G20)
5. B's log is gone from the node, and the file holds half of it. The page shows that half and
   C's lines, with a notice that names `web-1`'s previous log. (G22)
6. A page from a moment after B finished ignores a 503 on B's log. (G22)
7. A view of 100 containers, one of them restarted, pages through all 101 instances. (G20)
8. `TestTheFileKeepsItsInvariant` passes with rotations and restarts.

**The reader**

9. Over 10:00:00 to 10:00:09, a lost gap and 10:00:40 on, the record for 10:00:40 carries a gap
   from 10:00:09 to 10:00:40, read either way. (G21)
10. A reader that starts at 10:00:40 carries the same gap on its first line. (G21)
11. Under a test that rejects 10:00:40, the gap is on 10:00:41. (G21)
12. A look back that runs out of bytes, or meets a live gap, returns what it found and stops.

**The syncer**

13. The instance's log moves between two batches: the first is saved, the second is not, and the
    demand ends Replaced at the first batch's last line. The page is cut there.
14. The file holds up to 10:00:09 and the kubelet now serves from 10:00:40: a demand going newer
    leaves a lost gap between 10:00:09 and 10:00:40.
15. A finished instance read to its last line has its newest chunk at-end. A second demand past it
    sends no request.
16. A line the new instance wrote in the second the old instance finished in, filed under the old
    instance, is gone from the old instance after the trim and present once under the new. (G25)

17. `TestChangingHistoryIsReported` passes with rotations and restarts. (G21, G22)

**What is not reported**

18. The node rotated `web-1`'s log before any line of it was saved. A page shows the lines from
    the kubelet's first one on, and the first record carries no hole. (G21)
19. The mirror shows a restart late. A page read before it does shows the new instance's first
    lines under the old instance. A page read after it does shows each of them once, under the
    new instance. (G25)
20. `web-1` is deleted and created again under its name, and the mirror shows it late. A page
    read before it does shows the new pod's lines under the old pod's instance. A page read
    after it does shows them once, under the new pod's. (G25)
21. `web-1` holds an ERROR line, a lost gap, then INFO lines to the window's end. A closed
    window with the grep `ERROR` gives the one line, and its last page carries a
    `stream-skipped` notice for the hole. (G21)
22. Paging toward older lines, a page gives 10:00:40. The node then rotates away what lies below
    it. The next page reports no hole, and a later read of 10:00:40 carries one. (G21)

23. `x` and `y` share a timestamp and a page ended on `y`. The node rotates `x` away, and a
    read replaces the timestamp with `y` alone. The next page gives `y` again, with a hole,
    though the file holds no line at `y`'s old position. (G47)
24. Going older with a page size of 1 over a replaced timestamp of three lines: three pages
    give the three lines, none twice, and the oldest carries the hole. (G19, G47)
25. The file is cleared, and a rotation puts another line at the position a cursor names. The
    next page does not join: it gives that line. (G47)
26. A closed window's page reads A to its end after A restarted as B. The page has a `Next`,
    and the next page gives B's lines. (G19, G20)
27. The viewer holds `x`, and a page gives `y` with a hole under `x`'s line cursor. The viewer
    shows `y`.

## What still panics

- A tail's reader per instance (step 15).
