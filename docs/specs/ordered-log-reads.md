# Ordered log reads

Answers [#2803](https://github.com/kubetail-org/kubetail/issues/2803).

## Goal

In Kubetail Desktop, a page of logs is complete and in time order, or it is refused. A live tail
sends lines as they arrive and ends when a container cannot be read.

Today a page skips a container that fails for a moment and goes on with the others (rule 14 of
`local-server/internal/services/logs/README.md`). The skipped container's lines arrive on a later
page, after newer lines from the other containers. A tail retries a failing container without end,
and a tail that starts in the past sends its old lines one container at a time.

## The reads

Neither read changes its contract. Both keep their names.

| Read | Family | Kind | Contract | Go | GraphQL | Webview |
| --- | --- | --- | --- | --- | --- | --- |
| A page of log lines | Sequence | Entries | Fetch, a query | `logs.Service.Fetch` | `logsFetch` | `Client.fetch` |
| A tail of log lines | Sequence | Entries | Cursor tail, a subscription | `logs.Service.TailFromCursor` | `logsTail` | `Client.tail` |

## Design

### Facts and faults

A read of one container ends in a line, a fact or a fault. `kubelet.FailureKind` stays the one
place that classifies a failed read, and gains this split.

**A fact** is the cluster's answer about the log. The container gives no more lines, and the page
or tail goes on:

- its pod is gone (`FailGone`);
- its container is waiting to start (`FailEnded` on a waiting container);
- a previous log the server does not serve (`stream.unserved`): the file's lines of it are served.

**A fault** is every other failed read: a 5xx, a 408, a 429, a transport error, a 403, and any
status the list above does not name. A fault of one container fails the whole read.

Two things keep their rules:

- **A fatal failure** (a 401, a revoked claim) fails the read at once, as now.
- **A second too loud to read** (`FailLimit`) cuts the page at that second and is named in a
  `stream-skipped` notice. It is a limit, not a failed read.

### A page retries, then refuses

A page's fill of one container retries a fault that may pass (`FailTransient`). Each try reads on
from the container's last line read. The budget is three tries, with waits of 250 ms and 1 s
between them, and never runs past the request's deadline. A 429's `Retry-After` replaces a wait
when it fits the budget. The numbers are fields of `Service`, so a test sets its own.

When the budget is spent, or the fault is one that will not pass, the page is refused:

- **`read-failed`** for a fault that may pass. The caller sends the same request again.
- **`unauthorized`** for a 403.

The refusal names the container it failed on. No page cursor was handed out, so nothing has moved.
Lines the fill read before the fault stay in the file, and the next try reads on from them.

The first container to fail cancels the others' reads. With several faults, the refusal names the
first by the page's stream order.

### What a page promises

1. **A page holds every line of every container between its two edges**, merged by timestamp.
2. **A page that stops early stops at a cut**, as now: a spent read budget, a byte cap, a loud
   second. Every container is read up to the cut, and `Next` goes on from it.
3. **No `stream-skipped` notice names a container that failed.** The code stays for a loud second
   and for a previous log the server does not serve.
4. **A late line still arrives on the next `Next` or `Follow`.** A page cursor keeps one position
   per container, so a container whose clock runs behind loses nothing. This is the one way a line
   older than one already delivered reaches a caller, and it happens only at the live end.

A counted `After` needs no rule of its own: every container is read before a line of it is
delivered.

### A tail from the past merges, then follows

`TailFromCursor` starts from now, from `Since`, or from a page cursor. A start in the past has two
parts:

1. **The catch-up.** The tail reads pages forward from its start, as `Fetch` does, and sends each
   page's records as `Line` frames. Lines are merged by timestamp. A page that is refused ends
   the tail with that refusal.
2. **The live end.** When a page reaches the end of every container, the tail opens its readers
   from that page's `Follow` cursor. From there lines are sent as they arrive, ordered within one
   container and not across containers.

A start from now has no catch-up. Nothing on the wire marks where the catch-up ends.

### A tail ends on a fault

At the live end, a reader that hits a fault ends the tail. The last frame is `Ended` with the
page's codes: `read-failed` or `unauthorized`, naming the container. The tail does not retry.

- **A fact ends one reader and the tail goes on**, as now: a deleted pod, a container waiting to
  start, a previous log the server does not serve.
- **A clean end of the stream of a running container is not a fault.** A proxy or the API server
  closes an idle stream. The reader opens again from its watermark, as now.
- **The backoff and the `stream-skipped` notice of a failed reader are removed** (`tailRetryCap`,
  `cursorTail.backoff`, `cursorTail.notice`).

To tail again after `read-failed`, the caller sends the same start with the last line it holds of
each container as `Seen`.

### The refusal names the container

`refusal.Refusal` gains `Stream *logline.Stream`, set on `read-failed` and `unauthorized` when one
container caused it. Its `Reason` names the container in words, as a `stream-skipped` notice does.

On the wire, `LogNotice` gains `stream: LogStream`, null when the notice names none. A refused
`logsFetch` is a validation error whose rule is the refusal's code (`logsErr`); it carries the
stream in its `extensions`.

### The log viewer

- **A refused page is drawn with its container's name.** The viewer already draws a failed page
  and offers a retry.
- **`Ended` with `read-failed` unpins the view instead of ending it**, as a refused follow does
  (`LogWindow`, `window.ts`). The next scroll to the bottom tries again through a page, which
  retries. Every other `Ended` code ends the follow, as now.
- The viewer's README says a follow's lines are merged up to the live end, then arrive per stream.

### The agent's log tools

- `LogsRead` passes a refusal through `logsinput.Refusal`. The model reads `read-failed` or
  `unauthorized` and the container's name, through `logline.ForModel`.
- `LogsWatch` ends with the tail's reason. It keeps sorting the lines it holds, since the live
  end is in arrival order.

## Tasks

Built in this order. Each is one PR into `wip/ordered-log-reads`.

1. **Name the container on a refusal.** `Refusal.Stream`, `LogNotice.stream`, the `logsFetch`
   error's extension, `make generate-desktop`. Status: Planned.
2. **Split facts from faults** in `kubelet.FailureKind`'s callers, with no change of behaviour.
   Status: Planned.
3. **Retry a page's fill.** The budget, its fields on `Service`, the resume from the last line
   read. Status: Planned.
4. **Refuse a page on a fault.** Remove the skip path from `page.answer`: `unreadStreams`,
   `everyStreamFailed`, `streamFill.shortErr`'s cut, and `holdAfter` if
   [#2782](https://github.com/kubetail-org/kubetail/pull/2782) has merged. Extend
   `TestPagesJoinWithoutLossOrRepeat` to fail random containers on random pages and check each
   page's order. Status: Planned.
5. **Merge a tail's catch-up.** Status: Planned.
6. **End a tail on a fault.** Status: Planned.
7. **The log viewer**: the refused page's name, the unpin on `read-failed`. Status: Planned.
8. **The agent's log tools**: the refusal's name in `LogsRead` and `LogsWatch`, and each tool's
   contract version if its output changes. Status: Planned.

## Acceptance cases

`web-1` has lines at 10:00:00 and 10:00:05. `web-2` has lines at 10:00:03 and 10:00:12.

1. `web-1` answers 503 once. The first page holds the four lines in time order, with no notice.
2. `web-1` answers 503 on every try. The page is refused `read-failed` and names `web-1`. The same
   request, sent once `web-1` answers, returns the four lines.
3. `web-1` answers 403. The page is refused `unauthorized` and names `web-1`, with no retry.
4. `web-1`'s pod is deleted between two pages. The second page holds `web-2`'s lines and no notice.
5. `web-1` fails after its first line. The page is refused, and the retried page repeats no line.
6. A page with a counted `After` and a failing container is refused, never short.
7. A tail from 10:00:00 sends 10:00:00, 10:00:03, 10:00:05, 10:00:12, then lines as they arrive.
8. A tail at the live end whose `web-1` answers 503 ends with `Ended`, `read-failed`, naming
   `web-1`. A tail again with `Seen` repeats no line and misses none.
9. A tail whose `web-1` pod is deleted goes on with `web-2`.
10. A tail whose idle stream closes clean goes on, with no notice.
11. In the viewer, `Ended` with `read-failed` unpins, and a scroll to the bottom follows again.

## Open questions

Settled in this spec's review.

1. **A 403 refuses a page.** A scope across namespaces then cannot be read until the caller
   narrows it. The other choice is to treat a 403 as a fact with a notice.
2. **The retry budget's numbers.** Three tries inside about 1.25 s of waiting.
3. **A fault after the first line refuses the page** rather than cutting it there. One rule is
   simpler, and the file keeps what was read.
4. **A clean end of an idle stream reopens**, though a tail does not retry. Without it, a quiet
   container behind a proxy ends every tail.

## Not in scope

- Retrying a fault inside a live tail.
- A scope that leaves one container out. The refusal names the container, so a later change can
  offer it.
- The Dashboard's and the CLI's readers in `libs/go-common/logs`.

## When it lands

- **`local-server/internal/services/logs/README.md`**: rewrite rules 3, 11 and 14, the
  `read-failed` row and the Tail section. Add `unauthorized` to the refusals.
- **`local-server/internal/services/logs/CLAUDE.md`**: the `FailureKind` line, the page's skip
  lines under *The service*, and the retry lines under *Tails*.
- **The doc comments of `Fetch` and `TailFromCursor`**: rules 2 and 10, and the tail's endings.
- **`apps/desktop/docs/read-contracts/README.md`**, *Cursor tail*: an `Ended` whose code is
  `read-failed` can be tailed again from the same position.
- **`apps/desktop/src/lib/log-viewer/README.md`** and
  **`apps/desktop/src/components/logs/CLAUDE.md`**: a follow's order, and the unpin.
- **A new ADR** in `local-server/docs/adr/`: a page is complete or refused, and a tail ends on a
  fault. It records why skipping was dropped.
- **`2026-12-22-show-the-previous-and-current-runs-of-living-pods.md`** and
  **`2026-12-22-a-tail-reads-by-instance-in-restart-order.md`**: update or supersede what each
  says of a skipped run and of a reader's backoff.
- Close [#2763](https://github.com/kubetail-org/kubetail/issues/2763): no page skips a run, so
  none is left to resume.
