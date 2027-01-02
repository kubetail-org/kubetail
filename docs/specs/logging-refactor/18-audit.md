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
- Run `logsync` 100 times with `-race -count`, as the nightly `stress.yml` does. Run the `logs`
  package 100 times with `-count`, and with `-race` as many times as a job's time allows: the
  seeded run covers it under `-race`. No test may fail once.
- Run the desktop app against a real cluster for a working day, with a view of at least 20
  containers open and tailing.

### 4. Measure

Compare with the old engine on `main`, on one machine:

| What | How |
| --- | --- |
| The `logs` package's test time | `go test` wall time, three runs each |
| A first page of 100 containers on an empty file | The time to the answer, and the GETs sent |
| The same page again | The GETs sent, which must be no more than the old engine's: a running instance's newest second up to `Until` is read again, since the file cannot record that it is empty |
| A tail of 100 containers, each writing 10 lines a second | The delay from a line's write to its frame |

A result that is worse than the old engine's by more than a quarter is looked into before the
landing.

## Tasks

Built in this order. Each is one PR into `wip/logging-refactor`, but the last.

Tasks 1 to 3 first ran on the engine before
[#3051](https://github.com/kubetail-org/kubetail/issues/3051) simplified it. Each runs again on
the simplified engine, and each records that run, not the first.

1. **Check each guarantee has its test.** Status: Done, to check again just before the
   landing, since #3051 edited the contract.
   - Every guarantee from G1 to G51 is cited by a test, G32 by the desktop's log viewer
     tests, but for G16 and G41, which are withdrawn. G10, G44 and G46 were cited by none:
     each is now cited where a test already pinned it. G45 gets a test of its own: a tail
     sends the next instance's line under the old one while the mirror lags, with no notice.
   - Every row of *What is not promised* has a test of what the caller is told. New ones
     pin a late line whose pod is deleted before the poll (G12), a line written behind a
     traversal toward older lines (G12), a line stamped behind its instance's last (G17),
     a message the file cut, whose record counts no byte of that cut (G8), and a follow
     that reads a file twice, whose lines the tail sends again with no hole or notice
     (G50). Kind cannot time that rotation, so G50's row of the kubelet table is checked
     by hand, and the test's follow is a fake's.
   - G17 no longer says a new first page shows a line stamped behind its instance's last:
     it is missed in silence.
   - A new row of *What is not promised*: a tail's follow answered 400, waiting to start,
     while the cluster cache still shows the container running when the tail checks the
     answer, excludes the instance as `read-failed`. G27 and G39 say a view waits once the cache shows it. A test answers a
     real follow so, the cache showing the container running.
   - The contract's paragraph that said it describes an engine being built is gone.
2. **Run the old page tests once.** Status: Planned.
   - The first run's table is of the engine before #3051, which changed the padding, the
     window sizes and several endings. Run again on the simplified engine.
   - Check each row the first run added to *What is not promised* against the rows #3051
     added. None may contradict another.
3. **Stress and measure.** Status: Planned.
   - A dispatch of `stress-local-server.yml` takes a `packages` input and a `seed-factor`
     input, which `scripts/stress.sh` reads as `PKG` and `KUBETAIL_SEED_FACTOR`. Every seeded
     test counts its seeds through `testutil.Seeds`, which multiplies them by the factor. The
     first bullet of §3 is a dispatch with `seed-factor` 10, `count` 1 and `cpu` `[1,4,8]`. The
     second is one with `packages` set to the two packages and `count` 100.
   - Each dispatch must finish inside `scripts/stress.sh`'s 90-minute `go test -timeout`. As one
     dispatch each, neither does: on the simplified engine, the `-race` legs at ten times the
     seeds and every leg at `count` 100 ran out of time. In 90 minutes, a `-race` leg ran the
     `logs` package only one to three times, and `logsync` 97 to 100 times. So each bullet is
     split into dispatches:
     - The seeded tests run alone, through the dispatch's `run` input, in 15 dispatches. Each
       seed is a subtest named by its number, so a pattern picks the seeds that end in given
       digits. `TestServiceContextJoinsThePages`, the slowest, runs in five dispatches of two
       digits each (`^TestServiceContextJoinsThePages$//[01]$`). The other seeded tests run in
       ten of one digit each, and the generator's own tests, which have no subtests, in the
       first of those.
     - `logsync` runs in two dispatches of `count` 50, and `logs` in five of `count` 20. The
       `-race` legs of the `logs` dispatches run out of time: their timeout is expected, a
       test that fails before it is not.
   - A job that runs out of time files one issue per package, not one per test that was
     running ([#3885](https://github.com/kubetail-org/kubetail/issues/3885)).
   - The measurements of §4 run against the fake kubelet, behind `-tags measure`
     (`fetch_measure_test.go`, `tail_measure_test.go`). CI's vet keeps them compiling. `main`
     is measured by the same tests copied onto its API.
   - The first run's results are of the engine before #3051. Stress and measure again on the
     simplified engine. The table of results goes in the landing pull request.
   - The working day on a real cluster, and the by-hand cases of step 16, remain open.
4. **Check each write against the mirror in one statement.** Status: Planned.
   - The first measurement found a first page of 100 containers 21% to 36% slower than
     `main`'s, and a tail using 1.8 times its CPU. The cause was not the serialized reads of
     one instance but the whole resolve a syncer runs before every write.
   - This task replaces that resolve with one statement. It merges only if task 3's second
     measurement still finds a result more than a quarter worse than `main`'s. Otherwise it is
     dropped.
5. **Land.** The pull request from `wip/logging-refactor` into `main`, with everything the
   [README](README.md#when-it-lands) lists. Status: Planned.

## Acceptance cases

1. Every guarantee in the contract is cited by a test.
2. The landing pull request holds the table of the old page tests' failures, each sorted.
3. The seeded tests pass at ten times their seeds.
4. 100 runs of `logsync` with `-race`, 100 runs of `logs`, and the runs of `logs` with `-race`
   that fit in a job have no failure.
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
