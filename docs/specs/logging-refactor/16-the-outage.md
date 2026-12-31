# Step 16: The outage

Step 16 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user is tailing two pods and one pod's node drops off the network. The other
pod's lines keep coming, and the quiet pod is tried again. If it comes back within two minutes,
its lines arrive with none missing, and the user is told nothing. If it does not, it is excluded
from the view, the warning of [step 8](8-failures.md) names it, and the tail goes on.

The rule:

> **A failing container never ends an otherwise healthy tail.**

This step also builds every way a tail does end.

Every example uses a tail of `web-1` and `web-2`.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Webview | `apps/desktop/src/lib/log-viewer/`, `logs-client.ts` | Exclusions from a tail's frames. `Ended`'s code |
| Tools | `internal/tools/logswatch` | `LogsWatch` tells the model what was excluded, and why a tail ended |
| Tail | `outage.go` | The clock for one failing container |
| Tail | `tail_exclude.go`, `tail_ending.go` | The notices, the exclusion, the endings |

The syncer's follow already reports a failure and tries again (step 12). This step is what a tail
does about it.

## Design

### 1. An outage

A live tail's lines are not sorted by time, so a container that drops out for a moment breaks
nothing.

1. The tail goes on sending `web-2`'s lines.
2. It says nothing yet. Showing a retry is a [next step](next-steps.md#1-log-stream-health).
3. The syncer tries `web-1` again under its backoff.
4. If a try works within **two minutes**, `web-1`'s lines arrive, starting after the last one
   sent. None is lost.
5. If no try has worked after two minutes, the tail **excludes** `web-1`'s instance. It sends a
   `stream-excluded` notice with the exclusion, lets go of the follow, and goes on.

**The syncer reports, the tail decides.** `Following.State` says when a failure began and whether
the follow is connected, and `Following.Changed` wakes the tail when that changes. The tail holds
the clock, excludes, and sends the notice.

**When a try has worked.** A try has worked when it saves a line, or when its connection has
stayed open for **10 seconds** with no error. An answer of 200 that breaks a second later has not.
Lines saved before the outage and sent during it are not a try that worked.

**When the two minutes are up:**

- A try with no answer yet is cancelled, and the instance is excluded.
- A wait between tries is cut short, and the instance is excluded.
- A try that is connected, but for less than 10 seconds, is left to finish its 10 seconds.

**An outage that ends in recovery sends nothing.** An outage starts at the first failed try and ends
when a try works or the instance is excluded.

**The backoff**: a failed follow waits the retry, doubled for each failure in a row up to a cap.
A follow that ran for the cap, or saved a line, starts the count again.

Both numbers are settings (`settings.outageLimit`, `logsync.Timing.Steady`).

### 2. Exclusions in a tail

A tail follows the rules of [step 8](8-failures.md#3-an-exclusion), with these of its own:

- **A tail opens with the view's exclusions** (`TailRequest.Excluded`, or its cursor's). It
  starts no reader for an excluded instance.
- **Catching up excludes as a page does**, after a page's three tries, and the live part keeps
  the exclusion.
- **A tail hands out no cursor**, so each `stream-excluded` notice carries the exclusion. The
  viewer adds it to the view's set, and sends the set with the next page or tail.
- **An excluded instance is never tried again by the tail.** A restart of the container, or a
  pod that replaces its pod, is a new instance: `reconcile` starts a reader for it.
- **A 403 excludes at once**, as `denied`. An answer that explains nothing excludes at once, as
  `read-failed`.

### 3. What does not exclude, and does not end a tail

| What happened | What the tail does |
| --- | --- |
| A pod is deleted | Goes on with the others. An outage of its container ends with it |
| A container has not started | Waits for it, and says nothing |
| A quiet connection closed with no error | Opens it again, and says nothing |
| A finished container | Reads it to its end once |
| An earlier instance that holds up a later one | Waits for it. Its own outage excludes it, and the later one goes on (step 15) |

### 4. What ends a tail

| What happened | The ending |
| --- | --- |
| Every instance in the view is excluded | `Ended`, `read-failed` listing them, or `unauthorized` when all are `denied` |
| A 401 | `Ended`, `unauthorized` |
| The cluster is disabled, or its identity moved | `Ended`, `revoked` |
| Every source is finished or gone (step 14) | `Ended`, `finished`, after their last lines, naming each gone source |
| The view grows past 100 containers | `Ended`, `too-many` |
| The log file closes under it, or a mirror watch fails | An error, with no frame |
| The caller cancels | Nothing: no frame and no error |

- **A source is finished when no new line can come from it.** A pod is finished when its phase
  is Succeeded or Failed: a stopped container in a pod that will restart it is not. A Job is
  finished when it is Complete or Failed and its pods are finished. No other workload is ever
  finished, since it can get new pods.
- **The first row waits for new pods, not new instances.** A tail of pods named by themselves
  ends when every instance is excluded, though a container could restart. The caller opens a new
  tail to read the new instance.
- **A view whose every instance is excluded but whose workload may still get new pods does not
  end.** It waits for them, as a Deployment scaled to zero does.
- **An ending the user can read is an `Ended` frame, not an error.** Any refusal is one.
- **A tail delivers what it holds before it ends.**
- **A tail that ends releases what it holds**: its follows, its rows, its watches.

**To resume after a drop or a close**, the caller opens a new tail with the same `Since` or
cursor, the cursor of the last line it has from each instance as `Seen`, and the view's
exclusions. A tail that started from now resumes with its `ResolvedAt` as `Since` (G43).

**A caller does not open a tail again by itself after `Ended`.** The cause usually still holds,
so the new tail would end the same way. A person may try again. That is the cursor tail's
contract, and every ending in the table above keeps it.

### 5. The viewer

- **A `stream-excluded` notice from a tail joins the view's set**, and the warning of step 8
  shows it.
- **`Ended` carries its code.** The frame type gains `code`, and the client adapter passes it
  on.
- **`Ended` with `read-failed` leaves the view usable**: it stops following and shows the
  warning. Reload reads the view again.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **The viewer and `LogsWatch`.** Built against the wire, with a fake client that sends the
   notices and `Ended`. Status: Done.

   - `LogsTailInput` gains `excluded`, passed to `TailRequest.Excluded`. `Client.tail` takes,
     after `seen`, a function answering the view's exclusions as they stand, which it reads on
     open and on each reconnect. The inline card sends those of every page it read on.
   - A follow's `Notice` carries `exclusion` on a `stream-excluded` notice. The window joins it
     to the view's set as it arrives: a line the follow sent before the notice is kept, one
     after is dropped. The lines wait as one batch for the animation frame, and a pause, a
     scroll up, a page or the follow's close takes the batch first, so none is let go. The
     window and the inline card each hold their exclusions in an `ExclusionSet`. The logs
     client keeps the tokens a tail made and sends them with the view's on a reconnect.
   - `Ended` carries `code`. The window stops following on any `Ended` and leaves the view as
     it was, so `read-failed` needs no case of its own: both edges page, the warning shows each
     exclusion, and Reload lands again. An `Ended` with a blank reason shows its code. An
     `Ended` that arrives while the window is paused or scrolled up counts too.
   - The fake client names an instance it excludes under a follow once, in a notice that
     carries the exclusion, and never reads it again in that follow. `endFollows` takes a code.
   - `LogsWatch` prints each instance a notice excluded, once by `logs.Exclusion.Key`, ahead of
     the notices under a budget of their own, formatted as it arrives. Past the budget it counts
     them and keeps no key. An `Ended` with no reason ends the watch with its code.
   - Acceptance cases 1 to 3.
2. **The endings.** Section 4, and the `Ended` frame. Status: Done.

   - `viewEnding` says when nothing more can come from the view: each source is gone, or no
     reader of it still reads and it is finished or a pod whose instances are all excluded and
     none starting (`reading.starting`, by source). It reads each reader by its `prospect`
     alone. A previous instance that is done says nothing of whether its pod can give more,
     and one read to its end that a plain request serves, a waiting container's last one too,
     keeps the tail open for the restart. An instance the tail is past is skipped, whatever
     excludes it, and counts toward no ending. A view whose every source ends by its
     exclusions, a finished pod only where no instance of it was read, ends `read-failed`, or
     `unauthorized` when each was denied (`excludedEnding`). Any other ends `finished`, naming
     the sources that finished, then those gone (`finishedEnding`). `Ended` stays a
     `Refusal`, so `read-failed` names its containers in the reason, as
     `namespace/pod/container`.
   - A tail's resolve says which sources are finished (`reading.finished`): a pod whose phase
     is Succeeded or Failed, and a Job that is Complete or Failed with no unfinished pod,
     whatever the filters keep. `noteSources` keeps the answer.
   - `tail.end` asks once the tail has caught up, then after every turn, answer, reconcile and
     given-up reader. A refusal ends the tail through it too: a 401 a demand answers, a
     revoked claim, which the live loop watches (`Claim.Revoked`) and a follow's open can meet,
     or a fatal failure that ended a follow (`FollowState.EndedBy`), which the loop hears of
     through `Following.Changed`. A follow the loop gives back leaves such a failure with the
     tail (`tail.release`, the one way it does), and `tail.end` asks for it ahead of the
     view's ending, so neither a reader's last turn nor a joiner that left can lose it. So
     every ending drains each reader before `Ended`.
   - A refusal while catching up leaves each reader at its place in the pages sent
     (`tail.stand`), and the drain sends what the file holds past them.
   - A live demand that ends `Ended` because its pod is gone waits for the view's next resolve
     (`awaitView`, as a `Replaced` that saved nothing does), across what its read proved. So
     does a probe that finds its pod gone, or its instance gone from the mirror
     (`logsync.ErrMoved`) once its tries are spent: it excludes nothing. Every failed read a tail
     meets, a probe's, a joiner's or a demand's, is classified by `failureOf`. The `denied`
     and `Failed` answers are tasks 3 and 4's.
   - A reader is excluded one way before the tail is live (`tailReader.exclude`), and keeps
     the hole it owes its instance, which the tail names as it ends: the cursor's, and one
     the catch-up page that excluded it passed.
   - Acceptance cases 16 to 24. Case 16's instances are excluded by their probes: the
     exclusions task 3 makes live count the same way, through their readers. Case 18 runs
     over a hand-built live tail, and over a follow the cluster answers 401.
3. **Exclusions in a tail.** Section 2. Status: Done.

   - `LogsTailInput`'s `excluded` is task 1's, so this task changes no schema.
   - `failureOf` classifies a follow's ending too, so a probe, a joiner's probe, a demand and a
     follow each answer a failed read the same way. `readExclusion` makes the exclusion: a 403
     as `denied`, any other failure as `read-failed`, in the status's own words.
   - The read that met a status says whether it answers for the instance
     (`syncer.answersInstance`): the mirror shows it served as the GET asked, and its
     container not waiting to start again (`kubelet.Log.Waiting`). A demand's answer that does
     not is `Outcome.Stale`, which `demandFailure` reads as `failureStale`, and a follow tries
     such a status again. A failure a try may mend, its tries spent, is `failureRetryable`:
     a live demand's runs the outage, and any other read's excludes as `failureExcludes`
     does. A 403 answers however the
     instance is served. A probe that meets such a status fails as `logsync.ErrStale`, which
     `failureOf` reads as `failureStale`.
   - A follow ends by a status no try mends and keeps it (`FollowState.EndedBy`), as it keeps a
     fatal failure, from the failure on. The tail reads `EndedBy` when the follow changes,
     before a walk and before a reader's last one ends it, before its demand's answer, before
     it leaves the view and as the tail ends (`tail.followEnded`). A fatal one ends the tail.
     A refusal excludes the instance at once. A fatal failure outranks a refusal: a demand's
     is taken though its reader waits on it no more.
   - A catch-up page's demand that is `Stale` excludes nothing: its reader stops as one
     `Replaced` does (`reader.catchingUp`), and the live part reads on.
   - A previous log's follow that ends `stream-skipped` excludes nothing: the tail names the
     log at once, and once the follow has ended gives it back and reads the file's lines to
     the end (`followUnserved`), so the container's next instance gets its turn.
   - `tail.exclude` queues the reader for its container's turn (`readerLeaving`). There
     `sendLeaving` sends what the file holds of the instance, a notice for a hole no line
     carried, then the `stream-excluded` notice, and the reader is `readerExcluded`. An
     instance behind an earlier one waits for that turn, so lines stay in restart order and
     none is lost. A tail that ends, or a reconcile that sees the pod deleted, sends all three
     first. A pod that leaves the view another way sends the `stream-excluded` notice alone
     (G39).
   - An excluded reader's lines wait in one place, `tail.drain`, for one signal
     (`tail.settle`): its cancelled demand has returned, its follow has ended where a failure
     ended it, and the file's writer has written every batch it was handed
     (`logsync.Registry.Settle`). A follow another tail shares reads on, so its release says
     nothing of its lines. A line such a follow had received and not yet handed over is past
     the exclusion, as every later line is: the drain stops at the newest line the file
     held once the reads settled (`tailReader.settledAt`), however long the reader waits
     for its turn. A settle that cannot read that line fails the tail rather than drop the
     bound. The reader keeps its follow until its turn, so a
     fatal failure the follow meets meanwhile still ends the tail.
   - A settle is one of the loop's events (`tail.settles`): the reader queues for its turn
     only once its reads have settled, and the loop goes on with every other reader
     meanwhile. A demand hands its answer to the loop before it counts as returned, so the
     loop has taken it by then. A reconcile that sees the pod deleted while the reads
     settle leaves the reader, and each later instance of its container, to its turn, so
     lines keep restart order; the reader keeps the deletion, which the mirror may forget
     first (`tailReader.podDeleted`). A pod that leaves the view another way sends its
     notice at once, without waiting.
   - An ending is what the tail knew when it began to end. It reports every refusal and
     exclusion met by then, and the answer of each piece of work still out, as the work
     answers: before it ends, the tail cancels each demand and each joiner's ask for a
     follow, and takes every answer still to come, as the loop does
     (`tail.collect`). A refusal first met after that, as a follow's during the drain,
     is past the ending, as a line past an exclusion is. A fatal failure the tail knows of
     by its drain, the one that began the ending, one the answers it takes hold (a
     cancelled read's whose GET met it first too) or one a follow ended with, ends the tail in place of the ending it had,
     though the drain fails after it (`tail.endingAtClose`). One met after that is past the
     ending too: the caller's next request meets it. An answer dropped because its
     reader left still ends the tail when it is fatal.
   - A live exclusion is its reader's alone. `viewEnding` reads it by the reader's `prospect`,
     which is `prospectReading` until the notice is sent, and `retire` drops a deleted pod's
     with the reader.
   - A probe that finds the container waiting to start excludes nothing: the reader has no edge
     and reads from the tail's start. A demand that meets it waits for the next resolve
     (`awaitView`, G39), and a resolve that shows the container still waiting leaves the reader
     waiting (`stay`). A live `Failed` answer whose tries are spent is task 4's.
   - Step 13's tests meet cases 13 and 14. Case 15 is
     `TestALiveTailExcludesAnInstanceTheClusterRefuses`. Case 16 also runs with each instance
     excluded live. Case 18 is task 2's `TestATailWhoseFollowMeetsA401EndsAsUnauthorized`.
4. **The outage.** `outage.go`, tested as a value under `testing/synctest`, then in the tail.
   Status: Done.

   - Each live reader holds its clock in its `liveState` (`tailReader.outage`), so a reader
     that stops, is excluded or leaves the view drops it with the rest. An outage names
     its holder: the follow, or with no follow trying, the reader's demands.
   - `outage.observe` starts the clock at the follow's `FailingSince`, which may predate the
     tail's hold, and ends it once `Failure` clears. Past the limit it excludes, unless a
     try is connected: that try finishes its `Timing.Steady`, no timer runs meanwhile, and
     the follow's next change decides.
   - A follow's `FailingSince` begins anew when the kind of its failure changes
     (`kubelet.FailureKind`), so an outage after a wait for a container to start has the
     limit to itself.
   - `observeFollow` is the one look at a follow's state: at each `Following.Changed`,
     once as the reader's listen opens, and when an outage runs out (`observeOverdue`).
     A failure a try may mend runs the clock. A status that does not answer for the
     instance, a gone pod and a failure that ends the follow run none: those are
     `followEnded`'s and the next resolve's.
   - An outage that runs out excludes nothing itself (`ranOutBy`): it asks for the view's
     next resolve, and `reconcile` excludes the instance through task 3's `tail.exclude`,
     as `read-failed`, where the view still shows it. A deleted pod has left the view
     and is drained (case 12); a mirror that cannot answer, or answers for another
     server, ends as any resolve does. Until then the reader sends no demand; one in
     flight goes on, and one that works ends the outage. The resolve looks at the follow
     again before it excludes, since it may have mended while the resolve read, and a
     reader whose outage stops running out walks again: a quiet follow may commit
     nothing to wake it. The excluded reader keeps its follow until its turn, as any
     live exclusion does, so a fatal failure the follow meets meanwhile still ends
     the tail.
   - A demand whose own read saves a line has worked (`logsync.Demand.Saved`, called
     after each batch the read writes): it ends the clock its demands hold, though it
     reads on, so a demand catching up on a long backlog is not cut off. One that saved
     a line and then failed starts a clock of its own. Another caller's commits, and a
     demand waiting in the syncer's queue, save nothing of the demand's.
   - A live `Failed` answer whose tries are spent on a failure a try may mend
     (`outageFailed`) walks what the read saved, and the next demand of the gap waits
     (`tailReader.retryLater`). While its follow tries, it waits `Timing.RetryCap`: a quiet
     follow may commit nothing to wake the reader. With no follow trying, none or one
     that has ended, the failure holds the clock (`outage.demandFailed`) and the next
     demand goes at once. Either way a `Retry-After` its tries had no time for holds the
     next demand back until then, whoever holds the clock.
   - A demand that works, or meets an answer the tail waits out, `Replaced` too, ends
     the clock its demands held. A demand that finds its log unserved ends any clock
     (`unfollow`).
   - A demand failed by its follow's fatal failure ends the tail. An answer logsync never
     gives is an error (`errUnknownEnding`).
   - An exclusion made from a demand's failure keeps the demand's words, said once
     (`readExclusion`).
   - Cases 4, 5, 6 and 8 to 11 run over a live tail of two readers, each following a
     scripted `logstest.Backend` through a real registry under `testing/synctest`. Cases 7
     and 12 run through `TailFromCursor`; `TestAnInstanceThatLeavesTheViewEndsItsOutage`
     pins the clock case 12 drops.

## Acceptance cases

**The viewer**

1. A tail sends `stream-excluded` for `web-1`. The warning names `web-1`, and the next page the
   viewer asks for carries the exclusion. (G32)
2. The wire sends `Ended` with `read-failed`. The view stops following and stays usable. (G42)
3. `LogsWatch`'s result names each container the tail excluded, and why the tail ended.

**The outage** (under `testing/synctest`)

4. The connection to `web-1` fails, and a try works one minute later. The tail sent `web-2`'s
   lines all along, no notice, and then `web-1`'s lines with none missing. (G40)
5. `web-1` fails for two minutes. The tail sends `stream-excluded` for `web-1`, and goes on
   sending `web-2`'s lines for an hour. (G40)
6. `web-1` works again after it was excluded. The tail sends none of its lines. (G29)
7. `web-1` restarts after it was excluded. The tail sends the new instance's lines. (G28)
8. A try to `web-1` hangs with no answer. `web-1` is excluded two minutes after the first failed
   try. (G40)
9. Every try to `web-1` is answered 200 and breaks a second later with no line. `web-1` is
   excluded when the two minutes are up. (G40)
10. A try to `web-1` connects five seconds before the two minutes are up and stays open. `web-1`
    is not excluded. (G40)
11. `web-1` is quiet, fails, and connects again without writing a line. Ten seconds later it has
    recovered. An hour later it fails again, and it has two minutes again. (G40)
12. `web-1`'s pod is deleted during its outage. Nothing is excluded. (G27)

**Exclusions**

13. A tail opened with `web-1` excluded sends no line of `web-1`, and the kubelet is asked for
    none. (G40)
14. `web-1` fails three times while a tail catches up. The tail sends `stream-excluded`, the rest
    of the old lines in time order, and goes live with `web-2`. (G40)
15. `web-1` answers 403 during a tail. The tail excludes it as `denied` and goes on with `web-2`.
    (G40)

**The endings**

16. `web-1` and `web-2` are pods named by themselves, and both are excluded. The tail ends with
    `read-failed` listing both. (G42)
17. Both pods of a Deployment are excluded. The tail does not end, and reads a pod the Deployment
    adds. (G42)
18. `web-1` answers 401. The tail ends at once with `unauthorized`. (G42)
19. `web-1`'s quiet connection is closed with no error. The tail goes on, with no notice. (G42)
20. `web-1` and `web-2` are pods named by themselves, and both reach Succeeded. The tail sends
    each one's last lines, then `Ended` with `finished`. (G42)
21. The log file is closed under a tail. The tail ends `replaced`, and its caller opens it again. (G42)
22. A tail that ends on its own closes its mirror watches.
23. Every container of a Deployment's pods stops. The tail does not end, and reads the instances
    that restart. (G42)
24. A tail of a Job ends with `finished` once the Job is Complete and its pods are finished. A
    tail of a CronJob does not end when one of its Jobs completes. (G42)

**By hand**, with the desktop app on a real cluster, before the landing:

25. Open a view of two pods on two nodes, and stop the kubelet on one node. The tail goes on with
    the other pod, and after two minutes shows a warning that names the
    container. It keeps following. (G40)
26. Start the kubelet again. No line of the excluded container appears. Reload, and the view has
    every line of both. (G29)

## What still panics

- The follow's grace, and shutdown (step 17).
