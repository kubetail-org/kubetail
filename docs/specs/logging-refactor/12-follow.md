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
| Syncer | `syncer.go` | `Handle.Cover` at the follow's stretch |
| Syncer | `follow.go` | The follow, its check, and `Following` |
| Test fixtures | `logstest/server.go` | A follow that stops at a rotation, as before Kubernetes 1.29 |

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
- **It writes in batches**, and each commit pings the file's bus. `Committed` is the last place
  saved.
- **The stretch past `Committed` is its own.** Coverage marks a gap there as `Tailed`. A demand
  never reads it.
- **A follow that resumes at a saved line extends that line's chunk** when its GET returned the
  line's moment whole.
- **A finished instance's follow ends** with its chunk closed at its last line. It does not mark
  at-end: a follow cannot tell a log's end from a quiet moment.
- **A follow the file's writer cannot keep up with** closes its chunk at the last saved line and
  reads again from now. The stretch between is a live gap.
- **A follow claims the cluster for itself**, and holds the claim for its whole life. A start
  that cannot take it fails.
- **A follow that fails reports it.** `Following.State` says whether it is connected, and when a
  failure began and what it was. It tries again under a backoff for as long as a holder remains.
  What a caller does about a failure is its own rule (step 16).
- **A second holder starts no second GET.**

### 3. Waiting at the follow's stretch

A follow reads lines before it saves them. The syncer keeps two places of it:

- **`Received`**: the last line the follow has taken off the wire.
- **`Committed`**: the last line it has saved.

A reader holds no follow and reads neither place. At the follow's stretch it sends a demand, as
at any gap, and `Handle.Cover` answers from the two. Such a demand sends no request and waits in
no queue.

Between the follow's start and `Committed` the follow saved every line, though the janitor may
evict some since. Between `Committed` and `Received` the follow holds lines the file does not.
A follow from the log's beginning has no place to give coverage before its first commit, and a
nil tail tells `CoverageOf` that no follow runs. This step gives coverage a tail at the
beginning, so every gap of the row is `Tailed` until then. The follow owns only what lies past
`Committed`: a gap the janitor leaves below it is demanded
as any gap, since the follow will not send those lines again.

- **A reader crosses the follow's stretch up to `Committed`.**
- **A demand waits only for lines the follow holds.** The syncer notes `Received` when the demand
  comes. If it equals `Committed`, there is nothing to wait for. If not, the demand waits until
  `Committed` reaches the place noted, and no further, and ends Covered.
- **A quiet container costs no wait.** A healthy follow that has received nothing new has
  `Received` equal to `Committed`. The demand ends Live at once, and the reader stops Live: a
  page ends there, and a tail waits.
- **The wait is short and bounded.** A follow saves what it holds within its flush interval,
  whether or not more lines come. A demand that has waited two flush intervals ends Failed.
- **A page's view of a followed container is as of the follow's last receipt.** A line the
  kubelet has not sent yet is on the next poll, once: `Follow` keeps a position per instance.
- **A follow that is not connected proves nothing past `Committed`**, though it holds no line.
  A page's demand never ends Live on it: it waits within the page's tries, then ends Failed,
  and the page excludes the instance ([step 8](8-failures.md)). A tail that holds the follow
  gets Live, and judges the outage by its own clock ([step 16](16-the-outage.md)).
- **A stretch below the follow's start is demanded and read** as any gap is.

Example: a follow started at 10:00:30 and has saved up to 10:00:40, while holding 10:00:41 and
10:00:42 in memory. A page going newer from 10:00:35 to 10:00:42 waits for the commit, then
returns all eight lines.

### 4. A quiet follow is checked

A kubelet before Kubernetes 1.29 can keep a follow on the file it opened, so the follow gives
nothing past that rotation (G50). Its connection stays open and looks healthy. A follow
cannot tell that from a quiet container, so it asks the cluster.

- **A connected follow that has received nothing for `FollowCheck` checks** (30 seconds by
  default, a parameter). A follow that is receiving lines, or not connected, sends no check.
- **A check is one GET under the follow's claim**, with no follow: `tailLines=1` and a
  `limitBytes` of 64. Its answer opens with the time of the last record the cluster serves, a
  part of a split message included, which every kubelet stamps
  and the limit keeps the time and cuts the message
  ([step 3's table](3-test-ground.md#5-the-kubelet-checked-on-a-real-cluster), `tail-limit`).
- **A follow has a mark, the latest time it has accounted for**: `Received`, or its start while
  it has received nothing, moved on to the time of each check that reopened it.
- **A check whose time is after the mark reopens the follow** from `Committed`, as after a
  quiet connection closed with no error, and moves the mark to its time. While the follow has
  received nothing, a time in the second of its start counts as after it, since a follow starts
  at a whole second. The new GET cannot join a line rotated away, so its first line carries a
  hole (G47). `Following.State` stays connected, and the reopen is logged with no line in it.
- **A check whose answer is empty, opens with no time or is not after the mark, or that fails,
  changes nothing.** A follow that receives a line while its check runs drops the check's
  answer. The next check comes `FollowCheck` later.
- **A healthy follow reopens at most once for one record.** The last record can be later than
  `Received` with no line missing: the last part of a split message, which arrives at its first
  part's time, or a part of a message still being written. The reopen that follows gives
  nothing new, and the mark it moved keeps the next check quiet.
- **No check reads the Kubernetes version.** It catches any follow left on an old file once that
  file ends, on any kubelet (G50).

A check compares times to the nanosecond, so a line later in `Received`'s own second is seen. A
line with `Received`'s exact timestamp is not (G48).

Example: a follow of `web-1` has received up to 10:00:40.1 when the node rotates the log, on
Kubernetes 1.28. The container writes one more line, at 10:00:40.9. At 10:01:10 the check finds
the last record at 10:00:40.9, and the follow opens again from 10:00:40.1. The line arrives,
with a hole.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **`Follow` and the poll.** Status: Planned.
2. **The reader demands at the follow's stretch**, over a syncer a test scripts. Status: Planned.
3. **`Cover` answers at the follow's stretch.** Tested over a follow a test drives.
   Status: Planned.
4. **The follow.** Status: Planned.
5. **`logstest.Server` answers a follow as a kubelet before 1.29**, behind a field: a follow
   gives nothing written after the first rotation since it opened, and stays open. The table's
   `before` for that row runs against it. Status: Planned.
6. **A quiet follow is checked.** Status: Planned.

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
   10:00:35 to 10:00:40 and stops Live.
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

**The check**

20. On a fake that answers as before 1.29, the log rotates under a follow of `web-1`. Within
    `FollowCheck` of its last line, the follow reopens from `Committed`. Every line of the new
    file arrives, and the first carries a hole. (G50)
21. A follow of a quiet, healthy container sends one check each `FollowCheck` and reopens
    nothing.
22. A follow that receives a line each second sends no check.
23. A follow that is not connected sends no check.
24. A follow that receives a line while its check runs drops the check's answer and does not
    reopen.
25. A check that fails changes nothing, and the next one runs `FollowCheck` later.
26. On a fake that answers as before 1.29, the new file holds one line, in the second of the
    follow's last line and after it. The follow reopens and the line arrives.
27. The cluster's last record is the last part of a split message the follow has received,
    stamped after its first part. The follow reopens once, gives no line twice, and the next
    check reopens nothing.
28. A follow starts from now on a log that holds an older line, and receives nothing. A check
    reopens nothing. On a fake that answers as before 1.29, a line written to the new file after
    the follow's start reopens it, and the line arrives.

## What still panics

- `TailFromCursor` (step 13).
- The follow's grace after its last holder (step 17).
