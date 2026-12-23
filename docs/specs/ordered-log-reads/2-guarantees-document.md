# Step 2: The guarantees document

Step 2 of [ordered log reads](README.md). Answers
[#2803](https://github.com/kubetail-org/kubetail/issues/2803).

## The problem

Nobody can look up what Kubetail Desktop's logs promise.

`local-server/internal/services/logs/README.md` is the closest thing. It is correct, but it is
written for someone who already knows the code. Take its rule 3:

> Padding by count is a number of lines past the bound, which the pages share: as pages move away
> from the bound they deliver up to that many, and no more.

A reader has to work out what this means. The same rule with an example:

> You ask for logs from 10:00 to 10:05, plus 3 lines after. You get every line from 10:00 to
> 10:05, and then the next 3 lines, whatever their time. If you read in pages, you still get 3
> extra lines in all, not 3 on each page.

The other gap is that no document lists the features. To learn that a tail can start in the
past, a reader must find it in the Tail section's second sentence.

## The goal

One document that answers two questions, in very simple language, with an example for each
answer:

1. **What can I do?** Each log feature, what you ask for and what you get back.
2. **What can I count on?** Each guarantee, and the limits where a guarantee stops.

The readers are a person building on the log reads (the log viewer, the agent's tools), a person
reviewing a change to them, and a person explaining a bug report.

This step adds no read and changes none. It changes no code.

## Design

### Where it lives

The document replaces `local-server/internal/services/logs/README.md`. It keeps that path, so
every link to it still works.

There is one document, not two. A second document beside the README would say the same things in
other words, and the two would drift apart.

The exact rules stay where they are: the doc comments of `Fetch` and `TailFromCursor`. The
document says what is true. The doc comments say how the code holds it.

### How it is written

- **Very simple language.** Short sentences. Common words. One idea per sentence.
- **Every feature and every guarantee has an example.** An example names real times and real
  containers, and shows what comes back.
- **One set of containers in every example**, given at the top of the document:

  | Container | Lines at |
  | --- | --- |
  | `web-1` | 10:00:00, 10:00:05, 10:00:11 |
  | `web-2` | 10:00:03, 10:00:12, 10:00:13 |

  An example adds a line or a container only when it needs one, and says so.
- **A word is explained the first time it is used**: page, cursor, tail, range, live end.
- **No names from the code in the text.** A reader who has never opened `fetch.go` can read the
  whole document. Field names such as `Since` and `After` are used, because a caller types them.
- **Each guarantee says when it holds.** "No line is skipped" is false as it stands: a log the
  node removed cannot be read. The document says "no line Kubetail can read is skipped", and
  lists in one place what Kubetail cannot read. Every exception today's README states is kept.
- **Each guarantee names the test that checks it**, in a table at the end. A guarantee with no
  test is not a guarantee: the step adds the test or drops the line. A test that exists is
  used; a new one is written only where none does.

### Part 1: what you can do

One section per feature. Each says what you ask for, what you get back, and shows an example.

| Feature | What the section shows |
| --- | --- |
| Choosing what to read | A pod or a workload, which containers, and the node filters. Example: the `web` Deployment reads `web-1` and `web-2` |
| Choosing a time range | `Since` and `Until`, each including its own moment, and either left open. Example: 10:00:03 to 10:00:11 gives three lines |
| Reading from the start or the end | The first page comes from the oldest lines or the newest. Example: a page of 2 from the end gives 10:00:12 and 10:00:13 |
| Paging forward | `Next`. Example: three pages of 2 read all six lines once |
| Paging backward | `Prev`. Example: from the newest page back to 10:00:00 |
| Lines before and after | `Before` and `After`, by a number of lines or by a span of time. Example: up to 10:00:10 plus 2 lines gives 10:00:11 and 10:00:12 as the extra lines |
| Searching | Grep. It applies to the range, not to the extra lines. Example: a grep for `error` from 10:00:00 to 10:00:10 with 2 lines after gives the matching lines in the range, then 10:00:11 and 10:00:12 whatever they say. The extra lines follow the end of the range, not each match |
| Waiting for new lines | `Follow`: ask again at the live end. Example: nothing new, then one line at 10:00:20 |
| Live tail | Lines sent as they are written. Example: `web-2`'s 10:00:21 arrives before `web-1`'s 10:00:20 |
| A tail that starts in the past | Old lines in time order, then live lines as they arrive |
| Picking up where you left off | `Seen`: the last line you have of each container. Example: a tail opened again repeats no line |
| Restarted containers | The previous run and the current run are both read. Example: `web-1` restarted at 10:00:08 |
| Long lines and big pages | The three caps, their defaults and their most. Example: a 2 MiB line is cut, and the record says by how much |

### Part 2: what you can count on

One section per guarantee. Each has an example of the guarantee holding, and where it has one, an
example of its limit.

The part opens with **what Kubetail can read**, since every guarantee below is about those lines
and no others:

- the previous run and the current run of each container, in pods that exist now;
- only lines the node still has, or that Kubetail saved earlier and has not yet cleared from its
  own file;
- only containers the user may read;
- the pods the view matches when the page is read, which can change between two pages.

| Guarantee | Its limit, said beside it |
| --- | --- |
| A page is in time order | A line written late by a container whose clock runs behind is on the next page. The same holds for the old lines a tail sends first |
| A page is complete: every line Kubetail can read between its first and last line is on it | A second with more than 1 MiB of log is cut, and a notice says so |
| Paging one way repeats no line and skips none that Kubetail can read | A hole in the log itself is marked on the line after it. A container that restarts within one second can show a line under both runs in an open tail |
| A cursor never expires | A cursor Kubetail did not write is refused |
| A failed container is tried again, then is an error that names it | Three tries for a page. Two minutes of tries for a tail, which can end up to 10 seconds later when a try is connected as the two minutes run out. A page whose read limits run out stops early when it has a safe place to stop, and is an error when it has none |
| A container that comes back inside a tail's two minutes loses no line | Not when it restarted while it was failing: its old run is given up after 30 seconds, and the hole is marked |
| A page that fails moves nothing: ask again with the same request | — |
| A deleted pod, or a container not started yet, stops nothing | Lines of a deleted pod are no longer shown |
| A container you may not read is named in a notice, and the rest is shown | If you may read none, the read is an error |
| Lines of one container are always in order | — |
| A live tail's lines are not in time order across containers | Sort by timestamp if you need that |
| A tail takes no line back | After a restart inside one second, a line can appear under both runs |
| Extra lines are counted across pages, not per page | — |

### Part 3: errors and notices

Two tables: every error code and every notice code a caller can see. Each row says what happened,
in the user's words, and what to do next. Example row: `read-failed`, "Kubetail could not read
one container after three tries", "ask again; the message names the container".

### Part 4: limits

One table of the numbers: 100 containers in a view, 100 lines a page by default and 500 at most,
1 MiB a page, 500 extra lines or 7 days of extra time, a grep of 1000 bytes.

## Tasks

Built in this order, after step 1 has landed on `wip/ordered-log-reads`. Each is one PR into it.

1. **List the guarantees and find each one's test.** A table of guarantee, test name and file,
   read from the code as step 1 left it. Add a test for a guarantee that has none, or mark the
   guarantee to be dropped. Status: Planned.
2. **Write parts 1 and 2**, replacing the README's body. Status: Planned.
3. **Write parts 3 and 4** and the table of tests. Status: Planned.
4. **Check every example against the code.** Run each example as a test against
   `logstest.Server`, in a test file beside `fetch.go` and `tail.go`, so an example that stops
   being true fails a test. Status: Planned.
5. **Point the guides at it.** `logs/CLAUDE.md` and the log viewer's README name the document as
   the place for what the reads promise, and drop lines it now states. Status: Planned.

## Acceptance cases

1. A person who has not read the code can answer these from the document alone: "I asked for 2
   lines after 10:00:10 and read two pages. How many extra lines do I get?" and "My tail stopped
   with `read-failed`. What do I do?"
2. Every feature in part 1 and every guarantee in part 2 has an example with times and container
   names.
3. Every guarantee has a row in the table of tests, and the test exists.
4. Every example in the document is a test that passes.
5. No sentence names a function, a type or a file of the code, outside the table of tests.
6. Every rule of today's README is in the new document, or the PR says why it was dropped.
7. `make lint-repo-md` passes, and no link to the README is broken.

## Not in scope

- The Dashboard's and the CLI's logs. They read through `libs/go-common/logs` and promise other
  things.
- A page for users on kubetail.com.
- Any change to what the reads do. A guarantee found to be untested or false becomes an issue of
  its own.

## When it lands

- **`local-server/internal/services/logs/README.md`** is the new document.
- **`local-server/internal/services/logs/CLAUDE.md`**: its first paragraph names the README as
  the guarantees document. Raise its byte budget in `.github/ci-config/claude-md-budgets.yml`
  only if the change needs it.
- **`apps/desktop/src/lib/log-viewer/README.md`**: its *contract* section links to the document
  for what a page and a follow promise, and keeps only what is the viewer's own.
- **`apps/desktop/docs/read-contracts/README.md`** is not changed: it defines Fetch and Cursor
  tail for every read, and the document describes one pair of them.
- No ADR: the step records no new decision.
