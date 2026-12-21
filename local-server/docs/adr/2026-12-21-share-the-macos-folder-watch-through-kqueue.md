---
title: Share the macOS folder watch through internal/lib/kqueue
date: 2026-12-21
scope: local-server
status: Accepted
---

# Share the macOS folder watch through internal/lib/kqueue

## Context

fsnotify's kqueue backend misses a re-pointed link. It watches each entry of a folder by opening it
with `O_EVTONLY`, which follows the link, so the descriptor sits on the old target. On the folder's
own `NOTE_WRITE` it reports a `Create` only for a name it has not seen. A link renamed over
`config` reports a `Create` of the temporary name alone, and `ln -sfn` (unlink, then symlink)
reports nothing.

`internal/services/systemtimezone` met this for `/etc/localtime` and watches `/private/etc` with a
kqueue of its own (`watchDir`, in `watch_darwin.go`). `internal/services/kubeconfig` meets it when
a dotfiles manager re-points `~/.kube/config`: until the next poke or the 30-minute tick, Kubetail
shows the old contexts. The kubeconfig service needs the same watch.

[Read the machine's time zone in Local-Server](2026-12-20-read-the-machines-time-zone-in-local-server.md)
says `systemtimezone` imports nothing else of Local-Server's, so it can move when another component
needs it.

## Decision

**The kqueue folder watch is `internal/lib/kqueue`**, built for macOS alone.
`kqueue.ListenForDirChanges(dir, changes)` signals `changes` on each change of `dir`'s entries,
dropping a send that finds the channel full, so several watches can share one channel. It imports
nothing of Local-Server's.

- `systemtimezone`'s macOS `watchDir` calls `kqueue.ListenForDirChanges` on `/private/etc`.
- `kubeconfig` watches, on macOS, the folder of each precedence path that is a link (`linkWatch`,
  `linkwatch_darwin.go`). Each signal arms the settle timer, and the reload re-resolves the links and
  drops a load that changed nothing. A folder stays watched once added: `ln -sfn` leaves a moment
  with no link, and a reload in it must not stop the watch that has to see the new one.

This replaces one sentence of the time zone ADR: **`systemtimezone` imports nothing of
Local-Server's but `internal/lib/kqueue`**, a leaf that imports nothing of Local-Server's either.
The two move together.

## Alternatives considered

- **Copy `watchDir` into `kubeconfig`.** Two copies of the descriptor, pipe and close-order handling
  would drift, and a fix to one would miss the other.
- **Export the watch from `systemtimezone`.** The kubeconfig service would import the time zone
  reader for a helper that has nothing to do with time zones.
- **Patch or replace fsnotify.** The miss is in its kqueue backend's design, and a fork would be
  ours to keep up.
- **A shorter tick.** It shows a re-point late by up to its period, and parses the kubeconfig all
  day for a change that comes rarely.

## Consequences

- On macOS a re-pointed kubeconfig link reaches subscribers within the settle period, with no poke
  and no tick. The 30-minute tick and the pokes stay as the backstop.
- Any change of an entry in a linked kubeconfig's folder wakes a reload, which a load that changed
  nothing ends. That folder is usually `~/.kube`, whose entries rarely change; `kubectl` writes its
  cache inside subfolders, which a folder's `NOTE_WRITE` does not report.
- Moving `systemtimezone` to another component moves `kqueue` with it.
