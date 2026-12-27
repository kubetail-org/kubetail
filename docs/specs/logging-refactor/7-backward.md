# Step 7: Backward

Step 7 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user opens a log and sees its newest lines, then scrolls up for older ones.
This is what the log viewer opens with.

A page can start from the end of its window (`PageFromLast`) and go on toward older lines with
`Prev`.

The kubelet cannot seek, so reading backward is the hardest read there is. This step builds it.

Every example uses `web-1`, with a line every second from 10:00:00 to 10:00:59.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Fetch | `fetch.go` | `PageFromLast`. `Prev`. A turn back with `Next` |
| Fetch | `position.go` | Where a page goes on from, going older |
| Fetch | `merge.go` | The merge newest first, answered oldest first |
| Reader | `reader.go` | A walk going older |
| Syncer | `backward.go` | One backward read, in windows |
| `kubelet` | `read.go` | A check `Options` carries, run before every GET of a read |

## Design

### 1. Windows

A backward read is a run of **windows**. Each is one GET over a stretch of time, newest window
first. The lines inside a window arrive oldest first. `kubelet` already sizes the windows from
nearby rates (`sizing.go`), and reads the first one off the log's end with `tailLines`.

- **A window links up, and counts, only when it completes.** Its newest line then joins the chunk
  above it.
- **A window cut part way is an island**: a chunk linked to nothing. The lines between its last
  line and the window's end were never read.
- **An empty window writes nothing.** The window older than it links up over it.
- **The read's link down is written once it ends.**
- **A window is written when it completes**, before the read has ended, so a syncer holds about
  two windows in memory and never the whole read.
- **A read stops between two windows, never inside one.**
- **A finished instance's first window, read from the end, marks its newest chunk at-end.** A
  first window cut part way does not: it may not hold the log's last line.
- **A read that reaches the log's first line** marks its oldest chunk at-beginning.
- **A read that needs the rate of the lines above its gap and cannot sample it fails.** It does
  not guess.

A demand going older says how many kept lines it wants. The read goes on, window by window, until
the file holds that many past the demand's place, or the gap ends.

Example: a demand wants 20 lines before 10:00:59. The first window covers 10:00:45 to 10:00:59
and holds 15. The second covers 10:00:30 to 10:00:44. The read stops after it, with 30 lines
saved.

### 2. A sparse grep

With a grep that matches few lines, a page needs many windows to find its lines.

- **The read goes on until the file holds the page's kept lines plus one**, the one that says
  more lies older.
- **A grep with no match reads back to the log's first line.**
- **Windows are sized by bytes**, from the lines next to the point, not by the count of matches.

### 3. The page

- **`PageFromLast` reads the window's newest lines**, and answers them oldest first.
- **`Prev` is set only when a line is known to lie older** inside the window.
- **Going older, the page's cut gives each instance its position.** Each reads from strictly
  before the cut, as the merge orders it, or from the position it came with where that is
  stricter (G33).
- **A `Prev` chain from the window's end reaches its start.**
- **A `Next` that turns back** delivers again what lies past the page.
- **A page that needs fewer lines than the log's first moment holds** leaves the rest of that
  moment to the next page.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **`PageFromLast` and `Prev`.** The page and its positions, over a reader that panics going
   older. Status: Done
   ([#2889](https://github.com/kubetail-org/kubetail/pull/2889)).

   - Going older, each instance goes on from the cut as the merge orders it (G11). A reader
     meets its instance's lines in order, so one that read no line past the cut goes on
     from its last line passed, which a later demand can join. One that read past the cut,
     through lines the grep rejected, goes on from the cut itself: a position that names
     no line (`atCut`, `cutPlace`), whose reader starts at no line. A page then never reads
     those lines again from the window's end. An instance keeps the position it came with
     where that is stricter (G33).
   - A cursor's position carries `atCut`, which only a page read older writes, with no
     sum. Its ordinal is `math.MaxInt` where the instance still reads every line of the
     cut's timestamp. A golden fixture pins it.
   - `cutAtStops` cuts at the newest edge going older (`compareMergePlacesIn`).
   - A page hands on the cursor back the way it came (`cursorBack`) once it has a
     position: a `Prev` read newer, a `Next` read older, each instance from strictly past
     the first line its reader read. A first page read older has no `Next`.
   - The newest page of a live window read older still panics (step 12's `Follow`).
   - Cases 1 to 3, and G18's example from both ends, pass over readers a test scripts
     (`sliceReader`). Through the service they wait for task 3.
2. **The reader going older.** Tested over files a test writes. Status: In review
   ([#2890](https://github.com/kubetail-org/kubetail/pull/2890)).

   - One walk reads either way: it steps, bounds and crosses a proved range by the
     reader's direction, and reads a span from its newer end going older. Its lines
     come newest first, and `first` and `last` are the first and last it read that way.
   - A walk stops Far once its next place passes its far bound. Going older, an
     inclusive `Since` sits before ordinal 0 of its moment, where no line is, so a walk
     at the moment's first line never stands at it: without this it would demand the
     gap below, outside the window, or stop Cut there.
   - A hole belongs to the later of the two lines it lies between (G21). So going
     older, the lost gap newer than every span is crossed with no demand and no hole:
     past a finished instance's last line, or on an instance no request serves. The
     lost gap before the log's beginning ends the reader, as does an empty file of an
     instance no request serves. A lost gap still panics where a line the reader
     already gave would owe its hole: between two spans, or below the oldest span of
     an instance no request serves (step 11).
   - Cases 6 and 7 pass over files a test writes, with a syncer the test scripts
     (`writesOlder`). Through the service a demand going older still panics, until
     task 3.
3. **One window off the end.** The syncer's first backward window. Status: Planned.
4. **Windows of time.** Links, islands, the empty window, the stop between windows.
   Status: Planned.

## Acceptance cases

**The page**

1. From the end with a page size of 10, page 1 shows 10:00:50 to 10:00:59, oldest first. (G11)
2. Its `Prev` shows 10:00:40 to 10:00:49. Six `Prev` pages reach 10:00:00, and the last has no
   `Prev`. (G18, G19)
3. A `Next` from the second page shows 10:00:50 to 10:00:59 again. (G18)
4. A log quiet for a day, then 5,000 lines a second for two seconds before the point, pages back
   with lines on every page and none lost or repeated. (G18)
5. The seeded tests pass with pages from either end. (G18)

**The reader**

6. Going older from 10:00:59 for 10 lines returns 10:00:50 to 10:00:59.
7. A reader does not cross an island's newer edge without a demand.

**The syncer**

8. A demand for 20 lines before 10:00:59 leaves at least 20 saved lines ending at 10:00:59, in
   one span.
9. A window whose GET is cut after half its lines leaves an island.
10. A window with no line writes nothing, and the next older window links up over it.
11. A demand that reaches the log's first line marks the oldest chunk at-beginning.
12. A demand cancelled inside a window stops only when that window has ended.
13. With a test that keeps one line a minute, a demand for 3 lines reads back until the file holds
    4 kept lines, or the log's first line.

## What still panics

- A window that fails part way (step 8).
- A read that spends its limits (step 9).
- Padding read backward from `Since` (step 10).
