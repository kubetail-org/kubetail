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
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
)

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
	stmtInsertIncident
	stmtJoinIncident
	stmtAlertIncident
	stmtSelectAlertNotification
	stmtInsertOccurrence
	stmtTrimOccurrences
	stmtEndOccurrence
	stmtSetIncidentSeen
	stmtSetIncidentsSeen
	stmtSelectServedTarget
	stmtSetTargetEnabled
	stmtStopTargetOccurrences
	stmtDeleteOldIncidents
	stmtSelectServedTargets
	stmtSelectServedIncidents
	stmtSelectServedOccurrences
	stmtSelectServedIncident
	stmtSelectTriageSubject
	stmtQueueTriage
	stmtSelectTargetMoved
	stmtAdmitTriage
	stmtFinishTriage
	stmtFailStrandedTriages
	stmtTrimTriageStarts
	stmtCountTriageStarts
	stmtInsertTriageStart
	stmtSelectIncidentAtStart
	stmtSelectTriageModel
	stmtUpsertTriageModel
	stmtCancelAutomaticTriages
	numStmts int = iota
)

var statements = []sqlstmt.Statement{
	stmtSelectTargetsOf: sqlstmt.OnWriter(`SELECT id, key, label FROM monitor_targets WHERE integration = ?`),
	stmtInsertTarget: sqlstmt.OnWriter(`INSERT INTO monitor_targets (id, integration, key, label, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?)`),
	stmtRelabelTarget: sqlstmt.OnWriter(`UPDATE monitor_targets SET label = ?, updated_at = ? WHERE id = ?`),
	// The cascade takes the target's incidents and their occurrences.
	stmtDeleteTarget:           sqlstmt.OnWriter(`DELETE FROM monitor_targets WHERE id = ?`),
	stmtSelectMonitoredTargets: sqlstmt.OnReader(`SELECT id, integration, key, label, generation FROM monitor_targets WHERE is_enabled = 1`),

	stmtSelectTargetState: sqlstmt.OnReader(`SELECT current_uid, unknown_signals_json, last_read_at IS NOT NULL FROM monitor_targets WHERE id = ?`),
	stmtSelectOpenOccurrences: sqlstmt.OnReader(`SELECT o.id, o.incident_id, o.started_at, i.target_uid, i.signal, i.subject_key, i.last_seen_at, i.occurrence_count
	FROM incidents i JOIN incident_occurrences o ON o.incident_id = i.id AND o.ended_at IS NULL
	WHERE i.target_id = ?`),
	// Oldest first, so the newest incident of each key is the one kept.
	stmtSelectRecentIncidents: sqlstmt.OnReader(`SELECT i.id, i.target_uid, i.signal, i.subject_key, i.occurrence_count,
	  (SELECT o.ended_at FROM incident_occurrences o WHERE o.incident_id = i.id ORDER BY o.seq DESC LIMIT 1)
	FROM incidents i WHERE i.target_id = ? AND i.last_seen_at >= ? ORDER BY i.rowid`),

	// A fold commits only under the generation its reading started under, while
	// the target is enabled: no row is a fold to discard.
	stmtClaimFold: sqlstmt.OnWriter(`UPDATE monitor_targets SET last_read_at = ?
	WHERE id = ? AND generation = ? AND is_enabled = 1`),
	stmtSetTargetUID:      sqlstmt.OnWriter(`UPDATE monitor_targets SET current_uid = ? WHERE id = ?`),
	stmtSetUnknownSignals: sqlstmt.OnWriter(`UPDATE monitor_targets SET unknown_signals_json = ? WHERE id = ?`),
	stmtInsertIncident: sqlstmt.OnWriter(`INSERT INTO incidents (id, target_id, target_uid, subject_key, subject_label,
	  subject_attributes_json, signal, signal_label, severity, first_seen_at, last_seen_at, occurrence_count)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`),
	stmtJoinIncident: sqlstmt.OnWriter(`UPDATE incidents SET occurrence_count = ?, last_seen_at = ? WHERE id = ?`),
	// The one write of alerted_at: it raises an incident's alert once, and a row
	// changed is an alert raised, which then has its notification.
	stmtAlertIncident: sqlstmt.OnWriter(`UPDATE incidents SET alerted_at = ? WHERE id = ? AND alerted_at IS NULL`),
	// What an alerted incident's notification is made of.
	stmtSelectAlertNotification: sqlstmt.OnWriter(`SELECT i.subject_label, i.signal_label, i.severity, t.label, t.integration, t.key
	FROM incidents i JOIN monitor_targets t ON t.id = i.target_id WHERE i.id = ?`),
	stmtInsertOccurrence: sqlstmt.OnWriter(`INSERT INTO incident_occurrences (id, incident_id, seq, started_at, detail_json)
	VALUES (?, ?, ?, ?, ?)`),
	stmtTrimOccurrences: sqlstmt.OnWriter(`DELETE FROM incident_occurrences WHERE incident_id = ? AND seq <= ?`),
	stmtEndOccurrence: sqlstmt.OnWriter(`UPDATE incident_occurrences SET ended_at = ?, end_reason = ?
	WHERE id = ? AND ended_at IS NULL`),
	stmtSetIncidentSeen:  sqlstmt.OnWriter(`UPDATE incidents SET last_seen_at = ? WHERE id = ?`),
	stmtSetIncidentsSeen: sqlstmt.OnWriter(`UPDATE incidents SET last_seen_at = ? WHERE id IN (SELECT value FROM json_each(?))`),

	stmtSelectServedTarget: sqlstmt.OnWriter(`SELECT ` + servedTargetColumns + ` FROM monitor_targets
	WHERE id = ? AND integration IN (SELECT value FROM json_each(?))`),
	stmtSetTargetEnabled: sqlstmt.OnWriter(`UPDATE monitor_targets SET is_enabled = ?, generation = generation + 1, updated_at = ?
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
	stmtSelectServedOccurrences: sqlstmt.OnReader(`SELECT o.id, o.seq, o.started_at, o.ended_at, o.end_reason, o.detail_json
	FROM incident_occurrences o
	JOIN incidents i ON i.id = o.incident_id
	JOIN monitor_targets t ON t.id = i.target_id
	WHERE o.incident_id = ? AND t.integration IN (SELECT value FROM json_each(?))
	ORDER BY o.seq DESC`),
	// On the writer, so the mutation answers what its own commit wrote.
	stmtSelectServedIncident: sqlstmt.OnWriter(servedIncidentsQuery + ` AND i.id = ?`),

	// What a triage's run is handed and checked against, read in the transaction
	// that queues it and before it, to check the model: the newest occurrence's
	// detail is the one with the highest seq.
	stmtSelectTriageSubject: sqlstmt.OnBoth(`SELECT t.id, t.integration, t.key, t.label, t.generation, coalesce(t.current_uid, ''),
	  i.target_uid, i.triage_state, i.subject_label, i.subject_attributes_json, i.signal_label, i.first_seen_at, i.occurrence_count,
	  coalesce((SELECT o.detail_json FROM incident_occurrences o WHERE o.incident_id = i.id ORDER BY o.seq DESC LIMIT 1), '{}')
	FROM incidents i JOIN monitor_targets t ON t.id = i.target_id
	WHERE i.id = ? AND t.integration IN (SELECT value FROM json_each(?))`),
	// A new request clears the last triage's link, verdict and error, so the row
	// describes the request alone.
	stmtQueueTriage: sqlstmt.OnWriter(`UPDATE incidents SET triage_state = 'queued', triage_request_id = ?, triage_trigger = ?,
	  triage_run_id = NULL, triage_verdict = NULL, triage_error = NULL WHERE id = ?`),
	// The admit, run on the run's own transaction: it links the run only while the
	// incident holds the request and the target is on under the request's generation.
	// Whether the incident's target reads another server than the incident opened on.
	stmtSelectTargetMoved: sqlstmt.OnWriter(`SELECT EXISTS (SELECT 1 FROM incidents i JOIN monitor_targets t ON t.id = i.target_id
	WHERE i.id = ? AND coalesce(t.current_uid, '') != i.target_uid)`),
	stmtAdmitTriage: sqlstmt.OnWriter(`UPDATE incidents SET triage_run_id = ?
	WHERE id = ? AND triage_request_id = ?
	  AND EXISTS (SELECT 1 FROM monitor_targets t WHERE t.id = incidents.target_id AND t.is_enabled = 1 AND t.generation = ?)`),
	// The cap's three, on the admit's transaction: what is left past the hour goes,
	// the target's rows are counted, and the start that passes is added.
	stmtTrimTriageStarts:  sqlstmt.OnWriter(`DELETE FROM monitor_triage_starts WHERE target_id = ? AND started_at <= ?`),
	stmtCountTriageStarts: sqlstmt.OnWriter(`SELECT count(*) FROM monitor_triage_starts WHERE target_id = ?`),
	stmtInsertTriageStart: sqlstmt.OnWriter(`INSERT INTO monitor_triage_starts (target_id, started_at) VALUES (?, ?)`),
	stmtFinishTriage: sqlstmt.OnWriter(`UPDATE incidents SET triage_state = ?, triage_request_id = NULL, triage_verdict = ?, triage_error = ?
	WHERE id = ? AND triage_request_id = ?`),
	// Each row answers whether its triage was automatic: a stranded automatic
	// triage alerts, as triageOutcome.alerts has any failed automatic one do.
	stmtFailStrandedTriages: sqlstmt.OnWriter(`UPDATE incidents SET triage_state = 'failed', triage_request_id = NULL,
	  triage_error = '` + string(TriageCodeInterrupted) + `'
	WHERE triage_state = 'queued' RETURNING id, triage_trigger = 'automatic'`),
	// What the alert rule reads of the incident an occurrence joins: who asked
	// for its queued triage, '' for none.
	stmtSelectIncidentAtStart: sqlstmt.OnWriter(`SELECT CASE WHEN triage_state = 'queued' THEN triage_trigger ELSE '' END
	FROM incidents WHERE id = ?`),

	// The triage setting, read by the watch and inside a fold's transaction.
	stmtSelectTriageModel: sqlstmt.OnBoth(settings.SelectMonitoringTriageModel),
	stmtUpsertTriageModel: sqlstmt.OnWriter(settings.UpsertMonitoringTriageModel),
	// A run not yet inserted has no link: queueing clears the last one's. Each
	// fails, and a failed automatic triage alerts (triageOutcome.alerts). Its
	// rows are shaped as stmtFailStrandedTriages', for failTriages.
	stmtCancelAutomaticTriages: sqlstmt.OnWriter(`UPDATE incidents SET triage_state = 'failed', triage_request_id = NULL,
	  triage_error = '` + string(TriageCodeSettingChanged) + `'
	WHERE triage_state = 'queued' AND triage_trigger = 'automatic' AND triage_run_id IS NULL
	RETURNING id, triage_trigger = 'automatic'`),
}

// servedIncidentsQuery is each served incident with its newest occurrence, which
// says whether it is open: the one whose seq is its occurrence_count. Its triage's run
// gives the report and the model. The ? is the integrations' names, as a JSON array.
const servedIncidentsQuery = `SELECT i.id, i.target_id, i.target_uid, i.subject_label, i.subject_attributes_json,
	  i.signal, i.signal_label, i.severity, i.first_seen_at, i.last_seen_at, i.occurrence_count, o.started_at, o.end_reason,
	  i.triage_state, coalesce(i.triage_verdict, ''), coalesce(i.triage_error, ''),
	  coalesce(r.result, ''), coalesce(r.provider, ''), coalesce(r.model, ''), coalesce(r.effort, '')
	FROM incidents i
	JOIN monitor_targets t ON t.id = i.target_id
	JOIN incident_occurrences o ON o.incident_id = i.id AND o.seq = i.occurrence_count
	LEFT JOIN agent_runs r ON r.id = i.triage_run_id
	WHERE t.integration IN (SELECT value FROM json_each(?))`

// servedTargetColumns is what storedTarget scans, in its order.
const servedTargetColumns = `id, integration, key, label, is_enabled, coalesce(current_uid, ''), unknown_signals_json, last_read_at IS NOT NULL`

type stmts = sqlstmt.Stmts[stmtID]
