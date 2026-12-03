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
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
)

func watchTargets(t *testing.T, m *Monitor) <-chan MonitorTargetCollectionWatchFrame {
	t.Helper()
	st, err := m.WatchTargetCollection(t.Context())
	require.NoError(t, err)
	return st.Frames
}

func watchIncidents(t *testing.T, m *Monitor) <-chan IncidentCollectionWatchFrame {
	t.Helper()
	st, err := m.WatchIncidentCollection(t.Context())
	require.NoError(t, err)
	return st.Frames
}

func feedOccurrences(t *testing.T, m *Monitor, id IncidentID) <-chan IncidentOccurrenceEventFeedFrame {
	t.Helper()
	st, err := m.SubscribeIncidentOccurrenceEventFeed(t.Context(), id)
	require.NoError(t, err)
	return st.Frames
}

func feedAlerts(t *testing.T, m *Monitor) <-chan AlertEventFeedFrame {
	t.Helper()
	st, err := m.SubscribeAlertEventFeed(t.Context())
	require.NoError(t, err)
	return st.Frames
}

func alertBookmark(f AlertEventFeedFrame) bool { return f.Type == AlertEventFeedFrameBookmark }

// insertAlert stores an open incident on targetID that raised its alert minutes
// after t0, its notification's delivery numbered minutes+1 in commit order.
func insertAlert(t *testing.T, db *appdb.DB, targetID, id string, minutes int) {
	t.Helper()
	insertIncident(t, db, targetID, id, "fake.crash", 1)
	markAlerted(t, db, id, t0.Add(time.Duration(minutes)*time.Minute), int64(minutes+1))
}

// markAlerted marks incident id alerted at, and stores its notification's
// delivery numbered seq.
func markAlerted(t *testing.T, db *appdb.DB, id string, at time.Time, seq int64) {
	t.Helper()
	_, err := db.Write.Exec(`UPDATE incidents SET alerted_at = ? WHERE id = ?`, at.UnixMilli(), id)
	require.NoError(t, err)
	_, err = db.Write.Exec(`INSERT INTO notifications (id, event_key, category, event_type, severity, title, body, source_type, source_id, occurred_at, created_at)
		VALUES (?, ?, 'monitoring', 'incident_alerted', 'critical', 'Gone signal', '', 'incident', ?, 0, 0)`, "n-"+id, "monitor:incident:"+id, id)
	require.NoError(t, err)
	_, err = db.Write.Exec(`INSERT INTO os_notification_deliveries (seq, notification_id) VALUES (?, ?)`, seq, "n-"+id)
	require.NoError(t, err)
}

// untilBookmark takes frames off ch up to the Bookmark, which it leaves out.
func untilBookmark[F any](t *testing.T, ch <-chan F, isBookmark func(F) bool) []F {
	t.Helper()
	var got []F
	for {
		f := testutil.Recv(t, ch, "a snapshot frame")
		if isBookmark(f) {
			return got
		}
		got = append(got, f)
	}
}

func targetBookmark(f MonitorTargetCollectionWatchFrame) bool {
	return f.Type == apimeta.CollectionWatchFrameBookmark
}

func incidentBookmark(f IncidentCollectionWatchFrame) bool {
	return f.Type == apimeta.CollectionWatchFrameBookmark
}

// insertOther stores a target of an integration the build lacks, with one
// incident of two occurrences, and answers the incident's id.
func insertOther(t *testing.T, db *appdb.DB) IncidentID {
	t.Helper()
	_, err := db.Write.Exec(`INSERT INTO monitor_targets (id, integration, key, label, created_at, updated_at) VALUES ('o1', 'other', 'k', 'Other', 0, 0)`)
	require.NoError(t, err)
	insertIncident(t, db, "o1", "oi1", "other.down", 2)
	return "oi1"
}

// insertIncident stores an incident of n occurrences on targetID, every one
// ended but the newest.
func insertIncident(t *testing.T, db *appdb.DB, targetID, id, signal string, n int) {
	t.Helper()
	at := t0.UnixMilli()
	_, err := db.Write.Exec(`INSERT INTO incidents (id, target_id, target_uid, subject_key, subject_label, signal, signal_label, severity,
		first_seen_at, last_seen_at, occurrence_count) VALUES (?, ?, 'u1', 'web', 'Deployment web', ?, 'Gone signal', 'critical', ?, ?, ?)`,
		id, targetID, signal, at, at, n)
	require.NoError(t, err)
	for i := 1; i <= n; i++ {
		if i < n {
			_, err = db.Write.Exec(`INSERT INTO incident_occurrences (id, incident_id, number, started_at, ended_at, end_reason) VALUES (?, ?, ?, ?, ?, 'resolved')`,
				id+"-"+strconv.Itoa(i), id, i, at, at)
		} else {
			_, err = db.Write.Exec(`INSERT INTO incident_occurrences (id, incident_id, number, started_at) VALUES (?, ?, ?, ?)`,
				id+"-"+strconv.Itoa(i), id, i, at)
		}
		require.NoError(t, err)
	}
}

// A subscriber gets every target as Added, then one Bookmark; with none, the
// Bookmark alone. A target whose integration the build lacks is no item.
func TestTheTargetWatchSendsEveryTargetThenABookmark(t *testing.T) {
	m := newTestMonitor(t)
	assert.Empty(t, untilBookmark(t, watchTargets(t, m), targetBookmark), "the Bookmark alone")

	insertOther(t, m.store.db)
	require.NoError(t, m.store.reconcile(t.Context(), "fake", []Target{{Key: "a", Label: "A"}, {Key: "b", Label: "B"}}))

	got := map[string]MonitorTarget{}
	for _, f := range untilBookmark(t, watchTargets(t, m), targetBookmark) {
		assert.Equal(t, apimeta.CollectionWatchFrameAdded, f.Type)
		got[f.Target.Key] = *f.Target
	}
	require.Len(t, got, 2)
	a := got["a"]
	assert.NotEmpty(t, a.ID)
	assert.Equal(t, MonitorTarget{ID: a.ID, Integration: "fake", Key: "a", Label: "A", Enabled: true, ReadState: ReadStateNeverRead, UnknownJSON: `{}`}, a)
}

// Each write to a served field arrives as one Modified: a rename, the first
// reading, a reading that judges nothing and a new UID. A change to a retired
// signal's entry sends nothing.
func TestTheTargetWatchSendsOneModifiedPerServedChange(t *testing.T) {
	m := newTestMonitor(t)
	id := targetOf(t, m.store, "t")
	frames := watchTargets(t, m)
	untilBookmark(t, frames, targetBookmark)
	c := newCommitter(t, m.store, id)

	modified := func(what string) MonitorTarget {
		t.Helper()
		f := testutil.Recv(t, frames, what)
		require.Equal(t, apimeta.CollectionWatchFrameModified, f.Type, what)
		return *f.Target
	}

	require.NoError(t, m.store.reconcile(t.Context(), "fake", []Target{{Key: "t", Label: "Renamed"}}))
	assert.Equal(t, "Renamed", modified("the rename").Label)

	c.mustAt(0, nothing())
	got := modified("the first reading")
	assert.Equal(t, ReadStateOk, got.ReadState)
	assert.Equal(t, "u1", got.CurrentUID)

	c.mustAt(30*time.Second, unknown(CodeTimeout))
	got = modified("a reading that judges nothing")
	assert.Equal(t, ReadStateFailed, got.ReadState)
	assert.Equal(t, `{"fake.crash":"timeout","fake.flip":"timeout"}`, got.UnknownJSON)

	_, err := m.store.db.Write.Exec(`UPDATE monitor_targets SET unknown_signals = json_set(unknown_signals, '$."fake.gone"', 'invalid')`)
	require.NoError(t, err)
	m.store.db.Notify(appdb.KeyMonitorTargets)
	c.mustAt(time.Minute, Reading{UID: "u2"})
	got = modified("the new UID, and no frame before it for the retired signal")
	assert.Equal(t, "u2", got.CurrentUID)
	assert.Equal(t, ReadStateOk, got.ReadState)
}

// Writes that land between two re-reads arrive as one frame with the last
// state: a target inserted and read arrives as one Added, already Ok.
func TestTargetWritesBetweenReReadsArriveAsOneFrame(t *testing.T) {
	m := newTestMonitor(t)
	require.NoError(t, m.store.reconcile(t.Context(), "fake", []Target{{Key: "a", Label: "A"}, {Key: "b", Label: "B"}}))
	frames := watchTargets(t, m)
	// The snapshot has been read once its first frame arrives; the pump then
	// waits to send the Bookmark, so the writes below land before its re-read.
	testutil.Recv(t, frames, "the first Added")

	require.NoError(t, m.store.reconcile(t.Context(), "fake", []Target{{Key: "a", Label: "A"}, {Key: "b", Label: "B"}, {Key: "new", Label: "New"}}))
	newCommitter(t, m.store, targetIDOf(t, m.store.db, "new")).mustAt(0, nothing())

	untilBookmark(t, frames, targetBookmark)
	f := testutil.Recv(t, frames, "the new target")
	assert.Equal(t, apimeta.CollectionWatchFrameAdded, f.Type)
	assert.Equal(t, "new", f.Target.Key)
	assert.Equal(t, ReadStateOk, f.Target.ReadState)

	require.NoError(t, m.store.reconcile(t.Context(), "fake", []Target{{Key: "a", Label: "A2"}, {Key: "b", Label: "B"}, {Key: "new", Label: "New"}}))
	f = testutil.Recv(t, frames, "the next write's frame, and none between")
	assert.Equal(t, "A2", f.Target.Label)
}

// The switch returns the target as the watch then delivers it. Off ends the
// open occurrences as stopped, each arriving as a Modified of its incident; a
// switch to the state the target holds sends nothing. An id naming no target, or
// a target whose integration the build lacks, is ErrNoTarget.
func TestTheSwitchReturnsTheTargetAsTheWatchDeliversIt(t *testing.T) {
	m := newTestMonitor(t)
	id := targetOf(t, m.store, "t")
	newCommitter(t, m.store, id).mustAt(0, seeing(flip.Name, "web"))
	targets := watchTargets(t, m)
	untilBookmark(t, targets, targetBookmark)
	incidents := watchIncidents(t, m)
	untilBookmark(t, incidents, incidentBookmark)

	got, err := m.SetEnabled(t.Context(), MonitorTargetID(id), false)
	require.NoError(t, err)
	assert.False(t, got.Enabled)

	f := testutil.Recv(t, targets, "the switch")
	assert.Equal(t, got, *f.Target)
	inc := testutil.Recv(t, incidents, "the stop")
	assert.Equal(t, apimeta.CollectionWatchFrameModified, inc.Type)
	assert.False(t, inc.Incident.Open)
	assert.Equal(t, EndStopped, inc.Incident.LastEndReason)

	again, err := m.SetEnabled(t.Context(), MonitorTargetID(id), false)
	require.NoError(t, err)
	assert.Equal(t, got, again)
	require.NoError(t, m.store.reconcile(t.Context(), "fake", []Target{{Key: "t", Label: "Renamed"}}))
	assert.Equal(t, "Renamed", testutil.Recv(t, targets, "the rename, and no frame for the repeat").Target.Label)

	_, err = m.SetEnabled(t.Context(), "nope", true)
	assert.ErrorIs(t, err, ErrNoTarget)
	insertOther(t, m.store.db)
	_, err = m.SetEnabled(t.Context(), "o1", false)
	assert.ErrorIs(t, err, ErrNoTarget)
}

// A subscriber gets every incident as Added, then one Bookmark; with none, the
// Bookmark alone. An incident carries what the list draws, and one whose signal
// the build lacks is served with its stored label and severity; one of a target
// whose integration the build lacks is no item.
func TestTheIncidentWatchSendsEveryIncidentThenABookmark(t *testing.T) {
	m := newTestMonitor(t)
	assert.Empty(t, untilBookmark(t, watchIncidents(t, m), incidentBookmark), "the Bookmark alone")

	insertOther(t, m.store.db)
	id := targetOf(t, m.store, "t")
	c := newCommitter(t, m.store, id)
	c.mustAt(0, seeing(flip.Name, "web"))
	c.mustAt(30*time.Second, nothing())
	insertIncident(t, m.store.db, id, "gone", "fake.gone", 1)

	got := map[string]Incident{}
	for _, f := range untilBookmark(t, watchIncidents(t, m), incidentBookmark) {
		assert.Equal(t, apimeta.CollectionWatchFrameAdded, f.Type)
		got[f.Incident.Signal] = *f.Incident
	}
	require.Len(t, got, 2)
	resolved := got[flip.Name]
	assert.Equal(t, Incident{
		ID: resolved.ID, TargetID: MonitorTargetID(id), TargetUID: "u1",
		SubjectLabel: "Deployment web", AttributesJSON: `{"name":"web"}`,
		Signal: flip.Name, SignalLabel: "Flip", Severity: SeverityInfo,
		FirstSeenAt: t0, OccurrenceCount: 1, LastStartedAt: t0,
		LastSeenAt: t0, LastEndReason: EndResolved, Baseline: true, Triage: IncidentTriage{State: TriageStateNone},
	}, resolved, "found at the target's first reading")
	gone := got["fake.gone"]
	assert.Equal(t, "Gone signal", gone.SignalLabel)
	assert.Equal(t, SeverityCritical, gone.Severity)
	assert.True(t, gone.Open)
	assert.True(t, gone.LastSeenAt.IsZero(), "an open incident serves no last sighting")
}

// With each write held until the watch has re-read, an occurrence that starts or
// ends arrives as one Modified of its incident; a sighting of an open incident
// sends nothing, whatever wakes the watch.
func TestTheIncidentWatchSendsOneModifiedPerOccurrence(t *testing.T) {
	m := newTestMonitor(t)
	c := newCommitter(t, m.store, targetOf(t, m.store, "t"))
	c.mustAt(0, seeing(flip.Name, "web"))
	frames := watchIncidents(t, m)
	untilBookmark(t, frames, incidentBookmark)

	c.mustAt(30*time.Second, seeing(flip.Name, "web"))
	m.store.db.Notify(appdb.KeyIncidents)
	c.mustAt(time.Minute, nothing())
	f := testutil.Recv(t, frames, "the end, and no frame before it for the sighting")
	assert.Equal(t, apimeta.CollectionWatchFrameModified, f.Type)
	assert.False(t, f.Incident.Open)
	assert.Equal(t, t0.Add(30*time.Second), f.Incident.LastSeenAt)
	assert.Equal(t, EndResolved, f.Incident.LastEndReason)

	c.mustAt(90*time.Second, seeing(flip.Name, "web"))
	f = testutil.Recv(t, frames, "the next start")
	assert.True(t, f.Incident.Open)
	assert.Equal(t, 2, f.Incident.OccurrenceCount)
	assert.Equal(t, t0.Add(90*time.Second), f.Incident.LastStartedAt)
	assert.Empty(t, f.Incident.LastEndReason)
}

// An occurrence that ends while the next starts, both between two re-reads,
// arrives as one Modified of an open incident with the later start.
func TestIncidentWritesBetweenReReadsArriveAsOneFrame(t *testing.T) {
	m := newTestMonitor(t)
	c := newCommitter(t, m.store, targetOf(t, m.store, "t"))
	c.mustAt(0, seeing(flip.Name, "web", "api"))
	frames := watchIncidents(t, m)
	// As for the targets: the pump waits to send the snapshot's rest.
	testutil.Recv(t, frames, "the first Added")

	c.mustAt(30*time.Second, seeing(flip.Name, "api"))
	c.mustAt(time.Minute, seeing(flip.Name, "web", "api"))

	untilBookmark(t, frames, incidentBookmark)
	f := testutil.Recv(t, frames, "web's one frame")
	assert.Equal(t, "Deployment web", f.Incident.SubjectLabel)
	assert.True(t, f.Incident.Open)
	assert.Equal(t, t0.Add(time.Minute), f.Incident.LastStartedAt)

	c.mustAt(90*time.Second, seeing(flip.Name, "web"))
	f = testutil.Recv(t, frames, "the next write's frame, and none between")
	assert.Equal(t, "Deployment api", f.Incident.SubjectLabel)
	assert.False(t, f.Incident.Open)
}

// An incident deleted with its target, though only KeyMonitorTargets is
// notified, or by retention, arrives as Deleted with its last-known state.
func TestADeletedIncidentArrivesAsDeleted(t *testing.T) {
	m := newTestMonitor(t)
	c := newCommitter(t, m.store, targetOf(t, m.store, "t"))
	c.mustAt(0, seeing(flip.Name, "web", "api"))
	c.mustAt(30*time.Second, seeing(flip.Name, "web"))
	frames := watchIncidents(t, m)
	untilBookmark(t, frames, incidentBookmark)

	require.NoError(t, m.store.sweep(t.Context(), t0.Add(31*24*time.Hour)))
	f := testutil.Recv(t, frames, "the swept incident")
	assert.Equal(t, apimeta.CollectionWatchFrameDeleted, f.Type)
	assert.Equal(t, "Deployment api", f.Incident.SubjectLabel)

	require.NoError(t, m.store.reconcile(t.Context(), "fake", nil))
	f = testutil.Recv(t, frames, "the target's incident")
	assert.Equal(t, apimeta.CollectionWatchFrameDeleted, f.Type)
	assert.Equal(t, "Deployment web", f.Incident.SubjectLabel)
	assert.True(t, f.Incident.Open)
}

// The feed's snapshot is the retained occurrences, highest number first, then
// one Bookmark; each frame carries the incident's id. An occurrence that ends is
// sent again under its id, and one that starts is sent.
func TestTheOccurrenceFeedReplaysThenSendsWhatStartsOrEnds(t *testing.T) {
	m := newTestMonitor(t)
	c := newCommitter(t, m.store, targetOf(t, m.store, "t"))
	c.mustAt(0, seeing(flip.Name, "web"))
	c.mustAt(30*time.Second, nothing())
	c.mustAt(time.Minute, seeing(flip.Name, "web"))
	var incidentID IncidentID
	require.NoError(t, m.store.db.Read.QueryRow(`SELECT id FROM incidents`).Scan(&incidentID))

	frames := feedOccurrences(t, m, incidentID)
	var numbers []int
	var open IncidentOccurrence
	for {
		f := testutil.Recv(t, frames, "a snapshot frame")
		assert.Equal(t, incidentID, f.IncidentID)
		if f.Type == IncidentOccurrenceEventFeedFrameBookmark {
			assert.Nil(t, f.Occurrence)
			break
		}
		require.Equal(t, IncidentOccurrenceEventFeedFrameOccurrence, f.Type)
		numbers = append(numbers, f.Occurrence.Number)
		if f.Occurrence.Number == 2 {
			open = *f.Occurrence
		}
	}
	assert.Equal(t, []int{2, 1}, numbers)
	assert.Equal(t, IncidentOccurrence{ID: open.ID, IncidentID: incidentID, Number: 2, StartedAt: t0.Add(time.Minute), DetailJSON: `{"pod":"web-0"}`}, open)

	c.mustAt(90*time.Second, nothing())
	f := testutil.Recv(t, frames, "the end")
	assert.Equal(t, incidentID, f.IncidentID)
	assert.Equal(t, open.ID, f.Occurrence.ID)
	assert.Equal(t, t0.Add(time.Minute), f.Occurrence.EndedAt)
	assert.Equal(t, EndResolved, f.Occurrence.EndReason)

	c.mustAt(2*time.Minute, seeing(flip.Name, "web"))
	f = testutil.Recv(t, frames, "the next start")
	assert.Equal(t, 3, f.Occurrence.Number)
}

// An id naming no incident, or one of a target whose integration the build
// lacks, sends the Bookmark alone, carrying the id asked for. A deletion after
// the Bookmark sends nothing, and no second Bookmark.
func TestTheOccurrenceFeedServesNoIncidentTheWatchLeavesOut(t *testing.T) {
	m := newTestMonitor(t)
	other := insertOther(t, m.store.db)
	for _, id := range []IncidentID{"nope", other} {
		f := testutil.Recv(t, feedOccurrences(t, m, id), "the Bookmark")
		assert.Equal(t, IncidentOccurrenceEventFeedFrame{Type: IncidentOccurrenceEventFeedFrameBookmark, IncidentID: id}, f)
	}

	c := newCommitter(t, m.store, targetOf(t, m.store, "t"))
	c.mustAt(0, seeing(flip.Name, "web"))
	var incidentID IncidentID
	require.NoError(t, m.store.db.Read.QueryRow(`SELECT id FROM incidents WHERE target_id <> 'o1'`).Scan(&incidentID))
	frames := feedOccurrences(t, m, incidentID)
	testutil.Recv(t, frames, "the occurrence")
	testutil.Recv(t, frames, "the Bookmark")

	require.NoError(t, m.store.reconcile(t.Context(), "fake", nil))
	m.store.db.Notify(appdb.KeyIncidents)
	// Bounded: the deleted incident's feed must stay silent, against many cadences
	// of a pump that re-reads at once.
	testutil.NoRecv(t, frames, 50*time.Millisecond, "a deletion")
}

// A read that fails ends each subscription with its error.
func TestAFailedReadEndsTheSubscription(t *testing.T) {
	m := newTestMonitor(t)
	_, err := m.store.db.Write.Exec(`ALTER TABLE incident_occurrences RENAME TO gone_occurrences`)
	require.NoError(t, err)
	_, err = m.store.db.Write.Exec(`ALTER TABLE monitor_targets RENAME TO gone_targets`)
	require.NoError(t, err)

	targets, err := m.WatchTargetCollection(t.Context())
	require.NoError(t, err)
	testutil.WaitClosed(t, targets.Frames, "the targets")
	assert.Error(t, targets.Err())
	incidents, err := m.WatchIncidentCollection(t.Context())
	require.NoError(t, err)
	testutil.WaitClosed(t, incidents.Frames, "the incidents")
	assert.Error(t, incidents.Err())
	feed, err := m.SubscribeIncidentOccurrenceEventFeed(t.Context(), "i1")
	require.NoError(t, err)
	testutil.WaitClosed(t, feed.Frames, "the feed")
	assert.Error(t, feed.Err())
	alerts, err := m.SubscribeAlertEventFeed(t.Context())
	require.NoError(t, err)
	testutil.WaitClosed(t, alerts.Frames, "the alerts")
	assert.Error(t, alerts.Err())
}

// A failed re-read ends a subscription that has delivered its snapshot.
func TestAFailedReReadEndsTheSubscription(t *testing.T) {
	m := newTestMonitor(t)
	targets, err := m.WatchTargetCollection(t.Context())
	require.NoError(t, err)
	incidents, err := m.WatchIncidentCollection(t.Context())
	require.NoError(t, err)
	feed, err := m.SubscribeIncidentOccurrenceEventFeed(t.Context(), "i1")
	require.NoError(t, err)
	untilBookmark(t, targets.Frames, targetBookmark)
	untilBookmark(t, incidents.Frames, incidentBookmark)
	testutil.Recv(t, feed.Frames, "the feed's Bookmark")

	_, err = m.store.db.Write.Exec(`ALTER TABLE incident_occurrences RENAME TO gone_occurrences`)
	require.NoError(t, err)
	_, err = m.store.db.Write.Exec(`ALTER TABLE monitor_targets RENAME TO gone_targets`)
	require.NoError(t, err)
	m.store.db.Notify(appdb.KeyMonitorTargets)
	m.store.db.Notify(appdb.KeyIncidents)

	testutil.WaitClosed(t, targets.Frames, "the targets")
	assert.Error(t, targets.Err())
	testutil.WaitClosed(t, incidents.Frames, "the incidents")
	assert.Error(t, incidents.Err())
	testutil.WaitClosed(t, feed.Frames, "the feed")
	assert.Error(t, feed.Err())
}

// A subscription ends when the monitor stops and ends cleanly; one opened once
// it is stopping is refused with ErrStopping.
func TestAStopEndsEverySubscription(t *testing.T) {
	m := newTestMonitor(t)
	stop, err := m.Start(t.Context())
	require.NoError(t, err)
	targets, err := m.WatchTargetCollection(t.Context())
	require.NoError(t, err)
	incidents, err := m.WatchIncidentCollection(t.Context())
	require.NoError(t, err)
	feed, err := m.SubscribeIncidentOccurrenceEventFeed(t.Context(), "i1")
	require.NoError(t, err)
	alerts, err := m.SubscribeAlertEventFeed(t.Context())
	require.NoError(t, err)

	require.NoError(t, stop(context.Background()))

	testutil.WaitClosed(t, targets.Frames, "the targets")
	testutil.WaitClosed(t, incidents.Frames, "the incidents")
	testutil.WaitClosed(t, feed.Frames, "the feed")
	testutil.WaitClosed(t, alerts.Frames, "the alerts")
	assert.NoError(t, targets.Err())
	assert.NoError(t, incidents.Err())
	assert.NoError(t, feed.Err())
	assert.NoError(t, alerts.Err())
	_, err = m.WatchTargetCollection(t.Context())
	assert.ErrorIs(t, err, ErrStopping)
	_, err = m.WatchIncidentCollection(t.Context())
	assert.ErrorIs(t, err, ErrStopping)
	_, err = m.SubscribeIncidentOccurrenceEventFeed(t.Context(), "i1")
	assert.ErrorIs(t, err, ErrStopping)
	_, err = m.SubscribeAlertEventFeed(t.Context())
	assert.ErrorIs(t, err, ErrStopping)
}

// A subscriber that leaves ends the pump wherever it waits to send: in the
// snapshot, in a diff or in the feed's re-read, and the stream ends cleanly.
func TestASubscriberThatLeavesEndsThePump(t *testing.T) {
	m := newTestMonitor(t)
	three := []Target{{Key: "a", Label: "A"}, {Key: "b", Label: "B"}, {Key: "c", Label: "C"}}

	leave := func(what string, st *Stream[MonitorTargetCollectionWatchFrame], cancel context.CancelFunc) {
		t.Helper()
		cancel()
		testutil.WaitClosed(t, st.Frames, what)
		assert.NoError(t, st.Err(), what)
	}

	// In the diff: the pump has sent one of three Added frames, and waits.
	ctx, cancel := context.WithCancel(t.Context())
	st, err := m.WatchTargetCollection(ctx)
	require.NoError(t, err)
	untilBookmark(t, st.Frames, targetBookmark)
	require.NoError(t, m.store.reconcile(t.Context(), "fake", three))
	testutil.Recv(t, st.Frames, "the first Added of the diff")
	leave("the diff", st, cancel)

	// In the snapshot: the same three, now stored.
	ctx, cancel = context.WithCancel(t.Context())
	st, err = m.WatchTargetCollection(ctx)
	require.NoError(t, err)
	testutil.Recv(t, st.Frames, "the first Added of the snapshot")
	leave("the snapshot", st, cancel)

	// The feed, in its snapshot and in a re-read.
	c := newCommitter(t, m.store, targetIDOf(t, m.store.db, "a"))
	c.mustAt(0, seeing(flip.Name, "web"))
	var id IncidentID
	require.NoError(t, m.store.db.Read.QueryRow(`SELECT id FROM incidents`).Scan(&id))
	addOccurrences := func(from int) {
		t.Helper()
		for n := from; n < from+3; n++ {
			_, err := m.store.db.Write.Exec(`INSERT INTO incident_occurrences (id, incident_id, number, started_at, ended_at, end_reason)
				VALUES (?, ?, ?, 0, 0, 'resolved')`, string(id)+"-"+strconv.Itoa(n), string(id), n)
			require.NoError(t, err)
		}
		m.store.db.Notify(appdb.KeyIncidents)
	}

	ctx, cancel = context.WithCancel(t.Context())
	feed, err := m.SubscribeIncidentOccurrenceEventFeed(ctx, id)
	require.NoError(t, err)
	testutil.Recv(t, feed.Frames, "the open occurrence")
	testutil.Recv(t, feed.Frames, "the Bookmark")
	addOccurrences(10)
	testutil.Recv(t, feed.Frames, "the first of the re-read")
	cancel()
	testutil.WaitClosed(t, feed.Frames, "the re-read")
	assert.NoError(t, feed.Err())

	ctx, cancel = context.WithCancel(t.Context())
	feed, err = m.SubscribeIncidentOccurrenceEventFeed(ctx, id)
	require.NoError(t, err)
	testutil.Recv(t, feed.Frames, "the first of the snapshot")
	cancel()
	testutil.WaitClosed(t, feed.Frames, "the feed's snapshot")
	assert.NoError(t, feed.Err())
}

// The open incidents watch sends the state at once, with none open the zero
// state, then the state after each change to it: an incident opening, a baseline
// one opening, which changes nothing, and the last one ending.
func TestTheOpenIncidentsWatchSendsTheStateThenEachChange(t *testing.T) {
	m := newTestMonitor(t)
	id := targetOf(t, m.store, "t")
	st, err := m.WatchOpenIncidentsState(t.Context())
	require.NoError(t, err)
	assert.Equal(t, OpenIncidentsState{}, testutil.Recv(t, st.Frames, "the state at once"))

	insertIncident(t, m.store.db, id, "i1", crash.Name, 1)
	m.store.db.Notify(appdb.KeyIncidents)
	assert.Equal(t, OpenIncidentsState{1, SeverityCritical}, testutil.Recv(t, st.Frames, "the incident opening"))

	insertIncident(t, m.store.db, id, "i2", flip.Name, 1)
	_, err = m.store.db.Write.Exec(`UPDATE incidents SET baseline = 1 WHERE id = 'i2'`)
	require.NoError(t, err)
	m.store.db.Notify(appdb.KeyIncidents)
	// Bounded: the baseline incident changes nothing, so the watch must stay
	// silent, against many re-reads of a pump that re-reads at once.
	testutil.NoRecv(t, st.Frames, 50*time.Millisecond, "the baseline incident")

	_, err = m.store.db.Write.Exec(`UPDATE incident_occurrences SET ended_at = started_at, end_reason = 'resolved' WHERE incident_id = 'i1'`)
	require.NoError(t, err)
	m.store.db.Notify(appdb.KeyIncidents)
	assert.Equal(t, OpenIncidentsState{}, testutil.Recv(t, st.Frames, "the last one ending"))
}

// The open incidents watch ends with the read's error when its read fails, and
// cleanly when its context does.
func TestTheOpenIncidentsWatchEndsAsItsReadAndContextDo(t *testing.T) {
	m := newTestMonitor(t)
	ctx, cancel := context.WithCancel(t.Context())
	st, err := m.WatchOpenIncidentsState(ctx)
	require.NoError(t, err)
	testutil.Recv(t, st.Frames, "the state at once")
	cancel()
	testutil.WaitClosed(t, st.Frames, "the watch")
	assert.NoError(t, st.Err())

	_, err = m.store.db.Write.Exec(`ALTER TABLE monitor_targets RENAME TO gone_targets`)
	require.NoError(t, err)
	st, err = m.WatchOpenIncidentsState(t.Context())
	require.NoError(t, err)
	testutil.WaitClosed(t, st.Frames, "the failed watch")
	assert.ErrorContains(t, st.Err(), "read open incidents")
}

// A stored map of unknown signals that does not decode fails the targets read,
// and the watch ends with its error.
func TestATargetThatDoesNotDecodeEndsTheWatch(t *testing.T) {
	m := newTestMonitor(t)
	targetOf(t, m.store, "t")
	_, err := m.store.db.Write.Exec(`UPDATE monitor_targets SET unknown_signals = '{"fake.flip": 1}'`)
	require.NoError(t, err)

	st, err := m.WatchTargetCollection(t.Context())
	require.NoError(t, err)
	testutil.WaitClosed(t, st.Frames, "the watch")
	assert.ErrorContains(t, st.Err(), "read unknown signals")
}

// A subscriber gets the retained alerts, the newest 100, in commit order, then
// one Bookmark; with none, the Bookmark alone. An incident that raised no alert,
// or one of a target whose integration the build lacks, is none.
func TestTheAlertFeedSendsTheRetainedAlertsInCommitOrderThenABookmark(t *testing.T) {
	m := newTestMonitor(t)
	assert.Empty(t, untilBookmark(t, feedAlerts(t, m), alertBookmark), "the Bookmark alone")

	other := insertOther(t, m.store.db)
	markAlerted(t, m.store.db, string(other), t0.Add(time.Hour), 1000)
	id := targetOf(t, m.store, "t")
	insertIncident(t, m.store.db, id, "quiet", crash.Name, 1)
	for n := 0; n <= keepAlerts; n++ {
		insertAlert(t, m.store.db, id, "a"+strconv.Itoa(n), n)
	}

	got := untilBookmark(t, feedAlerts(t, m), alertBookmark)

	require.Len(t, got, keepAlerts)
	for _, f := range got {
		assert.Equal(t, AlertEventFeedFrameAlert, f.Type)
	}
	assert.Equal(t, Alert{
		IncidentID: "a100", TargetID: MonitorTargetID(id), Integration: "fake", TargetKey: "t", TargetLabel: "t",
		SubjectLabel: "Deployment web", SignalLabel: "Gone signal", Severity: SeverityCritical, AlertedAt: t0.Add(100 * time.Minute),
		Seq: 101,
	}, *got[keepAlerts-1].Alert)
	assert.Equal(t, IncidentID("a1"), got[0].Alert.IncidentID, "the oldest leaves the feed")
}

// After the Bookmark, each alert is sent as its occurrence starts, and once: a
// re-read that finds it again, even relabelled, sends nothing.
func TestTheAlertFeedSendsEachAlertOnceAsItIsRaised(t *testing.T) {
	m := newTestMonitor(t)
	id := targetOf(t, m.store, "t")
	alerts := feedAlerts(t, m)
	require.Empty(t, untilBookmark(t, alerts, alertBookmark))
	c := newCommitter(t, m.store, id)
	c.mustAt(0, nothing())

	var web []start
	for at := 5 * time.Minute; at <= 7*time.Minute; at += cadence {
		web = append(web, c.mustAt(at, seeing(crash.Name, "web")).starts...)
	}
	require.Len(t, web, 1)
	f := testutil.Recv(t, alerts, "web's alert")
	assert.Equal(t, IncidentID(web[0].incidentID), f.Alert.IncidentID)
	assert.Equal(t, t0.Add(7*time.Minute), f.Alert.AlertedAt)

	require.NoError(t, m.store.reconcile(t.Context(), "fake", []Target{{Key: "t", Label: "T"}}))
	var api []start
	for at := 10 * time.Minute; at <= 12*time.Minute; at += cadence {
		api = append(api, c.mustAt(at, seeing(crash.Name, "web", "api")).starts...)
	}
	require.Len(t, api, 1)
	f = testutil.Recv(t, alerts, "api's alert")
	assert.Equal(t, IncidentID(api[0].incidentID), f.Alert.IncidentID, "web's is not sent again")
	assert.Equal(t, "T", f.Alert.TargetLabel)
}

// Two alerts committed in the opposite order to their wall times are both sent,
// in the order they committed: a worker samples its time before it commits, and
// another can commit between.
func TestTheAlertFeedSendsAlertsInCommitOrderWhateverTheirTimes(t *testing.T) {
	m := newTestMonitor(t)
	require.NoError(t, m.store.reconcile(t.Context(), "fake", []Target{{Key: "early", Label: "early"}, {Key: "late", Label: "late"}}))
	early, late := targetIDOf(t, m.store.db, "early"), targetIDOf(t, m.store.db, "late")
	alerts := feedAlerts(t, m)
	require.Empty(t, untilBookmark(t, alerts, alertBookmark))
	startAt := func(c *committer, from, to time.Duration) []start {
		var starts []start
		for at := from; at <= to; at += cadence {
			starts = append(starts, c.mustAt(at, seeing(crash.Name, "web")).starts...)
		}
		return starts
	}
	lateC, earlyC := newCommitter(t, m.store, late), newCommitter(t, m.store, early)
	lateC.mustAt(0, nothing())
	earlyC.mustAt(0, nothing())

	require.Len(t, startAt(lateC, 6*time.Minute, 8*time.Minute), 1)
	first := testutil.Recv(t, alerts, "the later alert, committed first")
	require.Len(t, startAt(earlyC, 5*time.Minute, 7*time.Minute), 1)
	second := testutil.Recv(t, alerts, "the earlier alert, committed second")

	assert.Equal(t, MonitorTargetID(late), first.Alert.TargetID)
	assert.Equal(t, MonitorTargetID(early), second.Alert.TargetID)
	assert.True(t, second.Alert.AlertedAt.Before(first.Alert.AlertedAt))
	assert.Greater(t, second.Alert.Seq, first.Alert.Seq)
}

// An alerted incident's delete frees no number: the next alert takes one above
// it, so a subscriber that saw it still sees the next.
func TestADeletedAlertsNumberIsNeverGivenAgain(t *testing.T) {
	m := newTestMonitor(t)
	id := targetOf(t, m.store, "t")
	c := newCommitter(t, m.store, id)
	c.mustAt(0, nothing())
	var web []start
	for at := 5 * time.Minute; at <= 7*time.Minute; at += cadence {
		web = append(web, c.mustAt(at, seeing(crash.Name, "web")).starts...)
	}
	require.Len(t, web, 1)
	alerts := feedAlerts(t, m)
	first := untilBookmark(t, alerts, alertBookmark)
	require.Len(t, first, 1)
	_, err := m.store.db.Write.Exec(`DELETE FROM incidents`)
	require.NoError(t, err)

	var api []start
	for at := 8 * time.Minute; at <= 10*time.Minute; at += cadence {
		api = append(api, c.mustAt(at, seeing(crash.Name, "web", "api")).starts...)
	}
	require.NotEmpty(t, api)
	f := testutil.Recv(t, alerts, "the next alert")
	assert.Greater(t, f.Alert.Seq, first[0].Alert.Seq)
}

// An older alert that returns into the newest 100 as newer incidents are
// deleted is not sent as new; each alert raised after it is.
func TestTheAlertFeedSendsNoOldAlertAsNew(t *testing.T) {
	m := newTestMonitor(t)
	id := targetOf(t, m.store, "t")
	for n := 0; n <= keepAlerts; n++ {
		insertAlert(t, m.store.db, id, "a"+strconv.Itoa(n), n)
	}
	alerts := feedAlerts(t, m)
	require.Len(t, untilBookmark(t, alerts, alertBookmark), keepAlerts)

	_, err := m.store.db.Write.Exec(`DELETE FROM incidents WHERE id IN ('a99', 'a100')`)
	require.NoError(t, err)
	insertAlert(t, m.store.db, id, "new", 200)
	m.store.db.Notify(appdb.KeyIncidents)
	assert.Equal(t, IncidentID("new"), testutil.Recv(t, alerts, "the new alert").Alert.IncidentID)
	insertAlert(t, m.store.db, id, "newer", 300)
	m.store.db.Notify(appdb.KeyIncidents)

	f := testutil.Recv(t, alerts, "the next alert")
	assert.Equal(t, IncidentID("newer"), f.Alert.IncidentID, "a0 is not sent")
}

// With the OS switch off, an incident that alerts adds its notification and no
// delivery, and the alert feed sends nothing for it.
func TestWithTheOSSwitchOffTheAlertFeedSendsNothing(t *testing.T) {
	m := newTestMonitor(t)
	_, err := m.store.db.Write.Exec(settings.UpsertNotificationSetting, settings.NotificationOSEnabledValues(false, 0)...)
	require.NoError(t, err)
	alerts := feedAlerts(t, m)
	require.Empty(t, untilBookmark(t, alerts, alertBookmark))

	incident := alertWeb(t, newCommitter(t, m.store, targetOf(t, m.store, "dev")), seeing(crash.Name, "web"))

	stored := notificationsOf(t, m.store.db)
	require.Contains(t, stored, incident, "the notification is stored")
	assert.False(t, stored[incident].Delivered)
	// A negative assertion: the feed stays silent past a cadence of the fold.
	testutil.NoRecv(t, alerts, 50*time.Millisecond, "an alert with no delivery")
}

// The alert feed sends the alerts it sent before, in the same order, across a
// restart.
func TestTheAlertFeedSendsTheSameAlertsAcrossARestart(t *testing.T) {
	dir := t.TempDir()
	reg := Registration{Name: "fake", Cadence: cadence, Signals: []Signal{crash, flip}, Integration: newFake()}
	feed := func() []IncidentID {
		t.Helper()
		db := appdbtest.OpenIn(t, dir)
		m, err := newTestMonitorOn(t, db, func() time.Time { return t0 }, reg)
		require.NoError(t, err)
		defer func() { require.NoError(t, m.Close()) }()
		if count(t, db, `SELECT count(*) FROM incidents`) == 0 {
			c := newCommitter(t, m.store, targetOf(t, m.store, "dev"))
			require.Len(t, alertAll(t, c, seeing(crash.Name, "web", "api")), 2)
		}
		var ids []IncidentID
		for _, f := range untilBookmark(t, feedAlerts(t, m), alertBookmark) {
			ids = append(ids, f.Alert.IncidentID)
		}
		return ids
	}

	first := feed()
	require.Len(t, first, 2)
	assert.Equal(t, first, feed())
}
