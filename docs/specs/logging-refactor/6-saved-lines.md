# Step 6: Saved lines

Step 6 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user opens a log they looked at a minute ago, and it appears at once.

A page works over a log file that already holds part of its range. It reads from the kubelet only
what the file lacks, and it reads nothing when the file holds it all.

This is where the cache starts to be a cache, and where two pages can ask for the same container
at once.

Every example uses `web-1`, with a line every second from 10:00:00 to 10:00:59.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Reader | `reader.go` | A walk over several spans and gaps. `Proved`. The byte budget. The stamp, up to the cut |
| Fetch | `merge.go` | The cut at a reader's stop (`cutAtStops`) |
| Syncer | `syncer.go` | The queue. Looking at the file again before a read |
| Syncer | `forward.go` | A demand's cancel. The links down and up to the chunks around a gap |

## Design

### 1. The links

A forward read fills a gap between two chunks. The file records that nothing lies between them
with a link.

- **The first batch links down** to the line the read went on from, when the GET returned that
  line at its position, with the message the file holds of it: the join of [step
  2](2-skeleton.md#8-continuity). Then nothing lies between them.
- **The last batch links up** to the chunk past the gap only when the read reached it.
- **A read cut short leaves the rest a live gap.** It links to nothing past its last line.
- **A line two reads found is stored once.**
- **A reader keeps the checksum of the line it goes on from**, and the cursor carries it. It is
  taken over the message as the file stores it, cleaned, so storing a line again never changes
  it. A run reports it for each record, before the page caps or redacts the message.
- **A demand carries that line** (`Demand.From`). Where the file no longer holds it, the read
  joins by its checksum.

Example: the file holds 10:00:00 to 10:00:09 and 10:00:30 to 10:00:39. A demand going newer from
10:00:09 reads 10:00:10 to 10:00:29. The file then holds one span, 10:00:00 to 10:00:39.

### 2. The queue

- **A syncer handles its demands one at a time.**
- **Before each read it looks at the file again.** A demand whose gap is filled ends Covered with
  no request.
- **A demand whose context ends stops its read at the batch it is in.** What it read is written.
- **A read is never handed from one demand to the next.** The next demand starts a new read from
  the file's new edge.

### 3. The walk over a file with gaps

- **A reader crosses from one span to the next only through a link, or through `Proved`.**
- **`Proved` is used once.** A range a demand proved empty is crossed by the walk that follows
  that demand, and by no later one.
- **A reader reports the first and the last row it read**, kept by the grep or not, so the cursor
  goes on from them.
- **A walk has a byte budget** (`settings.walkBudget`). One that spends it stops Cut at its last
  line, and the page ends there with more to read. One that spends it on the last line before
  its far bound stops Far. The read of a first page's counted padding behind takes none: its
  count bounds it (step 10).
- **A chunk evicted between two walks is a gap on the second**, and is demanded again.

### 4. The stamp

- **A page's walk stamps the chunks it read a line from**, and none past where the page was cut.
  The stamp keeps the janitor from evicting what a user is looking at. Step 4 built the stamp;
  this step adds the cut.
- **A stamp the file refuses does not fail the page.**
- The stamp is the one write a reader causes. It goes through the registry, so the reader's
  handle still cannot write.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **The walk over gaps, and the stamp.** Tested over files a test writes. Status: Done
   ([#2870](https://github.com/kubetail-org/kubetail/pull/2870)).

   - A walk counts the message of each line it reads against the page's budget, which
     its readers share. Once a line spends it, the walk reads no more lines, and stops
     Cut at that line where a saved line or an unproved gap lies before its far bound.
     It crosses a range the last demand proved empty to find out, and looks for a saved
     line by position alone (`logstore.Reader.HasLine`). With none, it stops Far. A walk
     reads one line before it checks, so a page whose budget another reader spent still
     moves.
   - A lost gap with no span past it, after a finished instance's last line or on an
     instance no request serves, ends the reader with no demand, whether or not its walk
     spent the budget. No later line exists to carry its hole. A lost gap between two
     spans still panics (step 11).
   - `cutAtStops` cuts the page at the nearest edge of a reader stopped Cut. The page's
     cut is a `mergePlace`: a reader's rank and a place in its stream. The merge's order
     of two places is stated once (`compareMergePlaces`), and `positionsAfter` reads it.
     The cut instance goes on from its edge.
   - The stamp follows the cut through the lines the page shows.
   - An edge that is no line still panics (step 9), as do a reader stopped Replaced
     (step 11) and a cut going older (step 7).
   - A page over saved lines through the service needs task 3: a demand beside saved
     lines panics until then. Cases 1, 2, 4 and 5, and step 5's cases 10 to 15, wait for it.
2. **The queue and the cancel.** Status: Done
   ([#2873](https://github.com/kubetail-org/kubetail/pull/2873)).

   - Step 4 built the queue: one demand at a time, the file read again before each read.
     This task adds the cancel and the tests of cases 13 to 15.
   - A demand whose context ends stops its read at the line it is on. Its writes, and the
     locate before each, outlive the demand by `Timing.WriteGrace`, so the batch it was in
     is written, and the rest of the gap stays a live gap. The demand still ends with the
     context's error. A write still running when the grace runs out fails the demand, so
     a stalled locate cannot hold up the registry's close.
   - A registry that closes ends a read the same way, and closes the file after.
3. **The links.** Moves the joined cases of `kubelet/continuity_test.go` onto the syncer's own
   read. Status: Done
   ([#2876](https://github.com/kubetail-org/kubetail/pull/2876)).

   - A demand that stands at the line it goes on from reads from that line's second, the
     line included, and joins it when the read returns a line at its position with the
     message the file holds, or the reader's sum (`PassedLine.Sum`), or with neither, by
     position alone. Joined, where the file holds the line, the first batch merges into
     its chunk. A demand that stands past its line, across a range proved empty, reads from
     where it stands and links nothing down.
   - A demand whose range reaches the chunk past the gap reads up to that chunk's first
     line, included, and links up when the read returns it with the message the file
     holds. A read that wrote no line links the line it went on from to that chunk, or
     from the log's first line marks that chunk at-beginning.
   - The gap and the lines at its edges come from one read of the file. A chunk the
     janitor evicts during the read leaves a link that writes nothing. The read still
     proves every range it served no line in, a range a link records included, so the
     caller's walk crosses it rather than demanding its place again.
   - A demand carries its reader's far bound even past the gap's edge, and the read
     stops at the nearer of the two: the chunk past the gap may be evicted while the
     demand waits.
   - A finished instance's read that returns only the line it went on from marks that
     line's chunk at-end and proves the range past it.
   - A read that does not join, at either end, panics until step 11, as does a read whose
     line the kubelet no longer serves.
   - A lost gap with no span before it, on an instance a request serves, lies before the
     log's beginning (`Gap.BeforeBeginning`). A walk crosses it with no demand and no
     hole, and a demand that finds its gap became one ends Covered with no request,
     holding the span past it and proving the gap: the chunk marked at-beginning can
     be another span's, which the janitor may evict before the caller walks.
     A first page from the log's first line meets it, as does a continuation's reader
     with no position.
   - Step 5's cases 10 to 15 and this step's cases 1 and 2 pass through the service.
     The case of `continuity_test.go` where a rotation inside a timestamp meets a
     message the file holds does not join, and stays there for step 11.
   - `TestRandomDemandsOverSavedSpansLeaveOneSpan` walks random saved spans through the
     syncer, seeded.
4. **The seeded runs against the service.** A pager over the service for the generator's
   worlds, `checkStableTraversal` through it, and `TestTheFileKeepsItsInvariant` over
   random forward pages and evictions (case 5). Status: Done
   ([#2880](https://github.com/kubetail-org/kubetail/pull/2880)).

   - `servicePager` builds a mirror and a `logstest.Server` from a world, and its first
     page reads the world's containers. `built` is what the seeded runs against it
     generate: several containers, forward, closed windows. Step 7 adds `backward`,
     step 12 `live`.
   - A first page resolves its window at the service's clock (`settings.now`), so a run
     compares `ResolvedAt` with the model's.
   - `TestServicePagesJoinWithoutLossOrRepeat` runs `checkStableTraversal` through the
     service. `TestTheFileKeepsItsInvariant` also checks the file after every page
     (`fileBreaks`) and evicts random chunks before the next.

Task 1 builds `cutAtStops` for an edge that is a line of the reader that stopped, which is
the only edge this step makes. An edge with no line comes with step 9's Cut outcome, and that
step settles what its cut names. `positionsAfter` places a line against the cut by the cut's
rank; a rank before every reader's puts the cut before the whole moment, so at the cut's
timestamp each rejected line is read again. That is right for an edge before the whole moment
and wrong for one that includes it. A test tells the two apart.

A cut can fall between two instances' lines at one timestamp, and an empty backward window can
end at a moment with no line of its instance. Neither edge is a line, but a cursor's position
is one (`logline.Cursor.IsLine`, which `decodeCursor` requires). This step settles how a
cursor carries an edge that is no line, keeps `IsLine` strict for lines, and adds the shapes
to `testdata/cursors.json`.

## Acceptance cases

**The page**

Step 5's cases 10 to 15 land here too: a continuation's second page reads beside the chunk
the first page's read wrote. Their tests carry `pending(t, 6)`, and this step runs the seeded
traversal (`checkStableTraversal`) against the real service. An instance with no position
starts at the window's start, which on a first page from the log's first line meets the lost
gap before an at-beginning chunk: the walk must cross it with no hole, or this step meets
step 11's panic there (`TestLinesAtOneMomentArePagedOneAtATime`).

1. A second page over the range the first read asks the kubelet for nothing. (G18)
2. A page over a range the file holds answers while the kubelet is down. (G18)
3. A page stamps the chunks it read from, and none past its cut.
4. A sweep over budget between a page's read and its walk leaves what the page fetched.
5. `TestTheFileKeepsItsInvariant` passes over random forward pages and evictions.

**The reader**

6. Over a file that holds 10:00:00 to 10:00:59, a reader that wants 10 lines returns them and the
   backend saw no request.
7. Over the two spans of section 1's example, a reader that wants 35 lines from 10:00:00
   returns them in order, and the backend saw one read of the gap.
8. A chunk evicted between two walks is demanded again. No line is skipped. (G18)
9. A range a demand proved empty is crossed once. A later walk with no new demand stops at it.
10. A walk that spends its byte budget stops Cut at its last line.

**The syncer**

11. The same demand sent twice: the second ends Covered, and the backend saw no second request.
12. With 10:00:00 to 10:00:09 and 10:00:30 to 10:00:39 saved, a demand going newer from 10:00:09
    leaves one span from 10:00:00 to 10:00:39.
13. Two demands for the same gap, sent at once: the backend sees one read, and both end Covered.
14. A demand cancelled after its first batch leaves that batch and the lines of the batch it
    was in saved, and the rest a live gap.
15. Two demands never run at once: with one read held open, the second waits.

## What still panics

- A walk going older (step 7).
- A lost gap with a span past it, and the hole a record carries (step 11).
- The follow's stretch (step 12).
