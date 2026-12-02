# Step 2: the store, and the monitor's insert

Status: In progress

Needs: step 1 (#1931). Every host and webview name for the OS's notifications now says
`os_notification`, so `notification` alone is free for this step's rows.

## Goal

After this step, an incident that alerts also writes a notification, and the alert feed takes its
order from `notification_deliveries`. The user sees no change: the host still reads
`MonitorService`, and nothing reads the notifications yet.

The design is in [*Store*](README.md#store) and
[*Monitoring as a producer*](README.md#monitoring-as-a-producer).

## What it builds

**The schema**, in `sidecar/internal/appdb/migrations/0001_init.sql`:

- `notifications` and `notification_deliveries`, as the README's tables say, both `STRICT`.
  `severity` has its `CHECK`; `labels` and `destination` have `json_valid`; `source_type` and
  `source_id` are both set or both NULL.
- The indexes: `event_key` unique, `(created_at, id)`, a partial one on `read_at IS NULL`, and
  `(source_type, source_id)`.
- `incidents.alert_seq`, its `CHECK`, the `incidents_alerted` index and `monitor_alert_seq` go.
- The file's SHA-256 line in `appdb`'s `shippedMigrations` moves with it.

**The change bus:** `appdb.KeyNotifications`, beside `KeyIncidents`.

**The settings**, in `sidecar/internal/services/settings/notifications.go`:

| Key | Value | Default | A value Kubetail cannot use |
| --- | --- | --- | --- |
| `notifications.os.enabled` | A switch | On | Off |
| `notifications.retention_days` | An integer from 1 to 365 | 30 | 30 |

**The service**, `sidecar/internal/services/notifications`, built in `Runtime` after `settings`
and before the monitor:

- `Insert(ctx, tx, notification)`, `tx` a `*sql.Tx` as the monitor's `st.Tx()` gives one, checks
  `category`, `event_type`, the destination's `type` and every bound, then writes the row, and with
  the OS switch on its `notification_deliveries` row. An `event_key` already stored writes nothing
  and is no error. It notifies nothing: the producer does, after its commit.
- `MarkRead(ctx, id)` and `MarkAllRead(ctx)` set `read_at` where it is NULL, and notify
  `KeyNotifications`. Neither clears one.
- The sweep runs on a cadence taken as a parameter, and notifies `KeyNotifications` when it
  deleted a row.
- **`Insert` holds the cap.** After its row is written it deletes down to `maxNotifications`
  (1,000), in the same transaction: read rows first, oldest first by `created_at` then `id`, then
  unread rows the same way. A delete is no error to the producer. The cap is the service's
  parameter, so a test sets it small.
- The bounds, in bytes: `title` 256, `body` 1024, a label 256, at most 8 labels. A value over one
  is refused, never cut. None is tighter than the monitor's (`maxLabelBytes`, 256), which the
  core holds for all three labels once this step's change to it is in (*The monitor*).
- The retention sweep deletes each row whose `read_at` is more than the setting's days ago.

**The monitor** (`sidecar/internal/agent/monitor`):

- **The core bounds every label a notification carries**, since a refused insert would fail the
  fold and stop the target's monitoring. Today `withinBounds` checks the subject's alone.
  - A target's label is cut to `maxLabelBytes` at a rune boundary where the reconcile stores it,
    whatever its integration sent. `kubesignals` keeps its own cut.
  - A signal's label over `maxLabelBytes` is refused at registration (`New`), as a signal without
    its integration's prefix is.
- **Every statement that can set `alerted_at` reports the incidents it set from NULL**, and each
  gets one `notifications.Insert` in that transaction, with the values the README lists. There
  are four: an incident's insert and its join in the fold, a triage's outcome, the automatic
  triages a setting write fails, and the stranded triages a start fails. The last two set several
  rows at once. `app.db` has one writer, so reading the rows about to change and then changing
  them, in one transaction, is exact.
- **The insert follows the change, never the rule.** An incident whose `alerted_at` was already
  set gets none, whatever the outcome that reached it. So a late triage cannot make a second
  notification once retention has deleted the first and its `event_key`.
- Each path notifies `KeyNotifications` after its commit, with the keys it already names.
- `SubscribeAlertEventFeed` reads its alerts through `notification_deliveries`, and
  `Alert.alert_seq` is the row's `seq`. Its frames are otherwise what they were.
- `nextAlertSeq` and `stmtAdvanceAlertSeq` go.

## Before running it

`0001_init.sql` changes in place, so an `app.db` an earlier build made lacks the new tables and
the monitor's insert fails on it. Delete the dev profile's data and state together
(`make clean-desktop-data`): a fresh `app.db` gives `seq` from 1 again, and a
`<state>/alerts.json` left behind would hide every alert up to the number it holds.

## What it leaves alone

- `proto/`, the GraphQL schema, the host and the webview.
- The alert rule (`alert.go`).
- `WatchOpenIncidentsState`.

## Acceptance cases

Each is a test, named for what it holds.

- An incident that alerts adds one notification and one delivery, in the transaction that sets
  `alerted_at`: a fold that fails adds neither.
- An incident whose subject and target labels are each 256 bytes commits, and so does its
  notification (`TestAnIncidentAtTheMonitorsBoundsCommitsWithItsNotification`).
- A fake integration that lists a target with a 300-byte label has it stored cut to 256, and an
  incident on it alerts and commits with its notification
  (`TestATargetLabelOverTheBoundIsCutWhereItIsStored`).
- A registration whose signal label is over 256 bytes is refused.
- A triage's outcome that alerts adds one notification, and one for an incident already alerted
  adds none.
- A setting write that fails three queued automatic triages adds three notifications in its
  transaction, and so does a start that finds three stranded.
- An incident alerted, read and swept, then reached by a late triage outcome, gets no second
  notification.
- The same event inserted twice adds one row.
- A baseline incident and a dismissed automatic triage add none.
- With `notifications.os.enabled` off, an insert adds the notification and no delivery, and the
  alert feed sends nothing for it.
- A deleted notification's `seq` is never given again.
- A delivery goes with its notification.
- A 40-day-old notification read today is kept by the sweep; one read 31 days ago is deleted; an
  unread one of any age is kept.
- With the cap at 3 and 3 read rows stored, an insert leaves the new row and the 2 newest read
  ones. With 3 unread stored, it leaves the new row and the 2 newest unread.
- Rows that share a `created_at`, as one transaction's can, go lowest `id` first: the same rows
  are deleted on every run.
- The table holds the cap the moment the insert's transaction commits, with no sweep run
  (`TestTheTableNeverHoldsMoreThanTheCap`).
- A transaction that alerts three incidents at the cap leaves the cap's count.
- A row the cap deletes takes its delivery with it.
- `MarkAllRead` leaves a notification that commits after it unread.
- A `category`, an `event_type` or a destination `type` the service lacks is refused, and so is a
  value over a bound.
- The alert feed sends the alerts it sent before, in the same order, across a restart.
- The tables hold what their checks allow (`TestTheNotificationTablesHoldWhatTheirChecksAllow`).

## Checks

```sh
make lint-desktop-sidecar vet-desktop-sidecar test-desktop-sidecar
make cover-desktop
```

## When it lands

- `apps/desktop/docs/persisted-data.md`: a row for the two tables; the *Monitor targets and
  incidents* row loses `alert_seq` and `monitor_alert_seq`; the *Single-value settings* row gains
  the two keys.
- `sidecar/CLAUDE.md`: a *Notifications* entry under *Small services*.
- `sidecar/internal/agent/CLAUDE.md`: the monitor's alert bullet names the insert, and the
  `check` bullet the target's and the signal's label.
- `apps/desktop/docs/security-model/monitoring.md`: MON-11 covers the three labels and cites the
  new tests.
