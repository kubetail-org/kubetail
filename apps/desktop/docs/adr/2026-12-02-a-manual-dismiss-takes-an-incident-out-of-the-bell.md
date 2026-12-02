---
title: Take an incident out of the bell when the user's triage answers dismiss
date: 2026-12-02
scope: sidecar
status: Accepted
---

# Take an incident out of the bell when the user's triage answers dismiss

## Context

The bell counts what needs the user's attention: an incident counts once it has alerted. A triage
reads the incident's cluster and answers `DISMISS` or attention. An automatic triage runs before
the incident alerts, so its `DISMISS` keeps the incident from alerting and from the bell (MON-20).
A triage the user asks for runs on an incident that has, as a rule, already alerted, and its answer
had nowhere to go but the report.

## Decision

A manual triage that ends done sets `incidents.dismissed` to whether it answered `DISMISS`; an
automatic one leaves it alone (`finishTriage` in `internal/agent/monitor/store.go`). The bell's
counting statement (`stmtSelectBellSection`) leaves a dismissed incident out. The user's next manual
triage that answers otherwise puts it back.

## Alternatives considered

- **Count every alerted incident until it resolves.** The user asked for the triage to learn
  whether to care; leaving a dismissed incident in the bell makes the answer something they must
  act on twice.
- **Let an automatic `DISMISS` also take an alerted incident out.** An automatic triage runs
  unasked, so a model misled by the cluster's text could empty the bell of real incidents with no
  press by the user.

## Consequences

A model misled by the cluster's text can take an incident out of the bell, but only on a triage the
user asked for. Its report stays in the Incidents dialog, where the incident is still listed. This
is a **By decision** row of `docs/security-model/monitoring.md`.

## Revisit when

A triage runs unasked on an incident that has already alerted.
