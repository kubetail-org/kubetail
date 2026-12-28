# Step 10: Padding and Seen

Step 10 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user searches for `error` and sees each match with the five lines before it.
The model reads on from the lines it already has.

Two parts of a request that change where a page reads:

1. **Padding.** `Before` and `After` show lines around a range, as "5 lines before the match" or
   "one minute after".
2. **`Seen`.** A caller that already holds some lines says so, and each container goes on from
   its own.

Neither touches the reader or the syncer. Both are arithmetic over the window and the cursor.

Every example uses two containers:

| Container | Lines at |
| --- | --- |
| `web-1` | 10:00:00, 10:00:05 |
| `web-2` | 10:00:03, 10:00:12 |

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Fetch | `window.go` | Padding by count and by span. Which side of the range a line is on |
| Fetch | `position.go` | A counted padding paid down across pages. `Seen` entries |
| Fetch | `fetch.go` | A first page's two reads, and their join |

## Design

### 1. The window with padding (`window.go`)

Padding is a count of lines or a span of time, never both. A count is at most 500 lines, a span
at most 7 days.

For a line's timestamp, the window answers: is it in the range, in the padding before, or in the
padding after?

| Padding | The window's edge |
| --- | --- |
| None | The bound itself |
| A span | The bound widened by the span |
| A count | Unknown until a read finds the farthest line |
| A span past an open `Until` | Measured from the first page's clock, so every page agrees |

- **With an open `Until` and `After` set, the range ends the nanosecond before `ResolvedAt`.** A
  line at or past it is padding.
- **With an open `Since` there is no padding before it**, and the first page says so
  (`empty-padding`).
- **A window's edge reaches each reader as its far bound** (`pageCursor.far`). A reader reads its
  far bound included, and a `logline.StreamPos` excluded: the two agree only for an inclusive
  moment, the one shape the window gives now. An edge of another shape, an exclusive moment or a
  line, first settles one contract for `reader.far` and `logsync.Demand.Far`. Otherwise the walk
  reads one place too many, and going older demands a gap outside the window or stops Cut there.

### 2. The grep and the padding

- **The grep applies to the range alone.** Padding lines arrive unfiltered.
- **A counted padding costs its count whatever the grep.**

### 3. A counted padding across pages

- **The pages share the count.** As they move away from the bound they deliver up to that many,
  and no more.
- **A page smaller than its padding ends inside it.** Its `Next` goes on with the count still to
  come.
- **A counted `After` closes the window once its lines are in.** Until then the window is live.
- **A counted `Before` that came up short** starts the window at the log's edge, and the page
  says so (`padding-short`).

### 4. A first page's two reads

A first page with padding before `Since` reads two ways from `Since`: the range going newer, and
the padding going older.

- **Both share one resolve of the scope**, so they read the same streams.
- **The newer read goes first.** The older read then sizes its windows from the rate of the lines
  the newer read found.
- **They join at `Since`.** The older read's first window links up to the newer read's first
  line. So the file holds one span across `Since`, with no line twice.
- **A stream both reads left out is named once.**
- **A counted padding counts the lines of the containers the view still reads.** `web-1` fails
  three times under "up to 10:00:04, plus the next 2 lines": the page excludes `web-1`, and the
  two lines are `web-2`'s.

### 5. `Seen`

`Seen` is one line cursor per container instance, on a first page with no padding.

- **With `PageFromFirst`** it is the newest line the caller has, and that instance resumes past
  it. Every other instance reads from the window's start.
- **With `PageFromLast`** it is the oldest, and that container reads from strictly before it.
  Every `Prev` from there carries the entries on.
- **An entry positions a stream and adds none.**
- **Of two entries for one instance, the farther one stands.**
- **Two instances of one container have an entry each.** An instance with no entry reads from the
  window's start.
- **Beside a `Next` or a `Follow`**, `Seen` merges into the cursor's own entries, the newer line
  standing. Not beside a `Prev`, and not when the window's `After` is a count.
- **An entry outside the window positions its stream at the window's edge.** A page cursor
  holds no position outside its window: `decodeCursor` refuses one (`inWindow`), so a `Next`
  that kept such an entry would not decode.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **Padding by span.** Status: Done. A span widens its bound, and with an open `Until` an
   `After` span is measured from `ResolvedAt`. A line's side is its timestamp against the
   bounds. A first page with `Before` past an open `Since` says `empty-padding`, a count there
   included, since it needs no read. A `Since` at or past `ResolvedAt`, with an open `Until` and
   `After` set, moves to `ResolvedAt` (G2). Any other count panics until task 2. The seeded
   tests generate spans, from a random stream of their own, so a seed makes the worlds it made
   before.
2. **Padding by count**, the two reads and their join. Status: Planned.
3. **`Seen`.** Status: Planned.
4. **The window with padding.** Pure, with table tests. The last panic in `window.go` goes.
   `decodeCursor` then checks a padded window's start and positions against
   `resolvedWindow.start` and `end`, as it checks an unpadded one, with a `Since` past
   `ResolvedAt` and an open `Until`'s `After` measured from `ResolvedAt` (G2). The reference
   model's pages are the cursors it must take. Status: Planned.

## Acceptance cases

**Pure logic**

1. Padding with both a count and a span is `conflicting-parameters`. A count over 500 or a span
   over 7 days is `bad-padding`. (G3, G34)
2. A line stamped exactly at `Since` or at `Until` is in the range. (G1)
3. With an open `Until` and `After` set, a line at the first page's clock is padding. (G2)
4. A window with `Before` of one minute starts one minute before `Since`. (G3)

**The page**

5. `Until` 10:00:04 with `After` of 1 line shows 10:00:00, 10:00:03, 10:00:05, whatever the grep.
   (G3, G6)
6. `Since` 10:00:04 with `Before` of 1 line shows 10:00:03, 10:00:05, 10:00:12. (G3)
7. `Since` 10:00:04 and `Until` 10:00:06, with `Before` and `After` of 1 line and a grep that
   matches only 10:00:05, show 10:00:03, 10:00:05, 10:00:12. (G6)
8. `After` of 2 lines with a page size of 1: the pages deliver two padding lines in all, and the
   last has no `Next`. (G3)
9. `Since` 10:00:00 with `Before` of 3 lines shows the four lines and `padding-short`. (G4)
10. A first page's two reads leave one span across `Since` in the file.
11. `web-1` fails three times under a counted padding. The page excludes `web-1` and counts its
    padding over `web-2`, on either side. (G3, G26)
12. `Seen` naming `web-1`'s 10:00:00, from the start, shows 10:00:03, 10:00:05, 10:00:12. (G33)
13. `Seen` naming `web-2`'s 10:00:12, from the end, shows 10:00:00, 10:00:03, 10:00:05. (G33)
14. `Seen` naming a container the view does not hold adds no line. (G33)
15. `Seen` with padding, or beside a `Prev`, is `conflicting-parameters`. (G34)
16. The seeded tests pass with padding and `Seen`. (G18)

## What still panics

- A counted `After` filled by polls (step 12).
