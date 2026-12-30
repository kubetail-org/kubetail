# Step 9: Limits

Step 9 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

**In the app:** the user searches a hundred pods for a word that is in none of them. The page
comes back in bounded time with what it found, and scrolling goes on with the search.

A page reads within limits. One busy container cannot make a page download without end, and a
second of log too large to read stops its container there and says so.

`kubelet/limits.go` already holds the accounts. This step makes the syncer spend from them and
the page act on a read they cut.

Every example uses 100 containers, `web-1` to `web-100`, unless it says otherwise.

## What it fills in

| Layer | File | What |
| --- | --- | --- |
| Fetch | `fetch.go` | One query's limits, shared by its containers. The loud second's notice |
| Reader | `reader.go` | The stop Cut, from a limit |
| Syncer | `forward.go`, `backward.go` | Spending a demand's limits. The cut's edge |

## Design

### 1. The limits

A caller carries its page's `kubelet.Limits` (`logsync.Caller`). The numbers are `kubelet.DefaultQuota`. They are
first targets: what is guaranteed is that a page's work is bounded, that every instance makes
progress, and that a cut is reported.

| Limit | Default | Meaning |
| --- | --- | --- |
| A stream's bytes | 16 MiB | What one container downloads for one query |
| A stream's GETs | 16 | The requests one container sends for one query |
| A query's bytes | 64 MiB | What all its containers download together |
| A second | 1 MiB | The most of one second of one container's log a page reads |

- **Each container starts with its own allowance**: the smaller of the stream's bytes and the
  query's bytes divided by the containers. What the allowances leave seeds a pool they share.
- **Each try spends from them.** A try is one read of a gap: one GET going newer, and going
  older a probe of the log's first line and a GET for each window.
- **The demand that caused a read is charged for it.** A demand that finds its gap filled spends
  nothing.
- **A read that ends early gives back what it reserved**, so the other containers may spend it.

**The limits count the bytes of the response bodies the syncer reads.**

**This step shows that five promises hold together**: a byte bound on a page, G11's order across
instances, a page that always moves, bounded tries, and no exclusion for lack of budget. Each of
these cases has a test:

| Case | What it must show |
| --- | --- |
| A line larger than an instance's reserve, met when the shared pool is spent | A bounded read, and a next page that moves |
| A try that fails after it spent the reserve | No exclusion for lack of budget |
| Every instance has a loud second | Progress, with no second read twice |
| A grep that matches nothing | A traversal of stable history that ends |
| One instance sets the page's cut on every page | The cut moves on each page: no instance is starved |
| Many lines share the cut's timestamp | G11's order, and no line skipped |
| The file evicts between every page | Progress wherever the reads can still be joined |

They hold together, with one change to the bound: a try that fails after it spent its
reserve spends one more on the next try, so G24 counts a reserve per try.

### 2. A cut

- **A limit that runs out ends the demand Cut**, at the edge the read reached.
- **Every cut has an edge**: a line, an empty window's start, or a loud second's end or start.
- **A forward read is cut inside its GET, never before its first line in range.** A page always
  gets one line.
- **A backward read checks its limits only between windows.** A window begun past them is the
  one-second window.
- **A container reads no further gap once it has sent its GETs.** A try after a failure still
  reads its reserve.

The page then follows step 8's table. A cut past the page's start cuts the page there, with more
to read.

**A limit never excludes an instance, and never stops a view.** Running out of budget says the
query was expensive, not that the container is broken.

- **Every instance keeps a reserve the pool cannot spend**: enough for one line going newer, or
  one window going older. So every page moves, and no instance is left unread for lack of budget.
  An instance whose next line lies past the page's last line keeps its position.
- **A page's bound is the query's bytes plus a few reads of at most the loud limit per
  instance and try.** The reserve is one: a line going newer, a second going older. A read
  also passes its limits by what it reads to find where to stop: the second of the line it
  goes on from, the line it is in when they run out, a window it reads again smaller. The
  target is 64 MiB plus 4 MiB for each instance and try. The count of those reads is not
  promised, and no mechanism is built to lower it. Progress is kept over the 64 MiB figure,
  since paging and catching up end only because every instance moves (G19, G24, G37). The lever
  on the bound is the loud limit.
- **A cut therefore always has an edge past the page's start.**
- **Each page starts with fresh limits.** What one page could not afford, the next reads.
- **The one stretch no budget crosses is a second larger than the limit**, and that is skipped
  with a notice (section 3).
- **A page never hands back the cursor it was given**, unless it is a `Follow`. The seeded tests
  check it on every page.

### 3. The loud second

A second with more than 1 MiB of log is a **loud second**.

- **The container stops at that second.** Going older, the page is cut at the second's top, and
  its read saves no line of the second. Going newer, it is cut at the second's last nanosecond,
  with the lines the read took before the limit. A page going older shows only the lines of the
  second the file already held above the stretch left unread.
- **The page names the container in a `stream-skipped` notice** with the reason `too-loud`.
- **A page that ends at a second's top still reads the lines at that moment** when the second
  below is loud: they are a window of their own.
- **A loud second is never an error.** A view whose only container is too loud answers a page
  with no lines, the notice, and a cursor. The next page reads past the second.

### 4. A sparse grep over many containers

- **The containers share the query's limit.** A grep that matches nothing in 100 logs does not
  download 100 times a stream's allowance.
- **A page that runs out before it has its lines answers the honest short page**, with more to
  read, and the next page goes on.
- **With no match at all, the pages go on until every container reaches its first line.**

## Tasks

Built in this order, top down. Each is one PR into `wip/logging-refactor`.

1. **The query's shared limits**, handed to each demand, and the short page.
   Status: Done ([#2907](https://github.com/kubetail-org/kubetail/pull/2907)).

   - A page's quota is a service setting (`settings.quota`, `kubelet.DefaultQuota`), so a test
     sets small limits. `takeSyncers` divides one `kubelet.QueryLimits` among the instances it
     reads, and hands each stream's share to its syncer's `Caller`. An excluded instance takes
     no share.
   - Each page reader gives its stream's share back to the pool as it returns, failing or not
     (`sharingReader`, `Limits.Ended`), so the readers still going may spend it.
   - A demand that ends Cut stops its reader Cut, with its edge and cause, once a last walk has
     read the lines its read saved up to that edge, as for a Failed demand. A Cut with no edge
     fails the page. A Cut with a cause still panics until task 2.
   - The short page: a Cut stop cuts the page at its edge, excludes nothing and hands on a
     cursor the way it reads. A reader cut past its last line, at an empty window's start,
     goes on from the edge as a place that is no line (`position.atCut`). One whose edge lies
     past another reader's nearer cut goes on from that cut. A reader cut before its first
     line reads back from its edge, so a cursor going newer may now hold a cut.
   - Nothing in the syncer ends a demand Cut yet: these are tested over readers and syncers a
     test scripts. Task 3 makes the syncer spend and cut.
2. **The loud second's notice.** Status: In review ([#2908](https://github.com/kubetail-org/kubetail/pull/2908)).

   - A reader stopped Cut whose cause is a loud second (`kubelet.LoudSecond`) and whose edge
     is the page's cut names its instance in a `stream-skipped` notice, the cause its message
     and `too-loud` its reason (`pageQuery.tooLoud`, `LogNotice.reason`). One whose edge lies
     past the cut, another reader's or a full page's, names nothing: the page that reaches
     the edge meets the stop again and names it once. Going older, another
     reader's cut inside the loud second names it at once: the reader goes on from there, and
     its next read may not meet the limit again. A Cut with any other cause is a limit's, and names nothing.
   - The cut, the cursors and the page with no line are task 1's: a loud second excludes
     nothing, and a view whose only instance is too loud answers the notice and a cursor.
   - Going older, a reader cut at a loud second walks the file down to the second's end alone
     (`reader.walkToEdge`): a line of it saved below the stretch left unread is not on the
     page, and one the reader took above that stretch stays. A Cut edge past the reader's far
     bound, a loud second's across the window's edge, is the bound (`reader.cutEdge`), so no
     cursor holds a place outside the window.
   - Nothing in the syncer ends a demand Cut at a loud second yet: these are tested over
     reader results and syncers a test scripts, going older and going newer.
3. **Spend and cut.** The syncer spends a demand's limits and ends Cut with an edge, at a limit
   or at a loud second. Status: In review ([#2909](https://github.com/kubetail-org/kubetail/pull/2909)).

   - A forward read cut by a limit ends Cut at the last line it saved (`errSpent`). One cut by
     a loud second ends Cut past that second, at its last nanosecond with the greatest ordinal,
     its cause `kubelet.LoudSecond`, and proves the gap up to there. A read from a line joins
     by that line, which is not the first line the limits must let it read.
   - A backward read cut by a limit or a loud second ends Cut at the window's stop
     (`backwardRead.cut`): a moment proves the gap above it, a line is the edge. A window cut
     part way leaves an island without the lines of the second it was stopped in
     (`kubelet.Item.CutIn`), so a read going older saves no line of a loud second. A window
     that holds only its bound's line ends at its start.
   - A demand whose caller has spent its stream's bytes or GETs reads no further gap
     (`Limits.UsedUp`) and ends Cut at a cut place: its line, or the place before or after it
     that is no line (`nearestCutPlace`). A try after a failure reads all the same, and its limits
     cut it past its reserve: cut where it stood, a page could hand back the place it was
     given.
   - The acceptance cases are tested at each layer: 9 to 14 in `logsync`, 1 to 7 in
     `fetch_test.go`, 8 in `pages_join_test.go`, and the file's invariant under small limits.
     The five promises each have a test there. The `//go:build pending` tool tests still fail,
     and stay tagged.

## Acceptance cases

**The page**

1. Reading forward, every container is read up to 10:00:03, then `web-1` spends its request
   limit. The page shows the lines up to 10:00:03 and has a `Next`. It is not an error. (G24)
2. Reading backward, every container is read back to 10:00:05, then `web-1` spends its request
   limit. The page shows the lines from 10:00:05 on and has a `Prev`. (G24)
3. Reading backward, `web-1` spends its request limit inside its first window. The page is
   cut at that window's edge, has a `Prev`, and excludes nothing. The next page reads on. (G24, G30)
4. A loud second in `web-1`, going older: the page is cut at that second's top, and a notice
   names `web-1` with `too-loud`. The next page reads the lines below the second. (G23)
5. A view of one too-loud container answers a page with no lines, the notice and a `Prev`. (G23)
6. A grep with no match over 100 logs downloads no more than the query's bytes and a reserve per
   container on one page, and its pages reach every container's first line. (G24)
7. A burst in 100 containers at once pages back with lines on every page, none lost or repeated.
   (G18)
8. The seeded tests pass under small limits. (G24)

**The syncer**

9. A demand whose byte limit runs out part way ends Cut at the last line saved.
10. A demand whose limits are spent before its first line still saves one line.
11. A backward demand whose limits run out inside a window ends Cut after that window.
12. A read that ends early returns its unused reservation to the pool.
13. A demand that has sent its GETs reads no further gap.
14. A second with more than the loud limit ends the demand Cut at that second, `too-loud`.

## What still panics

- A tail's limits, which read every second whole (step 13).
