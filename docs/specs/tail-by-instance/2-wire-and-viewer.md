# Step 2: the wire and the viewer

Ref #2732. Task 5 of its build order.

## Goal

Every line says the same thing in its `previous` flag, whether a page or a tail sent it and
whichever source led to it. `LogsWatch` hands the model each line once.

## The reads it changes

Both are in the Sequence family, of kind Entries. Neither changes its contract: one field of
an entry changes what it says.

| Contract | Go | GraphQL | Webview |
| --- | --- | --- | --- |
| Cursor tail, a subscription | `Service.TailFromCursor` | `logsTail`, `LogsTailFrame` | `LogsTail` |
| Fetch, a query | `Service.Fetch` | `logsFetch` | `LogsFetch` |

## Today

`Record.Stream.Previous` has two meanings. For a stream the resolve handed out it is what the
source asked for (`src.Previous`). For an instance only the file holds it is whether the
instance is not the container's current one (`fileStream`). The two disagree while a container
waits to restart: a previous source's lines say `previous`, and a current source's lines of
the same instance do not.

The schema says of `LogStream` that its four fields together name the stream. The viewer does
not use them so: it keys a container by namespace, pod and container (`containerKey`) and a
line by its cursor.

## Design

### What `previous` says

**A line's `previous` is true when its instance is not the one a plain log request would
serve, according to the resolve its read ran under.** For a page that is the page's resolve.
For a tail it is the latest resolve when the line is sent. One function decides it for both.

| The line's instance | `previous` |
| --- | --- |
| The one running now | false |
| A terminated one that no instance has followed | false: a plain request serves it |
| The last one, while the container waits to restart | false: a plain request serves it |
| The last one, and another is running or terminated | true |
| Any older one, read from the file | true |
| Any instance of a pod the mirror no longer holds | true: no request serves it |

The source that led to the line plays no part. A previous-only source of a waiting container
sends `false`; a previous-only workload source needs the id running now, which step 1's
resolve hands out for every source.

So for an instance that was running when its first lines were sent and previous when its
last were: the first lines say `false` and the last say `true`. A page that reads the first
lines again after the restart says `true` for them. The flag describes the instance under
one resolve, as `place` describes where the pod runs. It takes no part in naming anything.

`logline.StreamKey` keeps its shape, and its doc comment says this. Nothing keys a map on it
after step 1 but notices and test fakes.

### The schema

- `LogStream`: namespace, pod and container name the line's container. `previous` describes
  the instance when the line was sent.
- `LogsTailInput.seen` and `LogsFetchInput.seen`: "each container", where they say "each
  stream".
- `LogsReadLine.previous` and `LogsViewSelectedLineInput.previous` carry the line's flag
  through unchanged.

No field is added, removed or renamed, so the webview's documents do not change.

### The viewer

- A line keeps the flag it arrived with. `streamName` labels it `(previous)` from that flag,
  so two lines of one instance can be labelled differently across a restart.
- The repeat check and `seen` do not change: both go by cursor and `containerKey`.
- The fake client keeps its `streamKey`. It also decides which lines a simulated skip
  covers, and a skip is of one stream the fake was given, not of a container.

### The stream count

The viewer draws no count of streams today. If one is added, it counts containers: an
instance is not something the user asked for.

The server's counts stay as they are. `MaxStreams` bounds what a scope asks for, per resolved
stream, on a page and a tail alike. A fill's share of the limits is step 1's.

### `LogsWatch`

A watch reads `TailFromCursor` and has no repeat check. Step 1 removes the repeat at its
source, and this step pins it with a test that runs the watch over the real tail. A test
that hands the watch its frames cannot fail for a repeat the tail makes. The line the model reads names its stream through
`logsinput.streamOf`, which takes the flag as sent.

## Tasks

A pull request into `wip/tail-by-instance`, after step 1's tasks.

| # | Task | Status | PR |
| --- | --- | --- | --- |
| 1 | Decide `previous` in one place, and say so in the schema | Planned | |
| 2 | Pin that `LogsWatch` receives each line once | Planned | |

1. **Decide `previous` in one place.** One function in `logs`, read by `walker.record`, the
   tail's reader and `fileStream`. The schema's descriptions change, then
   `make generate-desktop`.
2. **Pin `LogsWatch`.** A test that opens a watch on a `logs.Service` over the fake log
   server, with the current and the previous source of one container in scope, and restarts
   the container while the watch runs.

## Acceptance

- A tail reads an instance across a restart: the lines sent before it say `previous: false`,
  the lines sent after say `true`, and all carry the same container names.
- A page and a tail over the same scope, read after the same resolve, give a line the same
  flag.
- Each row of the table in *What `previous` says*, on a page and on a tail.
- A previous-only workload source's lines say `true` while another instance runs.
- A `LogsWatch` over the current and the previous source of one container, run over the
  real tail, across a restart: the watch reads instance A, the container restarts, the tail
  reads the rest of A and then B. The model's sample holds each line once, and its line
  count matches.

It ends on:

```sh
make generate-desktop
make lint-local-server vet-local-server test-local-server cover-local-server
make vet-desktop test-desktop
```

## When it lands

- `local-server/internal/services/logs/CLAUDE.md`, *The line*: what `previous` says.
- `local-server/internal/services/logs/README.md`: the record's stream.
- `apps/desktop/src/components/logs/CLAUDE.md`, if it states how a stream is named.
- The ADR step 1 lists gains this decision: `previous` describes, and names nothing.
- The `wip/tail-by-instance` pull request closes #2732 and deletes this folder.
