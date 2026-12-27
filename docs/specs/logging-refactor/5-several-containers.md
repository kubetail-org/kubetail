# Step 5: Several containers

Step 5 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user opens the logs of a Deployment, sees its pods' lines as one list, and
scrolls down for more.

A page reads several containers, merges their lines by time, cuts itself to its size and its
byte caps, and hands out a `Next` cursor that the next request goes on from.

Every example uses two containers:

| Container | Lines at |
| --- | --- |
| `web-1` | 10:00:00, 10:00:05 |
| `web-2` | 10:00:03, 10:00:12 |

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Fetch | `fetch.go` | One reader per stream, run side by side. Continuations |
| Fetch | `merge.go` | The merge by time |
| Fetch | `caps.go` | The cut of a message and of a page by bytes |
| Fetch | `cursor.go` | The encoding, and decoding a continuation |
| Fetch | `position.go` | Where each container goes on from, going newer |

Nothing in the reader or the syncer changes. Each stream has its own.

## Design

### 1. The merge (`merge.go`)

The merge takes one ordered run of records per container and returns the first N by time.

- Ties are broken by namespace, pod, container, the instance's restart count, then the line's place
  in its log, so two runs of the same merge agree ([the
  contract](../../../local-server/internal/services/logs/README.md#order), guarantee 11).
- A merge that has its lines asks no run for more, and the page cancels the readers still going.
- The merge takes its runs as iterators, so its tests pass slices and open no file.

### 2. The caps (`caps.go`)

- A message longer than `MaxMessageBytes` is cut at a character boundary, never inside a color
  sequence, and the record says how many bytes were cut.
- With `ForModel`, the message is redacted before the cut, so a cut never leaves part of a
  secret.
- A page keeps lines from its starting edge while their messages fit `MaxPageBytes`. The first
  line is always kept, with `page-byte-limit-exceeded` when it alone is over.
- A line the caps dropped is where the next page starts.

### 3. The page cursor (`cursor.go`)

A page cursor holds everything a continuation needs and nothing of the file: the scope, the
window, the first page's clock, the direction, and one position per container instance.

**The encoding is this work's own.** It is deflated, versioned JSON in base64url, with a new
version number. The app has not shipped, so no cursor of the old engine needs to decode.

- A cursor of another version is `cursor-invalid`, and the viewer reloads. So is any string
  this version did not write.
- Golden fixtures pin the new encoding from this step on, in `testdata/cursors.json`: a first
  page each way, a continuation each way, with a counted padding, with `Seen`, with more than
  100 entries, with bounds in two time zones. A later step that adds a field adds fixtures.
- The test decodes each fixture and encodes it again to the same string.

The fixtures hold shapes later steps build. Decoding them works now. Using them panics until
their step.

### 4. Where each instance goes on from (`position.go`)

- **A cursor holds one position per container instance**
  ([the README](README.md#5-a-container-instance)). Two instances of one container have two.
- **`LogStream` gains `instance`**, an opaque string a restart changes, set on every record.
  `make generate-desktop` follows.
- **The log viewer keys a container by its instance.** `containerKey` in `lib/log-viewer/lines.ts`
  takes it in, so the viewer keeps one newest line per instance for `Seen`.
- **Going newer, each instance goes on from its own last line passed.** An instance whose clock
  runs behind may still write a line stamped before another's last one. Its own position keeps
  that line from being lost.
- **An instance with no position starts from the place the first page started from.** A
  container that restarts between two pages is read from there, not from its old instance's place.
- **The cursor's encoding changes for this.** A cursor of the old encoding is `cursor-invalid`.
- **A line passed and a line on the page are different.** A line the grep rejects is passed. A
  line past the page's cut is not.
- **A page that passed no line hands back the positions it came with.**

Example: a page of 2 going newer is 10:00:00, 10:00:03. `web-1` goes on after 10:00:00 and
`web-2` after 10:00:03.

### 5. Continuations

- **`Next` is set only when a line is known to lie newer** inside the window.
- **A continuation sends its cursor alone.** The cursor holds the scope and the window, so
  sending those again is `conflicting-parameters`.
- **The scope is resolved again on every page.** A pod deleted since the last page gives no more
  lines.
- **Every page of one window reports the same `ResolvedAt`.**
- **A page cursor holds nothing of the file.** A `Next` answers the same after the cache is
  cleared.
- **Lines at one moment are paged through one at a time.** A page cut inside a moment hands back
  the cursor of the line it ended at, which names that line among the moment's.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **Where each instance goes on from, and `Next`.** The page works out each reader's start
   and the cursor it hands on. The merge, the caps and the encoding still panic. Status: Done
   ([#2866](https://github.com/kubetail-org/kubetail/pull/2866)).

   - A reader with a position starts at its line and goes on from it, owing the position's
     hole. Going older, a position panics (step 7).
   - Going newer, an instance with a kept line off the page goes on from its last line on the
     page. One with every kept line on the page goes on from its last line read where that
     lies within the cut, placed against it as the merge orders lines: by timestamp, then by
     instance in the readers' order, then by ordinal. One that passed no line keeps the
     position it came with. An instance the view no longer reads has none.
   - A page that passed no line counts itself (`moves`).
   - A stop's edge (step 6), a hole and a replaced timestamp (step 11) panic.
   - The `Next` is built as a value (`cursorAfter`) and tested so; `nextCursors` encodes it,
     which panics until task 2. A continuation panics until task 3 builds its `Prev`.
   - Acceptance cases 9, 10, 11 and 13 are written and stay `pending` until the merge and the
     encoding are built. Case 12 needs a mirror a test can change, and is written with task 3.
2. **The cursor's encoding**, with the fixtures from `main`. Status: Done
   ([#2868](https://github.com/kubetail-org/kubetail/pull/2868)).

   - The JSON carries `schemaVersion` 1. Another version is `cursor-invalid`, as is a cursor
     that `main` wrote.
   - A decoded cursor is checked as a first page builds one: its direction, its clock, its
     window, its counts and each position's line and hole. Fields it does not know refuse it,
     and so does a string or a JSON over 1 MiB.
   - The start and the positions are checked against the window only when it has no padding:
     a padded window's edges are `resolvedWindow.start` and `end`, which step 10 builds.
   - Fuzz tests check that every cursor the decoder takes encodes again and decodes to
     itself.
   - The scope, the start and each position have the cursor's own JSON shape.
   - `testdata/cursors.json` pins each fixture's JSON and a string that decodes to it.
   - Encoding a cursor with an exclusion panics (step 8).
   - A first page cut by its size hands on a `Next`. A continuation still panics until task 3.
3. **The merge and the caps.** Pure, with table tests. A continuation read newer hands out a
   `Prev`, which the seeded tests require of every page past a line. Status: In review
   ([#2869](https://github.com/kubetail-org/kubetail/pull/2869)).

   - The merge takes its runs in G11's order, which the resolve does not give: its streams
     come in the order the sources were asked, and a pod's containers in the order of its
     spec. The page sorts its streams by namespace, pod and container, an earlier instance
     of a container before a later one, as it takes their syncers (`compareStreams`). The
     readers, the merge and `positionsAfter` read that one order, readers with no kept line
     included. The resolve keeps its own order.
   - Two instances of a container that no request serves have no known order: their ids
     order them, the same on every page.
   - The merge takes each reader's lines as a slice: every reader has read the page's lines
     plus one before the merge starts.
   - A continuation with positions hands out a `Prev`: read older, each instance from
     strictly before the first line its reader read, kept or not, and one whose reader read
     none from the window's end. Each position is a line of its own instance, so no tie
     between instances at one timestamp is placed by rank. Decoding it works; reading it
     panics until step 7. Where the grep rejected every line the pages before passed, the
     `Prev` leads to an empty page.
   - The generator has a `live` feature: without it, every window is closed.
   - **A continuation through the service is step 6's.** The second page's reader meets
     the chunk the first page's read wrote, and a demand beside saved lines panics
     (`logsync/forward.go`). Cases 10 to 15 move to step 6. Their tests are written:
     `TestNextGoesOnWhereThePageEnded`, `TestLinesAtOneMomentArePagedOneAtATime` and
     `TestANextAnswersTheSameAfterTheFileIsCleared` carry `pending(t, 6)`. The seeded
     traversal against the real service is step 6's to write.

## Acceptance cases

**Pure logic** (no file, no server, no mirror)

1. Three containers' lines merge in time order. Lines stamped alike come out by pod, container,
   then ordinal. (G11)
2. A message of 10 bytes under a cap of 6 is cut to at most 6 at a character boundary, and says
   how many were cut. (G8)
3. With `ForModel`, a secret that straddles the cap is redacted whole, not cut in half. (G8)
4. A first line larger than `MaxPageBytes` is kept alone, with `page-byte-limit-exceeded`. (G9)
5. Every cursor in `testdata/cursors.json` decodes to its fixture, which encodes to the
   fixture's pinned JSON. The string is not pinned as `encode`'s output: a Go release may
   deflate one JSON to other bytes. A cursor of the old engine's version is `cursor-invalid`.
   (G34)
6. One window named in two time zones encodes to one string.
7. A cursor with its bytes changed is `cursor-invalid`. (G34)
8. A line the grep rejects moves its container's position. A line past the page's cut does not.
   (G12)

**The page**

Cases 10 to 15 move to step 6, with the continuations they read (task 3).

9. A first page shows 10:00:00, 10:00:03, 10:00:05, 10:00:12, and has no `Next`. (G7, G19)
10. With a page size of 2, page 1 shows 10:00:00, 10:00:03. Its `Next` shows 10:00:05, 10:00:12.
    (G18)
11. Two containers writing three lines each at 10:00:00 are paged through one line at a time,
    each line once. (G11, G18)
12. `web-1`'s pod is deleted after page 1. Page 2 shows `web-2`'s lines. (G20)
13. A `Next` sent after the log file is cleared shows the same lines. (G18)
14. A page that has its lines waits on no reader still reading.
15. The seeded tests pass against the service, with one container and then with several, and
    `Next`. They are first run against the service here, from step 4. (G18)

## What still panics

- A file that already holds some of the range (step 6), so any continuation through the
  service.
- `PageFromLast` and `Prev` (step 7).
- Any failed read (step 8).
- A cursor with padding or `Seen` (step 10).
- `Follow` (step 12).
