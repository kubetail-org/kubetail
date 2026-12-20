---
title: Draw a window's first times in the last timestamp settings seen
date: 2026-12-20
scope: frontend
status: Accepted
---

# Draw a window's first times in the last timestamp settings seen

## Context

Local-Server keeps the time zone, timestamp format and precision, so the agent writes times in
the user's style too. A window learns them from `timestampSettingsStateWatch`, held once by
`TimestampSettingsProvider` in `src/lib/timestamp-settings.tsx`. Its subscription starts in a
passive effect, and a child's effects run before its parent's, so a log tail or the
notifications can open and draw before the first frame arrives. Those times were drawn in the
defaults (UTC, ISO 8601, three digits), then redrawn in the user's style: the times flashed and
the log viewer measured its Timestamp column twice.

## Decision

The provider keeps the last frame's three values in `localStorage` under
`kubetail:timestamp-settings`, and reads them once, synchronously, when it mounts. Until the
watch's first frame, the style is built from the cached values; after it, from the watch alone,
so a refused replay draws the defaults as any watch's does. Every
frame rewrites the cache. The zone is cached as the setting holds it, so `system` resolves to the
machine's zone at each start. The watch's own value, which Settings draws, is never the cache's.

## Alternatives considered

- **Hold time-carrying views until the first frame, with a bound.** Every cold start waits on a
  round-trip, the window draws blank meanwhile, and a stalled watch still ends in the defaults,
  later.
- **Read the settings once in the startup gate (`components/shell/ready-gate.tsx`).** Every cold
  start waits on the read, for every user, to fix what only a user with non-default settings sees.
- **Mirror the settings into `desktop/settings.json`, as the theme is.** The host would hold a
  second copy of Local-Server's settings, with its own format, versioning and write path, for a
  value a disposable cache serves as well.

## Consequences

- A window's first times are drawn in the user's style unless a setting changed while no window
  was open, or no window has yet seen a frame. Then they draw once in the cached style or the
  defaults, and redraw at the first frame.
- Each window keeps its own watch, so the cache needs no cross-window sync: it only seeds a start.
- The cache's reader takes the zones, formats and precisions Local-Server takes. A change to
  what Local-Server takes is made there too, or a cached value naming it reads as no cache.
