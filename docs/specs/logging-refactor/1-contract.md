# Step 1: The contract

Step 1 of [the logging refactor](README.md). Answers
[#2827](https://github.com/kubetail-org/kubetail/issues/2827).

## The goal

One document says what the log system does and what it promises. It is written before any code,
and every later step is checked against it.

The document is `local-server/internal/services/logs/README.md`, which this step rewrites. It
stays in the repo when the work lands.

This step changes no code.

## Why it comes first

- **A test is written from the contract.** Each step's tests take their expected values from this
  document, so it has to exist before the first test does.
- **It is the cheapest place to disagree.** What a late line does, or an excluded container, is
  settled here in a page of prose, not in step 8's code.
- **The reference model of [step 3](3-test-ground.md) is this document as code.**
- **It is where the old engine's edge cases are kept.** The old tests are deleted and not
  rebuilt one for one. What they knew has to move somewhere, and it moves here.

## Design

### 1. What the document covers

It describes what a caller can observe, and nothing of how the engine does it.

| In the document | Not in it |
| --- | --- |
| A view, a page, a tail, a cursor | The syncer, the reader, a demand |
| The order of lines | Chunks, gaps and links |
| What is promised and what is reported | Retries' waits, limits' numbers beyond what a caller sees |
| When a read is an error | Which file holds what |

How the engine works stays in the package's `CLAUDE.md` and in the ADRs. So the document does
not change when the internals do.

### 2. Its outline

1. **What the log system is.** Three short paragraphs: it reads container logs from the cluster,
   keeps them in a file on the user's machine, and answers pages and tails from it.
2. **The words.** One line each:
   - a **view**: a scope, a window and a grep, as one request names them;
   - a **container instance**, or **run**: one start of one container;
   - a **page**, a **cursor**, a **tail**;
   - an **exclusion**: an instance the view has stopped reading;
   - a **hole**: lines nobody can read any more;
   - a **notice**: what a response says it left out;
   - **stable history** and **changing history**.
3. **The three reads.** Paging rebuilds history in time order. Catching up is paging to a fixed
   time. Live tailing delivers lines as they arrive.
4. **The principle.** Return as much useful data as possible. Report every known failure and
   omission. Say plainly what cannot be detected.
5. **One request, one page**, **One response** and **Paging**: the sections the document has
   today, kept, with `excluded` added to the request and the response.
6. **The guarantees**, numbered, in these groups:
   - the window;
   - the lines;
   - order;
   - completeness, and what is reported instead;
   - exclusions;
   - errors.
7. **Tail**: open, catching up, the live part, an outage, the endings.
8. **What is not promised.** One table: what can happen, and what the caller is told.

### 3. The guarantees

The text of the *order*, *completeness* and *clock* guarantees is
[the spec's own section](README.md#the-guarantees). The *exclusions* and *errors* groups come
from [step 8](8-failures.md), the *Tail* section from steps 13 to 16.

This step moves that text into the document. From then on the spec links to the document, and
its own copy is removed.

- **Each guarantee has a number and one sentence in bold**, then what it means, then one example
  with times and container names.
- **A guarantee says who it holds for**: stable history, or any history.
- **The numbers do not change once a test cites one.** A guarantee that is dropped keeps its
  number, marked withdrawn. A new one takes the next number.
- **The window and lines groups keep today's rules 1 to 10**, with their numbers.
- **Live order is worded this way**: "Live tailing preserves log order within each container
  instance and delivers lines from different containers as they become available, without
  imposing a global timestamp order."
- **Today's rules 11 to 15 are rewritten.** The document's last section maps each old number to
  the new ones, so a reader of the old document can find each rule.

### 4. Reading the old tests

The old engine has 463 tests. Each one is a case somebody thought of, and many are bugs that
review found. A contract written fresh can simply fail to think of one.

So before the document is finished, the old tests are read once, for their scenarios alone:
`fetch_test.go`, `tail_test.go`, `reader_test.go` and `gaps_test.go` on `main`.

For each test, ask what situation it sets up, and place that situation in the document:

| The situation is | It goes |
| --- | --- |
| Something the system promises | Under a guarantee, as its example or as a case it names |
| Something the system cannot promise | In *What is not promised*, with what the caller is told |
| A rule that changed on purpose | In the map of old rules to new, with the new behaviour |
| How the old engine worked inside: a filler, a flag, a tier | Nowhere. It is not a behaviour |

- **A situation is written in the document's words**, with times and container names, not as a
  test's name.
- **No list of the old tests is kept.** The check is the document: a reviewer who knows a hard
  case looks for it there.
- **Examples of what this is for**: a line stamped exactly at a window's bound; a container that
  restarts within the second it finished in; a page cut inside one moment; a pod deleted between
  two pages; a previous log that breaks off part way.

### 5. A document ahead of its code

From this step until the last, the document describes behaviour that is not all built.

- **The document's first line says so on the branch**: "On `wip/logging-refactor` this describes
  the engine being built. The spec in `docs/specs/logging-refactor/` says which steps are
  done." The landing removes the line.
- **A step that finds the document wrong or unclear fixes the document in its own pull request**,
  and says so. The code is never bent to a sentence nobody meant.
- **A step that builds a guarantee cites its number** in the test that pins it.

### 6. What cites it

- Each step's acceptance cases name the guarantee they check, where one applies.
- Each `Fetch` and `TailFromCursor` doc comment in [the skeleton](2-skeleton.md) points at the
  document, and repeats none of it.
- The desktop's read contracts (`apps/desktop/docs/read-contracts/README.md`) link to it for
  what a log page and a log tail promise.

## Tasks

1. **Read the old tests**, and list their situations in the pull request's description, grouped
   by where each went in the document. Status: Planned.
2. **Write the document.** The same pull request into `wip/logging-refactor`, reviewed as
   prose. Status: Planned.
3. **Cite it from the spec.** Replace the spec's own guarantees section with a link, and add the
   guarantee numbers to the acceptance cases of steps 3 to 17. Status: Planned.

## Acceptance cases

1. The document answers each of these with one numbered guarantee:
   - In what order are a page's lines, and how are ties broken?
   - What does paging through history that does not change promise?
   - Where does a line that arrives late appear, paging forward and paging backward?
   - In what order does a live tail send lines of two containers, of one container, and of two
     runs of one container?
   - What happens when two nodes' clocks disagree? When one container's clock goes backward?
   - Which omissions can the system not detect, and so not report?
   - What happens to a view when a container cannot be read? When can it be read again?
   - Which actions keep a view's exclusions, and which clear them?
   - How long can a page wait on a container that sends nothing?
   - What does running out of a read budget do, as against a container that fails?
   - When is a page an error? When does a tail end?
   - What is a caller told about rotated lines, a missing previous log, a loud second?
2. Every guarantee has an example.
3. The document names no type, function or file of the engine.
4. Every old rule number maps to a new guarantee, or is marked withdrawn with the reason.
5. `make lint-repo-md` passes.
6. The pull request lists the situations found in the old tests, and each is in the document or
   marked as the old engine's own.

## What still panics

Everything. The skeleton is step 2.
