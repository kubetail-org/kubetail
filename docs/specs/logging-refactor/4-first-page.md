# Step 4: A first page

Step 4 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user opens the logs of one pod, and its first lines appear.

One request works from end to end: a first page of one container, read forward from `Since`, on
a log file that holds nothing of it.

This is the thinnest path through every layer. `Fetch` resolves the view, a reader walks an empty
file and meets a gap, the syncer reads the gap from the kubelet and writes it, the reader walks
again, and `Fetch` answers.

Every example uses one container, `web-1`, with a line every second from 10:00:00 to 10:00:59.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Fetch | `fetch.go` | The nine steps of a page, for a first page, `PageFromFirst`, one stream |
| Fetch | `window.go` | `Since` and `Until`, with no padding |
| Fetch | `cursor.go` | Building a first page's cursor. Not its encoding |
| Fetch | `resolve.go` | `Service.locate`: one instance's log, by the mirror |
| Reader | `reader.go` | A walk going newer over one span, and the demand at a gap |
| Syncer | `syncer.go`, `demand.go` | The loop, for one demand at a time |
| Syncer | `forward.go` | One forward read, written a batch at a time |
| Syncer | `registry.go` | A syncer per row, alive while a page holds it. The stamp. The registry's close |

## Design

### 1. The page

- **A request is a first page or a continuation.** This step answers a first page and refuses
  one that sends both, or neither, as `conflicting-parameters`.
- **A bound includes its own moment.** `Since` 10:00:03 and `Until` 10:00:05 are three lines.
  `Since` after `Until` is `invalid-range`.
- **The grep keeps matching lines**, as Go's `regexp` does, over the stored text without its
  colors. The record keeps them.
- **The scope is resolved inside one reading of the mirror**, and the reading ends before any
  kubelet request starts: a reading holds one of the mirror's connections.
- **The response echoes the request as it ran**, defaults filled, and `ResolvedAt`, the page's
  clock.
- **Records come out oldest first**, each with its line cursor.
- **A page stamps the chunks its lines came from** (`pageQuery.stamp`), through the registry.
- **A page resolves again after its reads** (`Service.viewMoved`), and hands on a cursor when the
  instances changed. In this step they never do.

### 2. The walk

One walk is one read transaction: it reads the stream's chunks and the lines inside them
together.

1. Work out coverage: the spans the file holds and the gaps between them.
2. From the reader's place, read lines through the span it stands in.
3. At a live gap, stop, send a demand, and walk again when it ends.
4. Stop when the caller has its lines or the far bound is reached.

**A walk never passes a line it did not read.** It keeps only lines inside a chunk.

### 3. A forward read

A forward read is one GET from a second, oldest line first.

- **A chunk claims coverage only from the first line the read returned.** The kubelet's
  `sinceTime` is whole seconds, so a read from 10:00:05.300 is a GET from 10:00:05, and the lines
  before .300 are dropped. `Proved` holds the range before that first line.
- **The read is written a batch at a time as it arrives.**
- **The syncer locates its instance before the GET and before each batch is written**
  (`Locate`). In this step the log never moves between the two.
- **A read stops at the demand's far bound.** It never asks for a line past it.
- **A read that returned no line** ends Covered, and `Proved` is the range it read.
- **A write is held until the reader has walked it** (`Handle.Walked`).

### 4. The syncer's life, for now

A page takes each stream's syncer from the registry and releases it when it has answered. A
syncer with no holder ends. Sharing, the grace and shutdown are step 17.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **`Fetch` answers a first page.** The nine steps of a page, over a reader that still panics.
   Its tests are written and stay `pending`.
   Status: Done ([#2854](https://github.com/kubetail-org/kubetail/pull/2854)).

   - A function this step reaches builds the branch a first page of one container takes, and
     each other branch panics with the step that builds it: `mergeLines` merges one run (step
     5), `capMessage` and `capPage` keep what fits (step 5), `cutAtStops` cuts at no stop (step
     6), `live` answers a closed window (step 12), `start` and `end` take no padding (step 10).
   - A first page that reaches its window's end hands out nothing. Any other ending needs a
     cursor to hand on, so it waits for the encoding (step 5).
   - `readAll` runs each reader on a goroutine of its own and raises a reader's panic again on
     the caller's, which `recoverUnbuilt` guards.
   - The registry's `PutStreams`, `Stamp` and `Close` are built here: `Service.registry` makes
     a registry, and a service's `Close` closes it. `Registry.Syncer` still panics, so a page
     stops there until task 3.
   - `Service.locate` resolves the instance's pod by its UID, as a page resolves its scope.
2. **The reader walks and demands**, over a syncer that still panics. Status: Done ([#2856](https://github.com/kubetail-org/kubetail/pull/2856)).

   - A walk going newer reads through the span it stands in, crosses the range the last
     demand proved, and demands a live gap. A demand that ends Covered is walked again; any
     other ending panics with the step that builds it: Cut (step 9), Ended and Failed (step
     8), Replaced (step 11), Live (step 12). So do a lost gap (step 11), a tailed gap (step
     12), a reader going older (step 7) and one that owes a hole (step 11).
   - A call that fails leaves the reader where it stood. A demand that ends Covered and
     leaves the reader in its gap fails the call.
   - A passed line's sum is CRC-32 (IEEE) of its message as the file stores it.
   - The byte budget (step 6) is not spent yet, and the check for a replaced timestamp waits
     for the file to mark one (step 11).
3. **The syncer reads one forward gap.** The last panic on the path goes, and the tests of tasks
   1 and 2 are turned on. Status: In review ([#2861](https://github.com/kubetail-org/kubetail/pull/2861)).

   - `Registry.Syncer` starts a syncer per row. Once its last handle is released, the syncer
     removes itself from the registry under the registry's lock, unless a caller took it
     meanwhile. So a read still running for a caller that left is never beside a new syncer's.
     The skeleton had `Release` remove it.
   - The loop answers one demand at a time. It reads the row's coverage again first, and a gap
     another demand filled ends Covered with no request. A demand returns once its read has
     ended, and a panic of its read is raised again on the caller's goroutine, which `Fetch`
     guards.
   - A forward read is one GET, written held a batch at a time (`Retention.WriteBatch` and
     `WriteBatchBytes`, read through `Store.Retention`). It stops once it has written the kept
     lines the demand wants. A read that served every line up to the far bound proves the
     range past its last line.
   - A read beside saved lines (step 6), a failed read (step 8), one cut at a limit (step 9),
     an instance the mirror no longer shows where it was read (step 11) and a read with no far
     bound that returns no line (step 12) panic.
   - The seeded tests are not run against the service yet: every traversal they generate
     takes several pages, which need `Next` (step 5). Acceptance case 6 moves to step 5.

## Acceptance cases

**The page**

1. A first page from 10:00:00 until 10:00:09 shows those ten lines, oldest first, and no `Next`.
   (G11)
2. `Since` 10:00:03 and `Until` 10:00:05 show three lines. (G1)
3. A grep that matches five of the lines shows those five. (G6)
4. `Since` after `Until` is `invalid-range`. A request with a cursor and a scope is
   `conflicting-parameters`. (G1, G34)
5. The response echoes a page size of 100 when the request left it at 0.
6. Moved to step 5, which builds `Next`: the seeded tests' traversals take several pages.

**The reader**

7. On an empty file, a reader going newer from 10:00:00 that wants 10 lines returns 10:00:00 to
   10:00:09, Full.
8. A reader with a far bound of 10:00:20 returns nothing past it and stops Far.
9. With a test that keeps only even seconds, a reader that wants 3 lines returns 10:00:00,
   10:00:02, 10:00:04.

**The syncer**

10. On an empty file, a demand going newer from 10:00:10 to 10:00:19 leaves one chunk holding
    those ten lines, and the backend saw one request.
11. A demand over a range with no line in it ends Covered, and `Proved` is that range.
12. A demand with a far bound of 10:00:19 saves no line past 10:00:19.

## What still panics

- A page that has more than it shows: its `Next` needs the cursor's encoding (step 5).
- More than one container (step 5).
- A file that already holds some of the range (step 6).
- A window whose end is open or in the future (step 12).
- `PageFromLast` (step 7).
- Any failed read (step 8).
