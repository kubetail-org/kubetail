# Next steps

What [the logging refactor](README.md) leaves for later, and what was already decided about each.

The refactor is the core: lines in order, every known omission reported, and a failed container
that does not hide the others. Each item here builds on that core and changes none of it.

**When the refactor lands, each item becomes an issue**, and this file's text for it goes into
the issue. Then the spec folder is deleted. The app has not shipped, so none of these needs a
migration: each may change the schema, the cursor or the file freely.

| # | Item | Needs a spec |
| --- | --- | --- |
| 1 | [Log stream health](#1-log-stream-health) | Yes. [`stream-health.md`](stream-health.md) is most of it |
| 2 | [Say when a retry will give up](#2-say-when-a-retry-will-give-up) | No, once 1 is built |
| 3 | [Show a retry while a tail catches up](#3-show-a-retry-while-a-tail-catches-up) | No, once 1 is built |
| 4 | [A clock that goes backward](#4-a-clock-that-goes-backward) | No |
| 5 | [Log stream health with no tail](#5-log-stream-health-with-no-tail) | Yes |
| 6 | [Count a timestamp's lines to narrow G48](#6-count-a-timestamps-lines-to-narrow-g48) | No |
| 7 | [The limits left to the Cluster Agent](#7-the-limits-left-to-the-cluster-agent) | Yes |

## 1. Log stream health

**What the core does instead.** A response lists the instances the view has excluded, each with
a code, a message and its exclusion string. A tail says an instance was excluded with one
`stream-excluded` notice. While a tail retries a failing container it tells the user nothing.

**What this adds.** Every instance in a view has a health, on every page and in every tail. The
toolbar shows how many streams are being read, retried and excluded.

[`stream-health.md`](stream-health.md) holds the whole design. What was decided, and why:

| Decision | Why |
| --- | --- |
| Health has three parts: a verdict (`Unknown`, `Healthy`, `Degraded`), a reason (`NotRead`, `Reading`, `Retrying`, `Excluded`) and a failure code | It is the shape `ClusterCacheHealth` has. The verdict is for a roll-up and a colour. The reason is what code acts on |
| `Degraded` covers both retrying and excluded | A three-tier verdict folds simply. The reason tells the two apart |
| The reasons are a closed set, in a JSON file beside the schema, with a test | The viewer's behaviour hangs on `Excluded`. A new reason must not appear unnoticed |
| The failure reuses the kebab-case codes a notice and a refusal share | One vocabulary for why something went wrong |
| The verdict is derived from the reason, never stored | The two cannot then disagree |
| A page never reports `Retrying` | Its tries end inside the request |
| A page that answered from the file alone reports `NotRead` | Reading the file proves nothing about the cluster |
| Health is about the log, not the container | A crashed container's log reads well. The viewer must not show health as the pod's status |
| The syncer holds no health | Health depends on the view. Two windows on one Deployment can rightly disagree |
| In a tail, health is one frame, `Streams`, always the whole set | The viewer replaces what it holds and patches nothing. A missed frame is put right by the next |
| `Streams` is sent when the tail opens, when a reason changes and when the set of instances changes. Never because of a line | A healthy hour-long tail sends one |
| Changes that land together go out as one frame | A rollout moves ten pods in a second |
| `Excluded` sticks in the viewer until a new browsing session | A page and a tail can answer out of order. An older answer that says "reading" must not undo an exclusion |
| The toolbar's mark is the worst verdict, and its counts are by reason | "2 retrying" needs nothing. "2 excluded" needs a reload |
| A health entry is keyed by `LogStream.instance` | The core already puts it on every record, so a record and a health entry join on one key |
| Health replaces the `Excluded` list and the `stream-excluded` notice | An exclusion is then a health entry, with its string |
| Health rides in the tail, and is not a read of its own | See below |

**Why not a separate read.** Health belongs to one browsing session, and the service keeps no
session. A read of its own would need one of three things, and each was rejected:

1. The service remembers each window. It then holds state per window, must decide when to
   forget it, and loses it on a restart.
2. The read takes the tail's inputs and works health out again. Two things then decide when a
   container has failed for two minutes, and they can disagree.
3. The read reports connection state alone. It cannot then say "excluded", which is what the
   user most needs.

Riding in the tail also fixes the order: an instance's last lines, then the frame that says it
is excluded, then no more of its lines.

**What it changes outside the engine.** The cursor tail's contract says a subscriber "holds no
state the publisher gave it". This amends it: a cursor tail may carry one state frame, the whole
of a value, which the subscriber replaces. That touches
`apps/desktop/docs/read-contracts/README.md`, `webview.md`, and a new ADR.

**Not checked.** The design says the toolbar uses "the status marks the app already uses for
cache health". Nobody looked at whether those components can be reused.

## 2. Say when a retry will give up

**The gap.** Health carries `since`, so the viewer can say "retrying for 40 seconds". It cannot
say how much longer.

**What was decided.**

- Add a time to a retrying entry: when the instance will be excluded if it does not recover.
  The viewer shows "retrying web-2, giving up in 1m 20s".
- No attempt counter. It shows how the retry loop happens to work, and it means different things
  for a page's three tries and a tail's backoff.

## 3. Show a retry while a tail catches up

**The gap.** Catching up is paging, and a page reports nothing until it answers. A container
that fails during catch-up goes from nothing to excluded, as the user sees it, after up to ten
seconds.

**What was decided.**

- A tail has a channel for health, so a container being retried during catch-up can be shown as
  one retried live is.
- A plain page stays as it is. It is one request and one response. Ten seconds with a loading
  indicator is tolerable, and the result says what happened.

## 4. A clock that goes backward

**What the core does.** When one instance's timestamps go backward in its own log:

- the engine assumes it does not happen, and such an instance is outside the order and
  completeness guarantees;
- a page shows its lines by timestamp, not in log order;
- a page or a tail can miss a line stamped behind a place already read, until a reload;
- nothing detects it, and nothing tells the user. The contract lists it under what is not
  promised.

**What this adds.**

- The syncer sees a regression when one read returns a line stamped before the line it returned
  just before. It marks the instance in the file.
- Every page that reads a marked instance sends a `clock-regressed` notice that names it.
- The seeded test of changing history then checks such an instance too. In the core it is left
  out of the check that every missing line is accounted for.

**A tail that keeps log order.** The file keys a line by timestamp and holds no record of the
order lines came in. A tail reader walks by timestamp, so a line saved behind its place is never
met. The design that was worked out, and then left out of the core:

- `lines` gains a nullable column `seq`, set by a follow alone, rising by one per line of the
  instance.
- A reader inside a follow's stretch walks by `seq`. Everywhere else it walks by timestamp.
- A page ignores `seq`. A line a page's read wrote has none.
- A line a follow writes that the file already holds keeps its row and gains the `seq`.
- Prove it first, in `logstore`: write an instance's lines as a follow would, with a clock that
  goes backward part way; read them back by timestamp and by `seq`; fill the same range again as
  a page would and check no line is doubled and no `seq` is lost; evict a chunk in the middle
  and read both ways again.

It was left out because the core cannot report a regression anyway, and it costs a column, a
second walk and different behaviour inside and outside a follow's stretch.

This is not skew between two nodes, which the core handles and which loses nothing.

## 5. Log stream health with no tail

Not designed. It came up as the one form of a separate health read that makes sense.

- A count such as "3 of 100 log streams unreadable", for a dashboard tile, with no log view
  open.
- It would be connection state per container, shared by every window, with no notion of
  exclusion. That is option 3 above.
- It would sit beside item 1 and replace none of it.
- By the read contracts it is a keyed state watch, or a collection watch if it must say which
  streams exist.

## 6. Count a timestamp's lines to narrow G48

**The gap.** G48: the node rotates a log between two lines with one timestamp. A later read
counts that timestamp's lines from the second one, so the second takes the first's position.
When the two share a message, or the log file no longer holds the first's, the read takes the
second for the first, which was delivered, and never delivers it. Nothing reports the loss.

**What was decided.**

- A read that passes a timestamp whole records how many lines it held there, beside the
  position: in the file, at a chunk's edge, and in a page cursor's position.
- A read that goes on from a line joins only when it returns at least that many lines at the
  line's timestamp. Fewer means a rotation took some of them. It does not join, and delivers
  that timestamp's lines again with a hole (G47): a repeat in place of a silent loss.
- A line cursor carries a short hash of its line's message, so a join compares messages after
  the file has dropped the line. Two lines with different messages then never join by
  position alone. This work already keeps that checksum in a page cursor's position, for the
  reader's own check ([step 2](2-skeleton.md)). What is left is the line cursor every record
  carries, which a `Seen` entry is: a start from `Seen` trusts the position alone until then.
- It changes the file's schema and the cursor. The app has not shipped, so neither needs a
  migration.
- **What it leaves.** A read that stopped inside a timestamp, cut by a limit or a page, does not
  know its count. And an unchanged count proves nothing on its own: after a complete read of two
  identical lines, a rotation can drop the first and the container append a third with the same
  timestamp. The next read again sees two, and can take the third for the second. So G48
  narrows to identical messages, where either holds.
- It matters only where a runtime gives two lines one timestamp. Measure that on CRI-O and on a
  Windows node first: containerd on Linux never did.

## 7. The limits left to the Cluster Agent

**What the core does instead.** The service reads through the Kubernetes log API, and states as
a limit each case that API cannot settle. It builds no mechanism for one ([the
contract](../../../local-server/internal/services/logs/README.md#the-core)).

**What this adds.** The Cluster Agent reads the log files on the node. A backend over it can
name the instance behind a read, read from a line and not from a second, and see a rotation. It
is the place to settle:

- which lines of a second too large to read a page shows (G23);
- a line lost or repeated where two reads meet (G47, G48);
- a split message read as a line of its own, or merged with another (G49, G51);
- a follow that misses or repeats a log file's lines (G50);
- a restart under an open tail (G45), and a change of instance the cluster cache lags (G25).

## Other things noted, with no decision

- **The numbers.** A page waits at most 10 seconds on a silent container. A tail retries for 2
  minutes, and a connection must stay open 10 seconds to count as recovered. They were picked
  or inherited, not measured.
- **Step 15's "Stopped" reader state** says an instance answered 403 is read again "at another
  generation". With exclusions keyed by instance, another generation is a new instance, so the
  state may be redundant.
- **The size of a page's bound.** A page downloads at most the query's bytes plus a few reads
  of at most the loud limit per instance and try: 64 MiB plus up to 4 MiB for each of up to
  200 instances
  ([step 9](9-limits.md#2-a-cut)). The numbers are first targets. Settle them against a real
  cluster. A lower loud limit lowers the bound.
- **An exact resume of a tail that started from now.** An instance that sent nothing before the
  drop, on a node with a skewed clock, is read from `ResolvedAt` by its own timestamps (G43). A
  cursor in the tail's response that carries each instance's edge would make it exact, at the
  cost of a field and a frame on the wire.
- **Two demands for different stretches of one instance wait for each other.** It costs time,
  never correctness. A later change may run them side by side.
