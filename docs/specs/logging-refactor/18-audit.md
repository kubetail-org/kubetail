# Step 18: The audit

Step 18 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

Before the branch lands, check the new engine against everything the old one was known to do,
and against load. This step finds what the earlier steps missed. It adds no feature.

## Design

### 1. Check each guarantee has its test

The tests were built from [the contract](../../../local-server/internal/services/logs/README.md),
not from the old tests.

- Every numbered guarantee is cited by at least one test. A guarantee with none gets one, or is
  withdrawn with its reason.
- Every row of *What is not promised* has a test of what the caller is told.
- The document's first line, which says it describes an engine being built, is removed.

### 2. Run the old page tests once

Most of the old `fetch_test.go` goes through `Service.Fetch`, so it can run against the new
engine.

1. Copy `fetch_test.go` from `main` into a scratch branch off `wip/logging-refactor`.
2. Adapt its helpers to the new fixtures. Delete the tests that reach into the old engine's
   internals.
3. Run it. Sort each failure into one of four: the new engine is wrong, the old test was wrong,
   the test pinned how the old engine worked, or the guarantee changed on purpose.
4. A failure of the first kind becomes a test and a fix on `wip/logging-refactor`.

The scratch branch is never merged. Its result, a table of the failures and how each was sorted,
goes in the landing pull request. That table is the record of what changed on purpose.

The old `tail_test.go` reaches into internals too often for this to pay. Its situations were
read into the contract in step 1, and its pull request lists them.

### 3. Stress

- Run each seeded test with ten times its seeds, with `-race`, at `-cpu 1,4,8`.
- Run the `logs` package and `logsync` 100 times with `-race -count`, as the nightly `stress.yml`
  does. No test may fail once.
- Run the desktop app against a real cluster for a working day, with a view of at least 20
  containers open and tailing.

### 4. Measure

Compare with the old engine on `main`, on one machine:

| What | How |
| --- | --- |
| The `logs` package's test time | `go test` wall time, three runs each |
| A first page of 100 containers on an empty file | The time to the answer, and the GETs sent |
| The same page again | The GETs sent, which must be none |
| A tail of 100 containers, each writing 10 lines a second | The delay from a line's write to its frame |

A result that is worse than the old engine's by more than a quarter is looked into before the
landing. The serialized reads of one instance ([README](README.md#3-one-instance-one-queue)) are
the likely cause of any such result.

## Tasks

Built in this order.

1. **Check each guarantee has its test.** Status: Planned.
2. **Run the old page tests once.** Status: Planned.
3. **Stress and measure.** Status: Planned.
4. **Land.** The pull request from `wip/logging-refactor` into `main`, with everything the
   [README](README.md#when-it-lands) lists. Status: Planned.

## Acceptance cases

1. Every guarantee in the contract is cited by a test.
2. The landing pull request holds the table of the old page tests' failures, each sorted.
3. The seeded tests pass at ten times their seeds.
4. 100 runs of `logs` and `logsync` with `-race` have no failure.
5. The by-hand cases of [step 16](16-the-outage.md) pass on a real cluster.
6. No file carries `//go:build pending`, no test calls `pending`, and no `panic("not
   implemented")` is left.
7. `make lint-local-server vet-local-server test-local-server cover-local-server` passes with
   `FULL=1`, and so do the desktop's checks.
8. The measurements are in the landing pull request.
9. No row of the desktop's security model is **Pending rebuild** for this work, and
   `make lint-desktop-security-model` passes.

## When it lands

This step is the landing. See the [README](README.md#when-it-lands).
