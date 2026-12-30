---
title: Ask a Get only the user changes again on window focus
date: 2026-12-30
scope: frontend
status: Accepted
---

# Ask a Get only the user changes again on window focus

## Context

Three webview hooks hold a Get and its mutations: `useEnvVars`, `useSandboxPath` and
`useCustomInstructions`. Each asks the Get again after a write and when its window takes focus,
since the user can change the value in another window, and each window caches its own answer.

The [read contracts](../read-contracts/README.md) did not say whether that is allowed. Nothing polls
a query, and a query alone is for a value only the caller's own writes change. Read strictly,
another window is another caller, and each of the three needs a state watch. Nor did they say what
such a hook is named, so each new one copied the last.

## Decision

**The user is the caller, in every window.** A value only the user's own writes change may stay a
Get alone.

**The webview may ask such a Get again when its window takes focus.** The other
triggers are the view opening and a write made in that window. A timer is polling, and stays
refused.

**A value anything else changes gets a subscription**: one that Local-Server, the agent or the
cluster writes, or one that a window without focus must show at once.

**A hook that serves a read with its mutations is named for the value they share**, whatever the
read's contract: `useEnvVars`, as `useToolSettings` is over a state watch. A hook that serves an
operation alone keeps the operation's name.

**The focus listener belongs in one shared hook**, since the three repeat it line for line. The
check that an answer is for the scope now asked for stays in each hook, as `useSandboxPath` has no
scope.

## Alternatives considered

- **Make each a state watch.** It is right the moment another window saves, but it costs a
  publisher, a schema field and a reducer for each value, to update a window the user is not
  working in.
- **Name the hook for its read** (`useEnvVarsGet`), with the mutations in a hook of their own. A
  caller needs both, the read must be asked again after a write, and the name would change with the
  contract while the value stayed the same.
- **Ask again only after the hook's own writes.** A second window would keep an old value until its
  view was opened again, and a save from it could undo the newer one.

## Consequences

- The three hooks keep their names and their behavior.
- Two windows side by side can differ until the older one takes focus. Local-Server reads the stored
  value when it uses one, so a command or a chat never runs on what a window shows.
- A part of the answer read from the machine, such as whether a `PATH` folder is there, is as of the
  last ask.
- A value that gains another writer needs a subscription. Whoever adds the writer adds it.

## Revisit when

A window without focus has to show one of these values as it changes.
