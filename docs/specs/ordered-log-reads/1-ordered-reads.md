# Step 1: Ordered reads

Step 1 of [ordered log reads](README.md). Answers
[#2803](https://github.com/kubetail-org/kubetail/issues/2803).

## The problem

Kubetail Desktop reads logs from many containers and shows them as one list, sorted by time.
Sometimes one container cannot be read for a moment. Today Kubetail skips it and shows the
others. This puts lines in the wrong order.

Every example in this spec uses two containers:

| Container | Lines at |
| --- | --- |
| `web-1` | 10:00:00, 10:00:05 |
| `web-2` | 10:00:03, 10:00:12 |

**Today**, if `web-1` answers with a 503 error once:

- Page 1 shows 10:00:03 and 10:00:12, and a notice that `web-1` was skipped.
- Page 2 shows 10:00:00 and 10:00:05.

The user reads 10:00:12 before 10:00:00.

A live tail has a different problem. If `web-1` keeps failing, the tail tries it again forever.
The tail can run for hours with `web-1` silent, and nothing says so.

## The goal

Two rules replace the skipping:

1. **A page shows every line in time order, or it shows an error.** It never shows part of the
   lines.
2. **A live tail sends each line as soon as it arrives. It tries a failing container again for
   two minutes, then stops with an error.**

**After this change**, if `web-1` answers 503 once:

- Kubetail tries `web-1` again. It works.
- Page 1 shows 10:00:00, 10:00:03, 10:00:05, 10:00:12.

If `web-1` answers 503 every time:

- Page 1 is an error: "could not read `web-1`".
- The user asks again later and gets the four lines in order.

## The reads this changes

Both reads keep their names and their read contracts. Only what they do on a failure changes.

| Read | Family | Kind | Contract | Go | GraphQL | Webview |
| --- | --- | --- | --- | --- | --- | --- |
| A page of log lines | Sequence | Entries | Fetch, a query | `logs.Service.Fetch` | `logsFetch` | `Client.fetch` |
| A tail of log lines | Sequence | Entries | Cursor tail, a subscription | `logs.Service.TailFromCursor` | `logsTail` | `Client.tail` |

## Design

### 1. What counts as a failure

Not every error is a failure. Some errors are normal, and the read goes on without that
container.

| What happened | Example | Is it a failure? | What Kubetail does |
| --- | --- | --- | --- |
| The pod was deleted | A rollout replaced `web-1` | No | Reads on without it. No notice |
| The container has not started yet | `web-1` is still pulling its image | No | Reads on. Its lines come when it starts |
| An old log is no longer on the node | `web-1` restarted and the node removed its previous log | No | Shows the lines Kubetail saved earlier |
| The user may not read this log | 403 | No | Reads on without it, and says so in a notice |
| The server had a problem | 503, 500, 408, 429, a dropped connection | Yes, but it may pass | Tries again, then gives an error |
| Any other error | An unknown status | Yes | Error, with no second try |

Two cases keep today's rules:

- **The user's login to the cluster no longer works** (a 401). The whole read fails at once.
- **One second of log is bigger than 1 MiB.** The page stops at that second and says so in a
  `stream-skipped` notice. This is a size limit, not a failed read.

**A 403 is not a failure, because it will not pass and it hides nothing in the order.** Example:
a view reads `web-1` in `default` and `db-1` in `prod`, and the user may not read `prod`. Every
page shows `web-1`'s lines in order, with a `stream-skipped` notice that names `db-1`. If the user
may read no container of the view, the page is the error `unauthorized`. This changes the
contract: today that page is `read-failed`.

When a 403 and a failure meet on one page, the failure wins. Example: `db-1` answers 403 and
`web-1` answers 503 three times. The page is the error `read-failed` and names `web-1`.

In the code, `kubelet.FailureKind` stays the one place that sorts errors into these rows.

### 2. A page tries again, then gives an error

When a container fails with an error that may pass, the page tries it again.

- It tries **three times** in all.
- It waits **250 ms** before the second try and **1 second** before the third. That is 1.25
  seconds of waiting, on top of the time the requests themselves take.
- It never runs past the request's deadline.

Example: `web-1` answers 503, then 503, then 200.

- The page takes at least 1.25 seconds longer than usual.
- It shows all four lines in order. The user sees no error and no notice.

Example: `web-1` answers 503 three times.

- The page is an error with the code `read-failed`. The message names `web-1`.
- No cursor was handed out, so the user's place has not moved.
- The user sends the same request again and gets every line once.

When two containers fail on the same page, the error names one of them: the first in the page's
own order of containers.

The numbers above are fields of `Service`, so a test can set its own.

**A server that says how long to wait.** A 429 can carry `Retry-After`. The page waits that long
in place of its own wait. If that is longer than the waiting it has left, the page gives the
error at once: a wait it cannot finish helps nobody. Example: `Retry-After: 30` on the first try
gives `read-failed` with no second try. In the code, `kubelet.StatusError` gains the header's
value; it drops it today.

**A try counts against the read's limits.** A page already limits how many requests and how many
bytes it spends on one container (`kubelet.Limits`). Each try is one of those requests, and its
bytes count. A limit can run out while a container is being tried again. What happens next
depends on whether the page has a safe place to stop:

- **The page has read every container up to some line, and that line is past where the page
  started.** The page stops there, as a page that spends a limit does today. It is not an error.
  A page reading forward goes on through `Next`, and a page reading backward through `Prev`.
  Example: reading forward, every container is read up to 10:00:03, then `web-1` fails and its
  requests run out. The page shows the lines up to 10:00:03 and has a `Next`.
- **The page has no such line.** The page is the error `read-failed`, naming the container. A
  page with no lines and a cursor that leads back to itself would never get anywhere. Example:
  reading backward, `web-1`'s first window breaks on every try until its requests run out. No
  window of `web-1` is whole, so no line of any container is safe to show.

The code already holds this rule for a read that stops short: a stop with no proven place is not
served (`mergePage`).

**Where a try starts.** A try reads on from the last place the page has proved complete, not
from the last line it received.

- Reading forward, that is the last line read. Example: `web-1` sends 10:00:00 and then fails.
  The next try asks for lines after 10:00:00.
- Reading backward, a container is read in windows, newest window first, and the lines inside a
  window arrive oldest first. A window that breaks half way has a hole at its newer end. So the
  next try reads that whole window again. Example: a window covers 10:00:00 to 10:00:10 and
  breaks after 10:00:03. The next try reads 10:00:00 to 10:00:10 again.

So Kubetail may ask the cluster for some lines twice. The caller never gets a line twice. The
same holds when the user sends a failed request again.

### 3. What a page promises

1. **Every line Kubetail can read between the page's first and last line is on the page**, from
   every container of the view, in time order.
2. **A page can still stop early, and it says where.** For example, a page of 100 lines stops
   at line 100. Every container was read up to that line, and `Next` goes on from it.
3. **No notice says that a container was skipped because it failed.** A failed container is an
   error now. A notice still names a container the user may not read (a 403).
4. **A line can still arrive late at the live end.** Example: `web-1`'s node clock runs 5 seconds
   slow. At 10:00:20 the user has read up to 10:00:20. Then `web-1` writes a line stamped
   10:00:17. That line is on the next page, after newer lines. Nothing can prevent this, because
   the line did not exist when the earlier page was read. To make sure it is not lost, a page
   cursor keeps one position per container, as it does today.

"Every line Kubetail can read" has the limits it has today. This step changes none of them:

- **A view reads the previous run and the current run of pods that exist.** Lines of an older run
  or of a deleted pod are not shown.
- **A log the node has already removed cannot be read.** The hole is marked on the line after it
  (`Record.Gap`).
- **A second with more than 1 MiB of log is cut**, and a notice says so.
- **A container the user may not read gives no lines**, and a notice says so.
- **The view is worked out again on every page.** A pod deleted between two pages gives no more
  lines.
- **A container that restarts within one second** can have a line shown under both runs in an
  open tail, or one of the earlier run's missed. Reading the view again corrects it, as long as
  the previous log can still be read.

### 4. A tail that starts in the past

Example: at 10:00:20 the user starts a tail from 10:00:00.

**Today** the tail sends each container's old lines separately. The user may get 10:00:03,
10:00:12, 10:00:00, 10:00:05.

**After this change** the tail has two parts.

**Part 1: catching up.** The tail notes the time when it opens: here 10:00:20. It reads every
line stamped before that time as pages, and sends them in time order: 10:00:00, 10:00:03,
10:00:05, 10:00:12.

**Part 2: live.** Every line stamped 10:00:20 or later is live. The tail sends each one as soon
as it arrives. If `web-2` writes at 10:00:21 and `web-1`'s line stamped 10:00:20 arrives a moment
later, the user gets 10:00:21 first. Lines of one container are always in order.

**Catching up always ends**, because its end is a fixed time. Example: `web-2` writes 1000 lines a
second, and the user tails from an hour ago. Catching up reads the lines up to the open time and
stops there. It does not chase the lines `web-2` writes while it reads. Those are stamped after
the open time, so the live part sends them.

**The open time itself is live.** Catching up reads lines stamped strictly before the open time.
Example: three lines are stamped exactly 10:00:20. All three are sent once, in the live part. A
page's `Until` includes its own moment, so in the code catching up ends one nanosecond before the
open time, as a page with an open `Until` and an `After` already ends before `ResolvedAt`.

**A line written late can still arrive out of order while catching up.** Old lines are in time
order as long as the logs do not change under the tail. A page cannot show a line that does not
exist yet. Example: the tail opened at 10:00:20.

1. The first page sends 10:00:00 to 10:00:18.
2. `web-1`'s clock runs slow. It now writes a line stamped 10:00:17.
3. The second page sends 10:00:17 and then 10:00:19.

The line at 10:00:17 arrives after 10:00:18. This is the late line of section 3, and paging
through `Next` by hand does the same today. Catching up does not freeze the logs to avoid it.

**Nothing is lost or repeated where the two parts meet.** Catching up ends with one position per
container, and each live reader starts from its container's position. Example: `web-1`'s clock
runs 5 seconds slow, so after catching up ends it writes a line stamped 10:00:17. The live part
sends it, because it lies past `web-1`'s position. It arrives after newer lines, as any late line
does.

**A failure while catching up is a page's failure.** The tail tries the container three times, as
a page does, then ends with `read-failed` naming it. Old lines must be in order, so the tail
cannot go on without one container. The two minutes of section 5 apply to the live part only.

Every tail works this way, wherever it starts:

| The tail starts from | Catching up |
| --- | --- |
| Now | None. The open time is the start |
| `Since` in the past | From `Since` to the open time |
| A page's `Next` | From the cursor's positions to the open time. Example: the user read page 1 of 3 and opens a tail. The tail sends pages 2 and 3 in time order, then goes live |
| A page's `Follow`, with or without `Seen` | From the cursor's positions to the open time. Usually a few lines or none. Example: a tail ended two minutes ago and is opened again. The lines written in those two minutes arrive in time order, then the tail goes live |

Nothing in the frames marks where catching up ends.

**A tail's grep applies to every line, while catching up too.** A page shows its extra lines
whatever the grep says. A tail does not: it sends only lines that match. Example: a tail with a
grep for `error` opens from a cursor whose page had 2 extra lines. The old lines it sends are the
ones that match `error`, and no others. `TestATailGrepsTheCursorsPadding` checks this today, and
must pass through the new catching-up path.

In the code, catching up is the page engine run over the tail's start cursor with its end at the
open time, and the live part opens its readers from the last page's positions, the same way a
tail opens from a caller's cursor today.

### 5. A live tail tries again, then stops

A live tail's lines are not sorted by time, so a container that drops out for a moment breaks
nothing: its lines arrive when it comes back. The tail keeps going and tries the container again.
It stops only when the container stays broken.

Example: the user is tailing `web-1` and `web-2`. The connection to `web-1` breaks.

1. The tail goes on sending `web-2`'s lines.
2. It sends one notice, `stream-skipped`, that names `web-1`. Today it sends none.
3. It tries `web-1` again, waiting a little longer each time, as today.
4. If a try works within **two minutes**, `web-1`'s lines arrive, starting after the last one
   sent. None is lost.
5. If no try has worked after two minutes, the tail ends. Its last frame is `Ended` with
   the code `read-failed`, and names `web-1`.

**Today** step 5 never happens: the tail tries forever.

**When a try has worked.** A try has worked when it sends a line, or when its connection has
stayed open for **10 seconds** with no error. An answer of 200 is not enough by itself.

- A quiet container that connects again and stays connected has recovered, though it writes
  nothing.
- A server that answers 200 and drops the connection at once has not recovered. Example: every
  try to `web-1` is answered 200 and then breaks a second later, with no line. No try works, so
  the tail ends when the two minutes are up.

**The two minutes are a clock of their own.** The clock starts at the container's first failed
try and stops when a try works. It does not depend on a try coming back. When the two minutes
are up:

- A try with no answer yet is cancelled, and the tail ends. Example: a try hangs, with no answer
  and no error.
- A wait between tries is cut short, and the tail ends.
- A try that is connected, but for less than 10 seconds, is left to finish its 10 seconds. If it
  gets there, the container has recovered. If it breaks first, the tail ends. So a tail ends at
  most two minutes and 10 seconds after the first failed try.

Both numbers are fields of `Service`, so a test can set its own.

**One notice per outage.** An outage starts at the first failed try and ends when a try works.
The tail sends one notice when it starts and no other until it ends. Example: `web-1` fails,
connects again and stays quiet. Hours later it fails again. That is a new outage, with a new
notice and a new two minutes.

**A restart comes first.** The two minutes are for a container's newest run. An older run follows
a rule the tail already has: a run that holds up a newer run and makes no progress for 30 seconds
is given up (`tailInstanceWait`). The tail then sends what it saved of the old run, marks the
hole on the container's next line, says so in a notice, and goes on with the new run. It does not
end.

Example: the connection to `web-1` breaks at 10:01:00. `web-1` restarts at 10:01:10. The node
cannot serve the old run's log until 10:02:10.

- At 10:01:40 the tail gives up the old run. It sends a notice, and the new run's lines start to
  arrive, the first of them marked with the hole.
- The old run's last lines are not in this tail. Reading the view again as a page shows them.

So "none is lost" in step 4 holds for a container that did not restart while it was failing. A
new run's lines are never held back for two minutes.

**To start again after the tail ends**, the caller opens a new tail with the same start as the
first one, and adds the last line it has from each container (`Seen`). `Seen` alone is refused,
as today.

- A tail that started from a page's `Next` or `Follow` sends that cursor again. The log viewer
  always starts this way.
- A tail that started from `Since` sends that `Since` again.
- A tail that started from now sends `Since` set to the first tail's open time. In Go that is
  `TailResponse.ResolvedAt`, which `LogsWatch` reads. `logsTail` does not send it, so a GraphQL
  caller that wants to start again opens its tail from a page's `Follow`.

Things that do not stop a tail, as today:

- **A deleted pod.** `web-1` is deleted in a rollout. The tail goes on with `web-2`, and picks up
  the new pod when it starts.
- **A container that has not started yet.**
- **A container the user may not read (a 403).** The tail says so in a notice and goes on with
  the others. If the user may read none of them, the tail ends with `unauthorized`, as today.
- **A quiet connection that is closed cleanly.** Example: `web-1` writes nothing for ten minutes
  and a proxy closes the connection, with no error. The tail opens it again.

An error that is none of these and will not pass (an unknown status) ends the tail at once,
naming the container.

In the code, the clock is a timer the tail's loop holds for each failing reader, beside the one
`cursorTail.after` holds for its backoff.

### 6. The error names the container

Today an error is a code and a message. After this change it also carries the container, as
data:

```json
{
  "code": "read-failed",
  "message": "Kubetail could not read default/web-1/app: 503 Service Unavailable",
  "stream": { "namespace": "default", "podName": "web-1", "containerName": "app", "previous": false }
}
```

- In Go, the `refusal` package gains a small type, `refusal.Stream`, with the four fields above.
  `refusal.Refusal` gains `Stream *refusal.Stream`, set for `read-failed` when one container
  caused the error. `Notice` gains the same field, set on `stream-skipped`. The type lives in
  `refusal` because `logline` imports `refusal`: `refusal` cannot import `logline.StreamKey`
  back. `logs` fills it from the `StreamKey`.
- In GraphQL, `LogNotice` gains `stream: LogStream`, null when there is none. A page's notices, a
  tail's `Notice` frame and its `Ended` frame are all `LogNotice`, so each has the field.
- A page that fails is a GraphQL error (`logsErr`). It carries the same `stream` in its
  `extensions`.

### 7. The log viewer

- **A page that fails** shows the message with the container's name. The viewer already has a
  retry button for a failed page.
- **A tail that ends with `read-failed`** stops following, and the view stays usable. When the
  user scrolls to the bottom, the viewer reads a page, which tries the container again, and then
  follows again. Today an `Ended` frame ends the follow until the view is reloaded; that stays
  true for every other code.

The viewer cannot do this today, because the code never reaches it. Three places change:

- **The frame type** (`src/lib/log-viewer/types.ts`): `Ended` is `{ kind, reason }`. It gains
  `code` and `stream`. `Notice` gains `stream`.
- **The client adapter** (`src/lib/logs-client.ts`): it turns the wire's `ended` into a message
  alone. It passes the code and the stream on.
- **The window** (`LogWindow`, `window.ts`): `Ended` with `read-failed` unpins, as a follow that
  could not open does, and does not set the ended state. A later follow clears the message.

### 8. The agent's log tools

- **`LogsRead`** gives the model the error's code and the container's name. Example: the model
  reads `read-failed` for `default/web-1/app` and can tell the user which container to check. A
  notice about a container the user may not read reaches the model as it does today.
- **`LogsWatch`** ends when its tail ends, and gives the model the reason. It still sorts the
  lines it collected, because live lines are not in time order.

Both pass the text through `logline.ForModel`, as they do today.

## Tasks

Built in this order. Each is one PR into `wip/ordered-log-reads`.

1. **Put the container on an error.** `refusal.Stream`, `Refusal.Stream`, `Notice.Stream`,
   `LogNotice.stream`, the `logsFetch` error's extension, `make generate-desktop`.
   Status: Planned.
2. **Sort errors into "failure" and "not a failure"** around `kubelet.FailureKind`, as the table
   in section 1 does, with no change in what a page or a tail does yet. Status: Planned.
3. **Make a page try again.** The three tries, the waits, their fields on `Service`,
   `Retry-After` on `kubelet.StatusError`, the limits each try counts against and what a page
   does when one runs out, and where a forward and a backward try start. Status: Planned.
4. **Make a page give an error on a failure.** Remove the skipping from `page.answer`:
   `unreadStreams`, `everyStreamFailed`, the cut at `streamFill.shortErr`. A view the user may
   read none of becomes `unauthorized`. Extend `TestPagesJoinWithoutLossOrRepeat` to fail random
   containers on random pages and to check that every page is in order. Status: Planned.
5. **Send a tail's old lines in time order.** The open time, catching up over pages, the grep on
   every line, and the live readers' start from the last page's positions. Status: Planned.
6. **Give a live tail's retries a limit.** The notice once per outage, when a try has worked,
   the two-minute clock, both fields on `Service`, the `Ended` frame when the clock runs out.
   Status: Planned.
7. **The log viewer.** `Ended`'s `code` and `stream` in `types.ts`, the adapter in
   `logs-client.ts`, the unpin in `window.ts`, and the container's name on a failed page.
   Status: Planned.
8. **The agent's log tools.** The container's name in `LogsRead` and `LogsWatch`, and each tool's
   contract version if its output changes. Status: Planned.

**[#2782](https://github.com/kubetail-org/kubetail/pull/2782) is open and touches the same
code.** It stops a page from spending its extra lines while a container is skipped. Task 4
removes the skipping, so its fix (`holdAfter`) goes: task 4 deletes it if #2782 has merged. Its
test is kept either way. That test fails random containers on random pages and checks that every
line asked for arrives once, with the right extra lines. Task 4 moves it into
`TestPagesJoinWithoutLossOrRepeat` and changes what it expects of a failed page: an error, not a
short page.

## Acceptance cases

All use `web-1` (10:00:00, 10:00:05) and `web-2` (10:00:03, 10:00:12).

**Pages**

1. `web-1` answers 503 once. The page shows 10:00:00, 10:00:03, 10:00:05, 10:00:12, with no
   notice.
2. `web-1` answers 503 three times. The page is the error `read-failed` and names `web-1`. The
   same request, sent after `web-1` works again, shows the four lines.
3. `web-1` answers 403. The page shows 10:00:03 and 10:00:12, with a `stream-skipped` notice that
   names `web-1`. `web-1` was asked once.
4. `web-1` and `web-2` both answer 403. The page is the error `unauthorized`.
5. `web-1` answers 403 and `web-2` answers 503 three times. The page is the error `read-failed`
   and names `web-2`.
6. `web-1` answers 429 with `Retry-After: 30`. The page is the error `read-failed` after one try.
7. `web-1`'s pod is deleted after page 1. Page 2 shows `web-2`'s lines, with no error and no
   notice.
8. Reading forward, `web-1` sends 10:00:00 and then fails three times. The page is an error. The
   same request sent again shows 10:00:00 once.
9. Reading backward, `web-1` fails inside the first window it is asked for, then works. The page
   shows every line once.
10. Reading backward, `web-1`'s first window is read whole and a later window fails part way,
    then works. The page shows every line once, and the first window is not asked for again.
11. The user asks for lines up to 10:00:04 plus the next 2 lines, and `web-1` fails three times.
    The page is an error. It is never a page with some of the lines.
12. Reading forward, every container is read up to 10:00:03, then `web-1` spends its request
    limit while it is tried again. The page shows the lines up to 10:00:03 and has a `Next`. It
    is not an error.
13. Reading backward, every container is read back to 10:00:05, then `web-1` spends its request
    limit. The page shows the lines from 10:00:05 on and has a `Prev`.
14. Reading backward, `web-1` spends its request limit inside its first window. The page is the
    error `read-failed` and names `web-1`.
15. Reading forward, `web-1` spends its request limit before its first line. The page is the
    error `read-failed` and names `web-1`.

**A tail that catches up**

16. A tail opened at 10:00:20 from 10:00:00 sends 10:00:00, 10:00:03, 10:00:05, 10:00:12, and
    then new lines as they arrive.
17. `web-2` writes without a pause while a tail catches up from an hour ago. The tail reaches its
    live part, and sends no line twice.
18. Three lines are stamped exactly at the open time. Each is sent once, after catching up ends.
19. `web-1`'s clock runs slow. While the tail catches up, after a page has sent 10:00:18, `web-1`
    writes a line stamped 10:00:17. The next page sends it. No line is lost or sent twice.
20. `web-1`'s clock runs 5 seconds slow. After catching up ends, `web-1` writes a line stamped
    before the open time. The tail sends it.
21. A tail from a page's `Next` with two pages left sends those lines in time order, then goes
    live.
22. A tail from a page's `Follow` with `Seen`, opened two minutes after the last one ended, sends
    the lines written in between in time order, repeats none, and goes live.
23. `web-1` fails three times while a tail catches up. The tail ends with `Ended`, `read-failed`,
    naming `web-1`.

**A live tail**

24. The connection to `web-1` fails, and a try works one minute later. The tail sent `web-2`'s
    lines all along, one notice that names `web-1`, and then `web-1`'s lines with none missing.
25. `web-1` fails for two minutes. The tail ends with `Ended`, `read-failed`, naming `web-1`. A
    new tail with the same start and `Seen` repeats no line and misses none.
26. A try to `web-1` hangs with no answer. The tail ends two minutes after the first failed try.
27. Every try to `web-1` is answered 200 and breaks a second later with no line. The tail sends
    one notice and ends when the two minutes are up.
28. A try to `web-1` connects five seconds before the two minutes are up and stays open. The tail
    does not end.
29. A try to `web-1` connects five seconds before the two minutes are up, and breaks three seconds
    after them with no line. The tail ends at once with `Ended`, `read-failed`, naming `web-1`.
30. `web-1` is quiet, fails, and connects again without writing a line. Ten seconds later it has
    recovered. An hour later it fails again, and the tail sends a second notice.
31. `web-1` restarts while the tail waits between tries, and its old run cannot be read. 30
    seconds later the tail gives up the old run, sends a notice, and sends the new run's lines
    with the hole marked. It does not end.
32. `web-1` answers 403 during a tail. The tail sends a notice that names `web-1` and goes on with
    `web-2`.
33. `web-1`'s pod is deleted during a tail. The tail goes on with `web-2`.
34. `web-1`'s quiet connection is closed with no error. The tail goes on, with no notice.
35. A tail opened with `Seen` and no start is refused, as today.

**The viewer**

36. The wire sends `Ended` with `read-failed`. The adapter passes the code on, the view stops
    following, and its ended state is not set.
37. The user then scrolls to the bottom. The view reads a page, follows again, and the message is
    gone.
38. The wire sends `Ended` with any other code. The follow ends, as today.

## Not in scope

- A way to ask for a view without one container. The error names the container, so a later
  change can add a "read without `web-1`" button.
- The Dashboard's and the CLI's log readers in `libs/go-common/logs`.

## When it lands

- **`local-server/internal/services/logs/README.md`**: rewrite rules 3, 11 and 14, the
  `read-failed` row and the Tail section, and add `unauthorized` to the table of refusals, so
  that it is true when this step lands.
  [Step 2](2-guarantees-document.md) then rewrites the whole file.
- **`local-server/internal/services/logs/CLAUDE.md`**: the `FailureKind` line, the lines about a
  skipped stream under *The service*, and the lines about retries under *Tails*.
- **The doc comments of `Fetch` and `TailFromCursor`**: rules 2 and 10, and how a tail ends.
- **`apps/desktop/docs/read-contracts/README.md`**, *Cursor tail*: after an `Ended` with
  `read-failed`, tailing again from the same position can work.
- **`apps/desktop/src/lib/log-viewer/README.md`** and
  **`apps/desktop/src/components/logs/CLAUDE.md`**: the order of a follow's lines, and the unpin.
- **A new ADR** in `local-server/docs/adr/`: a page is complete or it is an error, and a tail
  stops trying a failed container after a limit. It records why a page no longer skips, and why a
  tail still goes on.
- **`2026-12-22-show-the-previous-and-current-runs-of-living-pods.md`** and
  **`2026-12-22-a-tail-reads-by-instance-in-restart-order.md`**: update or supersede what each
  says about a skipped run and about a reader's retries.
- Close [#2763](https://github.com/kubetail-org/kubetail/issues/2763): no page skips a run, so
  there is none left to resume.
