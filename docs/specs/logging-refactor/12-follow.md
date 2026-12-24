# Step 12: Follow

Step 12 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user scrolls to the bottom of a log and new lines keep arriving.

A page at the end of a live window hands out `Follow`, a cursor to poll for lines written since.
Under it, the syncer keeps one live read open per container instance: the **follow**.

This step also fixes [#2824](https://github.com/kubetail-org/kubetail/issues/2824): a page that
reaches lines a follow has read but not saved waits for them.

Every example uses `web-1`, with a line every second from 10:00:00 on.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Fetch | `fetch.go` | A live window. `Follow`. A poll |
| Fetch | `position.go` | A late line, on the next poll |
| Reader | `reader.go` | Waiting at the follow's stretch |
| Syncer | `follow.go` | The follow, and `Following` |

## Design

### 1. A live window and its poll

- **A window is live** while its end is open, lies in the future, or its counted `After` has not
  yet been filled.
- **A live window's newest page sets `Follow`**, never beside `Next`.
- **A `Follow` page answers like any other**: with `Follow` again when there is still nothing
  newer, or `Next` once there is more than a page.
- **A poll reads each container on from its own last line.** So a line stamped among lines
  already delivered is on the next poll, once. A container whose clock runs behind loses nothing.
- **A view with no container answers an empty page that polls.**
- **A counted `After` fills by polls** as its lines arrive.

A poll uses no follow. It is a page, and its demand reads the newest gap. The follow is for a
tail (step 13), and for a page that meets one.

### 2. The follow (`follow.go`)

A follow is one forward GET that stays open as the log grows.

- **It starts at the later of the stream's newest saved line and the place its first holder asks
  for.** It never reads what lies below every holder.
- **From now it reads from `sinceTime`, never `tailLines=0`.** A GET from the end numbers its
  first moment from wherever it joined it.
- **It writes in batches**, and each commit pings the file's bus. `Following.Committed` is the
  last place saved.
- **The stretch from its start to the live end is its own.** Coverage marks a gap there as
  `Tailed`. A demand never reads it.
- **A follow that resumes at a saved line extends that line's chunk** when its GET returned the
  line's moment whole.
- **A finished instance's follow ends** with its chunk closed at its last line. It does not mark
  at-end: a follow cannot tell a log's end from a quiet moment.
- **A follow the file's writer cannot keep up with** closes its chunk at the last saved line and
  reads again from now. The stretch between is a live gap.
- **A follow that fails reports it.** `Following` says whether it is connected, and when a
  failure began and what it was. It
  tries again under a backoff for as long as a holder remains. What a caller does about a failure
  is its own rule (step 16).
- **A second holder starts no second GET.**

### 3. Waiting at the follow's stretch

A follow reads lines before it saves them. `Following` reports two places:

- **`Received`**: the last line the follow has taken off the wire.
- **`Committed`**: the last line it has saved.

Between the follow's start and `Committed` the file is whole. Between `Committed` and `Received`
the follow holds lines the file does not.

- **A reader crosses the follow's stretch up to `Committed`.**
- **A reader waits only for lines the follow holds.** When it reaches `Committed` it notes
  `Received`. If the two are equal, there is nothing to wait for. If not, it waits until
  `Committed` reaches the place it noted, and no further.
- **A quiet container costs no wait.** A healthy follow that has received nothing new has
  `Received` equal to `Committed`. The reader stops there at once: End for a page, Waiting for a
  tail.
- **The wait is short and bounded.** A follow saves what it holds within its flush interval,
  whether or not more lines come. A reader that has waited two flush intervals stops Failed.
- **A page's view of a followed container is as of the follow's last receipt.** A line the
  kubelet has not sent yet is on the next poll, once: `Follow` keeps a position per instance.
- **A follow that is not connected proves nothing past `Committed`.** A page's reader waits for
  it within the page's tries, then stops Failed, and the page excludes the instance
  ([step 8](8-failures.md)).
- **A stretch below the follow's start is demanded and read** as any gap is.

Example: a follow started at 10:00:30 and has saved up to 10:00:40, while holding 10:00:41 and
10:00:42 in memory. A page going newer from 10:00:35 to 10:00:42 waits for the commit, then
returns all eight lines.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **`Follow` and the poll.** Status: Planned.
2. **The reader waits at the follow's stretch.** Tested over a `Following` a test drives.
   Status: Planned.
3. **The follow.** Status: Planned.

## Acceptance cases

**The page**

1. On a live window, the newest page sets `Follow` and no `Next`. (G5)
2. After `web-1` writes one more line, a poll shows it and sets `Follow` again. (G5)
3. A poll with nothing new shows no line and sets `Follow` again. (G5)
4. `web-1`'s clock runs slow. After a page that showed 10:00:12, `web-1` writes a line stamped
   10:00:08. The next poll shows it, once, and no later poll does. (G12)
5. A view no pod passes answers an empty page with `Follow`. (G35)
6. A page read while a follow of `web-1` holds lines it has not saved shows every line. (G18)

**The reader**

7. With a follow that has saved up to 10:00:40, a reader going newer from 10:00:35 returns
   10:00:35 to 10:00:40 and stops Waiting.
8. After the follow's next commit, the same reader returns the new lines.
9. A page's reader at a follow that stays disconnected stops Failed after the page's tries.
10. A follow of a silent, healthy container: a reader that reaches `Committed` stops at once,
    with no wait. A test pins that no timer runs.
11. A follow holds two unsaved lines and the container then goes silent. The reader gets both
    lines within one flush interval.
12. A stretch below the follow's start is demanded and read.

**The syncer**

13. A follow from 10:00:30 saves each new line, and `Committed` moves with each commit.
14. A demand for a stretch past the follow's start sends no request.
15. A second holder of a running follow starts no second GET.
16. A follow whose connection breaks reports the failure and its start time, tries again under
    the backoff, and goes on from the last line saved with none lost.
17. A follow resumed at the stream's newest line extends that line's chunk.
18. A follow whose batch the writer cannot take in time closes its chunk and reads from now.
19. The seeded tests pass with a follow open on one container while pages are read.

## What still panics

- `TailFromCursor` (step 13).
- The follow's grace after its last holder (step 17).
