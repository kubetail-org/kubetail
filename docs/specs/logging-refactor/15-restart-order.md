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

Nothing in the reader changes; in the syncer, a follow that ends pings its row, as a commit does.
Each instance has its own reader and its own syncer.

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
- **No line is dropped to keep the order.** An earlier instance's line that is saved late, as
  after catching up left its follow behind, is sent when it comes, though a later instance has
  sent lines.
- **Live, an instance first seen once the tail has sent a line of a later one is read too.** Its
  lines come next, and the later one's wait for them.

### 2. A reader's states

| State | Meaning | What moves it on |
| --- | --- | --- |
| Reading | It has the turn, or waits for it | Its instance ends, fails or leaves the view |
| Done | Its instance was read to its end, or is not read | Nothing. It stays done |
| Stopped | Its log is gone from the node | The view shows its instance at another generation |

- **A stopped reader keeps its place** and reads on from it.
- **A reader a 403 ended is excluded** ([step 8](8-failures.md#3-an-exclusion)), and is done:
  no generation reads it again. One stopped because its log is gone sends one `stream-skipped` notice, unless it waits to start or its pod is
  gone.
- **A refusal of a later instance is kept for its turn**, with no read made meanwhile.

### 3. An instance that holds up the next

**A later instance waits until the earlier one stops being read.** The earlier one stops when it
is read to its end, leaves the view, or is excluded ([step 16](16-the-outage.md)). The turn then
passes on.

- **A slow read of a big previous log is waited for.** One that fails for two minutes is
  excluded by its outage, as any failing container is.
- **An instance that is joining keeps the turn** while its follow is asked for.
- **An old instance whose follow ends with nothing new passes the turn on at once.**
- **While a later instance waits, the earlier one's lines are asked for again every ten
  seconds.** No line is given up, and nothing is asked again where no instance waits.

Example: `web-1` restarts at 10:01:10. The node cannot serve A's log until 10:02:10. B's lines
wait. At 10:02:10 the rest of A's lines are sent, then B's, with none missing.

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
   - `instances.turn` is the earliest reader reading or joining. A reader done, stopped or left
     passes the turn on. It changes no state.
   - Acceptance cases 1 to 3.
2. **An instance that holds up the next.** `tail.go`, with the turn in `instances.go`. Status:
   Done.

   - The live loop gives each container's turn by `instances.turn` (`takeTurn`). A later reader
     with a walk to make is held.
   - `instances.turn` counts a joining reader: a later instance whose follow was taken first
     waits for it.
   - `tail.stop` is the one way a live reader stops, as done or as left. It gives back the
     reader's follow and handle, counts the instances that share a query anew, and queues the
     held reader whose turn has come.
   - A reader catching up left behind a later instance's lines still takes its turn live.
   - A drain sends what the file holds past every gap, each a hole on the next line it sends.
     The hole starts no older than the reader's place. A joining reader is drained too, in its
     turn.
   - A follow that ends pings its row as a commit does (`Store.PingStream`), though its close may
     commit nothing. A reader waiting at its live end walks again, finds the end and passes the
     turn on.
   - A reader whose demand ended Replaced walks again at the view's next resolve (`tail.stay`).
   - While a reader is held, the live loop wakes the reader it waits for every `heldWait`
     (`tail.wakeTurns`), which asks for its lines again.
   - A follow whose connection is quiet checks every `Timing.Steady` that the mirror still shows
     its instance where its GET asked, and ends where it does not: a GET sent as the container
     restarted follows the next instance.
   - Acceptance cases 5, 7 and 8. Cases 5 and 8 run over a live tail whose readers a test
     scripts. Case 7 runs through `TailFromCursor` over a restart the mirror drives. The turn is
     tested on `instances` as values.
   - `TestATailSendsEveryLineAcrossRestarts` is seeded: web-1's app writes and restarts under a
     live tail, twice in a row now and then, and the tail must send each instance's lines once,
     in order, an earlier instance's first. A restart while a tail catches up, and a log the
     node no longer serves, are task 3's, and the script makes neither.
3. **Previous logs.** Status: Planned.

## Acceptance cases

**Pure logic** (no file, no server)

1. A container's readers stand in the order the pod's status gives, whatever the instances' start
   times.
2. A stopped reader passes the turn on, and takes it again only at another generation.
3. A reader that joins between two others stands between them, and is read.

**The tail**

4. `web-1` restarts. The tail sends A's lines, then B's, whatever their timestamps. (G16)
5. B's follow saves lines before A's read ends. B's lines wait for A's. (G16)
6. A's lines sent before the restart are not marked previous. The ones after are. (G20)
7. A's follow ends at the restart with nothing new. B's lines are sent at once, with no notice.
   (G41)
8. The view shows A and B at once, and B's follow is taken first. B's lines wait for A's. (G41)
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
