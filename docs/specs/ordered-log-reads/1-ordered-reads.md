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
may read no container of the view, the page is the error `unauthorized`, as today.

In the code, `kubelet.FailureKind` stays the one place that sorts errors into these rows.

### 2. A page tries again, then gives an error

When a container fails with an error that may pass, the page tries it again.

- It tries **three times** in all.
- It waits **250 ms** before the second try and **1 second** before the third.
- If the server says how long to wait (`Retry-After` on a 429), the page waits that long, when
  that fits inside the time left.
- It never runs past the request's deadline.

Example: `web-1` answers 503, then 503, then 200.

- The page takes about 1.25 seconds longer than usual.
- It shows all four lines in order. The user sees no error and no notice.

Example: `web-1` answers 503 three times.

- The page is an error with the code `read-failed`. The message names `web-1`.
- No cursor was handed out, so the user's place has not moved.
- The user sends the same request again. Lines that were read before the error are saved, so the
  second request does not read them from the cluster again.

When two containers fail on the same page, the error names one of them: the first in the page's
own order of containers.

The numbers above are fields of `Service`, so a test can set its own.

### 3. What a page promises

1. **Every line between the page's first and last line is on the page**, from every container,
   in time order.
2. **A page can still stop early, and it says where.** For example, a page of 100 lines stops
   at line 100. Every container was read up to that line, and `Next` goes on from it.
3. **No notice says that a container was skipped because it failed.** A failed container is an
   error now. A notice still names a container the user may not read (a 403).
4. **A line can still arrive late at the live end.** Example: `web-1`'s node clock runs 5 seconds
   slow. At 10:00:20 the user has read up to 10:00:20. Then `web-1` writes a line stamped
   10:00:17. That line is on the next page, after newer lines. Nothing can prevent this, because
   the line did not exist when the earlier page was read. To make sure it is not lost, a page
   cursor keeps one position per container, as it does today.

### 4. A tail that starts in the past

A tail can start from now or from a time in the past.

Example: at 10:00:20 the user starts a tail from 10:00:00.

**Today** the tail sends each container's old lines separately. The user may get 10:00:03,
10:00:12, 10:00:00, 10:00:05.

**After this change** the tail has two parts:

1. **Catching up.** The tail reads the old lines as pages and sends them in time order:
   10:00:00, 10:00:03, 10:00:05, 10:00:12. If a page gives an error, the tail ends with that
   error.
2. **Live.** Once the tail has reached the newest line of every container, it sends each new line
   as soon as it arrives. If `web-2` writes at 10:00:21 and `web-1`'s line stamped 10:00:20
   arrives a moment later, the user gets 10:00:21 first. Lines of one container are always in
   order.

A tail that starts from now has only the live part. Nothing in the frames marks where catching
up ends.

In the code, the live part opens its readers from the last catch-up page's `Follow` cursor, the
same way a tail opens from a caller's cursor today.

### 5. A live tail tries again, then stops

A live tail's lines are not sorted by time, so a container that drops out for a moment breaks
nothing: its lines arrive when it comes back. The tail keeps going and tries the container again.
It stops only when the container stays broken.

Example: the user is tailing `web-1` and `web-2`. The connection to `web-1` breaks.

1. The tail goes on sending `web-2`'s lines.
2. It sends one notice, `stream-skipped`, that names `web-1`. Today it sends none.
3. It tries `web-1` again, waiting a little longer each time, as today.
4. If `web-1` answers within **two minutes**, its lines arrive, starting after the last one sent.
   None is lost.
5. If `web-1` has not answered after two minutes, the tail ends. Its last frame is `Ended` with
   the code `read-failed`, and names `web-1`.

**Today** step 5 never happens: the tail tries forever.

The two minutes start at the container's first failed try. They start over once a try works,
and the next failure sends a notice again.
The number is a field of `Service`, so a test can set its own.

To start again after the tail ends, the caller opens a new tail and sends the last line it has
from each container (`Seen`). No line is repeated and none is missed.

Things that do not stop a tail, as today:

- **A deleted pod.** `web-1` is deleted in a rollout. The tail goes on with `web-2`, and picks up
  the new pod when it starts.
- **A container that has not started yet.**
- **A container the user may not read (a 403).** The tail says so in a notice and goes on with
  the others. If the user may read none of them, the tail ends with `unauthorized`.
- **A quiet connection that is closed cleanly.** Example: `web-1` writes nothing for ten minutes
  and a proxy closes the connection, with no error. The tail opens it again.

An error that is none of these and will not pass (an unknown status) ends the tail at once,
naming the container.

In the code, the two minutes are a deadline on `instanceReader`, checked where `cursorTail.failed`
holds a reader for its backoff.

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

- In Go, `refusal.Refusal` gains `Stream *logline.Stream`. It is set for `read-failed` when one
  container caused the error. `Notice` gains the same field, set on `stream-skipped`.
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

In the code, `LogWindow` (`window.ts`) treats `Ended` with `read-failed` as it treats a follow
that could not open: it unpins.

### 8. The agent's log tools

- **`LogsRead`** gives the model the error's code and the container's name. Example: the model
  reads `read-failed` for `default/web-1/app` and can tell the user which container to check. A
  notice about a container the user may not read reaches the model as it does today.
- **`LogsWatch`** ends when its tail ends, and gives the model the reason. It still sorts the
  lines it collected, because live lines are not in time order.

Both pass the text through `logline.ForModel`, as they do today.

## Tasks

Built in this order. Each is one PR into `wip/ordered-log-reads`.

1. **Put the container on an error.** `Refusal.Stream`, `LogNotice.stream`, the `logsFetch`
   error's extension, `make generate-desktop`. Status: Planned.
2. **Sort errors into "failure" and "not a failure"** around `kubelet.FailureKind`, as the table
   in section 1 does, with no change in what a page or a tail does yet. Status: Planned.
3. **Make a page try again.** The three tries, the waits, their fields on `Service`. Each try
   reads on from the last line read. Status: Planned.
4. **Make a page give an error on a failure.** Remove the skipping from `page.answer`:
   `unreadStreams`, `everyStreamFailed`, the cut at `streamFill.shortErr`, and `holdAfter` if
   [#2782](https://github.com/kubetail-org/kubetail/pull/2782) has merged. Extend
   `TestPagesJoinWithoutLossOrRepeat` to fail random containers on random pages and to check that
   every page is in order. Status: Planned.
5. **Send a tail's old lines in time order.** Status: Planned.
6. **Give a live tail's retries a limit.** The notice at the first failed try, the two minutes,
   their field on `Service`, the `Ended` frame when they are spent. Status: Planned.
7. **The log viewer.** The container's name on a failed page, and the unpin on `read-failed`.
   Status: Planned.
8. **The agent's log tools.** The container's name in `LogsRead` and `LogsWatch`, and each tool's
   contract version if its output changes. Status: Planned.

## Acceptance cases

All use `web-1` (10:00:00, 10:00:05) and `web-2` (10:00:03, 10:00:12).

**Pages**

1. `web-1` answers 503 once. The page shows 10:00:00, 10:00:03, 10:00:05, 10:00:12, with no
   notice.
2. `web-1` answers 503 three times. The page is the error `read-failed` and names `web-1`. The
   same request, sent after `web-1` works again, shows the four lines.
3. `web-1` answers 403. The page shows 10:00:03 and 10:00:12, with a `stream-skipped` notice that
   names `web-1`. `web-1` was asked once. If `web-2` answers 403 too, the page is the error
   `unauthorized`.
4. `web-1`'s pod is deleted after page 1. Page 2 shows `web-2`'s lines, with no error and no
   notice.
5. `web-1` sends 10:00:00 and then fails three times. The page is an error. The same request
   sent again shows 10:00:00 once.
6. The user asks for lines up to 10:00:04 plus the next 2 lines, and `web-1` fails three times.
   The page is an error. It is never a page with some of the lines.

**Tails**

7. A tail from 10:00:00 sends 10:00:00, 10:00:03, 10:00:05, 10:00:12, and then new lines as they
   arrive.
8. A live tail's connection to `web-1` fails, and `web-1` answers again one minute later. The
   tail sent `web-2`'s lines all along, one notice that names `web-1`, and then `web-1`'s lines
   with none missing.
9. `web-1` fails for two minutes. The tail ends with `Ended`, `read-failed`, naming `web-1`. A
   new tail with `Seen` repeats no line and misses none.
10. `web-1` answers 403 during a tail. The tail sends a notice that names `web-1` and goes on with
    `web-2`.
11. `web-1`'s pod is deleted during a tail. The tail goes on with `web-2`.
12. `web-1`'s quiet connection is closed with no error. The tail goes on, with no notice.

**The viewer**

13. A tail ends with `read-failed`. The view stops following. The user scrolls to the bottom,
    and the view follows again.

## Open questions

To settle in this spec's review. Each line says what the spec does now.

1. **A page tries three times, with waits of 250 ms and 1 second.** A failing container adds
   about 1.25 seconds before the error.
2. **A live tail tries a failing container for two minutes.** Shorter, and a node restart ends
   tails. Longer, and a tail sits with one container silent.
3. **A container that fails part way fails the page.** Example: `web-1` sends 10:00:00 and then
   fails. The other choice: show a page that stops at 10:00:00, as today.

## Not in scope

- A way to ask for a view without one container. The error names the container, so a later
  change can add a "read without `web-1`" button.
- The Dashboard's and the CLI's log readers in `libs/go-common/logs`.

## When it lands

- **`local-server/internal/services/logs/README.md`**: rewrite rules 3, 11 and 14, the
  `read-failed` row and the Tail section, so that it is true when this step lands.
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
