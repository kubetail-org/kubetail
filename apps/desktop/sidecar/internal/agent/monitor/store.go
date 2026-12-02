// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlstmt"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/bell"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
)

const (
	// keepOccurrences is how many of an incident's newest occurrences it keeps.
	keepOccurrences = 100
	// keepIncidents is how long an incident that is not open is kept past its
	// last sighting.
	keepIncidents = 30 * 24 * time.Hour
	// keepAlerts is how many of the newest alerts the alert feed retains.
	keepAlerts = 100
)

// ErrNoTarget is a target id that names no target, or one whose integration the
// build lacks.
var ErrNoTarget = errors.New("monitor: no such target")

// errDiscarded is a fold whose target moved under its reading: switched,
// switched off or deleted. Nothing it would have written is.
var errDiscarded = errors.New("monitor: the target moved under the reading")

type stmtID int

const (
	stmtSelectTargetsOf stmtID = iota
	stmtInsertTarget
	stmtRelabelTarget
	stmtDeleteTarget
	stmtSelectMonitoredTargets
	stmtSelectTargetState
	stmtSelectOpenOccurrences
	stmtSelectRecentIncidents
	stmtClaimFold
	stmtSetTargetUID
	stmtSetUnknownSignals
	stmtSetBaselines
	stmtInsertIncident
	stmtJoinIncident
	stmtAdvanceAlertSeq
	stmtTakeBellSeq
	stmtRaiseBellSeq
	stmtInsertOccurrence
	stmtTrimOccurrences
	stmtEndOccurrence
	stmtSetIncidentEnded
	stmtSetIncidentsSeen
	stmtSelectServedTarget
	stmtSetTargetEnabled
	stmtStopTargetOccurrences
	stmtDeleteOldIncidents
	stmtSelectServedTargets
	stmtSelectServedIncidents
	stmtSelectOpenIncidentsState
	stmtSelectServedOccurrences
	stmtSelectServedAlerts
	stmtSelectServedIncident
	stmtSelectTriageSubject
	stmtQueueTriage
	stmtSelectTargetMoved
	stmtAdmitTriage
	stmtSelectHeldTriage
	stmtFinishTriage
	stmtFailStrandedTriages
	stmtTrimTriageStarts
	stmtCountTriageStarts
	stmtInsertTriageStart
	stmtSelectIncidentAtStart
	stmtSelectTriageModel
	stmtUpsertTriageModel
	stmtCancelAutomaticTriages
	stmtSelectBellSection
	numStmts int = iota
)

var statements = []sqlstmt.Statement{
	stmtSelectTargetsOf: sqlstmt.OnWriter(`SELECT id, key, label FROM monitor_targets WHERE integration = ?`),
	stmtInsertTarget: sqlstmt.OnWriter(`INSERT INTO monitor_targets (id, integration, key, label, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?)`),
	stmtRelabelTarget: sqlstmt.OnWriter(`UPDATE monitor_targets SET label = ?, updated_at = ? WHERE id = ?`),
	// The cascade takes the target's incidents and their occurrences.
	stmtDeleteTarget:           sqlstmt.OnWriter(`DELETE FROM monitor_targets WHERE id = ?`),
	stmtSelectMonitoredTargets: sqlstmt.OnReader(`SELECT id, integration, key, label, generation FROM monitor_targets WHERE enabled = 1`),

	stmtSelectTargetState: sqlstmt.OnReader(`SELECT current_uid, unknown_signals, baselines, last_read_at IS NOT NULL FROM monitor_targets WHERE id = ?`),
	stmtSelectOpenOccurrences: sqlstmt.OnReader(`SELECT o.id, o.incident_id, o.started_at, i.target_uid, i.signal, i.subject_key, i.last_seen_at, i.occurrence_count
	FROM incidents i JOIN incident_occurrences o ON o.incident_id = i.id AND o.ended_at IS NULL
	WHERE i.target_id = ?`),
	// Oldest first, so the newest incident of each key is the one kept.
	stmtSelectRecentIncidents: sqlstmt.OnReader(`SELECT i.id, i.target_uid, i.signal, i.subject_key, i.occurrence_count,
	  (SELECT o.ended_at FROM incident_occurrences o WHERE o.incident_id = i.id ORDER BY o.number DESC LIMIT 1)
	FROM incidents i WHERE i.target_id = ? AND i.last_seen_at >= ? ORDER BY i.rowid`),

	// A fold commits only under the generation its reading started under, while
	// the target is enabled: no row is a fold to discard.
	stmtClaimFold: sqlstmt.OnWriter(`UPDATE monitor_targets SET last_read_at = ?
	WHERE id = ? AND generation = ? AND enabled = 1`),
	stmtSetTargetUID:      sqlstmt.OnWriter(`UPDATE monitor_targets SET current_uid = ? WHERE id = ?`),
	stmtSetUnknownSignals: sqlstmt.OnWriter(`UPDATE monitor_targets SET unknown_signals = ? WHERE id = ?`),
	stmtSetBaselines:      sqlstmt.OnWriter(`UPDATE monitor_targets SET baselines = ? WHERE id = ?`),
	// An alert takes a number past monitor_alert_seq's last, which
	// stmtAdvanceAlertSeq then raises to the highest given. app.db has one writer connection, so the
	// numbers follow the order the transactions commit, whatever their clocks say.
	// The occurrence's open and the alert it raises each take a bell position.
	stmtInsertIncident: sqlstmt.OnWriter(`INSERT INTO incidents (id, target_id, target_uid, subject_key, subject_label,
	  subject_attributes, signal, signal_label, severity, first_seen_at, last_seen_at, occurrence_count, baseline, alerted_at, alert_seq,
	  bell_alerted_seq, bell_opened_seq)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, CASE WHEN ? IS NOT NULL THEN ` + nextAlertSeq + ` END, ?, ?)`),
	// An ordinary occurrence clears baseline for good and raises the incident's one
	// alert, if it has none; a baseline one passes NULL and changes neither. Its
	// open replaces the last one's bell position and clears its resolution's.
	stmtJoinIncident: sqlstmt.OnWriter(`UPDATE incidents SET occurrence_count = ?, last_seen_at = ?, baseline = baseline AND ?,
	  alert_seq = CASE WHEN alerted_at IS NULL AND ? IS NOT NULL THEN ` + nextAlertSeq + ` ELSE alert_seq END,
	  bell_alerted_seq = coalesce(?, bell_alerted_seq),
	  bell_opened_seq = ?, bell_resolved_seq = NULL,
	  alerted_at = coalesce(alerted_at, ?) WHERE id = ?`),
	stmtAdvanceAlertSeq: sqlstmt.OnWriter(`INSERT INTO monitor_alert_seq (id, last)
	SELECT 1, max(alert_seq) FROM incidents WHERE alert_seq IS NOT NULL HAVING count(*) > 0
	ON CONFLICT (id) DO UPDATE SET last = max(last, excluded.last)`),
	stmtTakeBellSeq: sqlstmt.OnWriter(bell.TakeSeqSQL),
	// Run after a bulk statement, which numbers each alert it raises past
	// bell_seq's last: raises it to the highest given.
	stmtRaiseBellSeq: sqlstmt.OnWriter(bell.RaiseSeqSQL(`(SELECT max(bell_alerted_seq) FROM incidents)`)),
	stmtInsertOccurrence: sqlstmt.OnWriter(`INSERT INTO incident_occurrences (id, incident_id, number, started_at, detail, baseline)
	VALUES (?, ?, ?, ?, ?, ?)`),
	stmtTrimOccurrences: sqlstmt.OnWriter(`DELETE FROM incident_occurrences WHERE incident_id = ? AND number <= ?`),
	stmtEndOccurrence: sqlstmt.OnWriter(`UPDATE incident_occurrences SET ended_at = ?, end_reason = ?
	WHERE id = ? AND ended_at IS NULL`),
	// The second ? is the resolution's bell position, NULL for an end that saw no
	// recovery.
	stmtSetIncidentEnded: sqlstmt.OnWriter(`UPDATE incidents SET last_seen_at = ?,
	  bell_resolved_seq = coalesce(?, bell_resolved_seq) WHERE id = ?`),
	stmtSetIncidentsSeen: sqlstmt.OnWriter(`UPDATE incidents SET last_seen_at = ? WHERE id IN (SELECT value FROM json_each(?))`),

	stmtSelectServedTarget: sqlstmt.OnWriter(`SELECT ` + servedTargetColumns + ` FROM monitor_targets
	WHERE id = ? AND integration IN (SELECT value FROM json_each(?))`),
	stmtSetTargetEnabled: sqlstmt.OnWriter(`UPDATE monitor_targets SET enabled = ?, generation = generation + 1, updated_at = ?
	WHERE id = ?`),
	// Each at its last sighting, never before its start.
	stmtStopTargetOccurrences: sqlstmt.OnWriter(`UPDATE incident_occurrences
	SET ended_at = max(started_at, (SELECT i.last_seen_at FROM incidents i WHERE i.id = incident_id)), end_reason = 'stopped'
	WHERE ended_at IS NULL AND incident_id IN (SELECT id FROM incidents WHERE target_id = ?)`),
	stmtDeleteOldIncidents: sqlstmt.OnWriter(`DELETE FROM incidents WHERE last_seen_at < ?
	AND NOT EXISTS (SELECT 1 FROM incident_occurrences o WHERE o.incident_id = incidents.id AND o.ended_at IS NULL)`),

	// The served reads hold the targets of the integrations the build registers,
	// and what is under them: the ? is their names, as a JSON array.
	stmtSelectServedTargets: sqlstmt.OnReader(`SELECT ` + servedTargetColumns + ` FROM monitor_targets
	WHERE integration IN (SELECT value FROM json_each(?))`),
	stmtSelectServedIncidents: sqlstmt.OnReader(servedIncidentsQuery),
	stmtSelectOpenIncidentsState: sqlstmt.OnReader(`SELECT count(*), coalesce(max(` + severityRank + `), 0)
	FROM incidents i
	JOIN monitor_targets t ON t.id = i.target_id
	JOIN incident_occurrences o ON o.incident_id = i.id AND o.number = i.occurrence_count
	WHERE t.integration IN (SELECT value FROM json_each(?)) AND o.end_reason IS NULL AND NOT i.baseline`),
	stmtSelectServedOccurrences: sqlstmt.OnReader(`SELECT o.id, o.number, o.started_at, o.ended_at, o.end_reason, o.detail
	FROM incident_occurrences o
	JOIN incidents i ON i.id = o.incident_id
	JOIN monitor_targets t ON t.id = i.target_id
	WHERE o.incident_id = ? AND t.integration IN (SELECT value FROM json_each(?))
	ORDER BY o.number DESC`),
	// The newest keepAlerts by commit order, oldest first.
	stmtSelectServedAlerts: sqlstmt.OnReader(`SELECT * FROM (
	  SELECT i.id, i.target_id, t.integration, t.key, t.label, i.subject_label, i.signal_label, i.severity, i.alerted_at, i.alert_seq
	  FROM incidents i
	  JOIN monitor_targets t ON t.id = i.target_id
	  WHERE i.alert_seq IS NOT NULL AND t.integration IN (SELECT value FROM json_each(?))
	  ORDER BY i.alert_seq DESC
	  LIMIT ` + strconv.Itoa(keepAlerts) + `
	) ORDER BY alert_seq`),
	// On the writer, so the mutation answers what its own commit wrote.
	stmtSelectServedIncident: sqlstmt.OnWriter(servedIncidentsQuery + ` AND i.id = ?`),

	// What a triage's run is handed and checked against, read in the transaction
	// that queues it: the newest occurrence's detail is the one numbered highest.
	stmtSelectTriageSubject: sqlstmt.OnWriter(`SELECT t.id, t.integration, t.key, t.label, t.generation, coalesce(t.current_uid, ''),
	  i.target_uid, i.triage_state, i.subject_label, i.subject_attributes, i.signal_label, i.first_seen_at, i.occurrence_count,
	  coalesce((SELECT o.detail FROM incident_occurrences o WHERE o.incident_id = i.id ORDER BY o.number DESC LIMIT 1), '{}')
	FROM incidents i JOIN monitor_targets t ON t.id = i.target_id
	WHERE i.id = ? AND t.integration IN (SELECT value FROM json_each(?))`),
	// A new request clears the last triage's link, verdict and error, so the row
	// describes the request alone.
	stmtQueueTriage: sqlstmt.OnWriter(`UPDATE incidents SET triage_state = 'queued', triage_request_id = ?, triage_trigger = ?,
	  triage_run_id = NULL, triage_verdict = NULL, triage_error = NULL, bell_triage_done_seq = NULL WHERE id = ?`),
	// The admit, run on the run's own transaction: it links the run only while the
	// incident holds the request and the target is on under the request's generation.
	// Whether the incident's target reads another server than the incident opened on.
	stmtSelectTargetMoved: sqlstmt.OnWriter(`SELECT EXISTS (SELECT 1 FROM incidents i JOIN monitor_targets t ON t.id = i.target_id
	WHERE i.id = ? AND coalesce(t.current_uid, '') != i.target_uid)`),
	stmtAdmitTriage: sqlstmt.OnWriter(`UPDATE incidents SET triage_run_id = ?
	WHERE id = ? AND triage_request_id = ?
	  AND EXISTS (SELECT 1 FROM monitor_targets t WHERE t.id = incidents.target_id AND t.enabled = 1 AND t.generation = ?)`),
	// The cap's three, on the admit's transaction: what is left past the hour goes,
	// the target's rows are counted, and the start that passes is added.
	stmtTrimTriageStarts:  sqlstmt.OnWriter(`DELETE FROM monitor_triage_starts WHERE target_id = ? AND started_at <= ?`),
	stmtCountTriageStarts: sqlstmt.OnWriter(`SELECT count(*) FROM monitor_triage_starts WHERE target_id = ?`),
	stmtInsertTriageStart: sqlstmt.OnWriter(`INSERT INTO monitor_triage_starts (target_id, started_at) VALUES (?, ?)`),
	// An outcome that alerts passes its time and its bell position, and one that
	// does not NULL, which leaves alerted_at as it is. A done one passes its bell
	// position, and a manual done one whether it dismisses; NULL leaves dismissed.
	// No row when the incident no longer holds the request.
	stmtSelectHeldTriage: sqlstmt.OnWriter(`SELECT alerted_at IS NULL FROM incidents WHERE id = ? AND triage_request_id = ?`),
	stmtFinishTriage: sqlstmt.OnWriter(`UPDATE incidents SET triage_state = ?, triage_request_id = NULL, triage_verdict = ?, triage_error = ?,
	  alert_seq = CASE WHEN alerted_at IS NULL AND ? IS NOT NULL THEN ` + nextAlertSeq + ` ELSE alert_seq END,
	  bell_alerted_seq = coalesce(bell_alerted_seq, ?), alerted_at = coalesce(alerted_at, ?),
	  bell_triage_done_seq = ?, dismissed = coalesce(?, dismissed)
	WHERE id = ? AND triage_request_id = ?`),
	// A stranded automatic triage alerts, as triageOutcome.alerts has any failed
	// automatic one do, each taking its own number past monitor_alert_seq, and
	// each row that alerts now its own bell position past bell_seq's last.
	stmtFailStrandedTriages: sqlstmt.OnWriter(`UPDATE incidents SET triage_state = 'failed', triage_request_id = NULL,
	  triage_error = '` + string(TriageCodeInterrupted) + `',
	  alert_seq = CASE WHEN triage_trigger = 'automatic' AND alerted_at IS NULL THEN n.seq ELSE alert_seq END,
	  bell_alerted_seq = CASE WHEN triage_trigger = 'automatic' AND alerted_at IS NULL THEN n.bell_seq ELSE bell_alerted_seq END,
	  alerted_at = CASE WHEN triage_trigger = 'automatic' THEN coalesce(alerted_at, ?) ELSE alerted_at END
	FROM (SELECT id, ` + lastAlertSeq + ` + row_number() OVER (ORDER BY id) AS seq,
	  ` + bell.LastSeqSQL + ` + sum(triage_trigger = 'automatic' AND alerted_at IS NULL) OVER (ORDER BY id) AS bell_seq
	  FROM incidents WHERE triage_state = 'queued') AS n
	WHERE incidents.id = n.id`),
	// What the alert rule reads of the incident an occurrence joins: whether it is
	// still baseline, and who asked for its queued triage, '' for none.
	stmtSelectIncidentAtStart: sqlstmt.OnWriter(`SELECT baseline, CASE WHEN triage_state = 'queued' THEN triage_trigger ELSE '' END,
	  alerted_at IS NULL
	FROM incidents WHERE id = ?`),

	// The triage setting, read by the watch and inside a fold's transaction.
	stmtSelectTriageModel: sqlstmt.OnBoth(settings.SelectMonitoringTriageModel),
	stmtUpsertTriageModel: sqlstmt.OnWriter(settings.UpsertMonitoringTriageModel),
	// A run not yet inserted has no link: queueing clears the last one's. Each
	// fails, and a failed automatic triage alerts (triageOutcome.alerts).
	stmtCancelAutomaticTriages: sqlstmt.OnWriter(`UPDATE incidents SET triage_state = 'failed', triage_request_id = NULL,
	  triage_error = '` + string(TriageCodeSettingChanged) + `',
	  alert_seq = coalesce(alert_seq, n.seq), bell_alerted_seq = coalesce(bell_alerted_seq, n.bell_seq),
	  alerted_at = coalesce(alerted_at, ?)
	FROM (SELECT id, ` + lastAlertSeq + ` + row_number() OVER (ORDER BY id) AS seq,
	  ` + bell.LastSeqSQL + ` + sum(alerted_at IS NULL) OVER (ORDER BY id) AS bell_seq FROM incidents
	  WHERE triage_state = 'queued' AND triage_trigger = 'automatic' AND triage_run_id IS NULL) AS n
	WHERE incidents.id = n.id`),

	// The bell's counting rule: an incident counts once it has alerted, until a
	// manual triage dismisses it, on a target its integration shows. Each is new
	// as the bell's table says, past ?1; ?2 is the shown targets, as a JSON array
	// of [integration, key] pairs, listed once so the incidents are read by target.
	stmtSelectBellSection: sqlstmt.OnReader(`SELECT coalesce(max(CASE
	    WHEN o.end_reason IS NULL AND (i.bell_alerted_seq > ?1 OR i.bell_opened_seq > ?1) THEN ` + severityRank + `
	    WHEN i.bell_resolved_seq > ?1 OR i.bell_triage_done_seq > ?1 THEN 1
	    ELSE 0 END), 0)
	FROM incidents i
	JOIN incident_occurrences o ON o.incident_id = i.id AND o.number = i.occurrence_count
	WHERE i.alerted_at IS NOT NULL AND NOT i.dismissed
	  AND i.target_id IN (SELECT t.id FROM json_each(?2) s
	    JOIN monitor_targets t ON t.integration = s.value ->> 0 AND t.key = s.value ->> 1)`),
}

// lastAlertSeq is the last alert_seq given; nextAlertSeq is the one the next
// alert takes. A statement that alerts several rows numbers them past the last.
const (
	lastAlertSeq = `(SELECT coalesce(max(last), 0) FROM monitor_alert_seq)`
	nextAlertSeq = `(` + lastAlertSeq + ` + 1)`
	// severityRank is i.severity's index in severitiesByRank.
	severityRank = `CASE i.severity WHEN 'info' THEN 1 WHEN 'warning' THEN 2 WHEN 'critical' THEN 3 ELSE 0 END`
)

// servedIncidentsQuery is each served incident with its newest occurrence, which
// says whether it is open: the one numbered its occurrence_count. Its triage's run
// gives the report and the model. The ? is the integrations' names, as a JSON array.
const servedIncidentsQuery = `SELECT i.id, i.target_id, i.target_uid, i.subject_label, i.subject_attributes,
	  i.signal, i.signal_label, i.severity, i.first_seen_at, i.last_seen_at, i.occurrence_count, o.started_at, o.end_reason, i.baseline,
	  i.alerted_at, coalesce(i.bell_alerted_seq, 0), coalesce(i.bell_opened_seq, 0), coalesce(i.bell_resolved_seq, 0),
	  coalesce(i.bell_triage_done_seq, 0), i.dismissed,
	  i.triage_state, coalesce(i.triage_verdict, ''), coalesce(i.triage_error, ''),
	  coalesce(r.result, ''), coalesce(r.provider, ''), coalesce(r.model, ''), coalesce(r.effort, '')
	FROM incidents i
	JOIN monitor_targets t ON t.id = i.target_id
	JOIN incident_occurrences o ON o.incident_id = i.id AND o.number = i.occurrence_count
	LEFT JOIN agent_runs r ON r.id = i.triage_run_id
	WHERE t.integration IN (SELECT value FROM json_each(?))`

// servedTargetColumns is what storedTarget scans, in its order.
const servedTargetColumns = `id, integration, key, label, enabled, coalesce(current_uid, ''), unknown_signals, last_read_at IS NOT NULL`

type stmts = sqlstmt.Stmts[stmtID]

// store is the monitor's tables in app.db.
type store struct {
	db    *appdb.DB
	set   *sqlstmt.Set[stmtID]
	clock func() time.Time
	// integrations is the names of the integrations the build registers, as a
	// JSON array: the served reads hold their targets alone.
	integrations string
}

// targetRow is a monitored target as the loop reads it. The id, the switch and
// the UID are the core's; an integration sees the key and the label alone.
type targetRow struct {
	id, integration, key, label string
	generation                  int64
}

func openStore(db *appdb.DB, clock func() time.Time, integrations []string) (*store, error) {
	set, err := sqlstmt.Prepare[stmtID](context.Background(), db.Write.DB, db.Read.DB, statements)
	if err != nil {
		return nil, fmt.Errorf("prepare monitor statements: %w", err)
	}
	names, _ := json.Marshal(integrations) // a slice of strings always marshals
	return &store{db: db, set: set, clock: clock, integrations: string(names)}, nil
}

func (s *store) close() error { return s.set.Close() }

// reconcile makes integration's rows the targets listed: a row for each new key,
// enabled; a label that changed; and no row for a key listed no more, which
// takes its incidents. It notifies KeyMonitorTargets after a commit that changed
// anything.
func (s *store) reconcile(ctx context.Context, integration string, listed []Target) error {
	at := s.clock().UnixMilli()
	changed, deleted := false, false
	err := s.set.InTx(ctx, func(st stmts) error {
		changed, deleted = false, false
		held, err := targetsOf(ctx, st, integration)
		if err != nil {
			return err
		}
		listedKeys := map[string]bool{}
		for _, t := range listed {
			// A key listed twice is one target, its first label.
			if listedKeys[t.Key] {
				continue
			}
			listedKeys[t.Key] = true
			row, ok := held[t.Key]
			delete(held, t.Key)
			switch {
			case !ok:
				_, err = st.Exec(ctx, stmtInsertTarget, appdb.NewID(), integration, t.Key, t.Label, at, at)
			case row.label != t.Label:
				_, err = st.Exec(ctx, stmtRelabelTarget, t.Label, at, row.id)
			default:
				continue
			}
			if err != nil {
				return fmt.Errorf("write target: %w", err)
			}
			changed = true
		}
		for _, row := range held {
			if _, err := st.Exec(ctx, stmtDeleteTarget, row.id); err != nil {
				return fmt.Errorf("delete target: %w", err)
			}
			changed, deleted = true, true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if changed {
		s.db.Notify(appdb.KeyMonitorTargets)
	}
	// A target's delete cascades to its incidents.
	if deleted {
		s.db.Notify(appdb.KeyIncidents)
	}
	return nil
}

// targetsOf is integration's rows by key.
func targetsOf(ctx context.Context, st stmts, integration string) (map[string]targetRow, error) {
	rows, err := st.Query(ctx, stmtSelectTargetsOf, integration)
	if err != nil {
		return nil, fmt.Errorf("read targets: %w", err)
	}
	defer rows.Close()
	held := map[string]targetRow{}
	for rows.Next() {
		var r targetRow
		if err := rows.Scan(&r.id, &r.key, &r.label); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return nil, fmt.Errorf("read targets: %w", err)
		}
		held[r.key] = r
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return nil, fmt.Errorf("read targets: %w", err)
	}
	return held, nil
}

// monitored is every enabled target, of every integration.
func (s *store) monitored(ctx context.Context) ([]targetRow, error) {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectMonitoredTargets)
	if err != nil {
		return nil, fmt.Errorf("read monitored targets: %w", err)
	}
	defer rows.Close()
	var out []targetRow
	for rows.Next() {
		var r targetRow
		if err := rows.Scan(&r.id, &r.integration, &r.key, &r.label, &r.generation); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return nil, fmt.Errorf("read monitored targets: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return nil, fmt.Errorf("read monitored targets: %w", err)
	}
	return out, nil
}

// seed is a target's state as app.db holds it, for its first fold since the
// monitor started or since its memory was dropped: a pair for each open
// occurrence, first seen at its start and last seen when its incident was, and
// the incidents a new occurrence could join. ErrNoTarget for a target gone.
func (s *store) seed(ctx context.Context, targetID string, now time.Time) (targetState, error) {
	state := targetState{pairs: map[pairKey]pair{}, incidents: map[incidentKey]incidentRef{}}
	var uid sql.NullString
	var unknown, baselines string
	err := s.set.Stmts().QueryRow(ctx, stmtSelectTargetState, targetID).Scan(&uid, &unknown, &baselines, &state.read)
	if errors.Is(err, sql.ErrNoRows) {
		return targetState{}, ErrNoTarget
	}
	if err != nil {
		return targetState{}, fmt.Errorf("read target state: %w", err)
	}
	state.uid = uid.String
	if err := json.Unmarshal([]byte(unknown), &state.unknown); err != nil {
		return targetState{}, fmt.Errorf("read unknown signals: %w", err)
	}
	if state.baselines, err = decodeBaselines(baselines); err != nil {
		return targetState{}, err
	}

	if err := s.seedIncidents(ctx, &state, targetID, now); err != nil {
		return targetState{}, err
	}
	// Last, so an open occurrence's incident is the one its key holds.
	if err := s.seedOpenOccurrences(ctx, &state, targetID); err != nil {
		return targetState{}, err
	}
	return state, nil
}

// seedIncidents gives state the target's incidents last seen within recentFor
// of now.
func (s *store) seedIncidents(ctx context.Context, state *targetState, targetID string, now time.Time) error {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectRecentIncidents, targetID, now.Add(-recentFor).UnixMilli())
	if err != nil {
		return fmt.Errorf("read recent incidents: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key incidentKey
		var ref incidentRef
		var endedAt sql.NullInt64
		if err := rows.Scan(&ref.id, &key.uid, &key.signal, &key.subject, &ref.count, &endedAt); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return fmt.Errorf("read recent incidents: %w", err)
		}
		if endedAt.Valid {
			ref.endedAt = fromMillis(endedAt.Int64)
		}
		state.incidents[key] = ref
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return fmt.Errorf("read recent incidents: %w", err)
	}
	return nil
}

// seedOpenOccurrences gives state a pair for each of the target's open
// occurrences, and its incident.
func (s *store) seedOpenOccurrences(ctx context.Context, state *targetState, targetID string) error {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectOpenOccurrences, targetID)
	if err != nil {
		return fmt.Errorf("read open occurrences: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var o occurrence
		var startedAt, lastSeen int64
		var count int
		if err := rows.Scan(&o.id, &o.incidentID, &startedAt, &o.incident.uid, &o.incident.signal, &o.incident.subject, &lastSeen, &count); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return fmt.Errorf("read open occurrences: %w", err)
		}
		state.incidents[o.incident] = incidentRef{id: o.incidentID, count: count}
		// Under another UID only after a crash between a UID's write and its
		// stops; the reading that names the stored UID never sees such a pair.
		state.pairs[pairKey{o.incident.signal, o.incident.subject}] = pair{
			firstSeen: fromMillis(startedAt), lastSeen: fromMillis(lastSeen), open: &o,
		}
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return fmt.Errorf("read open occurrences: %w", err)
	}
	return nil
}

// decodeBaselines is monitor_targets.baselines, each signal's time in ms.
func decodeBaselines(stored string) (map[string]time.Time, error) {
	var ms map[string]int64
	if err := json.Unmarshal([]byte(stored), &ms); err != nil {
		return nil, fmt.Errorf("read baselines: %w", err)
	}
	out := make(map[string]time.Time, len(ms))
	for name, at := range ms {
		out[name] = fromMillis(at)
	}
	return out, nil
}

// encodeBaselines is baselines as monitor_targets.baselines holds them.
func encodeBaselines(baselines map[string]time.Time) string {
	ms := make(map[string]int64, len(baselines))
	for name, at := range baselines {
		ms[name] = at.UnixMilli()
	}
	b, _ := json.Marshal(ms) // a map of numbers always marshals
	return string(b)
}

// commit writes one fold's changes in one transaction, under the generation its
// reading started under: errDiscarded for a target switched or gone since. With
// the triage setting on and an integration that can triage, a start may queue an
// automatic triage, which it answers for the caller to hand to the queue. It
// notifies after the commit, each key whose served rows moved.
func (s *store) commit(ctx context.Context, targetID string, generation int64, ch changes, now time.Time, canTriage bool) ([]triageRequest, error) {
	var queued []triageRequest
	err := s.set.InTx(ctx, func(st stmts) error {
		res, err := st.Exec(ctx, stmtClaimFold, now.UnixMilli(), targetID, generation)
		if err != nil {
			return fmt.Errorf("claim fold: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errDiscarded
		}
		var model *TriageModel
		if canTriage && len(ch.starts) > 0 {
			if model, err = s.triageModel(ctx, st); err != nil { // coverage:ignore a read inside the fold's write transaction fails only on a closed pool, which outlives the monitor
				return err
			}
		}
		queued, err = s.writeChanges(ctx, st, targetID, ch, model)
		return err
	})
	if err != nil {
		return nil, err
	}
	if ch.notifiesTargets() {
		s.db.Notify(appdb.KeyMonitorTargets)
	}
	if ch.notifiesIncidents() {
		s.db.Notify(appdb.KeyIncidents)
	}
	return queued, nil
}

// writeChanges writes ch inside a fold's transaction: the UID, unknown signals
// and baselines, then the ends, the starts and the sightings. model is the
// triage setting, nil with automatic triage off; it answers the triages the
// starts queued.
func (s *store) writeChanges(ctx context.Context, st stmts, targetID string, ch changes, model *TriageModel) ([]triageRequest, error) {
	if ch.uid != "" {
		if _, err := st.Exec(ctx, stmtSetTargetUID, ch.uid, targetID); err != nil {
			return nil, fmt.Errorf("write target uid: %w", err)
		}
	}
	if ch.unknown != nil {
		b, _ := json.Marshal(ch.unknown) // a map of strings always marshals
		if _, err := st.Exec(ctx, stmtSetUnknownSignals, string(b), targetID); err != nil {
			return nil, fmt.Errorf("write unknown signals: %w", err)
		}
	}
	if ch.baselines != nil {
		if _, err := st.Exec(ctx, stmtSetBaselines, encodeBaselines(ch.baselines), targetID); err != nil {
			return nil, fmt.Errorf("write baselines: %w", err)
		}
	}
	// In key order, so the changes take their bell positions in sortedKeys'
	// order, and an end before a start of the same key, which may join its
	// incident.
	ends, starts := ch.ends, ch.starts
	var queued []triageRequest
	for len(ends) > 0 || len(starts) > 0 {
		if len(ends) > 0 && (len(starts) == 0 || ends[0].key.compare(starts[0].key) <= 0) {
			if err := writeEnd(ctx, st, ends[0]); err != nil {
				return nil, err
			}
			ends = ends[1:]
			continue
		}
		req, err := s.writeStart(ctx, st, targetID, starts[0], model)
		if err != nil {
			return nil, err
		}
		if req != nil {
			queued = append(queued, *req)
		}
		starts = starts[1:]
	}
	if len(ch.seen) > 0 {
		ids, _ := json.Marshal(ch.seen) // a slice of strings always marshals
		if _, err := st.Exec(ctx, stmtSetIncidentsSeen, ch.seenAt.UnixMilli(), string(ids)); err != nil {
			return nil, fmt.Errorf("write last seen: %w", err)
		}
	}
	return queued, nil
}

// writeEnd ends an occurrence, taking a bell position if it resolved.
func writeEnd(ctx context.Context, st stmts, e end) error {
	if _, err := st.Exec(ctx, stmtEndOccurrence, e.at.UnixMilli(), string(e.reason), e.occurrenceID); err != nil {
		return fmt.Errorf("end occurrence: %w", err)
	}
	// Only a resolution is news: a stopped or stale end saw no recovery.
	var resolvedSeq sql.NullInt64
	if e.reason == EndResolved {
		n, err := takeBellSeq(ctx, st)
		if err != nil {
			return err
		}
		resolvedSeq = sql.NullInt64{Int64: n, Valid: true}
	}
	if _, err := st.Exec(ctx, stmtSetIncidentEnded, e.at.UnixMilli(), resolvedSeq, e.incidentID); err != nil {
		return fmt.Errorf("end occurrence: %w", err)
	}
	return nil
}

// writeStart inserts one occurrence, opening its incident or joining it, and
// trims the incident to its newest keepOccurrences. ruleAtStart decides whether
// it raises the incident's alert, at most once an incident, or queues an
// automatic triage on model, which it answers.
func (s *store) writeStart(ctx context.Context, st stmts, targetID string, occ start, model *TriageModel) (*triageRequest, error) {
	incident := incidentAtStart{opens: occ.open != nil}
	unalerted := occ.open != nil
	if !occ.baseline && occ.open == nil {
		var baseline bool
		var queued string
		if err := st.QueryRow(ctx, stmtSelectIncidentAtStart, occ.incidentID).Scan(&baseline, &queued, &unalerted); err != nil { // coverage:ignore the incident was read into the fold's memory, and a read inside the write transaction fails only on a closed pool
			return nil, fmt.Errorf("read incident: %w", err)
		}
		incident.baseline, incident.queued = baseline, triageTrigger(queued)
	}
	rule := ruleAtStart(model != nil, occ.baseline, occ.number, incident)
	alertedAt := sql.NullInt64{Int64: occ.seenAt.UnixMilli(), Valid: rule.alerts}
	// The open, then the alert it raises: each is a change of its own.
	opened, err := takeBellSeq(ctx, st)
	if err != nil {
		return nil, err
	}
	var alertSeq sql.NullInt64
	if rule.alerts && unalerted {
		n, err := takeBellSeq(ctx, st)
		if err != nil { // coverage:ignore the open's number was just taken in this transaction, so this take fails only on a closed pool
			return nil, err
		}
		alertSeq = sql.NullInt64{Int64: n, Valid: true}
	}
	if inc := occ.open; inc != nil {
		attributes, _ := json.Marshal(nonNil(inc.subject.Attributes)) // a map of strings always marshals
		_, err = st.Exec(ctx, stmtInsertIncident, occ.incidentID, targetID, inc.uid, inc.subject.Key, inc.subject.Label,
			string(attributes), inc.signal.Name, inc.signal.Label, string(inc.signal.Severity), occ.startedAt.UnixMilli(), occ.seenAt.UnixMilli(),
			occ.baseline, alertedAt, alertedAt, alertSeq, opened)
	} else {
		_, err = st.Exec(ctx, stmtJoinIncident, occ.number, occ.seenAt.UnixMilli(), occ.baseline, alertedAt, alertSeq, opened,
			alertedAt, occ.incidentID)
	}
	if err != nil {
		return nil, fmt.Errorf("write incident: %w", err)
	}
	if alertedAt.Valid {
		if _, err := st.Exec(ctx, stmtAdvanceAlertSeq); err != nil {
			return nil, fmt.Errorf("write alert seq: %w", err)
		}
	}
	detail, _ := json.Marshal(nonNil(occ.detail)) // a map of strings always marshals
	if _, err := st.Exec(ctx, stmtInsertOccurrence, occ.occurrenceID, occ.incidentID, occ.number, occ.startedAt.UnixMilli(), string(detail), occ.baseline); err != nil {
		return nil, fmt.Errorf("write occurrence: %w", err)
	}
	if occ.number > keepOccurrences {
		if _, err := st.Exec(ctx, stmtTrimOccurrences, occ.incidentID, occ.number-keepOccurrences); err != nil {
			return nil, fmt.Errorf("trim occurrences: %w", err)
		}
	}
	if !rule.queues {
		return nil, nil
	}
	// After the occurrence's insert, so the brief carries its detail.
	req, err := s.queueAutomaticTriage(ctx, st, IncidentID(occ.incidentID), *model, occ.number == recurringOccurrence)
	if err != nil { // coverage:ignore the row was just written in this transaction, and the write sets values the CHECKs allow
		return nil, err
	}
	return &req, nil
}

// takeBellSeq takes the next bell position inside st.
func takeBellSeq(ctx context.Context, st stmts) (int64, error) {
	var n int64
	if err := st.QueryRow(ctx, stmtTakeBellSeq).Scan(&n); err != nil {
		return 0, fmt.Errorf("take bell seq: %w", err)
	}
	return n, nil
}

// queueAutomaticTriage queues an automatic triage of incident id on model inside
// st, its brief saying so when the incident's third occurrence queued it.
func (s *store) queueAutomaticTriage(ctx context.Context, st stmts, id IncidentID, model TriageModel, recurring bool) (triageRequest, error) {
	t, err := s.selectTriage(ctx, st, id)
	if err != nil { // coverage:ignore the incident was written in this transaction, by a fold of a served target
		return triageRequest{}, err
	}
	t.brief.recurring = recurring
	req, err := queueTriageIn(ctx, st, t, appdb.NewID(), triggerAutomatic)
	req.model = model
	return req, err
}

// setEnabled is the switch, in its own transaction: off ends the target's open
// occurrences as stopped, each at its last sighting, and empties its baselines,
// so the next reading takes a new one; either way the generation moves, so a
// reading begun before it commits nothing. A switch to the state the target
// holds writes nothing. It answers the target as the switch left it; ErrNoTarget
// for no such target, or one whose integration the build lacks.
func (s *store) setEnabled(ctx context.Context, targetID string, enabled bool) (storedTarget, error) {
	var row storedTarget
	switched, stopped := false, false
	err := s.set.InTx(ctx, func(st stmts) error {
		switched, stopped = false, false
		var err error
		row, err = scanStoredTarget(st.QueryRow(ctx, stmtSelectServedTarget, targetID, s.integrations))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrNoTarget
		case err != nil:
			return fmt.Errorf("read target: %w", err)
		case row.enabled == enabled:
			return nil
		}
		if _, err := st.Exec(ctx, stmtSetTargetEnabled, enabled, s.clock().UnixMilli(), targetID); err != nil {
			return fmt.Errorf("switch target: %w", err)
		}
		row.enabled, switched = enabled, true
		if enabled {
			return nil
		}
		res, err := st.Exec(ctx, stmtStopTargetOccurrences, targetID)
		if err != nil {
			return fmt.Errorf("stop occurrences: %w", err)
		}
		n, _ := res.RowsAffected()
		stopped = n > 0
		if _, err := st.Exec(ctx, stmtSetBaselines, "{}", targetID); err != nil {
			return fmt.Errorf("drop baselines: %w", err)
		}
		return nil
	})
	if err != nil {
		return storedTarget{}, err
	}
	if switched {
		s.db.Notify(appdb.KeyMonitorTargets)
	}
	if stopped {
		s.db.Notify(appdb.KeyIncidents)
	}
	return row, nil
}

// sweep deletes every incident that is not open and was last seen more than
// keepIncidents before now.
func (s *store) sweep(ctx context.Context, now time.Time) error {
	res, err := s.set.Stmts().Exec(ctx, stmtDeleteOldIncidents, now.Add(-keepIncidents).UnixMilli())
	if err != nil {
		return fmt.Errorf("delete old incidents: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.db.Notify(appdb.KeyIncidents)
	}
	return nil
}

// nonNil is m, or an empty map for nil, which stores as {}.
func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// fromMillis is a stored time, on the wall clock alone.
func fromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// storedTarget is a served target's row, as the served reads scan it.
type storedTarget struct {
	id, integration, key, label string
	enabled                     bool
	uid                         string // "" before a reading named one
	unknown                     string // monitor_targets.unknown_signals
	read                        bool   // last_read_at is set
}

// scanner is what *sql.Row and *sql.Rows share.
type scanner interface{ Scan(dest ...any) error }

func scanStoredTarget(r scanner) (storedTarget, error) {
	var t storedTarget
	err := r.Scan(&t.id, &t.integration, &t.key, &t.label, &t.enabled, &t.uid, &t.unknown, &t.read)
	return t, err
}

// servedTargets is every target of an integration the build registers.
func (s *store) servedTargets(ctx context.Context) ([]storedTarget, error) {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectServedTargets, s.integrations)
	if err != nil {
		return nil, fmt.Errorf("read targets: %w", err)
	}
	defer rows.Close()
	var out []storedTarget
	for rows.Next() {
		t, err := scanStoredTarget(rows)
		if err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return nil, fmt.Errorf("read targets: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return nil, fmt.Errorf("read targets: %w", err)
	}
	return out, nil
}

// servedIncidents is every incident of a target servedTargets holds.
func (s *store) servedIncidents(ctx context.Context) ([]Incident, error) {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectServedIncidents, s.integrations)
	if err != nil {
		return nil, fmt.Errorf("read incidents: %w", err)
	}
	defer rows.Close()
	var out []Incident
	for rows.Next() {
		i, err := scanServedIncident(rows)
		if err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return nil, fmt.Errorf("read incidents: %w", err)
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return nil, fmt.Errorf("read incidents: %w", err)
	}
	return out, nil
}

// severitiesByRank is each severity at its severityRank, quietest first; 0 is
// none.
var severitiesByRank = []Severity{"", SeverityInfo, SeverityWarning, SeverityCritical}

// openIncidentsState is the state of the open incidents servedIncidents holds,
// baseline ones left out.
func (s *store) openIncidentsState(ctx context.Context) (OpenIncidentsState, error) {
	var st OpenIncidentsState
	var rank int
	if err := s.set.Stmts().QueryRow(ctx, stmtSelectOpenIncidentsState, s.integrations).Scan(&st.Count, &rank); err != nil {
		return OpenIncidentsState{}, fmt.Errorf("read open incidents: %w", err)
	}
	st.HighestSeverity = severitiesByRank[rank]
	return st, nil
}

// bellSection is what is new past mark among the incidents of the shown
// targets, a JSON array of [integration, key] pairs.
func (s *store) bellSection(ctx context.Context, mark bell.Position, shownJSON string) (bell.Section, error) {
	var sec bell.Section
	var rank int
	if err := s.set.Stmts().QueryRow(ctx, stmtSelectBellSection, int64(mark), shownJSON).Scan(&rank); err != nil {
		return bell.Section{}, fmt.Errorf("read bell section: %w", err)
	}
	sec.NewSeverity = bell.Severity(severitiesByRank[rank])
	return sec, nil
}

// servedIncident is incident id as servedIncidents holds it: ErrNoIncident for
// one it does not.
func (s *store) servedIncident(ctx context.Context, id IncidentID) (Incident, error) {
	i, err := scanServedIncident(s.set.Stmts().QueryRow(ctx, stmtSelectServedIncident, s.integrations, string(id)))
	switch {
	case errors.Is(err, sql.ErrNoRows): // coverage:ignore the caller queued the incident on the writer just before, and a delete would need its target gone in between
		return Incident{}, ErrNoIncident
	case err != nil: // coverage:ignore a read on the writer fails only on a closed pool, which outlives the monitor
		return Incident{}, fmt.Errorf("read incident: %w", err)
	}
	return i, nil
}

// scanServedIncident is one row of servedIncidentsQuery.
func scanServedIncident(r scanner) (Incident, error) {
	var i Incident
	var firstSeen, lastSeen, lastStarted int64
	var reason sql.NullString
	var alertedAt sql.NullInt64
	tr, pos := &i.Triage, &i.BellPositions
	if err := r.Scan(&i.ID, &i.TargetID, &i.TargetUID, &i.SubjectLabel, &i.AttributesJSON, &i.Signal, &i.SignalLabel,
		&i.Severity, &firstSeen, &lastSeen, &i.OccurrenceCount, &lastStarted, &reason, &i.Baseline,
		&alertedAt, &pos.Alerted, &pos.Opened, &pos.Resolved, &pos.TriageDone, &i.Dismissed,
		&tr.State, &tr.Verdict, &tr.Error, &tr.Report, &tr.ProviderID, &tr.ModelID, &tr.Effort); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
		return Incident{}, err
	}
	i.FirstSeenAt, i.LastStartedAt = fromMillis(firstSeen), fromMillis(lastStarted)
	if alertedAt.Valid {
		i.AlertedAt = fromMillis(alertedAt.Int64)
	}
	// An open incident's last sighting moves with every reading, so it is not served.
	if i.Open = !reason.Valid; !i.Open {
		i.LastSeenAt, i.LastEndReason = fromMillis(lastSeen), EndReason(reason.String)
	}
	// The report is the run's once it has ended; a run under way has written none.
	if tr.State == TriageStateQueued {
		tr.Report = ""
	}
	return i, nil
}

// queueTriage queues the user's triage of incident id under requestID, in one
// transaction that reads what its run is handed, and writes setting, unless nil,
// as the triage setting: ErrNoIncident for an incident the reads do not serve,
// ErrCannotTriage for one whose integration canTriage refuses, ErrTriageQueued
// for one queued, ErrTargetMoved for one opened under a UID its target no longer
// has. A refusal writes nothing, the setting included. It notifies after the
// commit.
func (s *store) queueTriage(ctx context.Context, id IncidentID, requestID string, canTriage func(integration string) bool, setting *TriageModel) (triageRequest, error) {
	var req triageRequest
	var cancelled bool
	err := s.set.InTx(ctx, func(st stmts) error {
		t, err := s.selectTriage(ctx, st, id)
		switch {
		case err != nil:
			return err
		case !canTriage(t.req.integration):
			return ErrCannotTriage
		case t.state == TriageStateQueued:
			return ErrTriageQueued
		case t.req.uid != t.currentUID:
			return ErrTargetMoved
		}
		if setting != nil {
			if cancelled, err = s.writeTriageModel(ctx, st, setting); err != nil {
				return err
			}
		}
		req, err = queueTriageIn(ctx, st, t, requestID, triggerManual)
		return err
	})
	if err != nil {
		return triageRequest{}, err
	}
	if setting != nil {
		s.notifyTriageModel(cancelled)
	}
	s.db.Notify(appdb.KeyIncidents)
	return req, nil
}

// triageSubject is what a triage of an incident is handed and checked against,
// as read in the transaction that queues it.
type triageSubject struct {
	req        triageRequest // all but its id, trigger and model
	state      TriageState
	currentUID string // the target's
	brief      briefSubject
}

// selectTriage reads what a triage of incident id is handed, inside st:
// ErrNoIncident for an incident the reads do not serve.
func (s *store) selectTriage(ctx context.Context, st stmts, id IncidentID) (triageSubject, error) {
	t := triageSubject{req: triageRequest{incidentID: id}}
	var attributes, detail string
	var firstSeen int64
	err := st.QueryRow(ctx, stmtSelectTriageSubject, string(id), s.integrations).Scan(
		&t.req.targetID, &t.req.integration, &t.req.target.Key, &t.req.target.Label, &t.req.generation, &t.currentUID,
		&t.req.uid, &t.state, &t.brief.label, &attributes, &t.brief.signalLabel, &firstSeen, &t.brief.occurrences, &detail)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return triageSubject{}, ErrNoIncident
	case err != nil: // coverage:ignore a read inside a write transaction fails only on a closed pool, which outlives the monitor
		return triageSubject{}, fmt.Errorf("read incident: %w", err)
	}
	t.brief.firstSeen = fromMillis(firstSeen)
	if err := json.Unmarshal([]byte(attributes), &t.brief.attributes); err != nil { // coverage:ignore the column holds the JSON object of strings writeStart marshals
		return triageSubject{}, fmt.Errorf("read subject attributes: %w", err)
	}
	if err := json.Unmarshal([]byte(detail), &t.brief.detail); err != nil { // coverage:ignore the column holds the JSON object of strings writeStart marshals
		return triageSubject{}, fmt.Errorf("read occurrence detail: %w", err)
	}
	return t, nil
}

// queueTriageIn writes t's triage queued under requestID, asked for by trigger,
// inside st, and answers its request with its brief.
func queueTriageIn(ctx context.Context, st stmts, t triageSubject, requestID string, trigger triageTrigger) (triageRequest, error) {
	req := t.req
	req.id, req.trigger, req.brief = requestID, trigger, triageBrief(t.brief)
	if _, err := st.Exec(ctx, stmtQueueTriage, requestID, string(trigger), string(req.incidentID)); err != nil { // coverage:ignore the row was just read in this transaction, and the write sets values the CHECKs allow
		return triageRequest{}, fmt.Errorf("queue triage: %w", err)
	}
	return req, nil
}

// admitTriage is req's admit, run on tx, the transaction that inserted run
// runID: it links the run while the incident holds req and its target is on
// under req's generation, and, for an automatic triage, takes one of the
// target's maxAutomaticTriagesPerHour starts. A target that a fold has since
// moved to another server is server_changed. It answers why it refused, ""
// when it admits; the caller's refusal rolls back the link and the start alike.
// Nothing notifies: the run's end does.
func (s *store) admitTriage(ctx context.Context, tx *sql.Tx, req triageRequest, runID string) (TriageErrorCode, error) {
	st := s.set.On(tx)
	var moved bool
	if err := st.QueryRow(ctx, stmtSelectTargetMoved, string(req.incidentID)).Scan(&moved); err != nil { // coverage:ignore a read on the run's own open transaction fails only on a closed pool, which outlives the monitor
		return "", fmt.Errorf("admit triage: %w", err)
	}
	if moved {
		return TriageCodeServerChanged, nil
	}
	res, err := st.Exec(ctx, stmtAdmitTriage, runID, string(req.incidentID), req.id, req.generation)
	if err != nil { // coverage:ignore a write on the run's own open transaction fails only on a closed pool, which outlives the monitor
		return "", fmt.Errorf("admit triage: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return TriageCodeMonitoringOff, nil
	}
	if req.trigger != triggerAutomatic {
		return "", nil
	}
	now := s.clock()
	if _, err := st.Exec(ctx, stmtTrimTriageStarts, req.targetID, now.Add(-time.Hour).UnixMilli()); err != nil { // coverage:ignore a write on the run's own open transaction fails only on a closed pool, which outlives the monitor
		return "", fmt.Errorf("trim triage starts: %w", err)
	}
	var started int
	if err := st.QueryRow(ctx, stmtCountTriageStarts, req.targetID).Scan(&started); err != nil { // coverage:ignore a read on the run's own open transaction fails only on a closed pool, which outlives the monitor
		return "", fmt.Errorf("count triage starts: %w", err)
	}
	if started >= maxAutomaticTriagesPerHour {
		return TriageCodeCapReached, nil
	}
	if _, err := st.Exec(ctx, stmtInsertTriageStart, req.targetID, now.UnixMilli()); err != nil { // coverage:ignore a write on the run's own open transaction fails only on a closed pool, which outlives the monitor
		return "", fmt.Errorf("record triage start: %w", err)
	}
	return "", nil
}

// finishTriage writes how req ended while the incident still holds it, raising
// the incident's alert when the outcome alerts, and notifies KeyIncidents after
// a commit that wrote it.
func (s *store) finishTriage(ctx context.Context, req triageRequest, o triageOutcome) error {
	alertedAt := sql.NullInt64{Int64: s.clock().UnixMilli(), Valid: o.alerts(req.trigger)}
	done := o.state == TriageStateDone
	// Only the user's triage dismisses: a model's answer, which a cluster's text
	// can steer, never takes an alerted incident out or brings one back.
	var dismissed sql.NullBool
	if done && req.trigger == triggerManual {
		dismissed = sql.NullBool{Bool: o.verdict == TriageVerdictDismiss, Valid: true}
	}
	var held bool
	err := s.set.InTx(ctx, func(st stmts) error {
		// An outcome for a request its incident no longer holds writes nothing,
		// and an alert on an incident that has alerted is no news: every position
		// names a change.
		var unalerted bool
		err := st.QueryRow(ctx, stmtSelectHeldTriage, string(req.incidentID), req.id).Scan(&unalerted)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil { // coverage:ignore a read on the writer fails only on a closed pool, which outlives the monitor
			return fmt.Errorf("finish triage: %w", err)
		}
		held = true
		// The triage's end, then the alert it raises: each is a change of its own.
		var alertSeq, doneSeq sql.NullInt64
		if done {
			n, err := takeBellSeq(ctx, st)
			if err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the monitor
				return err
			}
			doneSeq = sql.NullInt64{Int64: n, Valid: true}
		}
		if alertedAt.Valid && unalerted {
			n, err := takeBellSeq(ctx, st)
			if err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the monitor
				return err
			}
			alertSeq = sql.NullInt64{Int64: n, Valid: true}
		}
		if _, err := st.Exec(ctx, stmtFinishTriage, string(o.state), nullable(string(o.verdict)), nullable(string(o.code)),
			alertedAt, alertSeq, alertedAt, doneSeq, dismissed, string(req.incidentID), req.id); err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the monitor
			return fmt.Errorf("finish triage: %w", err)
		}
		if _, err := st.Exec(ctx, stmtAdvanceAlertSeq); err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the monitor
			return fmt.Errorf("write alert seq: %w", err)
		}
		return nil
	})
	if err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the monitor
		return err
	}
	if held {
		s.db.Notify(appdb.KeyIncidents)
	}
	return nil
}

// failStrandedTriages fails every triage still queued, which no worker of this
// process holds: the app stopped before it ended. An automatic one alerts.
func (s *store) failStrandedTriages(ctx context.Context) error {
	return s.set.InTx(ctx, func(st stmts) error {
		if _, err := st.Exec(ctx, stmtFailStrandedTriages, s.clock().UnixMilli()); err != nil { // coverage:ignore the statement runs on the schema app.db was just migrated to
			return fmt.Errorf("fail stranded triages: %w", err)
		}
		if _, err := st.Exec(ctx, stmtAdvanceAlertSeq); err != nil { // coverage:ignore the statement runs on the schema app.db was just migrated to
			return fmt.Errorf("write alert seq: %w", err)
		}
		if _, err := st.Exec(ctx, stmtRaiseBellSeq); err != nil { // coverage:ignore the statement runs on the schema app.db was just migrated to
			return fmt.Errorf("write bell seq: %w", err)
		}
		return nil
	})
}

// nullable is s, NULL for "".
func nullable(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// servedOccurrences is an incident's retained occurrences, highest number first:
// none for an incident servedIncidents does not hold.
func (s *store) servedOccurrences(ctx context.Context, incidentID IncidentID) ([]IncidentOccurrence, error) {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectServedOccurrences, string(incidentID), s.integrations)
	if err != nil {
		return nil, fmt.Errorf("read occurrences: %w", err)
	}
	defer rows.Close()
	var out []IncidentOccurrence
	for rows.Next() {
		o := IncidentOccurrence{IncidentID: incidentID}
		var startedAt int64
		var endedAt sql.NullInt64
		var reason sql.NullString
		if err := rows.Scan(&o.ID, &o.Number, &startedAt, &endedAt, &reason, &o.DetailJSON); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return nil, fmt.Errorf("read occurrences: %w", err)
		}
		o.StartedAt = fromMillis(startedAt)
		if endedAt.Valid {
			o.EndedAt, o.EndReason = fromMillis(endedAt.Int64), EndReason(reason.String)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return nil, fmt.Errorf("read occurrences: %w", err)
	}
	return out, nil
}

// servedAlerts is the newest keepAlerts alerts of a target servedTargets holds,
// in the order they committed.
func (s *store) servedAlerts(ctx context.Context) ([]Alert, error) {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectServedAlerts, s.integrations)
	if err != nil {
		return nil, fmt.Errorf("read alerts: %w", err)
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		var a Alert
		var alertedAt int64
		if err := rows.Scan(&a.IncidentID, &a.TargetID, &a.Integration, &a.TargetKey, &a.TargetLabel, &a.SubjectLabel,
			&a.SignalLabel, &a.Severity, &alertedAt, &a.Seq); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return nil, fmt.Errorf("read alerts: %w", err)
		}
		a.AlertedAt = fromMillis(alertedAt)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return nil, fmt.Errorf("read alerts: %w", err)
	}
	return out, nil
}
