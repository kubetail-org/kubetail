---
title: Show the previous and current runs of living pods
date: 2026-12-22
scope: local-server
status: Accepted
amended_by: [A log page is complete or an error, and a tail gives up after a limit](2026-12-23-a-log-page-is-complete-or-an-error.md)
---

# Show the previous and current runs of living pods

## Context

The log cache keeps lines the cluster has deleted. A view used them: a pod's log showed every run
the file held, and a Deployment's log showed the pods it had replaced.

Kubetail saves lines only while someone reads them, so what the file holds of an old run is what
happened to be read. Say a container ran A, B, C and D, and Kubetail was closed while B ran. The
view showed A, then C and D, with nothing to say B was missing. The pod's status names two runs, the
current one and the one before it, so Kubetail cannot tell that B existed. The same holds for a
deleted pod: nothing says whether its last saved line was its last line.

## Decision

**A view shows each container's previous and current run, for pods that exist now.** These are the
runs the cluster names and still serves, so a hole in them is one Kubetail can find and mark. In the
example the view shows C and D. This holds for the viewer, for a page and a tail, and for the tools
the AI agents call.

**`previous: true` on a source reads the previous run alone.** Without it a source reads both.

**A previous log that cannot be read is always named.** A node deletes old logs on its own
schedule, and the kubelet says so only in the words of an error. Kubetail does not read those words
to decide what to say: every failure to read a previous log is a notice naming the container, and
the view shows what the file holds of the run. A failure that may pass does not hold back the
current run. The pages after it go on with the current run and do not come back for the previous
one; reading the view again does.

**A tail stops a run nothing serves at its first hole.** Once a container restarts twice, the
cluster serves the run a tail was reading no longer. The tail sends what the file holds up to the
first stretch it lacks, then marks the rest missing on the container's next line.

**Lines already on screen stay.** An open view keeps the lines it was sent when their pod is deleted
or their run is replaced, until they leave its window. Loading the view again does not bring them
back.

This replaces two parts of earlier decisions: that the file serves a log after its pod is gone ([the
log cache](2026-10-17-the-log-cache.md)), and that a workload finds its gone pods in the file ([a
bounded log window reads its dropped lines
back](../../../apps/desktop/docs/adr/2026-10-24-a-bounded-log-window-reads-dropped-lines-back.md)).

## Alternatives considered

- **Show every saved run, and mark where one may be missing.** The restart count says how many runs
  there were, but not which run a saved one was, and a deleted pod has no count left to read. The
  notice would say *something may be missing* on nearly every old run.
- **Show the current run alone.** It is the simplest rule, and it hides the log that says why a
  container crashed, which is what most people open a log for.
- **Say nothing when the previous log is simply gone.** Telling *gone* from *failed* means matching
  the kubelet's English, and each rule that hid a notice had cases where it hid a real failure.
- **Say that older runs are hidden.** Nothing asked for it yet, and a notice can be added later.

## Consequences

- A Deployment's log no longer shows the pods a rollout replaced, once the view is loaded again.
- Scrolling back past the window's bound cannot bring back a deleted pod's lines.
- A view reads up to two logs per container. `MaxStreams` counts containers, so its limit is the same.
- A view of a restarted container whose node deleted the previous log carries a notice saying so.
- Opening a view asks for one more log per restarted container. A tail from now asks for none that
  finished before it started.

## Revisit when

Kubetail can read a deleted pod's log, or a run before the previous, from a source that keeps it
whole: the Cluster Agent, or a logging provider.
