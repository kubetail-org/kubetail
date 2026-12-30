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

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **`Follow` and the poll.** Status: Done.

   - The reference model counts a counted `After` only up to the first page's clock, or up to
     `Until` where that is later (`countedAfterEnd`), and leaves the rest to polls (G5). The
     seeded tests run the service on live windows (`features.live`).
   - A page going newer that reaches a live window's end (`reachesEnd`) sets `Follow` in place
     of `Next`. Each instance goes on from its own last line. A poll that passed no line hands
     back the cursor it was given, and one that finds more than a page sets `Next`. A view
     with no container answers such a page.
   - A cursor that has reached the live end carries `follow`, and so does every cursor handed
     on from it. Its reads of a counted `After` that owes lines have no far bound: past the
     first page's clock the count fills by polls.
   - A live window's newest page read older sets `Follow` too (`pollBack`): each instance goes
     on past the newest line the page read. The `Follow` owes what the page found its counted
     `After` still owes, or holds the edge the page found of it.
   - A cursor counts each counted padding by its side (`passedBefore`, `passedAfter`), so a
     change of direction or an exclusion leaves what the pages delivered of it. Only a first
     page reads the counted padding behind it. An instance a page has shown every line of in
     a counted `Before` reads on from `Since`, as a poll does: a line it writes there now is
     late, beyond the count (G3).
   - On that page an instance with a `Seen` line goes on from that line. The page cannot tell
     which newer lines the caller holds, so the poll gives them again, unless the caller sends
     its newest line beside the `Follow`. G33 says so, and the reference model does the same.
   - A demand with no far bound that reads a running log to its live end proves the range
     past its last line to the end, with lines or none. The file records none of it, so the
     walk stops at End this once and the next demand reads on from that line. A poll uses no
     follow.
   - The contract's G2 example said the first page holds a line stamped past its clock. The
     line comes on the first poll, and G5 says how far the pages before it read a counted
     `After`.
   - Acceptance cases 1 to 5 are service tests.
2. **The reader demands at the follow's stretch**, over a syncer a test scripts. Status: Done.

   - The reader's coverage has no tail, so its walk meets no `Tailed` gap: the stretch past
     `Committed` is a gap it demands, and a demand that ends Live stops it Live.
   - Cases 7 to 12 run over a scripted syncer. The waits are `Cover`'s, so task 3 pins that no
     timer runs (case 10).
3. **`Cover` answers at the follow's stretch.** Tested over a follow a test drives.
   Status: Done.

   - `Cover` answers a demand past the follow's `since` (`Committed`, else its start, else the
     log's beginning) before the queue (`atFollow`, `stretch.go`). It sends no request.
   - What a demand does is a pure function (`view.step`) of one look at the follow:
     `Received`, `Committed`, the state, the line it waits for, and which of its timers have
     fired. `atFollow` looks, does what the step says, and looks again after each wait. No wait decides inside its
     `select`, so a timer that fires with a commit, a connection or a close fails no demand,
     and each case is a row of the step's table test.
   - A follow that has saved past the demand's place hands it to the queue: the file can hold
     a gap below the follow's first line, which the follow proves nothing of.
   - It waits once for the held lines it reads toward: going newer, those at or past its
     place, since those below lie behind its reader. It notes `Received` at its first look
     (`demandLook.decide`) and waits on the file's bus until `Committed` reaches that place,
     whatever the follow saves below it or receives past it meanwhile. Two `Timing.Flush`
     intervals end it Failed.
   - A connected follow that holds nothing the demand waits for ends it Live with no timer.
   - A disconnected follow makes it wait once, as long as the caller's `Tries.Waits` together.
     A change of the follow's state wakes it to look again and costs it no try. It then ends
     Failed as `read-failed` with the follow's failure. A handle that holds the follow gets
     Live at once, going newer.
   - A demand ends with an error once the syncer or the file has ended: the registry's close,
     which leaves the file open while another claim holds it, or a `Clear`. It reads the
     file's close off the file's context, which ends as the close begins: the bus's receivers
     learn of it later.
   - A demand whose follow is no longer the syncer's starts over: another follow, or the
     queue, has its place.
   - Going older there is no live end. A connected follow ends the demand Covered, with the
     stretch between `since` and the demand proved, once it has saved what it held. From the
     log's beginning the proof starts at `Oldest`, so the walk ends there.
   - A demand going older waits for the last line the follow held when it first looked, then
     answers. A line received during the wait is not waited for, one below the demand's place
     included.
   - **Every Covered answer moves the walk or proves a range.** A reader repeats a Covered
     demand at one place once, for a restart that dropped the span (`errNoProgress`), so an
     answer that only says "ask again" would spend that repeat. A demand the queue meets in a
     `Tailed` gap, a follow having started since `Cover` looked, is such an answer: the queue
     returns `errTailed`, and `Cover` answers the demand at the follow itself.
   - The queue's coverage takes `since` as its tail, read before the file, so the file holds
     every line up to it and no fill reads into the follow's stretch. A read of the gap below
     the follow's start stops at the start, its far bound.
   - The syncer's follow is an atomic pointer, as the follow's own places are: `Cover` reads it
     on its caller's goroutine with no lock. `Handle.follows` says the handle holds the follow.
     Task 4 sets both.
   - The registry's timer is a field (`after`), so a test pins that a quiet follow starts no
     wait.
   - Syncer tests cover acceptance cases 10, 11, 12 and 14, and the syncer's side of 7 and 9.
4. **The follow.** Status: Done.

   - `Handle.Follow` starts at the later of the holder's edge and the row's newest saved line,
     joins the line there as a forward read joins, and extends that line's chunk where the
     file holds it. A follow that cannot join leaves the rest of that moment to a demand: it
     writes from the next second in a chunk linked to nothing.
   - A follow is a hold on its syncer, as a handle is. Its starts and its last release are
     one at a time: a second holder joins the running follow, and a start after the last
     release finds every line that follow saved. One that ended is the syncer's no longer:
     its stretch is a demand's, and the next caller starts another.
   - The follow hands the writer each batch as its lines come, up to `WriteBatch`, so it
     saves what it holds within one flush interval. A batch the writer does not take within
     `Retention.WriteWait`, refuses, or takes and fails to save (`Tail.Failed`) closes the
     chunk and reads from now.
   - The follow publishes itself as one immutable view (`followView`): its read and its
     state. Its run alone replaces the view, and each replacement closes the old one's
     `changed`. A line received or saved publishes none. A demand's look (`follow.look`) is
     one view and one load of its read's places, looked at again if the follow published another
     meanwhile.
   - The follow's start, writer and `received` are one value (`followRead`), replaced as a
     whole when it reads from a new place. A try that ends with lines not handed on replaces
     it too, over the same writer, with `received` back at the last line handed, in the same
     view that clears `Connected`.
   - A demand's wait is for a line of one read. When the follow's read changes, the demand
     waits afresh on what the new read holds, under a timer of its own.
   - A follow that reads from a new place closes its old writer first and waits until its
     writes have landed or failed (`settle`), then starts no lower than the last line saved.
     No demand reads a gap the old writer still owns, and none ends Live below a saved line.
   - A writer that keeps failing with nothing saved between is backed off under `Timing`,
     as a failed GET is. A failure during a GET's backoff stretches that wait to the writer's
     own, so GETs that each hand over a line and break do not read again every `Retry`.
   - A read whose writer has failed is no read a demand waits on (`follow.look`): the demand
     waits as at an outage, through its caller's tries, until the follow reads from a new
     place.
   - The syncer stores its follow under the registry's lock, beside its holders, and `Cover`
     loads it with none. A follow's run clears it as it ends, unless another has taken its
     place, then wakes its waiters (`changed`): a demand looks again and finds it replaced or
     gone. Its last view says `Ended` and its `changed` is closed, so one who loads it as the
     follow leaves waits on nothing. `Follow` counts each hold per follow on the handle that
     starts or joins it (`Handle.follows`), and the `Following`'s release gives one back: a hold on a follow that
     ended is none on the next. Once the registry's close has begun, no follow starts and none
     is joined. A caller waits its turn to start or join under its context, and one whose
     context has ended takes no hold.
   - A new follow reads its start and is published on the syncer's loop, between two requests
     (`syncer.turn`). A fill the queue is serving sampled `since` with no follow, and has no
     bound at the follow's start: a follow published beside it could commit lines the fill
     then reads again. The claim is taken before the turn, and given back if the start fails.
   - `Connected` is set when the GET's response starts (`kubelet.Options.OnAnswer`), and
     cleared when the GET ends, a try that reads again at once included. A try has
     worked once it hands the writer a line, or stays open for `Timing.Steady`. `Changed`
     wakes when the view changes, not with each batch. A demand that comes before the
     GET's backlog arrives ends Live, so a closed window's traversal can end without the
     lines the kubelet had not sent yet, a limit the contract names.
   - A GET that ends clean ends the follow where the mirror shows the instance finished or
     moved; one of a running container is a failure, tried again. A fatal failure ends it,
     reported, whether the GET's or a locate's (`kubelet.FatalError`). So does a status no try
     mends: a 403, or another under 500 that answers for the instance (`failedGet`), a
     previous log's as `stream-skipped`. `FollowState.EndedBy` keeps the failure.
   - The last holder's release ends the follow at once and waits for its chunk's close and
     its claim's release with no grace; a grace panics until step 17.
   - Syncer tests cover acceptance cases 13 and 15 to 18. With the four tasks stacked, service
     tests read pages through `Fetch` at a follow the registry runs: cases 6 to 9, and 14 at
     the page. `TestServicePagesJoinWithAFollowOpen` is case 19: it follows one running
     container of each seeded world, waits until the follow has saved what the kubelet
     serves, then pages it. A page's view is as of the follow's last receipt, so the test
     waits for it.
   - A reader-level test drives a walk through a restart that drops the span a demand at the
     follow's stretch covered: the walk's one repeat is the queue's, which proves the gap past
     the finished instance lost, and the walk reads on.
   - The registry's timer is `Timing.After`, so a service test waits on a demand's timer
     having started.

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

## What still panics

- `TailFromCursor` (step 13).
- The follow's grace after its last holder (step 17).
