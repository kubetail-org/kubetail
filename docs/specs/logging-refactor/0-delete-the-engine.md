# Step 0: Delete the engine

Step 0 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

After this step the branch holds no code that answers a page or a tail, and no test of that code.
Everything else in Local-Server still builds and passes its checks.

This step builds nothing. It makes the ground clear, so each later pull request shows only new
code.

## Design

### 1. What is deleted

In `local-server/internal/services/logs`:

| File | What it holds |
| --- | --- |
| `fetch.go`, `fetch_test.go` | The page engine: the cursor, the window, the filler, the walker, the merge, the caps |
| `tail.go`, `tail_test.go` | The tail engine: `cursorTail`, the `tailer`, the `registry` |
| `reader.go`, `reader_test.go` | A tail's readers, one per instance |
| `gaps.go`, `gaps_test.go` | The holes a record carries |

Helpers in `testutil_test.go` that only those tests used go too. The fake cluster service, the
mirror fixtures and the small helpers (`at`, `line`, `lineAt`) stay.

### 2. What is left in their place

The types other packages name stay, in a new `api.go`, with no behaviour:

- `FetchRequest`, `FetchResponse`, `Page`, `Window`, `Padding`, `PageFrom`, `Notice`
- `TailRequest`, `TailResponse`, `TailFrame`

`Service.Fetch` and `Service.TailFromCursor` stay as stubs. Each returns one plain error,
`errRebuilding`. It is not a refusal and adds no code to `refusal`: step 2 replaces the stubs
with the skeleton.

So `graph/`, `internal/tools/logsread`, `internal/tools/logswatch` and `internal/app` build with
no change.

### 3. Tests outside `logs` that run a real service

Tests under `internal/tools` (`logsread`, `logswatch`, `logsview`, `internal/logsinput`) build a
real `logs.Service` through `logsinputtest`. Those that read a page or a tail fail while `Fetch`
is a stub.

- These tests are not part of the engine and are not rewritten.
- Each file that fails gets `//go:build pending` after its license header, and nothing else
  changes in it. The license check needs the header on the first line.
- A test in a file that holds other tests that still pass moves, unchanged, to a file of its own,
  and that file is tagged. `graph/logs_fetch_test.go` holds the one such test.
- From step 4 on, each step runs the tagged files and removes the line from every file that
  passes. Step 17 removes the last.

List the files this task tags in its pull request, so later steps know what to turn back on.

### 3a. The security model

A row of [the desktop's security model](../../../apps/desktop/docs/security-model.md) that cites
a deleted test, or one in a tagged file, no longer has a test that runs. Each such row becomes
**Pending rebuild**, was its old status, and keeps the tests it cites: they say what the rebuild
must prove again. A *Where* line that names a deleted file names
`local-server/internal/services/logs` instead.

The rows are KUBE-57, LOG-19, LOG-20, LOG-22, LOG-23, LOG-24, LOG-34, LOG-35 and MON-8. LOG-12
keeps **Enforced**: its tests are in `logline` and `kubelet`.

### 4. The tiers and the patterns (#2825)

The delete removes most of the code that passes a backend's tier around. What is left goes in the
second task:

- `Service.backends` becomes one backend. `namedBackend` goes.
- `logstore.Gap.Tier` and `tierOf` go. A gap is live or lost.
- `CoverageOf` takes no list of backends.
- `Fill.Pattern`, `Chunk.Pattern` and the pattern argument of `Store.Chunks` and `Reader.Chunks`
  go.
- The `pattern` and `backend` columns stay in the schema, written as `''` and `kubelet`. A
  shipped migration is never edited.

A gap is lost when it lies older than an at-beginning chunk, past an at-end chunk, or in a stream
whose instance the kubelet does not serve. That is today's rule with one backend.

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`.

1. **Delete the engine and its tests.** Sections 1 to 3. Status: In review,
   [#2829](https://github.com/kubetail-org/kubetail/pull/2829).
2. **Remove the tiers and the patterns.** Section 4, with the `logstore` tests that exist only
   for a second backend or a labelled chunk. Status: Planned.

## Acceptance cases

1. `grep -rn "filler\|cursorTail\|tailer\b" local-server/internal/services/logs` finds nothing.
2. `Service.Fetch` returns `errRebuilding` for any request. So does `Service.TailFromCursor`.
3. `make lint-local-server vet-local-server test-local-server` passes with `FULL=1`.
4. Every file tagged `pending` is listed in the pull request.
5. `make lint-desktop-security-model` passes, and no row marked **Enforced** cites a deleted
   test or one in a tagged file.
6. After task 2, no function in `logs` or `logstore` takes a tier or a pattern, and a file a
   release wrote still opens and reads.

The coverage gate reports this step's total against `main`'s. A fall from deleting tested code is
expected: say so in the pull request.

## When it lands

Nothing outside the branch. The guides still describe the old engine until the last step: the
landing rewrites them once.
