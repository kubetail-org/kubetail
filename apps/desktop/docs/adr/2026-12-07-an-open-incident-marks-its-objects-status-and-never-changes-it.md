---
title: An open incident marks its object's status and never changes it
date: 2026-12-07
scope: frontend
status: Accepted
amended_by: [Alert at an incident's first occurrence, with no baseline](2026-12-07-alert-at-an-incidents-first-occurrence-with-no-baseline.md)
---

# An open incident marks its object's status and never changes it

## Context

The dashboard draws each object's status from the verdict and label the Local Server stores for it
([Judge each object's status in the Local Server](2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md)).
The monitor opens incidents, and Pod signals roll up to the top owner, so a crash-looping Pod's
incident sits on its Deployment. That Deployment reads `Progressing` in amber while an alert is
open on it ([#2099](https://github.com/kubetail-org/kubetail/issues/2099)). The table said
nothing of the incident, so a user who got the alert saw amber and could think it was wrong.

The two judgments answer different questions: the verdict is about the object, the incident is
about what the monitor found.

## Decision

**An open incident draws a marker beside its object's status; the verdict, its label and its
colour stay as the Local Server judged them.** `IncidentMarker` (`components/dashboard/`) is a button
holding a warning icon, named and tooltipped by the incidents' signal labels, that opens the
incident in the Incidents dialog. The objects table draws it in the status cell, and the open
object's detail beside its status pill.

The webview joins the two reads (`useObjectIncidents`, `src/lib/object-incidents.ts`): the window's
cluster's target, while monitoring is on and reaches the server the incident opened on, and its
open incidents matched to an object by the subject's API group, kind, namespace and name. A
subject is named, not identified by UID, so an object made again under the same name carries the
old one's incident until it ends.

A baseline incident raised no alert, so its marker is grey and gives way to one that did.

## Alternatives considered

- **Raise the verdict to `failing` while an incident is open.** One field would carry two
  judgments again, the status tabs would count objects by the monitor's state, and the label
  would disagree with its colour.
- **Join in the Local Server**, an incident field on each object. The objects watch would carry the
  monitor's state, and an object would change on every incident, when the webview already holds
  both reads.

## Consequences

Each status column is wider by the marker's room on every row, so an incident appearing moves
nothing. A kind with no status column draws no marker in its table. The join depends on the
attributes `kubesignals.subjectOf` gives a subject (`apiGroup`, `kind`, `namespace`, `name`); a
change there must keep them or move the join with it.

## Revisit when

A subject carries the object's UID, or an incident's subject can be an object the dashboard does
not list.
