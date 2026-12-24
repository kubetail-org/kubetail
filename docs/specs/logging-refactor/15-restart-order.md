# Step 15: Restart order

Step 15 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user tails a container that crashes and restarts. The old run's last lines
come first, then the new run's, and the tail stays open.

A container that restarts has several runs. This step makes a tail read them in the right order.

Every example uses one container, `web-1`, whose old run is A and whose new run is B.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Tail | `instances.go` | A container's readers, in restart order. Whose turn it is |
| Tail | `tail.go` | The wait for an earlier run. The notice for a previous log |

Nothing in the reader or the syncer changes. Each run has its own reader and its own syncer.

## Design

### 1. One reader per run, in restart order

A page sorts runs by timestamp. A live tail does not
([the guarantees](README.md#restart-order-and-timestamp-order)).

Only the pod's status tells the order of a container's runs. A node's clock can be set back, so
timestamps cannot.

- **A tail has one reader per run**, and each starts from its own instance's position in the
  cursor or in `Seen`. A run with none starts from the tail's start.
- **A container's runs are sent in restart order.** A later run's lines wait for an earlier
  run's, though its follow may have saved them first.
- **Once a later run sends a line, no earlier one does.**
- **A run first seen once the caller has a line of a later one is not read.**

### 2. A reader's states

| State | Meaning | What moves it on |
| --- | --- | --- |
| Reading | It has the turn, or waits for it | Its run ends, fails or is given up |
| Done | Its run was read to its end, or given up | Nothing. It stays done |
| Stopped | An answer ended it: a 403, a log that is gone | The view shows its run at another generation |

- **A stopped reader keeps its place** and reads on from it.
- **A reader stopped by a 403 is excluded** ([step 8](8-failures.md#3-an-exclusion)). One stopped because its log is gone sends one
  `stream-skipped` notice, unless it waits to start or its pod is gone.
- **A refusal of a later run is kept for its turn**, with no read made meanwhile.

### 3. A run that holds up the next

**An earlier run may hold a later one up for 30 seconds with no progress.** Then it is given up.
The tail:

1. sends what was saved of the old run,
2. says so in a notice,
3. goes on with the new run, the first of its lines marked with the hole.

It does not end.

- **A walk past lines is progress**, whether the grep passes them or not.
- **The clock runs only while a later run waits and no earlier one is being read.** A run's
  silence before a restart does not count against it.
- **A read that answered just as the clock ran out is taken**, not given up.

The 30 seconds are a field of `Service` (`instanceWait`).

Example: the connection to `web-1` breaks at 10:01:00. `web-1` restarts at 10:01:10. The node
cannot serve A's log until 10:02:10. At 10:01:40 the tail gives up A, sends a notice, and B's
lines start, the first of them marked with the hole.

### 4. Previous logs

- **A tail asks for no previous log that finished before its start.**
- **A previous log the cluster does not serve is always named in a notice**, and what the file
  holds of it is sent first.
- **A previous log that fails for a moment is asked for again.**
- **A previous run neither ends a tail nor keeps it open.**
- **The lost end of a run the caller holds a line of is a hole**, though this tail sent none of
  it.

### 5. A restart within one second

Container times are whole seconds. When a container restarts in the second it finished in, an
open tail may send a line under both runs, or miss one of the earlier run's. Reading the view
again as a page corrects it, as long as the previous log can still be read.

A line a lagging mirror filed under the old run is sent once, under the new.

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`.

1. **Readers in restart order.** `instances.go`, tested as values with no file. Status: Planned.
2. **A run that holds up the next.** Status: Planned.
3. **Previous logs.** Status: Planned.

## Acceptance cases

**Pure logic** (no file, no server)

1. A container's readers stand in the order the pod's status gives, whatever the runs' start
   times.
2. A stopped reader passes the turn on, and takes it again only at another generation.
3. A reader that joins behind one that has sent a line is done.

**The tail**

4. `web-1` restarts. The tail sends A's lines, then B's, whatever their timestamps.
5. B's follow saves lines before A's read ends. B's lines wait for A's.
6. A's lines sent before the restart are not marked previous. The ones after are.
7. A's log never answers. 30 seconds after B has lines waiting, the tail gives up A, sends a
   notice, and sends B's lines with the hole marked. It does not end.
8. A's log answers one second before the clock runs out. A's lines are sent, with no notice.
9. A tail from now asks for no log of a run that finished before now.
10. A's log is gone from the node, and the file holds half of it. The tail sends that half, a
    notice, then B's lines.
11. A's log answers 403 while it waits its turn. The notice is sent at A's turn, and A is read
    again only if the view shows it at another generation.
12. Two restarts in a row, A, B, C: the tail reads B though it never saw B run.
13. A container that has finished is read to its end once, and not again when its pod changes
    for another reason.

## What still panics

- A follow that reports a failure (step 16).
