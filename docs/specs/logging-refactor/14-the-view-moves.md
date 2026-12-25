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
| Tail | `tail.go` | Mirror events in the loop. A source that is gone. `end`, for a view with no source left or over `MaxStreams` |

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
- **A view of several sources ends once every one is gone**, naming each once.
- **A pod deleted under a view that names other sources** leaves the others followed.
- **A view with no container yet is not refused.** The tail waits for its pods and reads them
  from its start.

### 4. A mirror that cannot be read

| What happened | What the tail does |
| --- | --- |
| The mirror is syncing | Asks again after the retry |
| A watch ends clean, as a cache's clear ends it | Opens it again, and goes on with what the new snapshot shows |
| A watch fails | Ends, with the watch's reason |
| The mirror's answer is cut at its bounds | Ends: asking again would be cut the same way |
| The view grows past 100 containers | Ends, saying so |
| The cluster's identity moved | Ends as revoked |

Until the view resolves again, nothing is read.

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`.

1. **The watches and `reconcile`.** Status: Planned.
2. **A source that is gone.** Status: Planned.
3. **A mirror that cannot be read.** Status: Planned.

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
12. A mirror watch that ends clean is opened again, and the tail goes on. (G42)
13. A mirror watch that fails ends the tail with the watch's reason. (G42)
14. A view that grows to 101 containers ends the tail, saying so. (G42)

## What still panics

- A container with more than one instance (step 15).
- A follow that reports a failure (step 16).
