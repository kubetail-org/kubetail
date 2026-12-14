---
title: Alert at an incident's first occurrence, with no baseline
date: 2026-12-07
scope: cross-cutting
status: Accepted
---

# Alert at an incident's first occurrence, with no baseline

## Context

The monitor kept a baseline per signal. Its window opened at the signal's first judged reading
and lasted the signal's resolve-after. A failure first seen in it started `is_baseline`: it raised
no alert and queued no automatic triage. The webview drew its marker grey and labelled it *Found
when monitoring started*. The intent was to keep a cluster's existing backlog from flooding the
user when monitoring went on.

It hid what the user expected to see. A failure present when monitoring started never notified,
however long it lasted, unless it resolved and came back. A new failure in the first five
minutes after the switch went on was silenced with it. Meanwhile the notifications inbox keeps
up to 1,000 notifications and has *Mark all as read*, and the host shows at most five OS
notifications per group, then a summary, and none while a Kubetail window is focused. A backlog
becomes a list of unread rows.

The baseline cost three columns (`monitor_targets.baselines_json`, `is_baseline` on
`incidents` and `incident_occurrences`), a window in `fold.go`, a branch in the alert rule, a
GraphQL field, a marker colour and a list label.

## Decision

**There is no baseline.** The occurrence that opens an incident alerts, or, with automatic
triage on, queues its triage, whether or not the failure predates monitoring
(`ruleAtStart`, `monitor/alert.go`). With automatic triage on, the third occurrence queues another,
as before. A new UID and the switch off end the open occurrences and drop the fold's memory; they
drop nothing else.

`app.db`'s `0001_init.sql` loses `baselines_json` and both `is_baseline` columns, the GraphQL
`Incident` loses `baseline`, and the webview's incident marker always takes its incident's
severity colour.

This replaces the baseline in [ADR: detect failures without a model and triage on
request](2026-11-28-detect-failures-without-a-model-and-triage-on-request.md) (automatic triage
takes each new incident), [ADR: a target holds one UID](../../../../local-server/docs/adr/2026-11-28-a-target-holds-one-uid-and-an-incident-belongs-to-the-uid-it-opened-under.md)
and [ADR: the target switch gates detection](2026-11-28-the-target-switch-gates-detection-and-the-triage-setting-gates-unattended-runs.md)
(neither drops a baseline), [ADR: the monitor core knows no integration](../../../../local-server/docs/adr/2026-11-28-the-monitor-core-knows-no-integration.md)
(the core holds no baseline), and [ADR: an open incident marks its object's
status](2026-12-07-an-open-incident-marks-its-objects-status-and-never-changes-it.md) (no grey
marker). The rest of each holds.

## Alternatives considered

- **Keep the baseline and add a way to see it.** The incidents were already listed; what the user
  missed was the notification, and a baseline failure has none to see.
- **Shorten the window.** A shorter window still silences what predates monitoring for good, and
  still silences a new failure inside it.
- **One summary notification for what monitoring found at start.** The host's grouping already
  folds a burst past five into a summary, and the inbox clears it with one press.

## Consequences

Turning monitoring on, or a target reaching a new server, alerts on everything the cluster already
has wrong once each failure has held for its open-after. A cluster with a backlog fills the inbox.
The inbox holds 1,000 rows (`maxNotifications`) and makes room by deleting read rows first, then
the oldest unread, so a backlog that large pushes out older unread notifications.

With automatic triage on, those incidents queue triages and spend the target's 6 automatic
triages an hour (MON-5) at once. One the cap refuses fails `cap_reached` and alerts its incident
untriaged, as a cap refusal always does; a new failure in that hour is refused and alerts the same
way (`TestTheSeventhAutomaticTriageOfAnHourTakesNoRun`).

`desktop/v0.1.0` has not shipped, so the one migration is edited in place.

## Revisit when

Users report that turning monitoring on, on clusters with large backlogs, buries the alerts they
care about under ones they already knew of.
