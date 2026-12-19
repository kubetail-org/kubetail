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
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
	"github.com/kubetail-org/kubetail/local-server/internal/services/notifications"
)

const (
	// keepOccurrences is how many of an incident's newest occurrences it keeps.
	keepOccurrences = 100
	// keepIncidents is how long an incident that is not open is kept past its
	// last sighting.
	keepIncidents = 30 * 24 * time.Hour
)

// ErrNoTarget is a target id that names no target, or one whose integration the
// build lacks.
var ErrNoTarget = errors.New("monitor: no such target")

// errDiscarded is a fold whose target moved under its reading: switched,
// switched off or deleted. Nothing it would have written is.
var errDiscarded = errors.New("monitor: the target moved under the reading")

// store is the monitor's tables in app.db.
type store struct {
	db            *appdb.DB
	notifications *notifications.Service
	set           *sqlstmt.Set[stmtID]
	clock         func() time.Time
	// integrations is the names of the integrations the build registers, as a
	// JSON array: the served reads hold their targets alone.
	integrations string
	// clusterOf is each registered integration's ClusterOf, by name.
	clusterOf map[string]func(key string) apimeta.ClusterID
	// unparsed is the stored attributes last warned of, by incident: every watch
	// rereads every incident, so a bad value is warned of once until it changes,
	// not per read.
	unparsedMu sync.Mutex
	unparsed   map[IncidentID]string
}

// targetRow is a monitored target as the loop reads it. The id, the switch and
// the UID are the core's; an integration sees the key and the label alone.
type targetRow struct {
	id, integration, key, label string
	generation                  int64
}

func openStore(db *appdb.DB, notes *notifications.Service, clock func() time.Time, regs []Registration) (*store, error) {
	set, err := sqlstmt.Prepare[stmtID](context.Background(), db.Write.DB, db.Read.DB, statements)
	if err != nil {
		return nil, fmt.Errorf("prepare monitor statements: %w", err)
	}
	integrations := make([]string, 0, len(regs))
	clusterOf := map[string]func(string) apimeta.ClusterID{}
	for _, r := range regs {
		integrations = append(integrations, r.Name)
		clusterOf[r.Name] = r.ClusterOf
	}
	names, _ := json.Marshal(integrations) // a slice of strings always marshals
	return &store{db: db, notifications: notes, set: set, clock: clock, integrations: string(names), clusterOf: clusterOf}, nil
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
			t.Label = CutLabel(t.Label)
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
	var unknown string
	err := s.set.Stmts().QueryRow(ctx, stmtSelectTargetState, targetID).Scan(&uid, &unknown, &state.read)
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

// commit writes one fold's changes in one transaction, under the generation its
// reading started under: errDiscarded for a target switched or gone since. With
// the triage setting on and an integration that can triage, a start may queue an
// automatic triage, which it answers for the caller to hand to the queue. It
// notifies after the commit, each key whose served rows moved.
func (s *store) commit(ctx context.Context, targetID string, generation int64, ch changes, now time.Time, canTriage bool) ([]triageRequest, error) {
	var queued []triageRequest
	var alerted bool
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
		queued, alerted, err = s.writeChanges(ctx, st, targetID, ch, model)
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
	if alerted {
		s.db.Notify(appdb.KeyNotifications)
	}
	return queued, nil
}

// writeChanges writes ch inside a fold's transaction: the UID and unknown
// signals, then the ends, the starts and the sightings. model is the
// triage setting, nil with automatic triage off; it answers the triages the
// starts queued, and whether a start alerted its incident.
func (s *store) writeChanges(ctx context.Context, st stmts, targetID string, ch changes, model *TriageModel) ([]triageRequest, bool, error) {
	if ch.uid != "" {
		if _, err := st.Exec(ctx, stmtSetTargetUID, ch.uid, targetID); err != nil {
			return nil, false, fmt.Errorf("write target uid: %w", err)
		}
	}
	if ch.unknown != nil {
		b, _ := json.Marshal(ch.unknown) // a map of strings always marshals
		if _, err := st.Exec(ctx, stmtSetUnknownSignals, string(b), targetID); err != nil {
			return nil, false, fmt.Errorf("write unknown signals: %w", err)
		}
	}
	for _, e := range ch.ends {
		if _, err := st.Exec(ctx, stmtEndOccurrence, e.at.UnixMilli(), string(e.reason), e.occurrenceID); err != nil {
			return nil, false, fmt.Errorf("end occurrence: %w", err)
		}
		if _, err := st.Exec(ctx, stmtSetIncidentSeen, e.at.UnixMilli(), e.incidentID); err != nil {
			return nil, false, fmt.Errorf("end occurrence: %w", err)
		}
	}
	var queued []triageRequest
	var alerted bool
	ins := s.notifications.On(st.Tx())
	for _, occ := range ch.starts {
		req, alerts, err := s.writeStart(ctx, st, ins, targetID, occ, model)
		if err != nil {
			return nil, false, err
		}
		alerted = alerted || alerts
		if req != nil {
			queued = append(queued, *req)
		}
	}
	if len(ch.seen) > 0 {
		ids, _ := json.Marshal(ch.seen) // a slice of strings always marshals
		if _, err := st.Exec(ctx, stmtSetIncidentsSeen, ch.seenAt.UnixMilli(), string(ids)); err != nil {
			return nil, false, fmt.Errorf("write last seen: %w", err)
		}
	}
	return queued, alerted, nil
}

// writeStart inserts one occurrence, opening its incident or joining it, and
// trims the incident to its newest keepOccurrences. ruleAtStart decides whether
// it raises the incident's alert, at most once an incident, or queues an
// automatic triage on model, which it answers. It answers too whether it
// alerted the incident, which then has its notification, inserted through ins.
func (s *store) writeStart(ctx context.Context, st stmts, ins *notifications.Inserter, targetID string, occ start, model *TriageModel) (*triageRequest, bool, error) {
	incident := incidentAtStart{opens: occ.open != nil}
	if occ.open == nil {
		var queued string
		if err := st.QueryRow(ctx, stmtSelectIncidentAtStart, occ.incidentID).Scan(&queued); err != nil { // coverage:ignore the incident was read into the fold's memory, and a read inside the write transaction fails only on a closed pool
			return nil, false, fmt.Errorf("read incident: %w", err)
		}
		incident.queued = triageTrigger(queued)
	}
	rule := ruleAtStart(model != nil, occ.seq, incident)
	var err error
	if inc := occ.open; inc != nil {
		attributes, _ := json.Marshal(nonNil(inc.subject.Attributes)) // a map of strings always marshals
		_, err = st.Exec(ctx, stmtInsertIncident, occ.incidentID, targetID, inc.uid, inc.subject.Key, inc.subject.Label,
			string(attributes), inc.signal.Name, inc.signal.Label, string(inc.signal.Severity), occ.startedAt.UnixMilli(), occ.seenAt.UnixMilli())
	} else {
		_, err = st.Exec(ctx, stmtJoinIncident, occ.seq, occ.seenAt.UnixMilli(), occ.incidentID)
	}
	if err != nil {
		return nil, false, fmt.Errorf("write incident: %w", err)
	}
	alerted := false
	if rule.alerts {
		if alerted, err = s.alertIncident(ctx, st, ins, occ.incidentID, occ.seenAt); err != nil {
			return nil, false, err
		}
	}
	detail, _ := json.Marshal(nonNil(occ.detail)) // a map of strings always marshals
	if _, err := st.Exec(ctx, stmtInsertOccurrence, occ.occurrenceID, occ.incidentID, occ.seq, occ.startedAt.UnixMilli(), string(detail)); err != nil {
		return nil, false, fmt.Errorf("write occurrence: %w", err)
	}
	if occ.seq > keepOccurrences {
		if _, err := st.Exec(ctx, stmtTrimOccurrences, occ.incidentID, occ.seq-keepOccurrences); err != nil {
			return nil, false, fmt.Errorf("trim occurrences: %w", err)
		}
	}
	if !rule.queues {
		return nil, alerted, nil
	}
	// After the occurrence's insert, so the brief carries its detail.
	req, err := s.queueAutomaticTriage(ctx, st, IncidentID(occ.incidentID), *model, occ.seq == recurringOccurrence)
	if err != nil { // coverage:ignore the row was just written in this transaction, and the write sets values the CHECKs allow
		return nil, false, err
	}
	return &req, alerted, nil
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
// occurrences as stopped, each at its last sighting; either way the generation
// moves, so a reading begun before it commits nothing. A switch to the state the target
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
	unknown                     string // monitor_targets.unknown_signals_json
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
	unparsed := map[IncidentID]string{}
	for rows.Next() {
		i, err := scanServedIncident(rows, unparsed)
		if err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
			return nil, fmt.Errorf("read incidents: %w", err)
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil { // coverage:ignore a read that began fails only on a closed pool, which outlives the monitor
		return nil, fmt.Errorf("read incidents: %w", err)
	}
	s.warnUnparsed(unparsed)
	return out, nil
}

// servedIncident is incident id as servedIncidents holds it: ErrNoIncident for
// one it does not.
func (s *store) servedIncident(ctx context.Context, id IncidentID) (Incident, error) {
	// The watches' whole reads warn of a value that does not parse.
	i, err := scanServedIncident(s.set.Stmts().QueryRow(ctx, stmtSelectServedIncident, s.integrations, string(id)), map[IncidentID]string{})
	switch {
	case errors.Is(err, sql.ErrNoRows): // coverage:ignore the caller queued the incident on the writer just before, and a delete would need its target gone in between
		return Incident{}, ErrNoIncident
	case err != nil: // coverage:ignore a read on the writer fails only on a closed pool, which outlives the monitor
		return Incident{}, fmt.Errorf("read incident: %w", err)
	}
	return i, nil
}

// scanServedIncident is one row of servedIncidentsQuery. Its subject's
// attributes are display detail, so a value that does not parse is served as
// none and added to unparsed rather than failing the read.
func scanServedIncident(r scanner, unparsed map[IncidentID]string) (Incident, error) {
	var i Incident
	var firstSeen, lastSeen, lastStarted int64
	var reason sql.NullString
	var attributes string
	tr := &i.Triage
	if err := r.Scan(&i.ID, &i.TargetID, &i.TargetUID, &i.SubjectLabel, &attributes, &i.Signal, &i.SignalLabel,
		&i.Severity, &firstSeen, &lastSeen, &i.OccurrenceCount, &lastStarted, &reason,
		&tr.State, &tr.Verdict, &tr.Error, &tr.Report, &tr.ProviderID, &tr.ModelID, &tr.Effort); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
		return Incident{}, err
	}
	i.FirstSeenAt, i.LastStartedAt = fromMillis(firstSeen), fromMillis(lastStarted)
	parsed, err := ParseAttributes(attributes)
	if err != nil {
		parsed = []Attribute{}
		unparsed[i.ID] = attributes
	}
	i.SubjectAttributes = parsed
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

// warnUnparsed warns of each incident in unparsed, a whole read's, once until
// its value changes. It keeps unparsed alone, so an incident gone or mended is
// forgotten.
func (s *store) warnUnparsed(unparsed map[IncidentID]string) {
	s.unparsedMu.Lock()
	defer s.unparsedMu.Unlock()
	for id, stored := range unparsed {
		if last, warned := s.unparsed[id]; !warned || last != stored {
			slog.Warn("monitor: an incident's subject attributes do not parse", "incident", string(id))
		}
	}
	s.unparsed = unparsed
}

// queueTriage queues the user's triage of incident id under requestID, in one
// transaction that reads what its run is handed, and writes setting, unless nil,
// as the triage setting: ErrNoIncident for an incident the reads do not serve,
// ErrCannotTriage for one whose integration triagerOf has no Triager for,
// ErrTriageQueued for one queued, ErrTargetMoved for one opened under a UID its
// target no longer has, ErrInvalidTriageModel for a setting with no ids, and the
// Triager's CheckModel error for model, in that order. A refusal writes nothing,
// the setting included. It notifies after the commit.
func (s *store) queueTriage(ctx context.Context, id IncidentID, requestID string, triagerOf func(integration string) Triager, model TriageModel, setting *TriageModel) (triageRequest, error) {
	// The model is checked on the reader before the transaction, which would
	// hold the writer while CheckModel reads the tool settings, and after the
	// incident's own refusals, which the transaction checks again. An
	// incident's integration never changes.
	t, err := s.selectTriage(ctx, s.set.Stmts(), id)
	if err != nil {
		return triageRequest{}, err
	}
	triager := triagerOf(t.req.integration)
	if err := triageRefusal(t, triager); err != nil {
		return triageRequest{}, err
	}
	if setting != nil {
		if _, err := triageModelValues(setting, 0); err != nil {
			return triageRequest{}, err
		}
	}
	if err := triager.CheckModel(ctx, model); err != nil {
		return triageRequest{}, err
	}
	var req triageRequest
	var cancelled, alerted bool
	err = s.set.InTx(ctx, func(st stmts) error {
		t, err := s.selectTriage(ctx, st, id)
		if err != nil {
			return err
		}
		if err := triageRefusal(t, triager); err != nil {
			return err
		}
		if setting != nil {
			if cancelled, alerted, err = s.writeTriageModel(ctx, st, setting); err != nil {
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
		s.notifyTriageModel(cancelled, alerted)
	}
	s.db.Notify(appdb.KeyIncidents)
	return req, nil
}

// triageRefusal is why incident t, whose integration's Triager is triager,
// cannot take a triage now, or nil.
func triageRefusal(t triageSubject, triager Triager) error {
	switch {
	case triager == nil:
		return ErrCannotTriage
	case t.state == TriageStateQueued:
		return ErrTriageQueued
	case t.req.uid != t.currentUID:
		return ErrTargetMoved
	}
	return nil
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
// the incident's alert when the outcome alerts. After the commit it notifies
// KeyIncidents if it wrote, and KeyNotifications if it alerted.
func (s *store) finishTriage(ctx context.Context, req triageRequest, o triageOutcome) error {
	var wrote, alerted bool
	err := s.set.InTx(ctx, func(st stmts) error {
		res, err := st.Exec(ctx, stmtFinishTriage, string(o.state), nullable(string(o.verdict)), nullable(string(o.code)),
			string(req.incidentID), req.id)
		if err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the monitor
			return fmt.Errorf("finish triage: %w", err)
		}
		n, _ := res.RowsAffected()
		wrote = n > 0
		if !wrote || !o.alerts(req.trigger) {
			return nil
		}
		alerted, err = s.alertIncident(ctx, st, s.notifications.On(st.Tx()), string(req.incidentID), s.clock())
		return err
	})
	if err != nil {
		return err
	}
	if wrote {
		s.db.Notify(appdb.KeyIncidents)
	}
	if alerted {
		s.db.Notify(appdb.KeyNotifications)
	}
	return nil
}

// failStrandedTriages fails every triage still queued, which no worker of this
// process holds: the app stopped before it ended. An automatic one alerts.
func (s *store) failStrandedTriages(ctx context.Context) error {
	var alerted bool
	err := s.set.InTx(ctx, func(st stmts) error {
		automatic, err := failTriages(ctx, st, stmtFailStrandedTriages)
		if err != nil { // coverage:ignore the statement runs on the schema app.db was just migrated to
			return fmt.Errorf("fail stranded triages: %w", err)
		}
		alerted, err = s.alertIncidents(ctx, st, automatic, s.clock())
		return err
	})
	if err != nil {
		return err
	}
	if alerted {
		s.db.Notify(appdb.KeyNotifications)
	}
	return nil
}

// failTriages runs statement id, which fails triages and returns each one's
// incident and whether it was automatic, and answers the automatic ones'
// incidents, those to alert, in id order: the order their alerts are delivered,
// which RETURNING leaves unspecified. The rows are read whole before the caller
// writes again in st.
func failTriages(ctx context.Context, st stmts, id stmtID) ([]string, error) {
	rows, err := st.Query(ctx, id)
	if err != nil { // coverage:ignore a write inside a write transaction fails only on a closed pool, which outlives the monitor
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var incidentID string
		var automatic bool
		if err := rows.Scan(&incidentID, &automatic); err != nil { // coverage:ignore the columns are an incident's id, TEXT NOT NULL, and a comparison
			return nil, err
		}
		if automatic {
			out = append(out, incidentID)
		}
	}
	slices.Sort(out)
	return out, rows.Err()
}

// nullable is s, NULL for "".
func nullable(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// servedOccurrences is an incident's retained occurrences, highest seq first:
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
		if err := rows.Scan(&o.ID, &o.Seq, &startedAt, &endedAt, &reason, &o.DetailJSON); err != nil { // coverage:ignore the statement's columns are these types, CHECKed by the schema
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
