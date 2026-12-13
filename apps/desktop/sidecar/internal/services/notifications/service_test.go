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

package notifications

import (
	"context"
	"database/sql"
	"strings"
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

var t0 = time.UnixMilli(1_700_000_000_000).UTC()

// clock is a test's time, which it moves by hand.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

// newTestService is a service over a fresh app.db, holding at most limit
// notifications, its clock at t0, never started.
func newTestService(t *testing.T, limit int) (*Service, *clock) {
	t.Helper()
	c := &clock{now: t0}
	s, err := newService(appdbtest.Open(t), c.Now, time.Hour, limit)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return s, c
}

// alerted is a monitoring notification for incident id, keyed by it.
func alerted(id string) Notification {
	return Notification{
		EventKey:    "monitor:incident:" + id,
		Category:    CategoryMonitoring,
		EventType:   EventIncidentAlerted,
		Severity:    SeverityWarning,
		Title:       "Crash loop",
		Body:        "web on dev",
		SourceType:  SourceIncident,
		SourceID:    id,
		Labels:      map[string]string{"subject": "web", "target": "dev", "signal": "Crash loop"},
		Destination: &Destination{Type: DestinationIncident, IncidentID: id},
		OccurredAt:  t0,
	}
}

// insert inserts each notification in a transaction of its own.
func insert(t *testing.T, s *Service, ns ...Notification) {
	t.Helper()
	for _, n := range ns {
		require.NoError(t, inTx(t, s, func(tx *sql.Tx) error { return s.On(tx).Insert(t.Context(), n) }))
	}
}

// insertBurst inserts n notifications in one transaction, and notifies once.
func insertBurst(t *testing.T, s *Service, n int) {
	t.Helper()
	require.NoError(t, inTx(t, s, func(tx *sql.Tx) error {
		in := s.On(tx)
		for range n {
			if err := in.Insert(t.Context(), alerted(appdb.NewID())); err != nil {
				return err
			}
		}
		return nil
	}))
	s.db.Notify(appdb.KeyNotifications)
}

// inTx runs fn in a write transaction, committed when it returns nil.
func inTx(t *testing.T, s *Service, fn func(tx *sql.Tx) error) error {
	t.Helper()
	tx, err := s.db.Write.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	if err := fn(tx); err != nil {
		require.NoError(t, tx.Rollback())
		return err
	}
	return tx.Commit()
}

// stored is each notification's event key, with whether it has a delivery.
func stored(t *testing.T, s *Service) map[string]bool {
	t.Helper()
	rows, err := s.db.Read.Query(`SELECT n.event_key, d.seq IS NOT NULL FROM notifications n
		LEFT JOIN os_notification_deliveries d ON d.notification_id = n.id`)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var key string
		var delivered bool
		require.NoError(t, rows.Scan(&key, &delivered))
		out[key] = delivered
	}
	require.NoError(t, rows.Err())
	return out
}

// idOf is the id of the notification keyed for incident id.
func idOf(t *testing.T, s *Service, id string) NotificationID {
	t.Helper()
	var out NotificationID
	require.NoError(t, s.db.Read.QueryRow(`SELECT id FROM notifications WHERE event_key = ?`, alerted(id).EventKey).Scan(&out))
	return out
}

// markRead sets incident id's notification read at, as if read then.
func markRead(t *testing.T, s *Service, id string, at time.Time) {
	t.Helper()
	_, err := s.db.Write.Exec(`UPDATE notifications SET read_at = ? WHERE event_key = ?`, at.UnixMilli(), alerted(id).EventKey)
	require.NoError(t, err)
}

// A notification's times are UTC, as the GraphQL Time scalar promises, on a
// machine in any zone.
func TestANotificationsTimesAreUTC(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id))

	n, err := s.MarkRead(t.Context(), idOf(t, s, id))

	require.NoError(t, err)
	require.NotNil(t, n.ReadAt)
	for _, at := range []time.Time{n.OccurredAt, n.CreatedAt, *n.ReadAt} {
		assert.Equal(t, time.UTC, at.Location())
	}
}

// An insert writes the notification as given, unread, and its delivery.
func TestInsertWritesTheNotificationAndItsDelivery(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id))

	var category, eventType, severity, title, body, sourceType, sourceID, labels, destination string
	var occurredAt, createdAt int64
	var readAt *int64
	require.NoError(t, s.db.Read.QueryRow(`SELECT category, event_type, severity, title, body, source_type, source_id,
		labels_json, destination_json, occurred_at, created_at, read_at FROM notifications`).
		Scan(&category, &eventType, &severity, &title, &body, &sourceType, &sourceID, &labels, &destination, &occurredAt, &createdAt, &readAt))
	assert.Equal(t, []any{"monitoring", "incident_alerted", "warning", "Crash loop", "web on dev", "incident", id},
		[]any{category, eventType, severity, title, body, sourceType, sourceID})
	assert.JSONEq(t, `{"subject":"web","target":"dev","signal":"Crash loop"}`, labels)
	assert.JSONEq(t, `{"type":"incident","incidentID":"`+id+`"}`, destination)
	assert.Equal(t, t0.UnixMilli(), occurredAt)
	assert.Equal(t, t0.UnixMilli(), createdAt)
	assert.Nil(t, readAt)
	assert.Equal(t, map[string]bool{alerted(id).EventKey: true}, stored(t, s))
}

// A notification keeps the cluster it was inserted with, and one inserted with
// none reads back with none.
func TestANotificationKeepsItsCluster(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	withCluster, withNone := appdb.NewID(), appdb.NewID()
	n := alerted(withCluster)
	n.ClusterID = new(apimeta.ClusterID("cluster-1"))
	insert(t, s, n, alerted(withNone))

	got, err := s.MarkRead(t.Context(), idOf(t, s, withCluster))
	require.NoError(t, err)
	assert.Equal(t, new(apimeta.ClusterID("cluster-1")), got.ClusterID)
	got, err = s.MarkRead(t.Context(), idOf(t, s, withNone))
	require.NoError(t, err)
	assert.Nil(t, got.ClusterID)
}

// The same event inserted twice is one row and one delivery, and no error.
func TestTheSameEventInsertedTwiceAddsOneRow(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id), alerted(id))

	var deliveries int
	require.NoError(t, s.db.Read.QueryRow(`SELECT count(*) FROM os_notification_deliveries`).Scan(&deliveries))
	assert.Equal(t, 1, deliveries)
	assert.Len(t, stored(t, s), 1)
}

// New holds the cap, and a notification with no labels or destination stores
// an empty object and NULL.
func TestNewStoresANotificationWithNoLabelsOrDestination(t *testing.T) {
	t.Parallel()
	s, err := New(appdbtest.Open(t), time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	assert.Equal(t, maxNotifications, s.limit)
	n := alerted(appdb.NewID())
	n.Labels, n.Destination = nil, nil
	insert(t, s, n)

	var labels string
	var destination sql.NullString
	require.NoError(t, s.db.Read.QueryRow(`SELECT labels_json, destination_json FROM notifications`).Scan(&labels, &destination))
	assert.Equal(t, "{}", labels)
	assert.False(t, destination.Valid)
}

// An insert the database refuses is an error, and writes no delivery.
func TestAnInsertTheDatabaseRefusesIsAnError(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	_, err := s.db.Write.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)

	assert.Error(t, inTx(t, s, func(tx *sql.Tx) error { return s.On(tx).Insert(t.Context(), alerted(appdb.NewID())) }))
	assert.Empty(t, stored(t, s))
}

// With the OS switch off, an insert adds the notification and no delivery.
func TestWithTheOSSwitchOffAnInsertAddsNoDelivery(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	_, err := s.db.Write.Exec(settings.UpsertNotificationSetting, settings.NotificationOSEnabledValues(false, 0)...)
	require.NoError(t, err)
	id := appdb.NewID()
	insert(t, s, alerted(id))

	assert.Equal(t, map[string]bool{alerted(id).EventKey: false}, stored(t, s))
}

// A category, an event type or a destination type the service lacks is
// refused, and so is a value over a bound, text that is not UTF-8, or a
// notification out of shape.
func TestInsertRefusesWhatTheServiceLacks(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	labels := map[string]string{}
	for i := range maxLabels + 1 {
		labels[string(rune('a'+i))] = "x"
	}
	for name, change := range map[string]func(n *Notification){
		"no event key":           func(n *Notification) { n.EventKey = "" },
		"an event key over 256":  func(n *Notification) { n.EventKey = strings.Repeat("k", 257) },
		"a category":             func(n *Notification) { n.Category = "billing" },
		"an event type":          func(n *Notification) { n.EventType = "incident_resolved" },
		"a severity":             func(n *Notification) { n.Severity = "loud" },
		"no title":               func(n *Notification) { n.Title = "" },
		"a title over 256":       func(n *Notification) { n.Title = strings.Repeat("t", 257) },
		"a body over 1024":       func(n *Notification) { n.Body = strings.Repeat("b", 1025) },
		"a label over 256":       func(n *Notification) { n.Labels = map[string]string{"subject": strings.Repeat("l", 257)} },
		"a label with no name":   func(n *Notification) { n.Labels = map[string]string{"": "x"} },
		"a title not UTF-8":      func(n *Notification) { n.Title = "\xff" },
		"a body not UTF-8":       func(n *Notification) { n.Body = "\xff" },
		"a label not UTF-8":      func(n *Notification) { n.Labels = map[string]string{"subject": strings.Repeat("\xff", 256)} },
		"a label name not UTF-8": func(n *Notification) { n.Labels = map[string]string{"\xff": "x"} },
		"more than 8 labels":     func(n *Notification) { n.Labels = labels },
		"a source with no id":    func(n *Notification) { n.SourceID = "" },
		"an id with no source":   func(n *Notification) { n.SourceType = "" },
		"a destination type":     func(n *Notification) { n.Destination = &Destination{Type: "chat"} },
		"an incident with no id": func(n *Notification) { n.Destination = &Destination{Type: DestinationIncident} },
	} {
		n := alerted(appdb.NewID())
		change(&n)
		err := inTx(t, s, func(tx *sql.Tx) error { return s.On(tx).Insert(t.Context(), n) })
		assert.ErrorIs(t, err, ErrInvalid, name)
	}
	assert.Empty(t, stored(t, s))

	at := alerted(appdb.NewID())
	at.Title, at.Body = strings.Repeat("t", 256), strings.Repeat("b", 1024)
	at.Labels = map[string]string{"subject": strings.Repeat("s", 256), "target": strings.Repeat("t", 256)}
	at.Destination = nil
	insert(t, s, at)
	assert.Len(t, stored(t, s), 1, "a notification at every bound, with no destination, is stored")
}

// The cap deletes read rows first, oldest first, then unread ones the same way.
func TestTheCapDeletesReadRowsFirst(t *testing.T) {
	t.Parallel()
	for name, read := range map[string]bool{"read": true, "unread": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, c := newTestService(t, 3)
			ids := []string{appdb.NewID(), appdb.NewID(), appdb.NewID()}
			for _, id := range ids {
				insert(t, s, alerted(id))
				if read {
					markRead(t, s, id, c.now)
				}
				c.now = c.now.Add(time.Second)
			}
			fresh := appdb.NewID()
			insert(t, s, alerted(fresh))

			assert.Equal(t, map[string]bool{
				alerted(ids[1]).EventKey: true, alerted(ids[2]).EventKey: true, alerted(fresh).EventKey: true,
			}, stored(t, s))
		})
	}
}

// With the clock set back behind a full table of unread rows, a transaction
// that inserts two keeps both, with their deliveries, and deletes the oldest of
// the rows stored before it.
func TestTheCapKeepsATransactionsRowsWhenTheClockGoesBack(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, 3)
	ids := []string{appdb.NewID(), appdb.NewID(), appdb.NewID()}
	for _, id := range ids {
		insert(t, s, alerted(id))
		c.now = c.now.Add(time.Second)
	}
	c.now = t0.Add(-time.Hour)
	a, b := appdb.NewID(), appdb.NewID()
	require.NoError(t, inTx(t, s, func(tx *sql.Tx) error {
		in := s.On(tx)
		if err := in.Insert(t.Context(), alerted(a)); err != nil {
			return err
		}
		return in.Insert(t.Context(), alerted(b))
	}))

	assert.Equal(t, map[string]bool{
		alerted(ids[2]).EventKey: true, alerted(a).EventKey: true, alerted(b).EventKey: true,
	}, stored(t, s))
}

// A transaction that inserts more than the cap deletes every row stored before
// it, then its own first inserted first, even when the clock goes back before
// its last insert.
func TestATransactionOverTheCapKeepsItsLastInserted(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, 3)
	insert(t, s, alerted(appdb.NewID()))
	ids := []string{appdb.NewID(), appdb.NewID(), appdb.NewID(), appdb.NewID()}
	require.NoError(t, inTx(t, s, func(tx *sql.Tx) error {
		in := s.On(tx)
		for i, id := range ids {
			if i == len(ids)-1 {
				c.now = t0.Add(-time.Hour)
			}
			if err := in.Insert(t.Context(), alerted(id)); err != nil {
				return err
			}
		}
		return nil
	}))

	assert.Equal(t, map[string]bool{
		alerted(ids[1]).EventKey: true, alerted(ids[2]).EventKey: true, alerted(ids[3]).EventKey: true,
	}, stored(t, s))
}

// Of rows stored before that share a created_at, as one transaction's do, the
// lowest id goes first, so every run deletes the same rows; read rows go before
// unread ones.
func TestRowsThatShareACreatedAtGoLowestIDFirst(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, 3)
	ids := []string{appdb.NewID(), appdb.NewID(), appdb.NewID()}
	require.NoError(t, inTx(t, s, func(tx *sql.Tx) error {
		in := s.On(tx)
		for _, id := range ids {
			if err := in.Insert(t.Context(), alerted(id)); err != nil {
				return err
			}
		}
		return nil
	}))

	insert(t, s, alerted(appdb.NewID()))
	assert.NotContains(t, stored(t, s), alerted(ids[0]).EventKey, "the lowest id goes first")
	assert.Len(t, stored(t, s), 3)

	markRead(t, s, ids[2], t0)
	insert(t, s, alerted(appdb.NewID()))
	assert.NotContains(t, stored(t, s), alerted(ids[2]).EventKey, "the read row goes before the older unread one")
	assert.Contains(t, stored(t, s), alerted(ids[1]).EventKey)
}

// The table holds the cap the moment an insert's transaction commits, with no
// sweep run, and a row the cap deletes takes its delivery with it.
func TestTheTableNeverHoldsMoreThanTheCap(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, 3)
	for range 10 {
		insert(t, s, alerted(appdb.NewID()))
		c.now = c.now.Add(time.Millisecond)
		var notifications, deliveries int
		require.NoError(t, s.db.Read.QueryRow(`SELECT (SELECT count(*) FROM notifications), (SELECT count(*) FROM os_notification_deliveries)`).
			Scan(&notifications, &deliveries))
		assert.LessOrEqual(t, notifications, 3)
		assert.Equal(t, notifications, deliveries)
	}
}

// A mark read sets read_at once, notifies, and answers the notification; a
// second leaves it as it was, and an id no notification has is ErrNotFound.
func TestMarkReadSetsReadAtOnce(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id))
	rx := s.db.ListenForChanges(appdb.KeyNotifications)
	defer rx.Close()

	got, err := s.MarkRead(t.Context(), idOf(t, s, id))
	require.NoError(t, err)
	testutil.Recv(t, rx.Chan(), "the mark read's notice")
	require.NotNil(t, got.ReadAt)
	assert.Equal(t, t0, *got.ReadAt)
	c.now = c.now.Add(time.Hour)
	again, err := s.MarkRead(t.Context(), idOf(t, s, id))
	require.NoError(t, err)
	assert.Equal(t, got, again, "the second leaves it as it was")
	// A negative assertion: the second changed nothing, so it may send no notice.
	testutil.NoRecv(t, rx.Chan(), 50*time.Millisecond, "a notice for no change")

	_, err = s.MarkRead(t.Context(), NotificationID(appdb.NewID()))
	assert.ErrorIs(t, err, ErrNotFound)
}

// Mark all read marks the unread rows it finds and answers how many; a
// notification that commits after it stays unread.
func TestMarkAllReadLeavesALaterNotificationUnread(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	first, second := appdb.NewID(), appdb.NewID()
	insert(t, s, alerted(first), alerted(second))
	markRead(t, s, first, t0)

	n, err := s.MarkAllRead(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	later := appdb.NewID()
	insert(t, s, alerted(later))

	var unread []string
	rows, err := s.db.Read.Query(`SELECT event_key FROM notifications WHERE read_at IS NULL`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var key string
		require.NoError(t, rows.Scan(&key))
		unread = append(unread, key)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{alerted(later).EventKey}, unread)
}

// The sweep counts from read_at: a 40-day-old notification read today is kept,
// one read 31 days ago is deleted, and an unread one of any age is kept.
func TestTheSweepDeletesWhatWasReadPastTheRetention(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, maxNotifications)
	old, stale, unread := appdb.NewID(), appdb.NewID(), appdb.NewID()
	insert(t, s, alerted(old), alerted(stale), alerted(unread))
	c.now = t0.Add(40 * 24 * time.Hour)
	markRead(t, s, old, c.now)
	markRead(t, s, stale, c.now.Add(-31*24*time.Hour))

	deleted, err := s.sweep(t.Context())
	require.NoError(t, err)
	assert.True(t, deleted)
	assert.Equal(t, map[string]bool{alerted(old).EventKey: true, alerted(unread).EventKey: true}, stored(t, s))

	deleted, err = s.sweep(t.Context())
	require.NoError(t, err)
	assert.False(t, deleted, "a sweep that finds nothing deletes nothing")
}

// The sweep follows the retention setting.
func TestTheSweepFollowsTheRetentionSetting(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, maxNotifications)
	args, err := settings.NotificationRetentionDaysValues(1, 0)
	require.NoError(t, err)
	_, err = s.db.Write.Exec(settings.UpsertNotificationSetting, args...)
	require.NoError(t, err)
	id := appdb.NewID()
	insert(t, s, alerted(id))
	markRead(t, s, id, t0)
	c.now = t0.Add(25 * time.Hour)

	deleted, err := s.sweep(t.Context())
	require.NoError(t, err)
	assert.True(t, deleted)
	assert.Empty(t, stored(t, s))
}

// Started, the service sweeps at once and then on its cadence, and notifies a
// sweep that deleted.
func TestTheSweepRunsOnItsCadenceAndNotifiesADelete(t *testing.T) {
	t.Parallel()
	c := &clock{now: t0}
	s, err := newService(appdbtest.Open(t), c.Now, time.Millisecond, maxNotifications)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	rx := s.db.ListenForChanges(appdb.KeyNotifications)
	defer rx.Close()
	stale := func() {
		id := appdb.NewID()
		insert(t, s, alerted(id))
		markRead(t, s, id, t0.Add(-31*24*time.Hour))
	}

	stale()
	stop, err := s.Start(t.Context())
	require.NoError(t, err)
	// Joins the sweep before the service closes, should the test end early.
	t.Cleanup(func() { require.NoError(t, stop(context.Background())) })
	testutil.Recv(t, rx.Chan(), "the first sweep's notice")
	assert.Empty(t, stored(t, s))

	// The first sweep is done, so a tick deletes this one.
	stale()
	testutil.Recv(t, rx.Chan(), "a later sweep's notice")
	assert.Empty(t, stored(t, s))
	require.NoError(t, stop(context.Background()))
	require.NoError(t, stop(context.Background()), "a second stop is a no-op")
}
