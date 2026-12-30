# Step 15: Restart order

Step 15 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user tails a container that crashes and restarts. The old instance's last lines
come first, then the new instance's, and the tail stays open.

A container that restarts has several instances. This step makes a tail read them in the right
order.

Every example uses one container, `web-1`, whose old instance is A and whose new instance is B.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Tail | `instances.go` | A container's readers, in restart order. Whose turn it is |
| Tail | `tail.go` | The wait for an earlier instance. The notice for a previous log |

Nothing in the reader or the syncer changes. Each instance has its own reader and its own syncer.

## Design

### 1. One reader per instance, in restart order

A page sorts instances by timestamp. A live tail does not ([the
contract](../../../local-server/internal/services/logs/README.md#order), guarantees 14 and 16).

Only the pod's status tells the order of a container's instances. A node's clock can be set back, so
timestamps cannot.

- **A tail has one reader per instance**, and each starts from its own instance's position in the
  cursor or in `Seen`. An instance with none starts from the tail's start.
- **A container's instances are sent in restart order.** A later instance's lines wait for an
  earlier instance's, though its follow may have saved them first.
- **Once a later instance sends a line, no earlier one does.**
- **Live, an instance first seen once the tail has sent a line of a later one is not read.**
  Catching up orders instances by timestamp and has no such rule.

### 2. A reader's states

| State | Meaning | What moves it on |
| --- | --- | --- |
| Reading | It has the turn, or waits for it | Its instance ends, fails or is given up |
| Done | Its instance was read to its end, or given up | Nothing. It stays done |
| Stopped | Its log is gone from the node | The view shows its instance at another generation |

- **A stopped reader keeps its place** and reads on from it.
- **A reader a 403 ended is excluded** ([step 8](8-failures.md#3-an-exclusion)), and is done:
  no generation reads it again. One stopped because its log is gone sends one `stream-skipped` notice, unless it waits to start or its pod is
  gone.
- **A refusal of a later instance is kept for its turn**, with no read made meanwhile.

### 3. An instance that holds up the next

**An earlier instance may hold a later one up for 30 seconds with no progress.** Then it is given
up. The tail:

1. sends what was saved of the old instance,
2. says so in a notice,
3. goes on with the new instance, the first of its lines marked with the hole.

It does not end.

- **A walk past lines is progress**, whether the grep passes them or not.
- **The clock runs only while a later instance waits and no earlier one is being read.** An
  instance's silence before a restart does not count against it.
- **A read that answered just as the clock ran out is taken**, not given up.

The 30 seconds are a setting (`settings.instanceWait`).

Example: the connection to `web-1` breaks at 10:01:00. `web-1` restarts at 10:01:10. The node
cannot serve A's log until 10:02:10. At 10:01:40 the tail gives up A, sends a notice, and B's
lines start, the first of them marked with the hole.

### 4. Previous logs

- **A tail asks for no previous log that finished before its start.**
- **A previous log the cluster does not serve is always named in a notice**, and what the file
  holds of it is sent first.
- **A previous log that fails for a moment is asked for again.**
- **A previous instance neither ends a tail nor keeps it open.**
- **The lost end of an instance the caller holds a line of is a hole**, though this tail sent none
  of it.

### 5. A restart within one second

Container times are whole seconds. When a container restarts in the second it finished in, an open
tail may send a line under both instances, or miss one of the earlier instance's. Reading the view
again as a page corrects it, as long as the previous log can still be read.

A line a lagging mirror filed under the old instance is sent once, under the new.

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`.

1. **Readers in restart order.** `instances.go`, tested as values with no file. Status: Done.

   - `instances.join` puts a reader before the first whose instance started after its own, or
     else last. The joiner's own resolve tells the order: it names the container's current and
     last instances, and an instance it does not name is older than both.
   - `tail.open` and `tail.reconcile` file every reader through `join` (`tail.add`), so a
     container's readers stand in restart order from the first.
   - A reader that joins, or one that left and joins again, behind one that has sent a line is
     done, and is not read.
   - `instances.turn` is the earliest reader reading, from the last that sent a line on. A
     reader done, stopped or left passes the turn on. It changes no state.
   - Acceptance cases 1 to 3.
2. **An instance that holds up the next.** Status: Planned.
3. **Previous logs.** Status: Planned.

## Acceptance cases

**Pure logic** (no file, no server)

1. A container's readers stand in the order the pod's status gives, whatever the instances' start
   times.
2. A stopped reader passes the turn on, and takes it again only at another generation.
3. A reader that joins behind one that has sent a line is done.

**The tail**

4. `web-1` restarts. The tail sends A's lines, then B's, whatever their timestamps. (G16)
5. B's follow saves lines before A's read ends. B's lines wait for A's. (G16)
6. A's lines sent before the restart are not marked previous. The ones after are. (G20)
7. A's log never answers. 30 seconds after B has lines waiting, the tail gives up A, sends a
   notice, and sends B's lines with the hole marked. It does not end. (G41)
8. A's log answers one second before the clock runs out. A's lines are sent, with no notice. (G41)
9. A tail from now asks for no log of an instance that finished before now. (G41)
10. A's log is gone from the node, and the file holds half of it. The tail sends that half, a
    notice, then B's lines. (G41)
11. A's log answers 403 while it waits its turn. The notice is sent at A's turn, and A is not
    read again, at any generation. (G28, G41)
12. Two restarts in a row, A, B, C: the tail reads B though it never saw B run. (G16, G41)
13. A container that has finished is read to its end once, and not again when its pod changes
    for another reason. (G42)

## What still panics

- A follow that reports a failure (step 16).
