---
title: A window names its cluster by ID in the URL
date: 2026-12-19
scope: frontend
status: Accepted
amended_by:
  - [A collection watch frame carries its item whole](2026-12-19-a-collection-watch-frame-carries-its-item-whole.md)
---

# A window names its cluster by ID in the URL

## Context

A window named its cluster by kube context in a `kubeContext` search param, and
`useActiveKubeContext` mapped that name to a cluster record. A context name is not a record's
identity: Local-Server's discovery keys records by context name at creation, so a renamed
context gets a new record and the old one stays, no longer in the kubeconfig. A window on the
old name then moved to the default, a cluster the user had not chosen
([ADR: a window fixes its cluster and never falls back](2026-11-25-a-window-fixes-its-cluster-and-never-falls-back.md)).

The clusters watch also holds rows it cannot read: a frame naming a record it cannot decode
keeps the record's last row and marks its ID unresolved
([ADR: hold a watch's last result at the fold](2026-12-18-hold-a-watchs-last-result-at-the-fold.md)).
A default chosen from such a list could be wrong, and the window's fix would write it for good.

## Decision

**The `cluster` search param on `_app` holds the record's `ClusterID`.** `validateAppSearch`
(`src/routes/_app.tsx`) takes it as a non-empty string; `retainSearchParams` keeps it.
`useActiveCluster` (`src/lib/active-cluster.tsx`) is the one resolver.

- **A default is chosen only from a settled list**: live, with nothing unresolved
  (`ClustersProvider`'s `settled`). `defaultClusterID` (`src/lib/kube-config.tsx`) is empty
  until then. `useFixWindowCluster` writes only from a settled list, with `replace: true`: the
  default where there is no param, the default in place of an absent param, or no param where an
  absent one has no default. It never rewrites a param whose record is held.
- **The window has one standing** (`ClusterStanding`): `connecting`, `ready`, `disabled`,
  `not-from-kubeconfig`, `context-gone`, `checking`, `unreadable`, `gone`, `unsettled`,
  `none-selected` or `no-clusters`. The omnibox and the dashboard each draw a word for every
  standing.
- **A window stays on a record that is not switchable.** A disabled cluster, or one whose context
  left the kubeconfig, keeps the window; the user picks another.
- **A turn waits on `ready`**: the standing is `ready` on a live list. Send, the new-chat box,
  Retry, Ask again, Reload, Edit, the rewind dialog's confirm and the chat route's suggestions
  wait on it. Cancel and Discard never do.
- **Two IDs.** `clusterID` (with `cluster`, `cacheID` and `active`) is set once the list holds the
  record; everything that writes, subscribes or acts reads it. `scopeID` is the param, else
  `clusterID`, and `known` is `scopeID` set or the list settled; only the views that filter what
  they show read them (the chat list, the open chat's scope check, the dashboard chat tabs).
- **Old URLs need no migration.** Nothing keeps a URL across a restart. A `kubeContext` key is
  left out of the typed search and stays in the address, unread.

## Alternatives considered

- **Keep the context name and follow renames.** Discovery cannot tell a rename from a removal
  and an addition, so the window would still move to a cluster the user did not choose.
- **Choose a default from any live list.** A stale row can say a record is not the default after
  an unresolved update made it one; the fix would then write the kubeconfig's current context for
  good.
- **One ID for every reader.** The param is provisional until its record arrives, and may prove
  absent. Watches and sends on it would subscribe or file under a cluster that never exists.

## Consequences

- A window keeps its cluster through a context rename, a disable and a removal from the
  kubeconfig, and says why it waits.
- One unreadable record, even a disabled one, leaves every new window at *Choose a cluster* until
  the user picks one or the row reads again.
- `clusterID` can name a cluster no turn can start on. A new reader of it that starts a turn
  waits on `ready`.
- The ADR on fixing a window's cluster loses its one exception: a cluster leaving the kubeconfig
  no longer moves the windows on it.
