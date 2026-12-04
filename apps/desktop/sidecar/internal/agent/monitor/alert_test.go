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
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// An occurrence that starts alerts or queues a triage as the setting, the
// occurrence and its incident say: with automatic triage off, the incident's
// first ordinary one alerts unless an automatic triage is queued; on, only the incident's first ordinary occurrence and its third queue
// one, a queued automatic triage answers for it, and a queued manual one alerts.
func TestAnOccurrenceAlertsOrQueuesByTheRule(t *testing.T) {
	opens := incidentAtStart{opens: true}
	stillBaseline := incidentAtStart{baseline: true}
	ordinary := incidentAtStart{}
	for name, c := range map[string]struct {
		automatic, baseline bool
		number              int
		incident            incidentAtStart
		want                startRule
	}{
		"off, ordinary":                       {number: 1, incident: opens, want: startRule{alerts: true}},
		"off, a later ordinary":               {number: 2, incident: ordinary},
		"off, the first ordinary":             {number: 2, incident: stillBaseline, want: startRule{alerts: true}},
		"off, an automatic triage queued":     {number: 1, incident: incidentAtStart{opens: true, queued: triggerAutomatic}},
		"off, a manual triage queued":         {number: 1, incident: incidentAtStart{opens: true, queued: triggerManual}, want: startRule{alerts: true}},
		"off, baseline":                       {baseline: true, number: 1, incident: opens},
		"on, baseline":                        {automatic: true, baseline: true, number: 1, incident: opens},
		"on, a baseline third":                {automatic: true, baseline: true, number: 3, incident: stillBaseline},
		"on, one that opens":                  {automatic: true, number: 1, incident: opens, want: startRule{queues: true}},
		"on, the first ordinary":              {automatic: true, number: 2, incident: stillBaseline, want: startRule{queues: true}},
		"on, the second":                      {automatic: true, number: 2, incident: ordinary},
		"on, the third":                       {automatic: true, number: 3, incident: ordinary, want: startRule{queues: true}},
		"on, a first ordinary that is third":  {automatic: true, number: 3, incident: stillBaseline, want: startRule{queues: true}},
		"on, the fourth":                      {automatic: true, number: 4, incident: ordinary},
		"on, an automatic triage queued":      {automatic: true, number: 3, incident: incidentAtStart{queued: triggerAutomatic}},
		"on, a manual triage queued":          {automatic: true, number: 2, incident: incidentAtStart{baseline: true, queued: triggerManual}, want: startRule{alerts: true}},
		"on, a manual triage queued, a later": {automatic: true, number: 4, incident: incidentAtStart{queued: triggerManual}},
	} {
		assert.Equal(t, c.want, ruleAtStart(c.automatic, c.baseline, c.number, c.incident), name)
	}
}

// An automatic triage alerts when it answers attention or fails; a dismiss and
// every manual triage raise nothing.
func TestATriagesOutcomeAlertsByTheRule(t *testing.T) {
	attention := triageOutcome{state: TriageStateDone, verdict: TriageVerdictAttention}
	dismiss := triageOutcome{state: TriageStateDone, verdict: TriageVerdictDismiss}
	failed := failedOutcome(TriageCodeRunFailed)
	assert.True(t, attention.alerts(triggerAutomatic))
	assert.True(t, failed.alerts(triggerAutomatic))
	assert.False(t, dismiss.alerts(triggerAutomatic))
	for _, o := range []triageOutcome{attention, dismiss, failed} {
		assert.False(t, o.alerts(triggerManual))
	}
}

// storedNotification is a notification row as the monitor writes it.
type storedNotification struct {
	EventKey, Category, EventType, Severity, Title, Body, SourceType, SourceID, Labels, Destination string
	OccurredAt                                                                                      int64
	Delivered                                                                                       bool
}

// refuseNotifications makes every insert into notifications fail.
func refuseNotifications(t *testing.T, db *appdb.DB) {
	t.Helper()
	_, err := db.Write.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
}

// notificationsOf is every notification in db, by its source's id, else its own.
func notificationsOf(t *testing.T, db *appdb.DB) map[string]storedNotification {
	t.Helper()
	rows, err := db.Read.Query(`SELECT n.event_key, n.category, n.event_type, n.severity, n.title, n.body,
		coalesce(n.source_type, ''), coalesce(n.source_id, n.id), n.labels, coalesce(n.destination, ''), n.occurred_at, d.seq IS NOT NULL
		FROM notifications n LEFT JOIN os_notification_deliveries d ON d.notification_id = n.id`)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]storedNotification{}
	for rows.Next() {
		var n storedNotification
		require.NoError(t, rows.Scan(&n.EventKey, &n.Category, &n.EventType, &n.Severity, &n.Title, &n.Body, &n.SourceType, &n.SourceID,
			&n.Labels, &n.Destination, &n.OccurredAt, &n.Delivered))
		out[n.SourceID] = n
	}
	require.NoError(t, rows.Err())
	return out
}

// alertWeb folds r's crash over c's target until its occurrence starts, which
// alerts it, and answers its incident's id.
func alertWeb(t *testing.T, c *committer, r Reading) string {
	t.Helper()
	ids := alertAll(t, c, r)
	require.Len(t, ids, 1)
	return ids[0]
}

// alertAll folds r over c's target until its occurrences start, and answers
// their incidents' ids.
func alertAll(t *testing.T, c *committer, r Reading) []string {
	t.Helper()
	c.mustAt(0, nothing())
	var ids []string
	for at := 5 * time.Minute; at <= 7*time.Minute; at += cadence {
		for _, s := range c.mustAt(at, r).starts {
			ids = append(ids, s.incidentID)
		}
	}
	return ids
}

// An incident that alerts adds one notification and its delivery in the fold
// that sets alerted_at, with what the README's monitoring producer lists, and
// the fold notifies them after its commit.
func TestAnIncidentThatAlertsAddsOneNotification(t *testing.T) {
	st := openTestStore(t)
	id := targetOf(t, st, "dev")
	rx := st.db.ListenForChanges(appdb.KeyNotifications)
	defer rx.Close()

	incident := alertWeb(t, newCommitter(t, st, id), seeing(crash.Name, "web"))

	testutil.Recv(t, rx.Chan(), "the fold's notice")
	_, at := incidentAlert(t, st.db, incident)
	got := notificationsOf(t, st.db)
	require.Len(t, got, 1)
	n := got[incident]
	assert.Equal(t, storedNotification{
		EventKey: "monitor:incident:" + incident, Category: "monitoring", EventType: "incident_alerted", Severity: "warning",
		Title: "Crash", Body: "Deployment web on dev", SourceType: "incident", SourceID: incident,
		Labels: n.Labels, Destination: n.Destination, OccurredAt: at, Delivered: true,
	}, n)
	assert.JSONEq(t, `{"subject":"Deployment web","target":"dev","signal":"Crash"}`, n.Labels)
	assert.JSONEq(t, `{"type":"incident","incidentID":"`+incident+`"}`, n.Destination)
}

// A fold that fails after its incident alerts adds neither the notification nor
// its delivery.
func TestAFoldThatFailsAddsNoNotification(t *testing.T) {
	st := openTestStore(t)
	id := targetOf(t, st, "dev")
	c := newCommitter(t, st, id)
	c.mustAt(0, nothing())
	_, err := st.db.Write.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON incident_occurrences BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)

	for at := 5 * time.Minute; at <= 7*time.Minute; at += cadence {
		_, _ = c.at(at, seeing(crash.Name, "web"))
	}
	assert.Zero(t, count(t, st.db, `SELECT count(*) FROM incidents`))
	assert.Zero(t, count(t, st.db, `SELECT (SELECT count(*) FROM notifications) + (SELECT count(*) FROM os_notification_deliveries)`))
}

// An incident whose subject and target labels are each at the monitor's bound
// commits, and so does its notification.
func TestAnIncidentAtTheMonitorsBoundsCommitsWithItsNotification(t *testing.T) {
	st := openTestStore(t)
	label := strings.Repeat("t", MaxLabelBytes)
	require.NoError(t, st.reconcile(t.Context(), "fake", []Target{{Key: "dev", Label: label}}))
	r := seeing(crash.Name, "web")
	r.Observations[0].Subject.Label = strings.Repeat("s", MaxLabelBytes)

	incident := alertWeb(t, newCommitter(t, st, targetIDOf(t, st.db, "dev")), r)

	assert.Contains(t, notificationsOf(t, st.db), incident)
}

// A target listed with a label over the bound is stored cut to it, at a rune
// boundary, and an incident on it alerts and commits with its notification.
func TestATargetLabelOverTheBoundIsCutWhereItIsStored(t *testing.T) {
	st := openTestStore(t)
	label := strings.Repeat("t", MaxLabelBytes-1) + strings.Repeat("é", 22)
	require.NoError(t, st.reconcile(t.Context(), "fake", []Target{{Key: "dev", Label: label}}))
	var stored string
	require.NoError(t, st.db.Read.QueryRow(`SELECT label FROM monitor_targets`).Scan(&stored))
	assert.Equal(t, strings.Repeat("t", MaxLabelBytes-1), stored, "cut before the rune the bound splits")
	assert.True(t, utf8.ValidString(stored))

	require.NoError(t, st.reconcile(t.Context(), "fake", []Target{{Key: "dev", Label: label}}))
	assert.Equal(t, 1, count(t, st.db, `SELECT count(*) FROM monitor_targets`), "a listing that cuts to the stored label changes nothing")

	incident := alertWeb(t, newCommitter(t, st, targetIDOf(t, st.db, "dev")), seeing(crash.Name, "web"))
	assert.Contains(t, notificationsOf(t, st.db), incident)
}

// A target listed with a label not UTF-8 is stored without its bad bytes, and
// an incident on it alerts and commits with its notification.
func TestATargetLabelNotUTF8IsStoredWithoutItsBadBytes(t *testing.T) {
	st := openTestStore(t)
	require.NoError(t, st.reconcile(t.Context(), "fake", []Target{{Key: "dev", Label: strings.Repeat("\xff", MaxLabelBytes) + "dev"}}))
	var stored string
	require.NoError(t, st.db.Read.QueryRow(`SELECT label FROM monitor_targets`).Scan(&stored))
	assert.Equal(t, "dev", stored)

	incident := alertWeb(t, newCommitter(t, st, targetIDOf(t, st.db, "dev")), seeing(crash.Name, "web"))
	assert.Contains(t, notificationsOf(t, st.db), incident)
}

// A baseline incident adds no notification.
func TestABaselineIncidentAddsNoNotification(t *testing.T) {
	st := openTestStore(t)
	id := targetOf(t, st, "dev")
	c := newCommitter(t, st, id)
	for at := time.Duration(0); at <= 2*time.Minute; at += cadence {
		c.mustAt(at, seeing(crash.Name, "web"))
	}
	require.Equal(t, 1, count(t, st.db, `SELECT count(*) FROM incidents WHERE baseline = 1`))
	assert.Empty(t, notificationsOf(t, st.db))
}

// A triage's outcome that alerts adds one notification; one that reaches an
// incident already alerted adds none, even once the first is read and swept.
func TestATriageOutcomeThatAlertsAddsOneNotification(t *testing.T) {
	st := openTestStore(t)
	insertTriageTarget(t, st.db, "t1", "k1")
	insertIncident(t, st.db, "t1", "i1", "fake.crash", 1)
	failed := failedOutcome(TriageCodeUnavailable)
	finish := func(request string) {
		t.Helper()
		_, err := st.db.Write.Exec(`UPDATE incidents SET triage_state = 'none', triage_trigger = NULL, triage_error = NULL`)
		require.NoError(t, err)
		queueAs(t, st.db, "i1", request, triggerAutomatic, nil)
		require.NoError(t, st.finishTriage(t.Context(), triageRequest{id: request, trigger: triggerAutomatic, incidentID: "i1"}, failed))
	}

	finish("r1")
	got := notificationsOf(t, st.db)
	require.Len(t, got, 1)
	assert.Equal(t, "Deployment web on Target k1", got["i1"].Body)

	// The sweep's delete of the read notification, which takes its event key.
	_, err := st.db.Write.Exec(`DELETE FROM notifications`)
	require.NoError(t, err)
	finish("r2")
	assert.Empty(t, notificationsOf(t, st.db), "the insert follows the change, never the rule")
}

// A triage outcome whose notification fails writes nothing: the triage stays
// queued, its incident unalerted.
func TestATriageOutcomeWhoseNotificationFailsWritesNothing(t *testing.T) {
	st := openTestStore(t)
	insertTriageTarget(t, st.db, "t1", "k1")
	insertIncident(t, st.db, "t1", "i1", "fake.crash", 1)
	queueAs(t, st.db, "i1", "r1", triggerAutomatic, nil)
	refuseNotifications(t, st.db)

	req := triageRequest{id: "r1", trigger: triggerAutomatic, incidentID: "i1"}
	require.Error(t, st.finishTriage(t.Context(), req, failedOutcome(TriageCodeUnavailable)))

	assert.Equal(t, 1, count(t, st.db, `SELECT count(*) FROM incidents WHERE id = 'i1' AND triage_state = 'queued' AND alerted_at IS NULL`))
}

// A dismissed automatic triage adds no notification.
func TestADismissedAutomaticTriageAddsNoNotification(t *testing.T) {
	st := openTestStore(t)
	insertTriageTarget(t, st.db, "t1", "k1")
	insertIncident(t, st.db, "t1", "i1", "fake.crash", 1)
	queueAs(t, st.db, "i1", "r1", triggerAutomatic, nil)
	dismissed := outcomeOf(TriageResult{Status: TriageRunSucceeded, Report: "DISMISS\nfine"}, nil)

	require.NoError(t, st.finishTriage(t.Context(), triageRequest{id: "r1", trigger: triggerAutomatic, incidentID: "i1"}, dismissed))
	assert.Equal(t, int64(-1), alertedAt(t, st.db, "i1"))
	assert.Empty(t, notificationsOf(t, st.db))
}

// A setting write that fails three queued automatic triages adds three
// notifications in its transaction.
func TestASettingWriteThatFailsThreeTriagesAddsThreeNotifications(t *testing.T) {
	tr := &fakeTriager{}
	m, db := startTriageMonitor(t, tr)
	*tr = *newFakeTriager(db)
	require.NoError(t, m.SetTriageModel(t.Context(), &testModel))
	for _, id := range []string{"i2", "i3", "i4"} {
		insertIncident(t, db, "t1", id, "fake.flip", 1)
		queueAs(t, db, id, "r-"+id, triggerAutomatic, nil)
	}

	require.NoError(t, m.SetTriageModel(t.Context(), nil))

	got := notificationsOf(t, db)
	assert.Len(t, got, 3)
	for _, id := range []string{"i2", "i3", "i4"} {
		assert.True(t, got[id].Delivered, id)
	}
}

// A setting write whose notification fails writes nothing: the setting stays,
// and the triage it would fail stays queued.
func TestASettingWriteWhoseNotificationFailsWritesNothing(t *testing.T) {
	tr := &fakeTriager{}
	m, db := startTriageMonitor(t, tr)
	*tr = *newFakeTriager(db)
	require.NoError(t, m.SetTriageModel(t.Context(), &testModel))
	insertIncident(t, db, "t1", "i2", "fake.flip", 1)
	queueAs(t, db, "i2", "r-i2", triggerAutomatic, nil)
	refuseNotifications(t, db)

	require.Error(t, m.SetTriageModel(t.Context(), nil))

	assert.Equal(t, 1, count(t, db, `SELECT count(*) FROM settings WHERE key = 'monitoring.triage.model' AND value IS NOT NULL`), "the setting stays")
	assert.Equal(t, 1, count(t, db, `SELECT count(*) FROM incidents WHERE id = 'i2' AND triage_state = 'queued' AND alerted_at IS NULL`))
}

// A start that finds three automatic triages stranded adds three notifications.
func TestAStartThatFindsThreeStrandedAddsThreeNotifications(t *testing.T) {
	db := appdbtest.Open(t)
	insertTriageTarget(t, db, "t1", "k1")
	for _, id := range []string{"i1", "i2", "i3"} {
		insertIncident(t, db, "t1", id, "fake.crash", 1)
		queueAs(t, db, id, "r-"+id, triggerAutomatic, nil)
	}
	insertIncident(t, db, "t1", "manual", "fake.crash", 1)
	queueAs(t, db, "manual", "r-manual", triggerManual, nil)

	startTriageMonitorOn(t, db, newFakeTriager(db))

	got := notificationsOf(t, db)
	assert.Len(t, got, 3)
	assert.NotContains(t, got, "manual")
}

// deliveryOrder is each delivered notification's source id, in delivery order.
func deliveryOrder(t *testing.T, db *appdb.DB) []string {
	t.Helper()
	rows, err := db.Read.Query(`SELECT n.source_id FROM os_notification_deliveries d JOIN notifications n ON n.id = d.notification_id ORDER BY d.seq`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		out = append(out, id)
	}
	require.NoError(t, rows.Err())
	return out
}

// Triages failed together deliver their alerts in their incidents' id order,
// whatever order the incidents were stored in: at a start and on a setting write.
func TestTriagesFailedTogetherDeliverInIDOrder(t *testing.T) {
	seeded := []string{"i4", "i2", "i5", "i3"}
	t.Run("stranded", func(t *testing.T) {
		db := appdbtest.Open(t)
		insertTriageTarget(t, db, "t1", "k1")
		for _, id := range seeded {
			insertIncident(t, db, "t1", id, "fake.crash", 1)
			queueAs(t, db, id, "r-"+id, triggerAutomatic, nil)
		}

		startTriageMonitorOn(t, db, newFakeTriager(db))

		assert.Equal(t, []string{"i2", "i3", "i4", "i5"}, deliveryOrder(t, db))
	})
	t.Run("setting write", func(t *testing.T) {
		tr := &fakeTriager{}
		m, db := startTriageMonitor(t, tr)
		*tr = *newFakeTriager(db)
		require.NoError(t, m.SetTriageModel(t.Context(), &testModel))
		for _, id := range seeded {
			insertIncident(t, db, "t1", id, "fake.flip", 1)
			queueAs(t, db, id, "r-"+id, triggerAutomatic, nil)
		}

		require.NoError(t, m.SetTriageModel(t.Context(), nil))

		assert.Equal(t, []string{"i2", "i3", "i4", "i5"}, deliveryOrder(t, db))
	})
}

// A start whose stranded triage's notification fails writes nothing: the
// triage stays queued.
func TestAStartWhoseStrandedNotificationFailsWritesNothing(t *testing.T) {
	st := openTestStore(t)
	insertTriageTarget(t, st.db, "t1", "k1")
	insertIncident(t, st.db, "t1", "i1", "fake.crash", 1)
	queueAs(t, st.db, "i1", "r1", triggerAutomatic, nil)
	refuseNotifications(t, st.db)

	require.Error(t, st.failStrandedTriages(t.Context()))

	assert.Equal(t, 1, count(t, st.db, `SELECT count(*) FROM incidents WHERE id = 'i1' AND triage_state = 'queued' AND alerted_at IS NULL`))
}

// A transaction that alerts three incidents at the cap leaves the cap's count.
func TestAlertsAtTheCapLeaveTheCapsCount(t *testing.T) {
	db := appdbtest.Open(t)
	insertTriageTarget(t, db, "t1", "k1")
	_, err := db.Write.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000)
		INSERT INTO notifications (id, event_key, category, event_type, severity, title, body, occurred_at, created_at)
		SELECT 'n' || i, 'k' || i, 'monitoring', 'incident_alerted', 'info', 'old', '', 0, 0 FROM n`)
	require.NoError(t, err)
	for _, id := range []string{"i1", "i2", "i3"} {
		insertIncident(t, db, "t1", id, "fake.crash", 1)
		queueAs(t, db, id, "r-"+id, triggerAutomatic, nil)
	}

	startTriageMonitorOn(t, db, newFakeTriager(db))

	assert.Equal(t, 1000, count(t, db, `SELECT count(*) FROM notifications`))
	assert.Equal(t, 3, count(t, db, `SELECT count(*) FROM notifications WHERE source_type = 'incident'`))
}
