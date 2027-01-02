# The log contract

This document is the contract of Local-Server's log service. It says what a caller of
`Service.Fetch` and `Service.TailFromCursor` can observe, and what is promised about it. How the
engine works is in `CLAUDE.md`.

## What you can rely on

- Every page is in timestamp order.
- Paging through stable history returns each line of the view once, apart from omissions a
  notice or a hole reports.
- Forward paging tracks each instance on its own. Clocks that disagree between nodes do not
  make the service skip a readable line.
- A tail catches up in timestamp order, then sends live lines. Live lines keep each instance's
  log order.
- Over continuous history, forward pages and tails deliver each line once. Where continuity is
  lost, the service keeps the readable lines, may repeat one, and reports a hole.
- A failure of one instance does not stop the service from reading the others. A failure of the
  whole connection, such as a login that no longer works, does.
- The service reports the omissions it knows of. The cluster can drop lines, or change which
  instance a log request serves, without giving the service a way to detect it.

The rest of this document makes each of these exact.

## What the log system is

Kubetail reads container logs from the user's clusters. Three things hold the data:

- **The cluster** serves each container's log through the Kubernetes API, one container per
  request. It keeps a limited amount of each log and drops the oldest lines when the log grows
  past that. It serves two instances of a container at most: the current one and the previous
  one.
- **The log file** is a file on the user's machine where the service saves the lines it reads.
  It is a cache. It may drop any line at any time. A dropped line is read from the cluster again
  when a request needs it, if the cluster still holds it.
- **The cluster cache** is Kubetail's copy of the cluster's pods, workloads and nodes. The
  service learns from it which pods and instances exist. It can lag the cluster. In this
  document a pod "is deleted" and a container "restarts" when the cluster cache shows it.

The service answers two reads. `Service.Fetch` answers one **page** of lines.
`Service.TailFromCursor` opens a **tail**, which sends lines as they are written.

## The words

- A **timestamp** is the time the container runtime on a line's node gave the line, in
  nanoseconds. Every order and every bound in this document uses it. The clock of the user's
  machine is used only where a rule names it.
- A **scope** is what to read: sources, containers, node filters and a grep.
- A **window** is when to read: a range of time and the padding around it.
- A **view** is one scope and one window. A first page names them. Every cursor made from that
  page carries them, so every continuation reads the same view.
- A **container instance**, or **instance**, is one start of one container. A container that
  restarts has a new instance. The **current** instance is the newest one, and the **previous**
  instance is the one before the last restart. A record names its instance
  (`stream.instance` on the wire), and a caller keys on that.
- A **line** is one occurrence of a log entry in one instance. Two occurrences are two lines,
  even when their timestamps and messages are the same. The service knows a log only as the
  cluster serves it. Where the cluster serves it other than the container wrote it, G50 and G51
  say how.
- A **split message** is one the node's container runtime stores in parts, each stamped with its
  own time. containerd splits a message over 16 KiB by default, and a node can set another size.
  It also splits the message it is writing when the node rotates the log, however short.
- A **position** is a line's place: its instance, its timestamp, and its place among the lines
  of that instance with that timestamp. Positions of one instance are ordered by timestamp, then
  by that place. Two reads of the cluster agree on a line's position unless the node rotated
  the log between two lines with one timestamp (G48), or the cluster served them differently
  (G50, G51).
- A **page** is one answer of `Fetch`: up to a page size of lines, in timestamp order.
- A **page cursor** is an opaque string a page hands out, to read the page before it, the page
  after it, or the lines written since. A **line cursor** is an opaque string that holds one
  line's position. Every record carries its own.
- A **tail** is one open stream of lines from `TailFromCursor`.
- An **exclusion** is an instance the view has stopped reading, because it could not be read.
- A **hole** is an interval of one instance's log over which the service cannot establish that
  it has every line. Lines may be missing in it, or none.
- **Continuity** between two reads of one instance means the service can establish how they
  join: which lines they share, and that no line lies between them. Where it cannot, continuity
  is **lost**: the service may have missed lines, or read some twice.
- A **notice** is a code and a message on a response, about what the response left out or
  about its lines.
- A **traversal** is a first page and the continuations that follow it in one direction, with
  the same `Seen` and exclusions throughout.
- **Stable history** is continuous history that does not change during a traversal. All of
  these hold from its first page to its last:
  - **The same instances.** No pod joins or leaves the view, no container restarts, no node
    moves across a filter, and no instance is excluded.
  - **Readable lines.** Every line of those instances in the window stays readable, from the
    cluster or from the log file.
  - **No new lines.** No line is written into the window.
  - **Fixed identity and order.** No line changes its instance or its position.

- **Continuous history** is history that may change, but in which the service can establish
  the instance behind every read and the continuity between every two reads of one instance.
  Lines may be written and pods may come and go.
- **Any history** has no condition: logs are dropped, instances change and reads fail.
- An **eligible** line is one the request asks for: it belongs to an instance the request reads,
  lies in the window, passes the filters that apply to it, and lies past the caller's starting
  position in the reading direction. An eligible line may be readable or not.
- **Once** means once in one traversal in one direction, or in one tail, for each eligible
  line. A new traversal, the other direction or an earlier cursor used again can give the same
  line again. G43 says what carries over to a resumed tail.
- A **target** is a number that is not final. The bound it stands for is promised; its value
  may change.

Every example below uses two pods of one Deployment, unless it says otherwise. Each pod has one
container, named here by its pod:

| Container | Lines at |
| --- | --- |
| `web-1` | 10:00:00, 10:00:05 |
| `web-2` | 10:00:03, 10:00:12 |

## Three ways lines are delivered

- **Paging** rebuilds history in timestamp order. A page is a slice of the lines of every
  instance in the view, merged by timestamp.
- **Catching up** is the first part of a tail. It is paging, from each instance's position up
  to the instance's newest line when the tail opened, or as far as a shared follow has saved.
- **Live tailing** is the rest of a tail. It sends each line as it arrives, and does not sort
  the lines of different containers against each other.

All three keep serving the instances that can be read, apply the same exclusions, and report
what they left out.

## The principle

> **Return as much useful data as possible. Report every known failure and omission. Say plainly
> what cannot be detected.**

Kubetail is used during incidents. A container that cannot be read must not stop a user from
reading the ones that can.

When the service cannot establish whether a line was already delivered, it delivers the line.
A repeated line is preferred to a line lost in silence.

## One request, one page

A request is either a **first page** or a **continuation**. Never both.

A **first page** names:

- **Scope.** One or more sources (a pod or a workload), which of their containers, optional
  filters on the node a pod runs on, and an optional grep, a regular expression matched against
  each message.
- **Window.** `Since` and `Until` bound the range. Either can be left open. `Before` pads the
  range with older lines and `After` with newer ones. Each padding is a span of time or a number
  of lines (G3).
- **PageFrom.** Which end the first page comes from. `PageFromFirst` serves the oldest lines of
  the window first. `PageFromLast` serves the newest.
- **Seen**, optionally, and only when the window has no padding: line cursors of lines the
  caller already holds, one per instance (G33).

A **continuation** sends one `Cursor`: an earlier page's `Prev`, `Next` or `Follow`, unchanged.
The cursor holds the scope and the window, so a request that sends those again is refused. The one
part it does not hold is a padding's number of lines, which a continuation may send (G3). Beside a
`Next` or a `Follow` it may send `Seen` (G33).

Any request may send **Excluded**: the exclusions the caller holds for the view (G31).

Every request may set three caps. They are read on every page, and a continuation does not
inherit them from the page before it.

| Cap | Meaning | Default, when 0 | Most |
| --- | --- | --- | --- |
| `PageSize` | lines of the range on the page; counted padding is extra | 100 | 500. A larger one is refused |
| `MaxMessageBytes` | longest message, cut past it | 16 KiB plus the 3-byte `…` | the default. A larger one is lowered to it |
| `MaxPageBytes` | sum of the page's messages | 1 MiB | 1 MiB. A larger one is lowered to it |

Two more fields are read on every page:

- `ForModel` strips color from each message and redacts the secrets it recognizes, before the
  message is cut (G8).
- `ServerUID` names the one API server the page may read. With none, that is the server the
  cluster cache was taken from. A page that would read another is an error (G35).

## One response

A response carries:

- **Records**, oldest first. Each has its timestamp, its message, its stream and its line
  cursor.
  - The stream names the pod, the container and the instance.
  - `stream.previous` is true when the line's instance was not the container's current one, as
    the cluster cache showed it when the page ran.
  - `Gap` is the hole before the record, or nil (G21).
- **Page**: `Prev`, `Next` and `Follow`, each a page cursor or nil.
  - `Prev` reads the page of older lines.
  - `Next` reads the page of newer lines.
  - `Follow` polls the end of a live window for lines written since. It is set in place of
    `Next`, never beside it.
- **Request**, as it ran: defaults filled, caps lowered, `ServerUID` the server the page read,
  and on a continuation the scope and window the cursor holds. A padding's number of lines is
  echoed as asked, read or not.
- **ResolvedAt**, the time on the user's machine when the first page ran. Every page of one
  window reports the same value.
- **Excluded**: every exclusion in effect for the view, new and inherited.
- **Notices**. Never nil. A page's notices name what is new on that page. A continuation
  repeats none of an earlier page's.

## Paging

Each page's cursors carry everything the next page needs: the scope, the window, `ResolvedAt`, a
position per instance, the view's exclusions, and each previous log a page named as no longer
served (G22). The service keeps nothing about a view
between calls, and a cursor does not expire with time.

Read older lines with `Prev`, newer lines with `Next`, and poll with `Follow`. A `Follow` page
answers like any other page. It returns the lines written since. It sets `Follow` again when it
holds all of them, and `Next` when more remain.

A page cursor is opaque. Do not build or parse one. A cursor that is malformed, of another
version of the service, or inconsistent with its request is refused as `cursor-invalid`. The
caller then reads the view again from a first page. The service does not check who wrote a
cursor.

## A tail

A tail request names where to start:

- `Since`, to start from that moment; or
- `Cursor`, a page's `Next` or `Follow`, to start where the page stopped. The scope is then the
  cursor's.

It names exactly one of the two. Beside either it may send `Seen` and `Excluded`.
`MaxMessageBytes` and `ForModel` apply to each message as they do on a page.

The response carries the request as it ran, `ResolvedAt`, and the frames. Each frame is exactly
one of:

- a **Record**, one line;
- a **Notice**; or
- **Ended**, a code and a reason. It is the last frame.

## Guarantees

Each guarantee has a number that does not change. It is cited as "G" and the number: G26. A
dropped guarantee keeps its number, marked withdrawn, and a new one takes the next free number.

Each rule is labelled with its kind:

- A **guarantee** is what the service promises. It says whether it holds for **any history**,
  for **continuous history**, or for **stable history** alone.
- A **limit** is what the service cannot promise, stated so a caller can plan for it.
- A **caller's rule** is what a caller does. The service cannot enforce it.

A number marked as a target is a bound whose value is not final.

| Topic | Rules |
| --- | --- |
| The window and its padding | G1 to G5 |
| Filters and message limits | G6 to G10 |
| Order | G11 to G17 |
| Completeness and read limits | G18 to G25 |
| Exclusions and the caller's positions | G26 to G33 |
| Errors | G34, G35 |
| Tails | G36 to G46 |
| Lost continuity | G47 to G51 |

### The core

The service reads through the Kubernetes log API. That API names no instance, starts a read at
a whole second and does not say what it dropped. So the service is built for the common case,
and states its boundary for the rest.

**The common case** is a view of running containers whose history is stable or continuous:
pages in either direction, a grep, and a tail.

A **core** guarantee is one the service is built and tested to keep in the common case:

| Topic | Core |
| --- | --- |
| The window | G1, G2, G5 |
| The lines | G6 to G10 |
| Order | G11, G15 |
| Completeness and read limits | G18 to G21, G23, G24 |
| Exclusions | G26 to G31 |
| Errors | G34, G35 |
| Tails | G36 to G40, G42, G44, G46 |

Every other guarantee is **best effort**: G3, G4, G12 to G14, G22, G25, G33, G43 and G47. It
holds as stated. It is the first to be narrowed: where keeping it would take a mechanism
of its own, it becomes a limit.

- A case a core guarantee cannot cover is still reported, by a cut, a notice or a hole. A loss
  in silence is a bug unless a limit names it.
- A case that only an unusual log or an unusual state of the log file can reach gets no
  mechanism of its own. It is stated as a limit, and listed under [What is not
  promised](#what-is-not-promised).
- The Cluster Agent reads the log files on the node, so it can settle what this API cannot.
  The limits here are left to it.

### The window

#### G1. Inclusive bounds

**`Since` and `Until` include the lines stamped at them.** Guarantee, any history.

`Since` after `Until` is `invalid-range`. An open `Until` has no bound to compare, even with
`After` set (G2).

A bound outside the times a line can be stamped at, 1677 to 2262, is brought to the nearest
of them, and the response echoes it so.

Example: `Since` 10:00:03 and `Until` 10:00:05 give 10:00:03 and 10:00:05.

#### G2. A line's place in the window

**A line's place in the window is its timestamp against the bounds the response echoes.**
Guarantee, any history.

- With an open `Until` and no span of `After`, every line stamped at or after `Since` is in the
  range, however late it is written.
- With an open `Until` and a span of `After`, the range ends one nanosecond before `ResolvedAt`. A
  line stamped at or after `ResolvedAt` is padding.
  A `Since` at or after `ResolvedAt` moves to `ResolvedAt` and leaves the range empty: every
  line from `ResolvedAt` on is `After`'s padding, and `Before` reaches back from `ResolvedAt`. It
  is not `invalid-range`.

`ResolvedAt` is the user's machine's clock, and a timestamp is a node's. A node whose clock runs
ahead of the user's machine has lines taken as padding earlier than a node whose clock is
right.

Example: a first page runs at 10:00:10 with an open `Until` and `After` of 1 minute. A line
stamped 10:00:10 is padding, not range, and the grep does not apply to it.

Example: a first page runs at 10:00:10 with `Since` 10:00:12, an open `Until` and `After` of 1
minute. A node whose clock runs ahead stamped the line the user picked 10:00:12. The range is
empty, and the padding is every line stamped from 10:00:10 to 10:01:10. The line the user picked
is in it.

#### G3. Padding

**Padding is a span of time past a bound, or the given number of lines nearest it.** Guarantee,
any history.

A span is 0 to 7 days. The padding is every line stamped within that much time of the bound, the
far moment included, and the pages of the window share it.

Example: `Until` 10:00:04, `After` of 8 seconds, `PageSize` 1. Four pages show 10:00:00, 10:00:03,
10:00:05 and 10:00:12. The last two are padding, and the last page has no `Next`.

A number is 0 to 100 lines. They are the nearest past the bound over every instance of the view,
merged by time, and never a line stamped at the bound.

- They come on the page that reaches that end of the range: `Before` with no `Prev`, `After` with no
  `Next` and no `Follow`. No cursor holds the number, so a caller sends it with each request.
- Beside a cursor, only the side the page reads toward comes: `Before` with a `Prev`, `After` with a
  `Next` or a `Follow`. So polling a quiet live range gives the lines before it once, on its first
  page.
- The page's cursors are the range's own.
- The range spends `MaxPageBytes` first, and the sides share what it leaves.
- A side with fewer lines says why in a `padding-short` notice. Its reason is `read-failed` or
  `denied` for a failed read, `read-limit` where the page's bytes ran out, and empty for the rest: no
  more lines, an excluded instance, a read that stopped before the end, an open bound, a cursor
  padded by a span, or a page not at that end. Only a side whose read reached the end of every
  instance says no line is left.
- An instance only a side's read excludes is named by that side's `stream-excluded` notice alone,
  which says so. It is not excluded from the view: the page's `Excluded` and cursors do not hold it.

Example: `Since` and `Until` 10:00:05, `Before` of 1 line and `After` of 2. The page shows 10:00:03,
10:00:05 and 10:00:12, and a `padding-short` notice says no newer line can be read.

Withdrawn: a cursor that holds a padding counted in lines.

#### G4. An open Since

**With an open `Since` there is no padding before it, and the first page says so.** Guarantee,
any history.

The notice is `empty-padding`. It is sent only when the request asked for `Before`.

With an open `Until`, a span of padding after it is measured from `ResolvedAt`. A number of lines
past either open bound answers none, with `padding-short` in place of `empty-padding`.

Example: an open `Since` with `Before` of 1 minute shows the four lines and `empty-padding`.

#### G5. Follow

**A live window's newest page sets `Follow`.** Guarantee, any history.

A window is **live** while either of these holds:

- its end is open; or
- its end is later than the clock of the user's machine when the page runs.

Example: a window with an open `Until`. The page that shows 10:00:12 sets `Follow` and no `Next`.

Withdrawn: a window kept live by a padding counted in lines.

### The lines

#### G6. Filters

**Node filters apply to every line. The grep applies to the range alone.** Guarantee, any
history.

A padding line is not matched against the grep. So the padding shows what happened just outside
the range, whatever the grep. Padding is around the range, not around each match.

The grep matches the message without its color sequences, as the log file holds it (G8).

Example: `Since` 10:00:04, `Until` 10:00:06, `Before` of 1 second, `After` of 6 seconds, and a
grep that matches no line but 10:00:05. The page shows 10:00:03, 10:00:05 and 10:00:12.

#### G7. One merged list

**A page merges the lines of every instance in the view into one list, in the order G11
gives.** Guarantee, any history.

Example: a page of the Deployment shows 10:00:00 (`web-1`), 10:00:03 (`web-2`), 10:00:05
(`web-1`), 10:00:12 (`web-2`).

#### G8. The message cap

**A message longer than `MaxMessageBytes` is cut at a character boundary, never inside a color
sequence, and the record says how many bytes this cut removed.** Guarantee, any history.

The log file keeps at most 16 KiB of a message. It cuts a longer one and ends it with `…`. The
record's count does not include what the log file cut.

With `ForModel` the message is redacted first and cut second, so this cut is made on redacted
text. Redaction removes the secrets it recognizes, and no others.

Example: a message of 10 bytes under a cap of 6 is cut to at most 6 bytes, and the record says
4 or more bytes were cut.

#### G9. The page's byte cap

**A page keeps lines from its starting edge while the sum of their messages fits
`MaxPageBytes`. The first line is always kept.** Guarantee, any history.

The starting edge is the oldest line of a page that reads toward newer lines, and the newest
line of a page that reads toward older ones. A first line that alone is over the cap comes with
a `page-byte-limit-exceeded` notice. The first line dropped is where the next page starts.

Example: `MaxPageBytes` is 100, and the messages at 10:00:00 and 10:00:03 are 60 bytes each. The
page shows 10:00:00, and its `Next` starts at 10:00:03.

#### G10. Control sequences

**Terminal control sequences and control characters are stripped from every message before
it leaves the service. Color sequences are kept.** Guarantee, any history.

With `ForModel`, color sequences are stripped too.

The message of a notice, an exclusion or a refusal can carry text from the cluster. Every
control sequence is stripped from it, color included, and a URL in it loses its credentials.

Example: a message with a cursor-movement sequence and a red color sequence arrives red, without
the cursor movement.

### Order

#### G11. Page order

**A page is in timestamp order. Ties are broken by namespace, pod, container, the
instance's restart count, then the line's place in its instance's log.** Guarantee, any history.

Two reads of the same lines give the same order.

Example: `web-1` and `web-2` both write a line at 10:00:20. The page shows `web-1`'s first.
`web-2` then writes three lines in one nanosecond. They come in the order `web-2` wrote them.

#### G12. Late lines

**A forward page does not skip a readable line because another instance has already
returned a later timestamp.** Guarantee, continuous history.

A line written after a page has shown lines with later timestamps is **late**. It comes from an
instance whose clock runs behind another's, so across pages it is out of timestamp order. Each
instance goes on from its own last line, so a late line stays due on forward pages until one
delivers it, once. A page's caps can leave it for a later page.

A late line that stops being readable first is not shown: one the cluster drops, or one whose
pod is deleted or leaves the view.

A traversal toward older lines does not promise a line written after it began. A forward read,
or a new first page, shows it.

A closed window whose last page had no `Next` and no `Follow` has no later page. A line written
into it after that is seen only by a new first page.

Example: a page showed 10:00:12. `web-1`, whose clock runs slow, then writes a line stamped
10:00:08. The next poll shows it once, and no later poll does. A `Prev` from that page may not
show it.

#### G13. Clocks that disagree

**Clocks that disagree between nodes do not make the service skip an eligible line.** Guarantee,
continuous history.

Each instance is in order by its own clock, and a cursor holds one position per instance. So a
disagreement between two clocks changes which page an eligible line is on (G12), not whether
it is delivered.

No timestamp is corrected. A line is in the window, or in its padding, by its own node's
timestamp (G2), so a node whose clock is wrong can put a line on the other side of a bound.

Example: `web-2`'s node runs five minutes behind. Its lines sit among `web-1`'s by their own
timestamps, and paging forward shows each once.

#### G14. Instances of one container on a page

**A page orders two instances of one container as it orders any two instances: by
timestamp. Each record names its instance.** Guarantee, any history.

A later instance normally starts after the earlier one ends, so timestamp order is also restart
order. When a node's clock is set back between the two, a page shows their lines interleaved. A
caller tells them apart by `stream.instance`.

If both instances wrote the same message at the same timestamp, in the same place among the
lines stamped then, a read can take the earlier copy for a restart. This happens when the node
has rotated the later copy away, and a read going newer cannot join it and looks for it in the
previous log. While the previous log still gives that line, pages going newer can stop at the
same place each time. A live reader tries again each time the view resolves, and sends no
notice of it. This is an exception to G19's guarantee that each page moves the traversal toward
its end.

Example: `web-1`'s instance A wrote from 10:00:00 to 10:00:30. The node's clock was set back,
and instance B wrote from 10:00:10. A page shows A's and B's lines interleaved from 10:00:10 to
10:00:30.

#### G15. Live order within an instance

**Live tailing keeps log order within each instance. It sends lines of different instances
as each becomes available, in no order between them.** Guarantee, any history.

Two instances of one container are two instances here. After a restart, the earlier instance's
last lines can come after the later one's first. Each record names its instance
(`stream.instance`), so a caller can tell them apart.

Example: a live tail sends `web-2`'s 10:00:12 as soon as it is read. `web-1`'s 10:00:11, read a
moment later, comes after it.

Example: `web-1` restarts from instance A into instance B. The read of A's last line is slow. The
tail sends B's first lines, then A's last line.

#### G16. Withdrawn

This number is withdrawn, and is not used again. G15 states the order of a live tail.

#### G17. Timestamps that go backward

**An instance whose own timestamps go backward is outside the order and completeness
guarantees.** Limit.

It is not detected or reported. The engine assumes that one instance's timestamps never go backward
in its own log. When they do, a page shows that instance's lines by timestamp, and a page or a tail
can miss a line stamped before a place already read, in silence.

Example: `web-1` writes 10:00:05. Its node's clock is set back, and it writes 10:00:02. A page
that reads newer lines from 10:00:04 may never show 10:00:02.

### Completeness

#### G18. Complete traversal

**A traversal of stable history gives every eligible line once, in G11's order, in either
direction and whatever each page's caps.** Guarantee, stable history.

Toward older lines, the pages come newest first, and the records of each page are still oldest
first.

The exceptions are a line of a second too large to read, which a notice names (G23), a line G48
loses, and a line a read loses or invents inside a split message (G49). A hole
the cluster left before the paging began is on a record (G21).

`Prev` from the window's end reaches its start. `Next` from its start reaches its end. A page
cut between two lines of one timestamp hands out a cursor that names the line it stopped at, so
the next page starts at the line after it.

Example: with `PageSize` 1, four pages forward show 10:00:00, 10:00:03, 10:00:05, 10:00:12. Four
pages back from the end show the same lines, newest page first.

#### G19. Cursors and progress

**`Prev` is nil only when the page found that no line of the view lies older inside the
window. `Next` and `Follow` are both nil only when it found that none lies newer and the window
is not live.** Guarantee, any history.

A cursor is set when a line is known to lie that way. It is also set when a stretch that way is
not read yet, because the page's budget ran out (G24). So a cursor can lead to a page with no
lines, and that page can have a cursor again.

A cursor back the way the pages came is also set when an instance holds a position that way,
though nothing it can read lies there: the instance is excluded, or gone from the view, or no line
lies between its position and the window's edge. Such a cursor leads to a page with no lines and
no cursor that way.

A page never hands back the cursor it was given, unless it is a `Follow`. Each `Prev` or `Next`
page moves the traversal toward its end. It passes no unread line of the view on the way, but
one a notice or a hole reports, or one G25 loses. A traversal of stable history over a closed
window ends.

Where continuity is lost, a page may repeat lines at that place (G47). Its cursor still moves
past what the page read of the log as it now is, so the same line is not given on page after
page. Progress is through the log the service can read, which may not be all the container
wrote.

Example: the window is closed, with `Until` 10:01:00 in the past. A first page from its start
that shows all four lines has no `Next`, no `Follow` and no `Prev`.

#### G20. The instances a view reads

**A view reads the previous and the current instance of each container in its scope, of the
pods the cluster cache holds.** Guarantee, any history.

- With `Previous`, it reads the previous instance alone.
- With no container named, it reads every container when `AllContainers` is set. Otherwise it
  reads each pod's default container: the one the pod's
  `kubectl.kubernetes.io/default-container` annotation names, else its first container.
- It reads no older instance and no line of a deleted pod, though the log file may still hold
  some.
- A pod with a deleted pod's name and another UID is another pod. A source bound to an object's
  UID reads nothing of an object recreated under its name.

All of this holds as the cluster cache shows the pods. G25 says what a lagging cache does.

The scope is resolved again on every page:

- A pod deleted since the last page gives no more lines. So does an instance that a second
  restart made older than the previous one.
- A cursor whose last line belongs to such a pod or instance goes on with the instances in
  scope now.
- An instance read as the current one and, after a restart, as the previous one is the same
  instance. A caller gets each of its lines once.
- A container that restarts while a page reads it is cut where its read stopped, as a limit
  cuts it (G30). The next page reads both instances.

Example: `web-1` ran instance A, then B, and runs C now. A page has B's and C's lines and none
of A's.

#### G21. Holes

**A hole between two lines the log file holds of one instance is reported at least once, and
may be reported more than once.** Guarantee, any history.

A hole says that lines may be missing between two timestamps. It does not say that any are.

- `Record.Gap` covers every hole between the record and the line of its instance before it that
  the caller was given. One exception: a line of a padding counted in lines does not carry a hole
  the range's page names in a notice ([What is not promised](#what-is-not-promised)).
- A hole between two lines goes to the later one, whichever way the pages read.
- A hole before a line the grep rejects is carried by the next line of that instance that
  passes.
- The first line a page or a tail gives of an instance also carries a hole that lies directly
  before it, though the read started past the hole.

The end of an earlier instance of a container may be missing too. That is no hole: a notice
names the instance's log (G22).

A hole with no later record to carry it is reported in a `stream-skipped` notice:

- by the page that reaches the end of the window, when no eligible line follows the hole. A
  grep that fails every later line is one cause. An empty answer and an incomplete search are
  different answers.
- by that page too, when pages that read toward older lines find the hole below a line an
  earlier page gave.
- by the page where its instance leaves the view or is excluded, when a cursor owed it.
- by a tail, before it ends.

A hole may be reported more than once: on more than one record, or on a record and in a notice.
A line an earlier page gave may have carried the hole that pages toward older lines then name.
A hole just before a `Seen` line the grep rejects can also be carried by the next line that
passes, or named in a notice. A timestamp's hole (G47) can ride on more than one line.

Lines the cluster dropped before Kubetail saved any line of that instance leave no hole. Nothing
tells a log whose oldest lines were dropped from a log that begins there.

Example: Kubetail saved `web-1`'s lines up to 10:00:09. The cluster then dropped 10:00:10 to
10:00:39. The record for 10:00:40 carries a hole from 10:00:09 to 10:00:40, paging either way.

#### G22. A previous log the cluster no longer serves

**A previous instance's log that the cluster no longer serves is named in a `stream-skipped`
notice, and the page serves what the log file holds of it.** Guarantee, any history.

A retry would not bring the log back, so this is an answer, not a failure. Nothing is excluded.

- A previous log that breaks off part way is named on the page that read its lines.
- A traversal names each such log on one page. The pages after it, either way, and the lines of
  context they count, serve what the log file holds of it and name it no more. A cursor keeps this
  only for instances its view reads, as it does exclusions (G31): an instance that leaves the view
  and comes back may be named again.
- A tail names the log as soon as it finds out. What the log file holds of it is still sent.
- A page ignores the failure of a previous instance that lies wholly outside what it reads: one
  that finished before the page's start, or before a line of a later instance its pages passed.
- A later instance the caller holds a line of (`Seen`) is no such proof, though the pages passed
  a line of it, in a page or in a tail's catching up: a live tail can send the later instance's
  lines first (G15). A `Seen` line of another instance, or one the page drops (G33), changes
  nothing. Where the caller holds one, a later page may name the same previous log again.

Example: after two restarts the node removed B's log, and the log file holds half of it. The
page shows that half and C's lines, with a notice that names `web-1`'s previous log.

#### G23. A second too large to read

**A page does not read a second of one container's log that is larger than 1 MiB (a target). It
names the container in a `stream-skipped` notice with the reason `too-loud`.** Guarantee, any
history.

The page is cut at that second, and the next page reads on past it. A page that reads toward
newer lines may hold the lines of that second it read before the limit. A page that reads
toward older lines reads none of it. The lines left out are on no later page of that direction.

Which lines of a loud second a page shows is not fixed. A page may also hold lines of that
second the log file already had, from an earlier page or a tail, so two traversals can differ
there. Every line a traversal leaves out lies in a second one of its notices names.

A loud second is never an error, and it excludes nothing. A view whose only container is too
loud answers a page with no lines, the notice and a cursor.

Example: `web-1` writes 3 MiB at 10:00:07. A first page from the end shows 10:00:12 and names
`web-1` as too loud. Its `Prev` reads on below 10:00:07 and shows 10:00:00, 10:00:03 and
10:00:05.

#### G24. The download budget

**A page downloads a bounded amount, and running out of that budget is never a failure.**
Guarantee, any history.

A page has limits on the bytes it downloads and the requests it sends, shared by the view's
containers. A page that runs out answers the lines it has, with a cursor to go on from. The
next page reads on with fresh limits. A limit never excludes an instance and never makes a page
an error.

Every page moves forward (G19), and no instance is left unread for lack of budget: an instance
the page needs a read from gets one. To keep that, each instance has a reserve the shared
budget cannot spend: one line toward newer lines, or one second of log toward older ones. A
try that fails has spent its reserve, and the next try gets another.

Each side of a padding counted in lines is read with limits of its own, as a page is.

Withdrawn: the share of the budget kept for a padding counted in lines.

A read also passes its budget by what it must read to find where to stop: the second of the
line it goes on from, the line it is in when the budget runs out, the one second it reads in
place of a longer window it stopped. Each is at most one second of log, so at most 1 MiB. So the
most a page downloads is its shared budget plus a few such reads for each try of each instance:
64 MiB plus up to 4 MiB a try (targets). The count of those reads is not promised. G26 bounds
the tries. The limits count the bytes of the response bodies the service reads, and every try
counts against them.

A look for a restart the cluster cache does not show yet (G25) is outside that bound. It reads
the current or the previous log, for the first line past a second or for the line the read went
on from. The look for that line can read a whole second of log, however loud it is.

An instance whose next line lies past the page's last line keeps its position. It has nothing
to give this page.

The limits bound a page's work, not its time. G26 bounds the wait on a container that sends
nothing. A container that sends lines slowly can hold a page for as long as it keeps sending,
until the caller's context ends.

Example: a grep that matches nothing over 100 containers. Each page downloads no more than its
budget and answers with no lines and a cursor. The pages go on until every container's first
line is reached.

#### G25. A change of instance

**A change of the instance behind a log is settled only by a page read after the cluster
cache shows it.** Limit.

The cluster's log request names a pod and a container by name. It names no pod UID and no
instance, and serves the container's current log or its previous one. Three cases follow:

- **The cluster cache lags a restart.** Until it shows the restart, a read of the current log
  can return the new instance's first lines, and a page or a tail delivers them under the old
  instance.
- **A container restarts within the second its earlier instance finished in.** A container's
  finish time is in whole seconds, so that second holds lines of both instances.
- **A pod is deleted and another is created under its name.** Until the cluster cache shows the
  new pod, a read can return the new pod's lines, and a page or a tail delivers them under the
  old pod's instance.

A container that restarts more than once between two reads is the first case, more than once.

A page read after the cluster cache shows the change, and for a restart the old instance's
finish time, gives each such line once, under its own instance, as long as the cluster still
serves the log the line belongs to. An open tail is not corrected (G45).

When the runtime loses a container before kubelet records that it finished, kubelet names an
older instance in its place, or none. An instance the cluster cache no longer names leaves the
view (G20) with every line saved under it, and a page gives the new instance's lines under the
new instance.

Example: `web-1`'s instance A finishes at 10:00:20.4 and instance B writes at 10:00:20.7. A page
read after the restart shows B's line once, under B.

The first case can also lose every line of the instance before the restart, with no hole and no
notice. A page read before the cluster cache shows the restart reads a line of the new instance,
and looks for the restart on the node. If nothing the node serves proves it, the page delivers
that line under the old instance, and a caller that goes on from the page's `Next` or `Follow`
can read on past every line of the old instance. The look can prove nothing, for example,
when:

- The old instance wrote nothing past the second it started in or, after the node's clock was
  set back, past the later second the instance before it finished in.
- The old instance's start time is unknown, or the cluster cache shows the container waiting to
  start again.

A new first page with no `Seen` gives those lines under their own instance if it is read after
the cluster cache shows the restart and the old instance's finish time, while the cluster still
serves the instance's log, and if the request does not exclude the instance (G29).

Example: `web-1`'s instance A starts at 10:00:03, writes one line at 10:00:03.4 and crashes.
Instance B writes at 10:00:06 and 10:00:07. With `PageFromFirst` and `PageSize` 1, a first page
read while the cluster cache shows only A gives 10:00:06 under A. The cluster cache then shows B,
and the pages from that page's `Next` give 10:00:06 and 10:00:07 under B. None gives 10:00:03.4.

### Exclusions

#### G26. Retry, then exclude

**An instance that cannot be read is tried again for a bounded time, then excluded from the
view. The page goes on with the others.** Guarantee, any history.

- A page waits on a container that sends nothing for about 10 seconds at most (a target), over
  three tries.
- A read that is sending lines is not failing, however long it takes (G24).
- A read that fails after the page already has its lines is not reported by that page. The next
  page meets it.
- The page that excludes an instance keeps the lines of it that it read, up to where the read
  stopped, and names the instance in a `stream-excluded` notice. A live tail sends the notice
  at once. Lines of the instance the log file holds and the tail had not sent are not sent.

Example: `web-1`'s node answers 503 three times. The page shows 10:00:03 and 10:00:12, names
`web-1` in a `stream-excluded` notice, and `Excluded` lists it.

A side of a padding counted in lines that cannot be read keeps the range and the other side (G3).
An instance excluded while one side is read is not read for the other, unless that side's read was
an error, which excludes none (G35).

#### G27. What each failure does

**What a failed read does depends on what the cluster answered.** Guarantee, any history.

| What happened | What the view does |
| --- | --- |
| The pod is gone | Reads on without it. Nothing is said |
| The container has not started, and the cluster cache shows it waiting | Reads on. Its lines come when it starts |
| The user may not read the log (403) | Excludes the instance at once, reason `denied` |
| The server had a problem (5xx, 408, 429, a dropped connection, no answer) | Tries again, then excludes, reason `read-failed` |
| The server says to wait longer than the read has left | Excludes at once, reason `read-failed` |
| The cluster answers another status under 500 for a previous log | The cluster no longer serves it. Names it in a `stream-skipped` notice and excludes nothing (G22) |
| Any other status | Excludes at once, reason `read-failed` |
| The login no longer works (401), or Kubetail no longer connects to the cluster | The page is an error (G35) |

Example: `web-1` answers 503 once, then works. The page shows the four lines, with no notice.

#### G28. What an exclusion names

**An exclusion names one instance of one container.** Guarantee, any history.

A restart of the container makes another instance. So does a pod that replaces its pod. Both
are read normally.

A read sent as the container restarts can be answered for the next instance. Where the cluster
cache shows that restart, the read's 403 excludes neither instance, and a live tail reads each
as the cache shows it. Where the cache cannot answer, the 403 excludes the instance the read
asked for.

Example: `web-1` is excluded, then restarts. The next page shows the new instance's lines.

Example: a tail reads `web-1`, which restarts, and its new instance answers 403. A read of the
old instance sent as it restarted meets that 403. The tail reads the old instance on as the
previous log, and excludes only the new one.

#### G29. An excluded instance gives no line

**A request that carries an exclusion reads nothing of that instance and returns no line of
it.** Guarantee, any history.

It returns none from the cluster and none from the log file. A line of the instance that turned
up later could sit among lines already shown.

A request carries the exclusions in its cursor and in its `Excluded` list. The service keeps
nothing about a view, so it applies only what a request carries:

- Every cursor made after an exclusion carries it, so `Prev`, `Next` and `Follow` from there on
  never read the instance again, even once it works.
- A first page sent without the exclusion reads the instance again.
- A cursor made before the exclusion, sent without it in `Excluded`, reads the instance again.
  G31 says how a caller avoids this.

Lines the caller was given before the exclusion are not taken back.

Example: the `Next` of the page that excluded `web-1`, sent after `web-1` works again, shows no
line of `web-1`.

#### G30. Exclusions and cuts

**An exclusion does not cut the page. A limit does.** Guarantee, any history.

- After an exclusion, the other containers are read to the page's end. No line of the excluded
  instance can arrive later, so nothing can land out of order.
- A container cut by a limit (G24) or by a loud second (G23) is read on by the next page. So the
  page keeps no line of any container past the cut, and has a cursor to go on from.

Example: a limit cuts `web-1` at 10:00:04. The page shows 10:00:00 and 10:00:03, has a `Next`,
and does not show 10:00:12.

#### G31. Exclusions travel with the view

**Exclusions travel with the view.** Guarantee, any history.

- Every cursor a page hands out carries the page's exclusions.
- Every response lists every exclusion in effect.
- Any request may send exclusions, with a cursor or without. An instance in the request's list
  or in the cursor's is excluded.
- A malformed exclusion is refused as `cursor-invalid`.
- An exclusion of an instance the view no longer reads is left out of the response and of the
  next cursor.
- An exclusion's token, and a cursor, carry no message and no `Previous`: only the page that
  excludes an instance gives them. One that came back from a request or a cursor has neither.

A caller that holds more than one cursor of a view keeps the union of every `Excluded` it was
given, and sends it with every request.

Example: the viewer holds page 5's `Prev` and `Next`. Page 6 excludes `web-1`. The viewer then
sends page 5's `Prev`, made before the exclusion, with its set. The page leaves `web-1` out,
though the log file holds its lines.

#### G32. The viewer's exclusions

**In the log viewer, an exclusion lasts for one continuous browsing session.** Caller's rule.

This is the log viewer's rule, not the service's. The service cannot tell a jump from a
re-read: both are first pages. The viewer keeps one set per browsing session, the union of
every `Excluded` it was given, and decides when to send it:

| The user, or the viewer | Exclusions |
| --- | --- |
| Scrolls forward or backward | Kept |
| Reads again lines the viewer dropped from memory | Kept |
| Pauses and resumes | Kept |
| Loses the connection and reconnects | Kept |
| Goes from paging to tailing | Kept |
| Jumps to a timestamp | Cleared |
| Reloads | Cleared |
| Changes the scope, the window or a filter | Cleared |
| Opens a new view | Cleared |

While the view has any exclusion, the viewer shows a warning that names each excluded container
and its reason, with a Reload button. The viewer drops a line of an excluded instance that
arrives after it learned of the exclusion.

Example: a jump to 09:00 sends a first page with no exclusions, and `web-1` is read again.

#### G33. Seen

**A first page with `Seen` starts each instance from the caller's own line.** Guarantee, any
history.

`Seen` is one line cursor per instance, on a first page with no padding.

- With `PageFromFirst`, an entry is the newest line the caller holds of its instance. That
  instance is read from the line after it.
- With `PageFromLast`, an entry is the oldest line the caller holds. That instance is read from
  the line before it, and every `Prev` from there carries the entries on. On a live window the
  page's `Follow` reads the instance on from the entry: the service cannot tell which newer
  lines the caller holds. A caller that holds any sends the newest beside the `Follow`.
- An instance with no entry is read from the window's edge.
- An entry outside the window reads its instance from the window's edge. A tail is the
  exception: an entry older than its start still applies (G43).
- An entry for an instance the view does not read adds no lines.
- An entry for an instance the page excludes places nothing: no way back leads to it.
- Of two entries for one instance, the one farther in the reading direction is used: the newer
  with `PageFromFirst`, the older with `PageFromLast`.

Beside a `Next` or a `Follow`, `Seen` is merged into the cursor's own positions, and the newer line
of each instance is used. An entry outside the window leaves the cursor's position. `Seen` beside a
`Prev` is refused.

Example: `Seen` names `web-1`'s 10:00:00, with `PageFromFirst`. The page shows 10:00:03,
10:00:05 and 10:00:12.

Withdrawn: the refusal of `Seen` beside a cursor whose `After` is counted in lines.

### Errors

#### G34. Refusals

**A request that cannot be served is refused with a code, never a partial page.** Guarantee, any
history.

| Code | Why |
| --- | --- |
| `conflicting-parameters` | a first page and a cursor together, or neither; a cursor with a scope or a window; `Seen` with padding on a first page, or beside a `Prev`; a `PageFrom` that is neither end; a tail with both `Since` and a cursor, or neither |
| `invalid-range` | `Since` after `Until` |
| `bad-padding` | a negative padding, over 100 lines or over 7 days, or one with both a number of lines and a span |
| `bad-page` | a `PageSize` below 0 or over 500, or a negative byte cap |
| `bad-grep` | a grep that does not compile, or one over 1000 bytes |
| `bad-scope` | a filter field or a source kind the service cannot read, or a scope over 256 KiB as JSON |
| `cursor-invalid` | a cursor, a `Seen` entry or an exclusion that is malformed, of another version of the service, or inconsistent with the request |
| `too-many` | more than 100 containers in scope, counted after the filters |
| `no-nodes` | a filter on a node label while the cluster cache holds no nodes |
| `not-mirrored` | the cluster cache does not hold pods, or the kind of a source |
| `no-cache` | the cluster has no cache yet |
| `syncing` | the cluster cache is still syncing |

Example: a request with a cursor and a `Since` is `conflicting-parameters`.

#### G35. When a page is an error

**A page is an error only when it cannot be a useful answer.** Guarantee, any history.

| What happened | The error |
| --- | --- |
| Every instance the page reads is excluded, at least one not as `denied`, and the page has no line to show | `read-failed`, listing them |
| Every instance the page reads is excluded as `denied`, and the page has no line to show | `unauthorized` |
| A 401 | `unauthorized` |
| Kubetail no longer connects to the cluster | `revoked` |
| The connection was replaced while the page was read | `replaced`. Send the same request again |
| The resolve, any read of the page or a follow the page waited on finds the cluster on another server than the page's: the one `ServerUID` names, or with none, the one the cluster cache was taken from | The cluster service's identity error. It wins over every other row: a page cancelled in the same moment still answers it |
| The log file fails | The file's error |
| The caller's context ends | The context's error |

During the read of a side of a padding counted in lines, a failure that makes a page an error (a
401, `revoked`, `replaced`, a log file failure, the caller's deadline) is that side's
`padding-short` notice with its reason, and the range is still answered. Another server, or a
caller's cancel, is still the error.

An error hands out no cursor and no exclusion. The same request sent again is tried from the
start.

The instances a page reads are those of its view, except a previous instance that finished
before the page's start or before a line its pages passed (G22). A line of a padding counted in
lines is a line to show.

A page that excludes every instance is still a page while it has a line to show. It lists each
exclusion and names each instance in a `stream-excluded` notice (G26). A request that carries
those exclusions then reads nothing, and is the error.

The view is as the page resolves it after its reads. An instance that joined it during them is
not excluded, so the page hands on a cursor that reads it.

A `read-failed` error's message names each container once, in G11's order, as a tail's ending
does (G42).

A view with no container in it is not an error. It answers an empty page, with `Follow` when
the window is live.

Example: `web-1` and `web-2` both answer 503 three times. The page is `read-failed`, listing
both.

Example: the view is `web-1` alone. Its read saves 300 lines, then the node answers 503 three
times. The page shows the 300 lines and excludes `web-1`. It is not an error.

Example: `web-1` restarted once. Its previous instance wrote `a1` at 10:00:01 and finished at
10:00:05. Its current instance answers 403. A first page from 10:10 with a padding of 1 line
before it shows `a1`, names the current instance in a `stream-excluded` notice and lists it in
`Excluded`. The same page with no padding is `unauthorized`.

### Tail

#### G36. Where a tail starts

**A tail starts from `Since`, or from a page's `Next` or `Follow` cursor.** Guarantee, any
history.

- A request with both, or with neither, is `conflicting-parameters`.
- A caller that wants new lines alone sends the current time as `Since`. Like any bound, it is
  compared with each instance's own timestamps (G2, G13).
- `Seen` may go beside either start, a cursor whose window has a padding among them. So every
  tail can be resumed (G43).
- `Excluded` may go beside either start.
- A tail from a cursor takes the cursor's scope and its position for each instance. It drops
  the window's end and its padding, and applies the grep to every line from there on (G38).
- A `Prev` cursor is `cursor-invalid`.
- A tail does not ask for a previous log that finished before the tail's start.

A request that G34 refuses, and one for a cluster Kubetail no longer connects to (`revoked`),
fails as the call's error, before any frame.

The response echoes the request as it ran, with the cursor's scope on a cursor start. Its
`ResolvedAt` is the cursor's, or the time on the user's machine when the tail opened.

Example: a tail from a page's `Follow` takes the page's scope and ignores its `Until`.

#### G37. Catching up

**A tail first catches up, in timestamp order, then goes live.** Guarantee, continuous history.

1. When the tail opens, it finds each instance's newest finished line, one instance after
   another. The position of that line is the instance's **edge**. It is fixed for the life of
   the tail. A message still being written is live. An instance with no finished line has no
   edge, and all its lines are live.
   - When the newest finished line cannot be read at its own time, the edge is that time
     alone. This happens when a split message was written over more than a second, or
     the log rotated while the edge was found. Lines at that time are then live, not caught up.
2. Catching up sends every line from the tail's start up to each instance's edge, merged as
   pages are (G11). An edge that is a time alone is not included.
3. Live, the tail sends each line past an instance's edge as it is saved (G15).

- An instance's line is either up to its edge or past it, so it is sent in one part only.
  Nothing is skipped or repeated where the two parts meet. G21, G45, G47 and G50 state the
  exceptions: a rotation after the edge is found can drop lines up to it. Until the edge's own
  line is read, the first line at the edge or past it then carries a hole, or a notice names
  the stretch. Past an edge that is a time alone, the first live line carries a hole too, since
  nothing shows the two parts met.
- An instance whose follow another tail opened is caught up only as far as that follow has
  saved, though that is short of its edge. Catching up does not wait for the rest. The lines
  the follow saves later are sent live, each once, and may be stamped before lines already sent.
  If the log loses them before the follow saves them, the next line carries the stretch as a
  hole. If the tail can never send them, as when the pod is deleted first, a `stream-skipped`
  notice names the stretch up to the edge (G21), unless the instance is excluded (G40). Past an
  edge that is a time alone, the first line at or past that time carries a hole too.
- A tail that ends while catching up sends what the file holds past each instance's place. It
  names in a `stream-skipped` notice the stretch up to an edge it did not reach (G21, G42).
- No frame marks the change from catching up to live.
- A line written past an instance's edge never adds to catching up: an edge does not move. So
  a tail whose reads and whose caller keep going reaches live delivery, however fast a
  container writes.
- An edge's timestamp is the instance's own node's. The clock of the user's machine plays no
  part.

Example: a tail opened at 10:00:20 from `Since` 10:00:00 sends 10:00:00, 10:00:03, 10:00:05 and
10:00:12, then each new line as it arrives.

#### G38. Each line once

**A tail sends each line once, and applies the grep to every line.** Guarantee, continuous
history.

G17, G45 and G47 state the exceptions to "once".

- A tail has no padding. A tail from a cursor whose page had padding sends only lines that
  match the grep.
- `MaxMessageBytes` and `ForModel` cut each message as a page's do.
- A tail reads every second whole, a loud one included. G23 holds for pages alone.
- A hole is carried by the next line sent of its instance (G21). A hole the tail makes, for a
  stretch it did not read, starts no earlier than the tail's place in the instance. A hole the
  log file already holds is given whole, though it starts before the tail does (G21).
- A line older than the tail's place in an instance is never sent, whenever it reaches the log
  file.

Example: while a tail runs, a page reads older lines of `web-1` into the log file. The tail
sends none of them.

#### G39. A view that changes

**A tail follows its view as the view changes.** Guarantee, any history.

- A pod that joins the view is read from the tail's start, or from its `Seen` entry. Its
  first lines are often the ones a rollout is watched for. The tail's start for such a pod is:
  - the tail's `Since`; or
  - for a tail from a cursor, the `Since` of the cursor's window, or the pod's first line when
    that is open. The cursor holds no position for a pod it never read.
- A pod that leaves the view and comes back is read from the line after the last one it sent.
- Live, an instance first seen after the tail has sent a line of a later instance is read too.
- A view with no container yet is not refused. The tail waits, and reads each container from
  the tail's start when it appears. The same holds for a container that has not started, once
  the cluster cache shows it waiting.
- Under a node filter, a pod's lines stop when its node no longer passes the filter, and start
  when it does.
- A deleted pod leaves the view once the lines the log file holds of it are sent, a hole
  marking each gap (G21), unless its instance is excluded (G40). A pod is deleted once the
  cluster cache records that the cluster deleted it.
- A pod with a deleted pod's name and another UID is another pod.

Example: a rollout adds `web-3` and deletes `web-1`. The tail goes on with `web-2` and `web-3`,
and reads `web-3` from the tail's start.

#### G40. A failing instance

**A failure of one instance does not end a tail that has other instances to read.** Guarantee,
any history.

- A failure of the whole connection is not such a failure: a 401, or a cluster Kubetail no
  longer connects to, ends the tail (G42).
- The other instances keep streaming while the failing one is tried again, another instance of
  its container among them. A previous log that fails for a moment is tried again too.
- If it recovers within about two minutes (a target), its lines arrive from the one after the
  last line sent, and no notice is sent. Lines the cluster dropped during the outage are a hole
  (G21), and a line can be repeated where continuity was lost (G47).
- If it does not recover, its instance is excluded. The tail sends a `stream-excluded` notice
  that carries the exclusion, and goes on. No line of the instance follows the notice. A hole
  the instance owed is named in a `stream-skipped` notice before it (G21).
- A 403 excludes at once.
- While catching up, a failure is handled as a page handles it (G26). A hole such an instance
  owed is named later, at the latest before the tail's `Ended` frame.
- A tail opened with exclusions reads no excluded instance.

Example: `web-1`'s node drops off the network for one minute. The tail sends `web-2`'s lines
all along and no notice, then `web-1`'s lines. Had the outage lasted three minutes, the tail
would have excluded `web-1` after two and gone on with `web-2`.

#### G41. Withdrawn

This number is withdrawn, and is not used again. No instance waits for another (G15).

#### G42. Endings

**A tail ends only when the view can give nothing more.** Guarantee, any history.

| What happened | The ending |
| --- | --- |
| Every instance in the view is excluded, and no new pod can join | `Ended`, `read-failed` listing them, or `unauthorized` when all are `denied` |
| A 401 that one of the tail's own reads meets | `Ended`, `unauthorized` |
| The cluster is disabled, or its identity moved | `Ended`, `revoked` |
| Every source is finished or gone | `Ended`, `finished`, after their last lines but an excluded instance's (G40), naming each gone source once |
| The view grows past 100 containers | `Ended`, `too-many` |
| The view no longer fits the read limits of the cluster cache | `Ended`, `too-many` |
| The log file closes or fails, a watch of the cluster cache fails, or Local-Server shuts down | An error, with no frame |
| The caller cancels | Nothing: no frame and no error |

A tail delivers what the log file holds of each instance it reads before it ends, a hole
marking each gap (G21). It delivers nothing more of an excluded instance (G40). An ending the
user can read is an `Ended` frame, not an error.

Tails of one instance share its follow. A 401 the follow meets after this tail gave it back, as
at an exclusion, is not reported.

A source is **finished** or **gone** when no new line can come from it:

- A pod source is finished when the pod's phase is Succeeded or Failed. A stopped container in
  a pod that will restart it is not finished.
- A Job source is finished when the Job is Complete or Failed and its pods are finished.
- No other workload source is ever finished. A Deployment, a CronJob and the others can get new
  pods.
- A pod named by itself or bound to a UID is gone once the cluster cache records that the
  cluster deleted it. An object the cache merely lacks is not gone.
- No workload source is ever gone.

These end nothing:

- A workload whose pods all left or finished. The tail waits for new ones, as with a Deployment
  scaled to zero.
- A workload whose every instance is excluded. It may still get new pods.
- A pod deleted from a workload, which can still get new pods.
- A deleted workload bound to a UID. The tail names it in a `source-deleted` notice, reads the
  pods it leaves until each is deleted, and waits.
- A container not started yet, and a previous instance.
- A quiet connection that closes with no error.
- A caller that stops taking frames (G46).

The first row is about new pods, not new instances. A tail of pods named by themselves ends
when every instance is excluded, though one of their containers could restart and its new
instance would be readable (G28). The caller opens a new tail to read it.

A finished container is read to its end once.

Example: a tail of the pod `web-1` alone ends, naming it, when `web-1` is deleted.

#### G43. Resuming

**A tail hands out no cursor. To resume, open a new tail with the same `Since` or cursor, the
last line the caller holds of each instance as `Seen`, and the view's exclusions.** Guarantee,
continuous history.

- A `Seen` entry is a line cursor, so it names the exact position its instance goes on from.
- The new tail reads from the same start, so it reads the same instances. One the caller holds
  no line of is read from the start again, an earlier instance of a restarted container among
  them.
- On a tail, a `Seen` entry older than `Since` still applies: its instance goes on from that
  line. So an instance the caller holds a line of loses nothing when its node's clock runs
  behind.
- Lines the cluster dropped while no tail was open are a hole, and a line can be repeated where
  continuity was lost (G47).

A caller does not open a tail again by itself after `Ended`. The cause usually still holds, so
the new tail would end the same way. A person may try again. `replaced` is the exception: the
log file was cleared, and the caller resumes the tail as above.

Example: the connection drops after `web-1`'s 10:00:05 and `web-2`'s 10:00:03. A tail opened
with those two as `Seen` sends `web-2`'s 10:00:12 next, and nothing before it.

#### G44. No line taken back

**A tail takes no line back.** Guarantee, any history.

A line sent is never withdrawn. A later correction comes from a page, not from the tail.

Example: a tail sent a line of `web-1` and then excluded `web-1`. The line stays sent.

#### G45. A restart under an open tail

**An open tail can repeat or miss a line at a restart.** Limit.

In the cases of G25, an open tail may send a line under both instances, or miss a line of the
earlier one. Reading the view again as a page corrects it, as long as the cluster still serves
the log the line belongs to.

Example: `web-1`'s instance A finishes at 10:00:20.4 and instance B writes at 10:00:20.7. The
tail may send B's line under A and again under B.

#### G46. A caller that stops

**A tail that waits for its caller to take a frame blocks no other tail, no page and no
read of the cluster.** Guarantee, any history.

- The lines the caller has not taken wait in the log file, which holds them within its budget:
  256 MiB for one instance and 1 GiB in all (targets).
- Past either, the log file may drop the oldest of them. When the caller takes frames again,
  the tail reads them from the cluster again. A line the cluster has dropped by then is a hole
  (G21). With no later line to carry it, the hole is a notice before the tail ends.
- The waiting tail still uses the log file's budget, so other readers may have to read from
  the cluster again what the file dropped to make room.
- The log file drops its oldest lines first, whenever they were last shown, so going back can
  read the cluster again. Lines a page or a tail asked for and has yet to read go last.
- The tail does not end, and sends no notice for the delay.

Example: a caller stops taking frames for an hour while `web-1` writes without a pause. Other
tails of `web-1` are not delayed. When the caller returns, it gets the lines still readable,
and a hole on the first line after any the cluster dropped.

#### G47. Repeated lines

**Where continuity is lost, a line with the timestamp at which two reads meet can be
repeated.** Limit.

A read that goes on from a line already delivered joins the read before it when the cluster
still serves that line at its position, with the message the log file holds of it. When it
does not, the service cannot establish which of the read's lines at that timestamp were
delivered. It delivers them all, and the first carries a hole. Lines at later timestamps are
never repeated.

So a line is repeated only where several lines share a timestamp, and the cluster dropped some
of them or the instance behind the log changed (G25).

Example: `web-1` wrote `x` and `y` with one timestamp, 10:00:09.5. A page ended on `y`. The
node then rotated the log between the two, so the cluster serves `y` as the first line at
10:00:09.5. The next page cannot join, and delivers `y` again, with a hole.

**A tail can repeat a line at that timestamp with no hole.** A read that cannot join saves the
timestamp's lines again, at the positions the cluster now serves. A tail that read them before
the rotation holds them at their old positions, and the log file keeps those out while it holds
what the read saved. Once its budget drops what the read saved, the file takes the tail's lines,
and a line the file still holds can be saved twice. It is not detected. It needs a tail that
still holds lines from before the rotation when the file drops the read.

Example: `web-1` wrote `a`, `b` and `c` at 10:00:09.5, and the node rotated `a` away. A read
saved `b` and `c` as the first and second line there, and the file dropped that read but kept
the two lines under an older one. A tail then handed over `b` and `c` as the second and third
line. The file holds `b`, `c`, `c`.

#### G48. A timestamp split by a rotation

**Two lines with one timestamp, on either side of a rotation, can lose a line in silence.**
Limit.

The node rotates a log by starting a new file, and the cluster serves the newest file alone. A
read then counts the lines at a timestamp from the first one the new file holds, so a line can
take the position of one delivered before it. The service takes the two for one line when they
share a message, or when the log file no longer holds the delivered line's message. It then
delivers none of the lines at that timestamp up to the delivered position. It is not detected.

It needs a runtime that gives two lines of one instance the same timestamp. containerd on a
Linux node gave each of 200,000 lines written at once a timestamp of its own.

Example: `web-1` wrote `x` and `y` with one timestamp, 10:00:09.5. A page ended on `x`, and the
log file then dropped it. The node rotated the log between the two, so the cluster serves `y`
as the first line at 10:00:09.5. The next page takes it for `x`, and never shows it.

#### G49. A long message that holds a timestamp

**Part of a split message can be read as a line of its own, and can end a read.** Limit.

A read that starts inside a split message gets
the rest of it with no timestamp, and drops it. But when the rest begins with text shaped like
a timestamp and a space, the service reads it as a line, at that time. It is not detected.

- Inside the read's window, it is a line the container never wrote. It can move the place of
  the real lines at that time, so a later read may not join (G47) or may join wrongly (G48).
- Past the read's window, the read takes it for the end of the window and stops. Every real
  line of the read after it is lost from that read, with no hole. A later read that starts
  past the message gets them.

It needs a split message, a read that starts inside it, and a timestamp at the start of one of
its parts.

Example: `web-1` writes a 40 KiB message whose second part begins `2026-10-08T10:00:05Z`. A page
read from 10:00:05 shows that part as a line at 10:00:05, beside the real lines of that second.

#### G50. A follow is not a full copy of the log

**A tail's follow can miss the lines of a log file, or give them twice, in silence.** Limit.

The node rotates a log by starting a new file. The cluster's follow reads one file at a time, and
reopens the log by its path when it sees a new file start. It can see that too late, or once too
often:

- **It can stay on the old file.** The node rotates while the follow is still reading the old
  file's backlog. The follow misses the new file's start, and keeps reading the old file while
  the new one fills.
- **It can skip a file.** The node rotates twice before the follow reopens. The follow opens
  the newest file, and never reads the one between.
- **It can read a file twice.** The same two rotations make the follow reopen the newest file
  twice, and read it again from its start. Lines with one timestamp then get new positions, and
  look new.

The follow stays open through each, so nothing fails or joins, and no hole is reported. The
cluster serves only the newest file to any later read, so no read can give the lines of a file
the follow skipped. A page still gives those the log file was given by an earlier read.

It needs a rotation the follow sees late: before it has read to the end of the file and begun
to watch it, or twice before it reopens the log. A busy container makes that likelier, but a
quiet one rotated at the wrong moment is enough. This comes from the kubelet's source; it has
not been seen on a cluster. Its row of the kubelet table (`logstest/testdata/kubelet.json`) is
checked by hand: kind cannot time a rotation against the kubelet's watch of the file. A fake
follow that reads a file twice pins what the tail says of it: nothing.

**A kubelet before Kubernetes 1.29 can stay on the old file at a rotation.** It watches the file,
not its folder, so it can miss the new one start. Its follow then gives no line written after
that rotation. Kubernetes 1.21 gives both answers to the same rotation (`make test-local-server-kubelets`).

#### G51. The cluster puts a long message together

**A split message can reach the service merged, cut short or at another time.** Limit.

The cluster joins a split message's parts back into one line as it serves the log. Where that goes wrong, the service
cannot tell:

- **A rotation between its parts.** A follow that read the first part gives the whole message,
  at the first part's time. A later read of the new file gives the parts the file holds as a
  line of their own, at the first of those parts' time. Part of the message is given twice, at
  two positions, and the second looks like a new line.
- **Its parts mixed with the other stream's.** stdout and stderr share one file. A message from
  one stream that lands between the parts of a message from the other is joined into it: the
  long message gains the other message's text at its first part's time, and its own later parts
  become a line of their own. One line is lost, and one the container never wrote is given.

Neither is detected. Each needs a split message: written over a rotation, or while the other
stream writes. A kind cluster shows both (`logstest/testdata/kubelet.json`, run by `make test-local-server-kubelets`).

**A kubelet before Kubernetes 1.26 stamps each part**, except 1.23.14, 1.24.8, 1.25.4 and the
patches after them. A split message then comes as one line with each later part's time inside its
text, at the part's start. A read takes that text for the message, and one that starts inside
the message gets its rest as a line at that part's time, as G49 says of a rest shaped like one.

## What is not promised

| What can happen | What the caller is told |
| --- | --- |
| The cluster dropped lines after Kubetail saved an older line of that instance | A hole on the next record of that instance (G21) |
| The cluster dropped lines before Kubetail saved any line of that instance | Nothing (G21) |
| A hole was found after the later line was delivered | A `stream-skipped` notice from the page that reaches the window's end (G21) |
| A hole lies just before the last line of a range, the grep rejects that line, and a padding counted in lines follows the range | A `stream-skipped` notice. The padding's first line of that instance does not carry the hole (G3, G21) |
| A first page from the end with `Seen`, on a live window | Nothing. Its `Follow` gives the lines after each entry, which the caller may hold, unless the newest line held is sent as `Seen` beside it (G33) |
| A hole lies just before a `Seen` line the grep rejects, or below a line an earlier page gave | The hole may be reported again, on another record or in a notice (G21) |
| A traversal toward older lines, and a line written after it began | Nothing. A forward read or a new first page shows it (G12) |
| Continuity was lost between two reads | A hole. A line may be repeated (G47) |
| Continuity was lost at a timestamp, and the log file dropped the read that saved it again while a tail held its lines from before the rotation | Nothing. A line at that timestamp may be given twice (G47) |
| The node rotated a log between two lines with one timestamp | Nothing. One of them may be lost (G48) |
| The node rotated a log while a tail's follow was busy | Nothing. A file's lines may be missing or given twice (G50) |
| A split message was written over a rotation, or while the other stream wrote | Nothing. Part of it may be given twice, or another message merged into it (G51) |
| A read started inside a split message that holds a timestamp | Nothing. Part of the message may show as a line, or the read may end early and miss lines (G49) |
| A previous log the cluster no longer serves | A `stream-skipped` notice, with what the log file holds of it (G22) |
| An instance was excluded | A `stream-excluded` notice and the `Excluded` list. The viewer shows a warning (G26 to G32) |
| An instance was excluded from a live tail before the tail sent every line the log file holds of it, or named a gap past the last line it sent | The `stream-excluded` notice alone. A page that does not carry the exclusion reads the instance again (G29, G40) |
| A second too loud for a page to read | A `stream-skipped` notice, `too-loud` (G23) |
| A message over 16 KiB | It ends with `…`. The record's count of cut bytes leaves this cut out (G8) |
| A line arrived late | It is on a later forward page, out of timestamp order. A backward page does not show it (G12) |
| A clock went backward inside one instance | Nothing (G17) |
| A pod was deleted | Nothing. Its lines leave the view (G20) |
| The cluster cache lags the cluster | Nothing. A deleted pod is read, and a new pod is not, until the cache shows the change |
| A pod's node passed a tail's node filter again, and the cluster cache lost its nodes before the tail resolved the view | Nothing. The tail reads the pod once the cache holds nodes again, from the line after the last one it sent. If the pod is deleted first, the tail sends nothing more of it (G39) |
| A container restarted, and the cluster cache lagged it or the restart fell within one second | Nothing. A later page corrects it under G25's conditions. An open tail is not corrected (G45) |
| A container restarted, the cluster cache lagged it, and nothing the node serves proved the restart | Nothing. A page or tail that goes on from a page read before the cache showed the restart can miss every line of the previous instance. A new first page with no `Seen` gives them, read once the cache shows the restart and the instance's finish time, while the cluster serves its log, and if the request does not exclude it (G25) |
| A pod was deleted and another created under its name, and the cluster cache lagged it | Nothing. The new pod's lines can be delivered under the old pod's instance, until a later page under G25's conditions |
| A late line was dropped, or its pod deleted, before the next page | Nothing (G12) |
| A workload bound to a UID was deleted under a tail | A `source-deleted` notice. The tail reads the pods it leaves and does not end (G42) |
| A workload bound to a UID was deleted, and the cluster cache forgot it before its pods were | Nothing. Its pods leave the view (G42) |
| A caller stopped taking a tail's frames, and the cluster dropped lines meanwhile | A hole on the next record of that instance (G46) |
| The log file's budget is too small for the lines its open pages and tails hold unread | The page or tail fails with an error (`errNoProgress`), rather than grow the file past its budget (G46) |
| The node's clock was set back between two instances of one container | Nothing. A page interleaves them by timestamp, and each record names its instance (G14) |
| A live tail sent a container's later instance before the last lines of its earlier one | Nothing more. Each record names its instance (G15) |
| Across a clock set back, two instances of one container wrote the same message at the same timestamp, in the same place among the lines stamped then, and the node rotated the later copy away | Nothing. Pages going newer can stop at the same place each time, and a live reader can keep trying (G14) |
| A tail opened on an instance before the follow of another tail had saved up to its edge | Nothing when the rest is sent live, stamped before lines already sent (G37). A `stream-skipped` notice for the stretch up to the edge when the tail can never send it, as when the pod is deleted first (G21) |
| A tail opened with the current time as `Since`, on an instance whose node's clock disagrees with the user's machine's | Nothing. Its lines are compared with `Since` by their own timestamps: a clock behind leaves out new lines until it reaches `Since`, and a clock ahead adds lines written before the tail opened (G13, G36) |
| A line was written, or an instance changed, between the read of a range and of its padding counted in lines | Nothing. They are not one snapshot (G3) |
| A tail's follow was answered 400, waiting to start, while the cluster cache still showed the container running when the tail checked the answer | A `stream-excluded` notice, `read-failed`. The tail does not wait for the container to start. A request without the exclusion reads the instance (G27, G39) |
| A container sends lines slowly | Nothing. The page takes as long as the container keeps sending (G24) |
| A page reached an instance as a tail's follow of it connected, before the cluster sent the follow its backlog | Nothing. The page reads that instance up to the last line the follow received. On a live window the next poll shows the rest. A closed window's traversal can end without them (G18) |
