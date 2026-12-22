# Tail by instance

Answers #2732. A log tail in Kubetail Desktop tracks its streams by instance, the way the log
file stores them, so a line is sent once and a restart needs no mode of its own.

An **instance** is one start-to-stop life of a container, named by its runtime id. The issue
calls it a run; the code, the schema and these specs say instance. **Current** and
**previous** are the two ways to ask the kubelet for a log. They are not facts about an
instance: the same instance is current before a restart and previous after it.

## Steps

Built one after another on `wip/tail-by-instance`.

| Step | Spec | Builds |
| --- | --- | --- |
| 1 | [`1-server-model.md`](1-server-model.md) | A resolve that hands out each instance once, and the tail's readers, keyed by instance |
| 2 | [`2-wire-and-viewer.md`](2-wire-and-viewer.md) | What `previous` says on a line, on the wire, in the viewer and to the model |

Step 2 needs step 1: it describes lines that step 1's readers send.

## What stays as it is

- **The page engine and the page cursor.** A page's one repeat, a waiting container asked
  for through both sources, is ended in the resolve, in step 1. Step 2 changes what a page's
  lines' `previous` says.
- **`seen`.** One line per container, on the wire and in a page cursor.
- **The viewer's check for repeated lines.** It handles the overlap at the edge a page or a
  reopened tail goes on from.
- **A tail opened anew.** It reads the previous instance only through a previous source, or
  from the file. Reading the rest of an instance its `seen` names is not in this work.

## Related issues

- #2726 is merged. Its tests are acceptance cases of step 1.
- #2727 is task 5 of step 1.
- #2729 is closed into #2732. Its example is task 4 of step 1.
- #2737 is an acceptance case of task 3 of step 1, and closes when step 1's spec is accepted.
