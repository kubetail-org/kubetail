# Step 8: Failures and exclusions

Step 8 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** one pod's node stops answering during an incident. The user still sees every
other pod's lines. A warning that stays on screen names the container that could not be read,
says why, and offers to reload the view.

The rule this step builds:

> **Return as much useful data as possible. Report every known failure and omission. Say plainly
> what cannot be detected.**

A container that cannot be read is tried again within a budget. When the tries are spent, that
container instance is **excluded** from the view: no later page or tail of the view reads it, and
every response says so.

Every example uses two containers:

| Container | Lines at |
| --- | --- |
| `web-1` | 10:00:00, 10:00:05 |
| `web-2` | 10:00:03, 10:00:12 |

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Webview | `apps/desktop/src/components/logs/`, `src/lib/log-viewer/`, `src/lib/logs-client.ts` | The view's exclusions, the warning, the reload |
| GraphQL, tools | `graph/`, `internal/tools/logsread` | Exclusions in and out, as data |
| Fetch | `exclusions.go` | `Exclusion`, and the merge of a request's with a cursor's |
| Fetch | `fetch.go` | How readers' stops become a page, an exclusion or an error. The refusals |
| Fetch | `cursor.go` | The exclusions a cursor carries |
| Fetch | `merge.go` | The cut of the page at a stop |
| Reader | `reader.go` | The stops Cut, Failed and End, with their edges |
| Syncer | `tries.go` | The tries after a failed read |
| Syncer | `forward.go`, `backward.go` | Where a try starts |
| `kubelet` | `claim.go` | `Retry-After` on `StatusError` |
| `refusal` | `refusal.go` | `refusal.Stream`, and the new codes |

## Design

### 1. What counts as a failure

`kubelet.FailureKind` stays the one place that sorts a failed read.

| What happened | Example | What the view does |
| --- | --- | --- |
| The pod is gone | A rollout replaced `web-1` | Reads on without it. Nothing is owed |
| The container has not started | It is pulling its image | Reads on. Its lines come when it starts |
| The user may not read it | 403 | Excludes it, reason `denied`. Asked once |
| The server had a problem | 503, 500, 408, 429, a dropped connection, no answer within the answer wait | Tries again, then excludes it, reason `read-failed` |
| An answer that explains nothing | An unknown status | Excludes it at once, reason `read-failed` |
| The login no longer works | 401, a revoked claim | The whole read is an error |

### 2. The tries

**The target: a page waits at most 10 seconds on a container that sends nothing.** The tries
are derived from it. The guarantee is that the wait is bounded. The figure is a first target,
to be settled against a real cluster.

| Setting | A page | Why |
| --- | --- | --- |
| The answer wait: how long a try waits for the response to start | 3 seconds | A kubelet that will answer does so well inside it |
| The stall wait: how long an open response may send nothing while lines are owed | 3 seconds | The same |
| Tries | Three in all | |
| The waits between tries | 250 ms, then 500 ms | |
| The worst case | 9.75 seconds | 3 + 0.25 + 3 + 0.5 + 3 |

- **The budget is for silence, not for work.** A read that is sending lines is not failing,
  however long it takes. Its bytes and requests are limited instead ([step 9](9-limits.md)).
- **The old engine's answer wait is 30 seconds**, so three tries could hold a page for over 90.
- **A tail's follow keeps the longer waits** and the two-minute outage
  ([step 16](16-the-outage.md)). The other containers keep streaming while it tries.
- **Every number is a field of `Service`**, so a test sets its own.

**A server that says how long to wait is obeyed.** A 429 with `Retry-After` replaces the wait. If
that is longer than the waiting the demand has left, or past its deadline, the demand fails at
once.

**A try starts from the last place proved, not the last line received.**

- Forward, that is the last line written. Example: `web-1` sends 10:00:00 and then fails. The
  next try asks for lines after 10:00:00.
- Backward, it is the last window that completed, an empty one included. A window that broke is
  read again whole.

So Kubetail may ask the cluster for some lines twice. The caller never gets a line twice.

**A failure after lines is still a failure.** The lines are written. The outcome is Failed, with
the edge the read reached.

**An ending after lines keeps them too.** Example: `web-1` sends 10:00:00 and fails, and the next
try gets a 403. The outcome is Ended, with its edge at 10:00:00, so the page shows that line and
then excludes `web-1` as `denied`. A pod that is gone by the next try is the same, with nothing
said.

**A write the file refuses is a Go error.**

### 3. An exclusion

```go
// An Exclusion is a container instance a view has stopped reading, and why.
type Exclusion struct {
	Stream   refusal.Stream // namespace, pod, container, previous
	Instance string         // the runtime's id of the instance
	Reason   refusal.Code   // read-failed or denied
	Message  string
}
```

- **An exclusion names one instance of one container**, by the runtime's id. A restart of the
  container, or a pod that replaces its pod, is another instance and is read normally.
- **An excluded instance gives the view no more lines**, from the kubelet or from the file. A
  line of it that turned up later could land among lines already shown.
- **It is never read again by that view**, even once it works. Only a fresh first page tries it
  again.
- **The page that excludes an instance keeps the lines of it that it read whole**, up to the edge
  its read stopped at. They are in order, and they are useful.
- **Lines already shown stay shown.** The viewer removes nothing.

### 4. Exclusions are the view's state

The service remembers nothing between calls, so the exclusions travel with the view.

- **Every cursor a page hands out carries the page's exclusions.** `Prev`, `Next` and `Follow`
  all do.
- **Every response lists the exclusions in effect** (`FetchResponse.Excluded`), new and
  inherited, so a caller can show them.
- **Any request may send exclusions** (`FetchRequest.Excluded`), with a cursor or without one.
  They are merged with the cursor's: an instance in either is excluded.

The third rule is what keeps a view consistent when it holds several cursors.

Example: the viewer holds page 5's `Prev` and `Next`. The user scrolls down, and page 6 excludes
`web-1`. The user then scrolls up with page 5's `Prev`, which was made before the exclusion. The
viewer sends its whole set with every request, so the older page leaves `web-1` out too.

- **The viewer keeps one set per browsing session**: the union of every `Excluded` it has been
  given. It sends the set with every page and every tail.

**An exclusion lasts for one continuous browsing session.** An action that sets a new starting
point starts a new session, with no exclusions.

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

- **Reading dropped lines again is a request with no cursor.** The viewer keeps a bounded number
  of lines. When the user scrolls back to ones it dropped, it asks with a start and `Seen`, not
  with a cursor it kept. That request carries the session's exclusions, which is why they are
  allowed without a cursor.
- **The service cannot tell a jump from a rebuild.** Both are first pages. The viewer decides
  which it is, and sends the set or does not.
- **Two reads in flight at once may each exclude.** Each answers with what it knew when it
  started plus what it found. The viewer's union settles them, and a line of an instance that
  arrives after the viewer learned of its exclusion is dropped by the viewer. It matches the
  line to the exclusion by `stream.instance`.
- **The agent's tools have no view.** A `LogsRead` continuation carries its cursor's exclusions,
  and the tool's result lists them for the model.
- **An exclusion of an instance the view no longer reads is dropped** from the next cursor: its
  pod was deleted, or two restarts put it out of reach.

**The cursor's encoding gains one optional field.** A cursor with no exclusions decodes to an
empty set. The field is bounded: `maxScopeBytes` holds every cursor under `maxCursorBytes` only
while the scope is its one unbounded part. `TestTheLargestCursorAPageWritesFits` gains the most
exclusions a page hands on, each at its longest.

### 5. How readers' stops become a page

| A reader stopped | The page |
| --- | --- |
| Full, Far or End, on every stream | Is whole |
| Cut, at an edge past where the page started | Is cut at the nearest such edge, with a cursor that goes on from there |
| Failed, or End with a 403 | Excludes the instance, keeps its lines up to the edge, and goes on with the others |
| End, the pod gone or the container not started | Leaves the container out, with nothing said |

- **An exclusion does not cut the page.** The other containers are read to the page's end. No
  line of the excluded instance can arrive later, so nothing can land out of order.
- **A page that excludes every instance is still a page while it has a line to show.** Example:
  the view is `web-1` alone. Its read saves 300 lines, then fails three times. The page shows
  the 300 lines and excludes `web-1`.
- **A Cut does cut the page.** The page keeps no line of any container past the nearest cut: the
  container that was cut will be read on, and its lines must not land behind ones already shown.
- **A cursor is always handed out with a page**, so a caller's place moves on.
- **A limit never excludes.** A container that works but costs too much to read on this page is
  read on by the next ([step 9](9-limits.md#2-a-cut)).

### 6. When a page is an error

A page is an error only when it cannot be a useful answer:

| What happened | The error |
| --- | --- |
| Every instance in the view is excluded, at least one not as `denied`, and the page has no line to show | `read-failed`, listing them |
| Every instance in the view is excluded as `denied`, and the page has no line to show | `unauthorized` |
| A 401, or a revoked claim | `unauthorized` or `revoked`. The other readers are cancelled |
| The log file fails | The file's error |
| The mirror cannot resolve the scope | `not-mirrored`, `no-cache`, `syncing` |
| The request is not valid | The codes below |
| The connection reaches another server | `replaced` |
| The context ends | The context's error |

An error hands out no cursor and records no exclusion. The same request sent again is tried
afresh.

The request's own refusals, each with its code from `refusal.go`:

| Code | Why |
| --- | --- |
| `conflicting-parameters` | A first page and a cursor together, or neither; a cursor with a scope or window |
| `bad-page` | `PageSize` over 500, or a negative cap |
| `bad-grep` | A grep that does not compile, or over 1000 bytes |
| `cursor-invalid` | A cursor or an exclusion the service did not write |
| `too-many` | More than 100 containers in scope |
| `no-nodes` | A label filter with no nodes to apply it over |

### 7. On the wire

- **Two notice codes.** `stream-excluded` says an instance left the view for good, and carries
  the exclusion. `stream-skipped` stays for an omission the next page is not affected by: a
  loud second (step 9), a previous log the node removed (step 11).
- **A page's notices name what is new on that page.** `Excluded` lists everything in effect.
- **In Go**, `refusal.Stream` has four fields: namespace, pod, container, previous. `Notice`
  gains `Stream`. A `read-failed` error is a `refusal.ReadFailed`: a `Refusal` with its
  `Streams`.
- **In GraphQL**, `LogsFetchInput` gains `excluded: [String!]`, `LogsFetchResult` gains
  `excluded: [LogExclusion!]!`, and `LogNotice` gains `stream` and `exclusion`. A `LogExclusion`
  is the container and its instance (`stream`, with its `instance`), a `reason`, a `message`, and
  `token`: the opaque string a caller sends back. A stream's `instance` is null where it names the
  container alone, as a notice's does.
- **`LogsRead`** tells the model which containers a page left out and why, through
  `logline.ForModel`.

### 8. The viewer

- **A warning stays on screen while the view has any exclusion.** It lists each excluded
  container instance, its reason, and a **Reload** button. It counts instances, not containers:
  a container that restarts is read again, and its lines show under the warning.
- **Reload reads the view again from a fresh first page**, with no exclusions. Every container is
  tried again. So does every action the table of section 4 marks as cleared.
- **Each name and message is text from the cluster.** It is rendered as text, never as HTML.
- **A page that is an error** shows the message and the retry button the viewer already has.

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **Exclusions on the wire, from the viewer down.** The warning, the reload, the viewer's set,
   `LogsRead`, the GraphQL fields, `make generate-desktop`, `Exclusion` and `refusal.Stream`.
   Built against the wire, with the resolver's fake service returning exclusions.
   Status: Done ([#2896](https://github.com/kubetail-org/kubetail/pull/2896)).

   - A record's `stream` gains `instance`, its `ContainerID`, so the viewer drops a line of an
     instance it holds an exclusion for. A notice's stream names no instance: it is null there.
   - `logline.StreamKey` is `refusal.Stream`, one type.
   - `Exclusion.Encode` writes the opaque string: versioned JSON in base64url, the instance and
     the reason. It carries no message, so a token holds no cluster text: only the page that
     excludes an instance has its message, and the viewer keeps that one. It carries no
     `previous` either, which a restart turns on for the same instance, so one instance has one
     token. The decoder takes every string `Encode` writes and refuses any other: a name
     Kubernetes could not hold, a bad id or reason, a field missing, null or out of place, an
     unknown key.
   - A page the window let go by a pause or a drop still joins its exclusions, but not its
     lines.
   - The wire sends each notice's and exclusion's message through `logline.ForModel` (G10).
   - `Fetch` refuses a malformed exclusion as `cursor-invalid`, and fails on any other until
     task 3 merges them.
   - `FetchQuery.excluded` is optional: the inline preview and the grep check send none, and so
     does the window while its set is empty. The window holds one exclusion per instance, the
     first seen, since two reads may each exclude one instance in words of their own. It sends
     its set with every page and none with a landing, and drops a later line of an excluded
     instance, a follow's too: a tail carries no exclusion yet.
   - The warning draws each exclusion and Reload, which lands again where the user is. While it
     shows, the `stream-excluded` notice is not drawn beside it.
   - `LogsRead` writes an `excluded:` line per exclusion under the notices, and its action's
     notices keep their stream.
2. **The refusals.** One table test for the request's codes.
   Status: Done ([#2897](https://github.com/kubetail-org/kubetail/pull/2897)).

   - The table is `TestARequestThatCannotBeServedIsRefused`, through `Fetch`: every code G34
     lists, the mirror's among them, and that no request reached the kubelet. The refusals of
     `Seen` beside a `Prev` or a counted `After`, and of a malformed `Seen` entry, wait for
     step 10, which builds `Seen`.
   - Every code was already raised where G34 says. The task adds no code, and folds the
     earlier refusal tests into the table.
3. **Exclusions in the cursor**, and the merge with a request's. Pure.
   Status: Done ([#2898](https://github.com/kubetail-org/kubetail/pull/2898)).

   - The cursor's `excluded` field holds each exclusion as its own JSON without the stamp, and
     the cursor's version stays 1. A cursor that excludes one instance twice, or holds an
     exclusion `Encode` could not have written, is `cursor-invalid`.
   - An exclusion names its instance by namespace, pod, container and runtime id. Its `previous`
     takes no part.
   - The set is kept in the order of instances, so one set has one cursor string.
     `mergeExclusions` keeps an instance's first exclusion, the cursor's before the request's.
   - A page drops the exclusions of instances its resolve does not read, then answers the rest
     in `Excluded` and in every cursor. It takes no syncer for an excluded instance.
   - A cursor's JSON escapes nothing for HTML, so no character takes more than twice its bytes.
     With that, `TestTheLargestCursorAPageWritesFits` gives every instance a position and an
     exclusion, in text JSON writes at its longest, and still fits with `maxScopeBytes` as it
     was.
   - Nothing caps how many exclusions a request sends: a long session's set may name instances
     that are gone, and the page drops those.
4. **Stops become a page.** Sections 5 and 6, over readers a test makes stop.
   Status: Done ([#2899](https://github.com/kubetail-org/kubetail/pull/2899)).

   - A demand that Ended stops its reader at End with its cause. An End whose cause is a
     `denied` refusal excludes the instance; any other End leaves it out with nothing said.
   - A demand that Failed stops its reader Failed, once a last walk has read the lines its
     read saved up to its edge, crossing what the outcome proved. So a Failed outcome
     proves the range before its first line, as a Covered one does. Where that walk fills
     the reader, or spends the page's budget, its Full or Cut stands: the page has what it
     needs of the instance, and the next page meets the failure (G26).
   - A page excludes an instance only when it shows every line the instance's reader
     kept. Where the page's size, a byte cap or another container's cut left one out, the
     instance is not excluded: the next page gives the line, reads the instance again and
     meets the failure (G26). So a page that left out a line of its last readable
     instance is a page, not an error.
   - An exclusion's message is its stop's cause, cut as `Encode` cuts it, so `Excluded`
     lists what a cursor carries. Its stream is the reader's, `previous` included.
   - An excluded instance has nothing more to give: it gets no position in either cursor,
     and a page whose other instances read to a closed window's end hands on no `Next`.
   - `Streams` is on `refusal.ReadFailed`, which wraps a `Refusal` as `Unmirrored` and
     `NoNodes` do, and `refusal.As` reads through it. A slice on `Refusal` itself would
     leave the sentinels no `==`. The wire does not carry `Streams` yet.
   - A page that excludes every instance of its view is that error only when it shows no
     line. With a line it is a page, with every exclusion and a notice for each. On a closed
     window it hands on no cursor the way it reads, and its cursor back carries the
     exclusions and no position (G35).
   - A view whose every instance the request or cursor excludes is the same error before
     any read, and asks the cluster for nothing.
   - The syncer's failed reads, `tries.go`, and the panic for a Cut with a cause (step 9)
     stay.
5. **The tries.** `tries.go`, `Retry-After`, and where a try starts, tested at the syncer under
   `testing/synctest`.
   Status: In review ([#2900](https://github.com/kubetail-org/kubetail/pull/2900)).

   - `tried` serves each demand. A read that fails writes what it received and answers a
     `failedTry`; the next try is the demand again from the try's edge, with the kept lines it
     wrote taken from `Want`, so `cover` finds its gap in the file as for any demand.
   - The answer wait and the stall wait are `kubelet.Options.AnswerWait` and `StallWait`: each
     GET waits for its response, and each read of a body waits for bytes. A follow's body never
     stalls. A backward try sends several GETs, and each has the answer wait.
   - `StatusError.RetryAfter` takes whole seconds, as the API server writes them. The waiting a
     demand has left is the waits it has not taken. The deadline is checked against a
     `Retry-After` alone.
   - A denied End's cause is a `denied` refusal wrapping the status; a Failed one's is a
     `read-failed` refusal wrapping the last failure. A gone pod's End carries the status alone.
   - An Ended outcome carries the edge and the proved ranges of the tries before it, as a Failed
     one does: a 403 or a gone pod after a try that wrote lines, or after a backward read's first
     windows. The reader walks to that edge as it does for a Failed demand, then stops at End
     with the cause, so the page shows the lines before it excludes a denied instance (G26).
     An End has no edge of its own: a position never goes on from one.
   - Any other status fails at once, but on a previous log it is the log the node removed, which
     panics until step 11. The tagged tool tests still reach it, so none is untagged.
   - A connection that reaches another server is fatal, as a revoked claim is. A retired one,
     and `errNoWholeLine`, are transient: the next try goes over the connection's successor.
   - The zero `Tries` is one try, whose GETs wait for ever.
   - Cases 37 and 38 run through the real engine in
     `TestAPageThatExcludesItsOnlyInstanceKeepsTheLinesItRead`.
   - Case 36, `TestChangingHistoryIsReported`, is not written yet.

## Acceptance cases

**The viewer**

1. A page comes back with `web-1` excluded. The viewer shows `web-2`'s lines and a warning that
   names `web-1`, its reason, and a Reload button. (G32)
2. The warning is still there after ten more pages, each way. (G32)
3. Every request after that carries `web-1`'s exclusion, including one from a cursor made before
   it and one that reads dropped lines again. (G31, G32)
4. A jump to a timestamp, and a change of the grep, each send no exclusions and clear the
   warning. (G32)
5. Reload sends a first page with no exclusions, and the warning goes if `web-1` now works. (G32)
6. `LogsRead`'s result for such a page names the container and the reason.

**Pure logic**

7. A cursor with no exclusions decodes to an empty set. (G31)
8. A request's exclusions and its cursor's merge to their union. (G31)
9. An exclusion the service did not write is `cursor-invalid`. (G31)

**The page**

10. `web-1` answers 503 once. The page shows the four lines, with no notice and no exclusion. (G27)
11. `web-1` answers 503 three times. The page shows 10:00:03 and 10:00:12, a `stream-excluded`
    notice that names `web-1`, and `Excluded` lists it. (G26)
12. The `Next` of that page, sent after `web-1` works again, shows no line of `web-1`. (G29)
13. The `Prev` of a page read before the exclusion, sent with the exclusion, shows no line of
    `web-1`, though the file holds some. (G31)
14. A fresh first page, sent after `web-1` works again, shows the four lines. (G29)
15. `web-1` restarts after it was excluded. The next page shows the new instance's lines. (G28)
16. Reading forward, `web-1` sends 10:00:00 and then fails three times. The page shows 10:00:00,
    10:00:03 and 10:00:12, and excludes `web-1`. (G26)
17. `web-1` answers 403. The page shows 10:00:03 and 10:00:12, and excludes `web-1` as `denied`
    after one request. (G27)
18. `web-1` and `web-2` both answer 403. The page is the error `unauthorized`. (G35)
19. `web-1` and `web-2` both answer 503 three times. The page is the error `read-failed` and
    lists both. (G35)
20. `web-1` answers 429 with `Retry-After: 30`. The page excludes `web-1` after one try. (G27)
21. `web-1` answers 401. The page is the error `unauthorized`, and `web-2`'s read is cancelled.
    (G35)
22. `web-1` stops Cut at 10:00:04. The page shows 10:00:00 and 10:00:03, has a `Next`, and does
    not show 10:00:12. (G30)
23. With a server that never answers `web-1`, the page answers within 10 seconds with `web-2`'s
    lines and `web-1` excluded. A test pins the bound. (G26)
24. `web-1` sends a line every two seconds for a minute. It is not excluded. (G26)
25. A first page with a start, `Seen` and `web-1`'s exclusion shows no line of `web-1`. (G31)
26. Each request code of section 6 is returned for a request that earns it. (G34)
27. The `Prev` of a page read before the exclusion, sent without the exclusion, reads `web-1`
    again and shows its lines. (G29)

**The syncer**

28. A 503, then a 200: the demand ends Covered after at least 250 ms.
29. Three 503s: the demand ends Failed after at least 750 ms.
30. A 429 with `Retry-After: 30`: the demand ends Failed after one request.
31. A body that breaks after its first line, three times: the demand ends Failed with its edge at
    that line, and the line is saved once.
32. A backward window that breaks, then works: the file holds each line once.
33. A 403 ends the demand Ended, denied, after one request. A 401 is a Go error.
34. A request the server never answers is a failed try after the answer wait.
35. A demand whose context ends while it waits for a try ends with the context.

**The seeded tests**

36. `TestChangingHistoryIsReported` is written here, against this step's engine: the world changes
    between pages, and containers are refused or broken off on random pages. It passes under the
    rules for changing history ([step 3](3-test-ground.md)), and fails when its pager gives a line
    of an excluded instance, or drops a line with no exclusion, hole or notice. (G18, G21, G26,
    G29)

**A view with every instance excluded**

37. The view is `web-1` alone. It sends 10:00:00 and then fails three times. The page shows
    10:00:00 and excludes `web-1`. It is not an error. (G26, G35)
38. The view's next request, sent with that exclusion, is the error `read-failed` and asks the
    cluster for nothing. (G29, G35)

## What comes later

This step reports an exclusion and nothing finer. A health for every stream, a retrying state and
a toolbar for them are [next steps](next-steps.md#1-log-stream-health).

## What still panics

- A read that spends its limits (step 9).
- A previous log the node removed (step 11).
- Exclusions in a tail (steps 13 and 16).
