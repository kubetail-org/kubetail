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
  far bound included, and a `logline.StreamPos` excluded: the two agree for an inclusive
  moment, and for the one exclusive moment the window gives, the first page's clock under an
  open `Until`, read going newer: its place lies before the moment's first line, where no line
  is. An edge of another shape, an exclusive moment going older or a line, first settles one
  contract for `reader.far` and `logsync.Demand.Far`. Otherwise the walk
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
  A read toward it stops at the first page's clock, or at `Until` past it: past the clock the
  count fills by polls (step 12).
- **A cursor back the way it came owes what the pages before it passed** of the padding behind
  them (`paddingPassed`), and carries what they still owe. The count it carries never passes the
  window's: a line written late behind the pages is beyond it.
- **A padding a first page read has an edge, not a count.** The cursor carries where it ends
  (`paddingEdge`): its farthest line, or the range's bound where it holds none. A page toward
  it reads to the edge line's moment and is cut at the line, whatever instances it reads: an
  edge whose instance the page reads no more is ordered as G11 would order it. So
  `Prev` from inside a counted `Before` stops at its farthest line, and neither counter counts
  that padding.
- **A counted `Before` that came up short** ends at its farthest line as any other, and the page
  says so (`padding-short`).
- **A counted padding that ends short of its count ends there.** No page reads past it.

### 4. A first page's two reads

A first page with padding before `Since` reads two ways from `Since`: the range going newer, and
the padding going older. A first page from the end with a counted `After` reads two ways from
`Until` the same way: the padding going newer, and the range going older.

- **Both share one resolve of the scope**, so they read the same streams.
- **The newer read goes first.** The older read then sizes its windows from the rate of the lines
  the newer read found.
- **They join at `Since`.** The older read's first window links up to the newer read's first
  line (`Demand.Up`), while that line is still the gap's newer edge. So the file holds one span
  across `Since`, with no line twice.
- **The padding's farthest line is the window's edge.** The next cursor places each instance the
  page shows no line of at that edge, as the merge orders it.
- **A padding read cut short of its count is not read again.** G3 is best effort, and a retry
  would take a mechanism of its own. The padding ends at the nearest cut across its reads: the
  page shows the range and the padding lines nearer than the cut, and the window's edge is the
  padding's farthest line, or the range's bound where the cut leaves none.
- **A padding read that fails cuts the padding as a limit does**, where it stopped, or at the
  range's bound where it proved nothing. The page may hold back a line of the instance and so
  not exclude it, and the next page reads away from the failure: nothing else would say the
  padding lacks its lines. An instance neither read found a line of is excluded by this page,
  and cuts nothing.
- **The page says why the padding is short** (G23, G24, G26). A loud second is named in its
  `too-loud` notice. A limit says `padding-short` with the reason `read-limit`, and a failed
  read `padding-short` with the failure's reason and its container. A loud second past the
  count's last line skips none of the padding, and is not named.
- **A padding read takes no walk budget.** Its count bounds the lines it reads, and the range's
  read, which spends the budget, would otherwise cut it short.
- **A padding read has download limits of its own**: a quarter of the bytes the page's streams
  share, and each stream's own bytes and requests again, over a second handle on each syncer. The range's read goes first going newer, and would otherwise
  spend them.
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
- **An entry outside the window positions nothing.** Its instance reads from the window's edge,
  or beside a cursor from the cursor's own position. `decodeCursor` refuses a position outside
  the range and any span of padding (`reaches`), so a `Next` that kept such an entry would not
  decode; on a counted padding's side it takes one at any distance. An entry past the range on a counted padding's side positions its instance only up to
  the edge a first page found of that padding (`holdsSeen`). Before a first page finds it, or
  past it, the entry positions nothing: read on from there, its instance would give padding
  lines past the count.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **Padding by span.** Status: Done. A span widens its bound, and with an open `Until` an
   `After` span is measured from `ResolvedAt`. A line's side is its timestamp against the
   bounds. A first page with `Before` past an open `Since` says `empty-padding`, a count there
   included, since it needs no read. A `Since` at or past `ResolvedAt`, with an open `Until` and
   `After` set, moves to `ResolvedAt` (G2). Any other count panics until task 2. The seeded
   tests generate spans, from a random stream of their own, so a seed makes the worlds it made
   before.
2. **Padding by count**, the two reads and their join. Status: Done. A page toward a counted
   padding takes the lines it still owes (`paddingLeft`) and ends the window at the last.
   Going newer it reads no further than the first page's clock, or `Until` past it. A first
   page with a count behind it reads both ways from the range's bound, the newer read first,
   and joins the two (`Demand.Up`); from the end, a counted `After` does the same. A cursor
   back the way it came owes what the pages passed (`paddingPassed`, a new cursor field). A
   first page hands on where the padding it read ends (`paddingEdge`, a new cursor field), and
   no page reads past it. A first page whose padding read ends short, at a limit, a loud
   second or a failure, ends the padding there and says so: the loud second's notice, or
   `padding-short` with its reason. No page reads the padding again. A short `Before` says
   `padding-short`, on the first page going newer and the last going older. `start` and `end` still panic for a
   count: no page reaches them, and task 4 gives them the edges. The seeded tests generate
   counts, an `After` no larger than the lines past `Until` while live windows are not
   built.
3. **`Seen`.** Status: Done. Each entry is decoded and checked as a line cursor
   (`cursor-invalid`) and positions its instance (`withSeen`), the farther of two the way the
   pages read standing, the newer beside a cursor's own. Each is merged once the scope is
   resolved: one for an instance the view does not read is dropped, and so is one the window
   does not hold, in its range, a span of padding or a counted padding up to the edge a first
   page found, as the view's streams order the edge's moment. Beside a `Prev` or a counted
   `After` it is `conflicting-parameters`. A page with `Seen` positions hands on a cursor back
   the way it came, though the instance may have nothing left there to read (G19). The seeded
   tests do not generate `Seen` yet: the model's cursor is one place for the whole view, and a
   `Seen` entry places one instance.
4. **The window with padding.** Status: Done. Pure, with table tests. The last panic in
   `window.go` goes: a counted padding's edge is open in `start` and `end`, since it is the
   farthest line a read finds. `decodeCursor` checks every window's start and positions
   against `resolvedWindow.start` and `end` (`reaches`), padded or not. A start fits as
   `edgeBehind` gives it. A `Since` past `ResolvedAt`, with an open `Until` and `After` set, is
   one no page writes (G2), and is `cursor-invalid`. The reference model's pages are the
   cursors it must take: the seeded tests read every cursor the service hands out back through
   it. They generate `Seen` too, on a random stream of its own: the model's cursor holds the
   caller's line of each instance, and a first page with `Seen` may hand on a way back.
5. **A padding edge's place, and the counters beside it.** Status: Done. `decodeCursor` checks
   a cursor's `paddingEdge` against the read that found it, as it checks its start and positions
   against the window. A first page reads a counted `After` no farther than `Until` or
   `ResolvedAt`, the later of the two (`countedAfterEnd`, which `farIn` uses too). An `After`
   edge stamped past that is one no page writes, and is `cursor-invalid`; one at that moment
   decodes. Read on from such an edge, a page would show padding lines past the count (G3).

   The edge and the counters agree, too. A cursor carries the way the page that read both ways
   went (`fromLast`, a new cursor field). That page is the first page, or a later page with no
   position, which reads as a first page does (`asFirstPage`): it owes the padding ahead by its
   count, drops any edge it held of it, and takes its own way. The way names the counted padding
   the page read behind it. A cursor carries that padding's edge and owes and has passed none of
   it (`countedIn`), or carries no edge where the page read no counted padding behind
   (`edgeFits`). A counted `After` still filling on a live window has no edge yet (step 12), and
   such a cursor still decodes.

   Without the check, a cursor could drop the edge and move a line between the counters. Under
   `Since` 10:00:03 with `Before` 1 line and `After` 2, the first page hands on `paddingLeft` 2
   and the `Before` edge. The same cursor with no edge, `paddingLeft` 1 and `paddingPassed` 1,
   would lose `After`'s second line; it is now refused. Without `asFirstPage`, a view that
   emptied and filled again between pages would cut the padding ahead at a stale edge, or at the
   range's bound once the new edge took its place.

   Decode cases pin each, and the case "padding owed and passed at its window's counts", which no
   page writes, becomes "padding owed and passed of an after still filling", which one does. The
   two golden cursors this changes were written again.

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
