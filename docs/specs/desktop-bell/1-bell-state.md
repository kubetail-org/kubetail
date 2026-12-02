# Step 1 — Bell state

Prerequisite: none. [The sequence's README](README.md) holds the decisions.

The sidecar serves what is new since the bell was last opened, and stores where the bell's counter stood at that moment. This step reads incidents alone.

## Design

**A new package, `internal/services/bell`, holds the state and reads its sources through one interface.** A source has two reads, both in Go alone: a Get of its bell section, which is what of it is new past a given mark, and a change notification to read it again on.

```go
// Source is one kind of item the bell lists.
type Source interface {
	// GetBellSection is what of the source is new past mark, bell_seq's last
	// when the bell was last opened; 0 before the first.
	GetBellSection(ctx context.Context, mark Position) (Section, error)
	// ListenForBellSectionChanges receives when GetBellSection may answer
	// differently, with notices coalesced, until ctx ends.
	ListenForBellSectionChanges(ctx context.Context) <-chan struct{}
}

// Section is what a source's section of the bell holds that is new.
type Section struct {
	NewSeverity Severity // "" when nothing is new
}
```

`Severity` is the package's own: `critical`, `warning`, `info`. The listener follows `monitor.Integration.ListenForTargetChanges`: a notice carries no value, and notices coalesce. `app/runtime.go` hands the service its sources by name, `map[string]bell.Source{"incidents": monitor}`; the name says which section a source fills. `bell` imports none of its sources.

**A position orders the moments a change was made visible.** It is not a time: a clock that steps back or two writes in one millisecond cannot reorder it. Every source draws its positions from one counter that never goes back, so a change made after the mark always sorts past it, whatever its source.

**The counter is a new table**, `bell_seq`, in `0001_init.sql`, one row holding the last position given. It works as `monitor_alert_seq` does, so a deleted row never frees a number. `bell` owns it and exports the SQL a source's statements embed to take a number, read the last and advance it, so a source takes each number in the transaction that makes its change visible. `app.db` has one writer, so the numbers follow the order the transactions commit.

```sql
-- bell_seq: the last position given, so a row's delete never frees one. No row
-- before the first.
CREATE TABLE bell_seq (
  id   INTEGER PRIMARY KEY CHECK (id = 1),
  last INTEGER NOT NULL
) STRICT;
```

**The monitor numbers its news.** The transaction that makes each change visible takes the next number, one per change:

| Change | Column on `incidents` |
| --- | --- |
| The incident alerts | `bell_alerted_seq` |
| An occurrence opens, once `OpenAfter` has elapsed | `bell_opened_seq`, replaced by each new occurrence |
| The newest occurrence ends `resolved`, once `ResolveAfter` has elapsed | `bell_resolved_seq`, cleared when one opens |
| A triage moves to `done` | `bell_triage_done_seq`, cleared when one is queued |

An alert takes its number after the open or the triage that raised it. A `stopped` or `stale` end and a `failed` triage are not news and take no number. An occurrence's `started_at` and `ended_at` keep their meaning, its first and last sighting. Newness never reads them.

**A manual dismissal is its own column**, `incidents.dismissed`, `0` or `1`. The transaction that moves a manual triage to `done` sets it to whether the verdict is `dismiss`; an automatic triage and a failed one leave it. So a dismissal stands through later occurrences and their automatic triages, with the triage setting on or off, until the user's next triage answers otherwise.

**A statement that changes many rows takes one number per row**, as it does for `alert_seq`, past `bell_seq`'s last, then advances `bell_seq` in the same transaction. `stmtFailStrandedTriages` and `stmtCancelAutomaticTriages` alert an incident whose automatic triage they fail only if it had not alerted, so each row that alerts now takes a `bell_alerted_seq`, and a row that had already alerted takes none. The switch-off end (`stmtStopTargetOccurrences`) ends occurrences `stopped` and numbers none. The fold numbers each open and each resolved end it commits, in the order of `sortedKeys`.

**The monitor is the first source.** `Monitor.GetBellSection` is one statement over the incidents the bell lists, by the README's table: an open counted incident is new when `bell_alerted_seq` or `bell_opened_seq` is past the mark, a counted incident that is not open when `bell_resolved_seq` is, and any counted incident when `bell_triage_done_seq` is.

**The integration says which of its targets the user sees**, so the core still never parses a key. `monitor.Integration` gains `ListShownTargetKeys(ctx) ([]string, error)`, the keys of the targets the app shows. `kubesignals` answers the clusters whose row exists and does not await deletion (`delete_requested_at` is null), the rule `IncidentsProvider` applies; `ListTargets` keeps listing a cluster awaiting deletion, and the monitor keeps its target until the next reconcile. The statement takes the shown keys as a JSON array. A target of an integration the build lacks is not shown. The notice rides `appdb.KeyIncidents`, `appdb.KeyMonitorTargets` and each integration's `ListenForTargetChanges`, which `kubesignals` fires on `appdb.KeyClusters`.

**The mark is one row of a new table**, `bell_seen`, in `0001_init.sql`, read and written by `bell` alone. Its write notifies a new key, `appdb.KeyBell`.

```sql
-- bell_seen: bell_seq's last when the bell was last opened. No row before the
-- first open.
CREATE TABLE bell_seen (
  id       INTEGER PRIMARY KEY CHECK (id = 1),
  position INTEGER NOT NULL
) STRICT;
```

**`Service.MarkSeen` raises the mark to `bell_seq`'s last in one transaction, never below the mark it replaces, and returns the mark it replaced.** A missing row reads as 0. A change that commits after it takes a later position, so it stays new. A source with no positions, as the chat service in step 3, ignores the mark.

**The read the sidecar serves is a state watch of the bell state**: a subscription, of the State family, whose kind is a value. The value is small and replaced whole. Nothing reads it once, so it has no Get.

| Surface | Name |
| --- | --- |
| Go | `bell.Service.WatchState`, a `*Stream[State]` |
| gRPC | `BellService.WatchBellState`, in a new `apps/desktop/proto/bell.proto` |
| GraphQL | `bellStateWatch` |
| Webview | `BellStateWatch`, `BellStateWatchDocument` and `useBellStateWatch`, folded with `stateWatchReducer` (step 2b) |

The watch listens to `KeyBell` and to each source before it reads, and sends the value at once and again whenever it changes. A source's failed read ends the stream with its error.

```graphql
enum BellSeverity {
  Critical
  Warning
  Info
}

"What is new since the bell was last opened."
type BellState {
  "The highest severity among the new items. Null when nothing is new."
  newSeverity: BellSeverity
}

"""
A position in a source's ordered changes: a 64-bit integer, as a decimal
string on the wire. Compare two as integers, never as strings.
"""
scalar BellPosition

type Subscription {
  "A state watch of what is new since the bell was last opened."
  bellStateWatch: BellState!
}

type Mutation {
  """
  Mark the bell seen now. Returns the mark this replaced, "0" before the first
  open: the bell's away mark.
  """
  bellSeenMark: BellPosition!
}
```

A position is an `int64` on every surface: `BellPosition` carries it as a decimal string, as `ObjectID` does an id. The mutation is the only way the webview learns a mark, so two windows and a window not yet on the watch each get the mark their own open replaced.

The gRPC value carries `new_severity` alone, `""` for none: the host draws nothing else in this step.

**The incident record gains what the bell needs to apply the same rules**: `Incident.alertedAt: Time`, null until it alerts, `Incident.bellPositions: IncidentBellPositions!`, the four positions as `BellPosition` (`alerted`, `opened`, `resolved`, `triageDone`), each null while unset, and `Incident.dismissed: Boolean!`, true while a manual triage's dismissal stands. Each is a comparable value on the Go record, so the watch's diff stays `==`. `incidentCollectionWatch` keeps its contract: its item gains three fields.

**`MonitorService.WatchOpenIncidentsState` stays until step 2a**, which moves its one consumer and removes it.

## Tasks

| Task | Status | PR |
| --- | --- | --- |
| 1. Service | Planned | — |
| 2. Record | Planned | — |
| 3. Source | Planned | — |
| 4. Serve | Planned | — |

1. **Service.** The package with `Source`, `Section` and `Severity`, the `bell_seq` and `bell_seen` tables and the counter's SQL, `KeyBell`, `MarkSeen`, `WatchState`, and its place in the runtime's build order, tested over a fake source.
2. **Record.** The four columns and the writes that number them from `bell_seq`, the bulk statements included; `incidents.dismissed` and its write; `alertedAt`, `bellPositions` and `dismissed` on the Go record and the schema; `make generate-desktop`.
3. **Source.** `Integration.ListShownTargetKeys` in the core, the fake and `kubesignals`; `Monitor.GetBellSection`, its statement and its notice, registered as `incidents`.
4. **Serve.** The proto and its server beside `monitor_server.go`, the GraphQL subscription and mutation.

## Acceptance

- The watch's first frame arrives at once: no severity on a fresh `app.db`. The first `MarkSeen` returns 0.
- A critical incident that alerts sends `Critical`; a warning one beside it leaves `Critical`; alone it sends `Warning`.
- A `baseline` incident sends nothing. An incident an automatic triage dismissed before it alerted sends nothing. An alerted incident a manual triage dismisses stops counting; one an automatic triage on its third occurrence dismisses, after an earlier `attention`, still counts.
- With the triage setting on, a manually dismissed incident's third occurrence queues an automatic triage; whatever it answers, the incident still does not count. A later manual triage answering `attention` counts it again.
- An incident that alerts and ends `resolved` before `MarkSeen` sends `Info`. One that ends `stopped` or `stale` sends none for its end.
- `MarkSeen` after an incident's last sighting and before `ResolveAfter` elapses, then the resolution: sends `Info`.
- `MarkSeen` after a seen incident's new first sighting and before `OpenAfter` elapses, then the occurrence opens: sends the incident's severity.
- A triage that ends `done` on a counted incident sends `Info`, whether the incident is open or ended. One that ends `failed` sends none for its end.
- At start, failing stranded triages and changing the triage setting alert each incident that had not alerted, each with its own number; each sends the incident's severity, and a second `MarkSeen` clears them all.
- A stranded automatic triage on an incident that had already alerted, its third occurrence's, sends nothing at start.
- Switching a target off ends its occurrences `stopped` and sends nothing for the ends.
- `MarkSeen` clears the severity on every open stream, and returns the mark it replaced. With the clock stepped back it still clears, and a change after it is still new.
- With `bell_seq` at 41, `MarkSeen` returns the old mark and stores 41. A resolution numbered 42 sends `Info`, and the next `MarkSeen` returns 41 and stores 42.
- A second `MarkSeen` with nothing new in between returns the first one's mark and sends no frame.
- The mark survives a restart.
- A target's delete, which cascades to its incidents, clears what they lit, and a later incident takes a number past theirs.
- Marking a cluster for deletion while its target and its one alerted incident still exist clears the severity at once.
- Deleting the cluster's row while its target and incident still exist keeps the severity clear until the monitor drops the target.
- The core's statement is tested over the fake integration's shown keys; `kubesignals`' `ListShownTargetKeys` is tested over a cluster marked and a cluster deleted.
- A position past 2³¹ round-trips through `bellSeenMark` and `Incident.bellPositions` unchanged.
- The gRPC stream ends cleanly at shutdown, as the alert feed does.

## When it lands

- `apps/desktop/sidecar/CLAUDE.md`'s *Small services* gains the bell: the `Source` interface, that every source numbers its changes from `bell_seq` in the transaction that makes each visible, and that `MarkSeen` returns the mark it replaced.
- `apps/desktop/sidecar/internal/agent/CLAUDE.md`'s *Monitor* section says the monitor is a source, that its statement holds the counting rule, that the transaction making a change visible takes the next `bell_seq` (one per row in a bulk statement), and that an integration lists the targets it shows.
- `apps/desktop/CLAUDE.md`'s *Host↔sidecar transport* lists the bell state among what gRPC carries.
- `apps/desktop/docs/persisted-data.md` gains `bell_seq`, `bell_seen` and the five `incidents` columns.
- `apps/desktop/docs/security-model/monitoring.md`: MON-20's note says an incident an automatic triage dismissed before it alerted also lights no dot and is not in the bell, and that an automatic dismiss never takes an alerted incident out. A new **By decision** row, with its ADR: a manual triage's `DISMISS` takes an alerted incident out of the bell, and a model misled by the cluster's text can do so; the user asked for that triage and its report stays in the Incidents dialog.
- `0001_init.sql` holds the schema change while `desktop/v0.1.0` is unshipped. If it ships first, the change is `0002` with its `shippedMigrations` line and the migration test `apps/desktop/sidecar/CLAUDE.md`'s *Persisted formats* asks for.
- `.github/ci-config/claude-md-budgets.yml` if a guide outgrows its budget.
