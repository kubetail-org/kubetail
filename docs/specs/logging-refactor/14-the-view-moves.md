# Step 14: The view moves

Step 14 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user tails a Deployment through a rollout. Old pods go, new pods come, and
the tail follows them without being opened again.

A tail's view changes while it runs. This step makes a tail watch the cluster mirror and keep its
readers in step with it.

Every example uses a Deployment `web` with two pods, `web-1` and `web-2`.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Tail | `view.go` | The settle, `reconcile` |
| Tail | `tail_live.go`, `tail_ending.go`, `outlook.go` | Mirror events in the loop. A source that is gone. `end`, for a view with no source left or over `MaxStreams` |

Nothing in the reader or the syncer changes.

## Design

### 1. The watches

A tail watches the mirror for what can change its view:

- **The pods** of the view's namespaces, and no others.
- **The workload kinds between a source and its pods.** A Deployment's pod can reach the mirror
  before its ReplicaSet does. The pod is followed once the ReplicaSet arrives, though no pod
  frame says so.
- **The nodes**, when a filter names a label. A node that leaves the zone a view filters on ends
  its pod's stream, with no pod frame.

### 2. `reconcile`

**One function turns the view into readers.** It resolves the scope again, starts a reader for
each stream that joined, and stops the reader of each that left.

It runs after a mirror event, a node change, a reader's end and a retry. It is the only place a
reader is started or stopped.

- **Pod frames settle.** The first frame of a burst arms one wait, the frames after it share it,
  and one resolve follows.
- **A stream that joins starts from the tail's start**, or from its `Seen` entry, not from the
  moment it joined. The start is the tail's `Since`; for a tail from a cursor, the `Since` of
  the cursor's window, or the stream's first line when that is open; and `ResolvedAt` for a tail
  from now. A resumed tail uses the same rule, so it reads a joiner as the first tail did.
- **A pod that leaves and comes back** is read again past the last line it sent.
- **A pod whose node's labels move keeps its reader**, and its next line carries the new labels.
- **A resolve reads one state of the mirror**, whatever commits between its statements.

### 3. A source that is gone

- **A source leaves the view once it is gone by UID.** A pod of the same name with another UID is
  another pod, and is not read in its place.
- **A tail of a pod named by itself ends when the pod is deleted**, whether or not a frame names
  the deletion.
- **A tail of a workload waits when its last pods leave**, as a Deployment scaled to zero and
  back has it.
- **Only the mirror's record of a deletion says an object is deleted.** One the mirror lacks
  may not be listed yet, and one a relist pruned may come back.
- **No workload is ever gone.** Nothing in the mirror says a workload's last pod has left: its
  kinds may still be listing, and its records are trimmed. A deleted workload bound to a UID is
  named in a `source-deleted` notice, once. Its pods are read until each is deleted, and the
  tail waits.
- **A view of several sources ends once every one is gone**, naming each once.
- **A pod deleted under a view that names other sources** leaves the others followed.
- **A deleted pod's saved lines are sent first**, whatever source led to it: what the file
  holds of it, each gap a hole on the next line sent. No request serves a deleted pod, so a
  demand in flight is cancelled and none is made. A pod that left another way, as by its node
  leaving a filter, stops at once. An excluded instance sends none
  ([step 16](16-the-outage.md)).
- **A view with no container yet is not refused.** The tail waits for its pods and reads them
  from its start.

### 4. A mirror that cannot be read

| What happened | What the tail does |
| --- | --- |
| The mirror is syncing | Asks again after the retry |
| The mirror holds no nodes for a node filter | Asks again after the retry |
| The cache is cleared or removed, which closes the log file and ends each watch clean | Ends as `replaced`, whatever it was doing: its caller opens it again from its last cursor and `Seen` |
| The service closes | Ends with an error |
| A watch fails | Ends, with the watch's reason |
| The mirror's answer is cut at its bounds | Ends: asking again would be cut the same way |
| The view grows past 100 containers | Ends, saying so |
| The cluster's identity moved | Ends as revoked, whether a resolve or a read finds it |

Until the view resolves again, nothing is read.

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`.

1. **The watches and `reconcile`.** Status: Done.

   - `tail.watch` starts one goroutine a watch (`view.forward`). It pings `tail.moved`, a
     channel of one, for the bookmark that closes the snapshot and for each frame past it:
     every pod and workload frame, and a node that came, went or moved a label a line
     carries. A node's status alone pings nothing. A watch's end goes to `view.ended`.
   - `tail.live` takes the pings: the first arms a wait of `settings.settle`, the others
     share it, and `reconcile` follows. Its readers in turn are a field, `tail.ready`, so
     `reconcile` can give a reader a turn or take it away.
   - `reconcile` resolves pinned to the tail's server, inside one `ReadActive`, and files
     every row again (`PutStreams`, which writes only what moved). A reader that stays takes
     the new stream, so its next line carries its node's new labels. A new instance gets a
     reader standing at `startOf` of the tail's start cursor, its handle, a follow from its
     log's beginning or its newest saved line, and a listen. One that the start excludes is
     done. A new instance of a container the tail reads gets a reader of its own in the same
     way (`tail.add`), and waits for no other instance.
   - A reader whose instance left (`readerLeft`) cancels its demand, gives up its turn, stops
     listening, and gives back its follow and its handle, keeping its place. Each demand has
     a context of its own for that, and an answer names its demand, so a late one is
     dropped. When the instance comes back, it takes a new handle and follow, and reads on
     past the last line it sent.
   - Left for task 3, as `panic("not implemented: step 14")`: a resolve that fails or finds
     no node for a label filter, and a watch that ends (`watchEnd`). Task 2 builds
     `end`. A reader's demand that fails or ends panics until step 16.
   - A joiner probes no edge: its follow reads from its log's beginning, or from the newest
     line the file holds of it. A new pod's log is short. A long-running pod that joins, as
     under a zone filter, has its whole log read.
   - Cases 1 to 6 and 10 are tested in `view_test.go` through `TailFromCursor`; case 4
     counts a tail's resolves by the statement only a tail's resolve asks, under a settle
     long beside its burst. Which frames ping is tested on `view.forward` itself. Cases 7
     to 9 are task 2's, 11 to 14 task 3's.
2. **A source that is gone.** Status: Done.

   - `noteSources` (`outlook.go`) reads each resolve for its sources. A pod named by itself is
     bound to its UID, in the tail's own copy of the scope, once the mirror shows it: a pod
     recreated under its name resolves as missing and is not read. A source bound to a UID,
     by the request or by the tail, is deleted while `deleted_objects` holds a deletion the
     cluster made of that UID under its name. A deleted pod is gone. A workload is never
     gone: `sendDeleted` names a deleted one in a notice, and its walk starts from its UID,
     so its pods stand in the view after it.
   - `drain` sends what the file holds of a reader past its place, a batch a walk, each gap it
     crosses a hole on the next line it sends. It cancels a demand in flight and makes none.
   - A deleted pod's live demand can end `Replaced` before the `reconcile` that drains it: the
     mirror no longer shows its instance. It leaves its reader idle and pings the view,
     whatever it saved: the `reconcile` sends that.
   - `open` notes the first resolve, and `reconcile` each later one, before it starts or
     stops a reader. A reader whose pod's deletion the mirror records drains, then leaves the
     view.
   - `end` ends a view whose every source is gone `finished`, naming each once, after the
     hole of each reader that left with one, and each hole the start cursor owes an instance
     the tail never read (`tail.unread`). The loop asks it after each `reconcile`, and
     `sendEnded` sends its frame. `run` asks before catching up, so a view already gone at
     open ends at once.
   - Cases 2 and 7 to 10, and a Deployment bound to its UID that is deleted before its pods,
     are tested through `TailFromCursor`; the rules on the resolve, on `end`, and on a
     `reconcile` of a tail with no loop, whose file holds a deleted pod's unsent line.
3. **A mirror that cannot be read.** Status: Done.

   - A tail lives no longer than its log file. The service closes the file's registry
     with a cause (`logsync.Registry.CloseWith`): `errCacheCleared`, a `replaced` refusal,
     for a cache's clear or removal, and `errServiceClosed` for its own close.
     `tail.runWhileOpen` runs the whole tail, catching up, going live and live, under a
     context the registry's ends (`Registry.Context`), so a tail with no reader, or one
     waiting on a demand, ends too. Once the file has closed, `tail.endingAtClose` answers
     the close's cause in place of whichever error the loop met it as. An ending the tail
     had reached stands: a refusal, one whose drain the close cut short too
     (`tail.refused`), and `ErrIdentityMismatch`, which the caller must not resume on.
     So does the tail's own cancel. `runWhileOpen` gives back the tail's claim and
     watches before the `Ended` frame is sent, so a caller slow to take it holds
     nothing. The tail does not read on in the new file; its caller's resume does.
   - A watch that ended goes to `watchEnd`. One that ended clean ends the tail as
     `errCacheCleared`: a watch ends clean only once its cache is gone. One that failed
     ends the tail with that error. No watch is opened again.
   - `reconcile` hands a resolve that fails to `retryResolve`, and one that finds no node for
     a label filter too, once it has noted the sources. `ErrSyncing`, `ErrNoCache` and
     `NoNodes` arm `tail.retry`, a wait of `settings.retry`, and `reconcile` runs again
     after it. While it is set, no reader takes a turn. `ErrIdentityMismatch`, from a
     resolve pinned to the tail's server, ends the tail as `revoked` (`errIdentityMoved`).
     Any other error ends it as it is.
   - `end` takes each `reconcile`'s error and answers the error that ends the tail. A
     refusal, as a view past `MaxStreams`, ends it once each reader has drained, as a view
     whose every source is gone does, and after the holes no line will carry. Any other
     error passes through. `drain` reads the
     newest line the file holds of each reader before it sends any, and sends none past
     it: the follows still save, so a busy stream would keep the drain going for good.
     Each of its walks reads under bytes of its own, as a live turn does.
   - `sendEnded` turns the refusal that ends the tail's loop into the `Ended` frame, and the
     tail ends with no error. It is the one place that does, and it reads
     `ErrIdentityMismatch` as `errIdentityMoved`, wherever the tail met it: a catch-up
     page's read, a live demand or a resolve.
   - Cases 11 to 14, the identity case and a source gone while a retry waits are tested
     through `TailFromCursor`; `watchEnd`, `endingAtClose`, `retryResolve`, `end` and
     `sendEnded` each on its own, and the turns a retry holds back on `live`.

## Acceptance cases

1. A pod added to the Deployment after the tail opened is read from the tail's start. A tail
   from a `Follow` whose window has an open `Since` reads it from its first line. (G39)
2. `web-1` is deleted during a tail. The tail goes on with `web-2`. (G39)
3. A pod that joined between the tail's resolve and its watch opening is followed once the
   watch's snapshot closes. (G39)
4. Ten pod frames in a burst cause one resolve.
5. A pod that leaves the view and comes back is read past the last line it sent. (G39)
6. Under a zone filter, a node that leaves the zone ends its pod's stream, and one that enters
   opens one. (G39)
7. A tail of the pod `web-1` alone ends when `web-1` is deleted, and when a pod of that name with
   another UID stands in its place. (G42)
8. A Deployment scaled to zero and back: the tail waits, then reads the new pods. (G42)
9. A view of two pods, both deleted, ends naming both. (G42)
10. A tail of a view with no pod yet waits, and reads the first pod from the tail's start. (G39)
11. A pod that joins while the mirror is syncing is followed once it is ready, with no frame
    after. (G39)
12. A cache cleared or removed under a tail, or a mirror watch that ends clean, ends the tail
    as `replaced`. (G42)
13. A mirror watch that fails ends the tail with the watch's reason. (G42)
14. A view that grows to 101 containers ends the tail, saying so. (G42)

## What still panics

- A container with more than one instance (step 15).
- A follow that reports a failure (step 16).
