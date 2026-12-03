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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
)

// subscribeFeed opens the OS feed for the test's length.
func subscribeFeed(t *testing.T, s *Service) *Stream[OSNotificationEventFeedFrame] {
	t.Helper()
	st, err := s.SubscribeOSNotificationEventFeed(t.Context())
	require.NoError(t, err)
	return st
}

// nextEvent is the feed's next frame, which must carry a delivery.
func nextEvent(t *testing.T, st *Stream[OSNotificationEventFeedFrame]) OSNotificationDelivery {
	t.Helper()
	f := testutil.Recv(t, st.Frames, "an event")
	require.Equal(t, OSNotificationEventFeedFrameEvent, f.Type)
	require.NotNil(t, f.Delivery)
	return *f.Delivery
}

// nextBookmark takes the feed's next frame, which must be the Bookmark.
func nextBookmark(t *testing.T, st *Stream[OSNotificationEventFeedFrame]) {
	t.Helper()
	f := testutil.Recv(t, st.Frames, "the Bookmark")
	require.Equal(t, OSNotificationEventFeedFrameBookmark, f.Type)
	assert.Nil(t, f.Delivery)
}

// The snapshot is the newest deliveries, newest first, then one Bookmark, then
// each delivery as it commits, carrying the notification's labels.
func TestTheFeedSendsTheNewestThenEachAsItCommits(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	first, second := appdb.NewID(), appdb.NewID()
	insert(t, s, alerted(first), alerted(second))

	st := subscribeFeed(t, s)
	got := nextEvent(t, st)
	assert.Equal(t, idOf(t, s, second), got.ID)
	assert.Equal(t, int64(2), got.Seq)
	assert.Equal(t, int64(1), nextEvent(t, st).Seq)
	nextBookmark(t, st)

	third := appdb.NewID()
	insert(t, s, critical(third))
	s.db.Notify(appdb.KeyNotifications)
	got = nextEvent(t, st)
	assert.Equal(t, OSNotificationDelivery{
		ID:        idOf(t, s, third),
		Category:  CategoryMonitoring,
		EventType: EventIncidentAlerted,
		Severity:  SeverityCritical,
		Labels:    map[string]string{"subject": "web", "target": "dev", "signal": "Crash loop"},
		Seq:       3,
		CreatedAt: t0,
	}, got)
}

// 101 deliveries that commit before a connected subscriber's next read are
// each sent, in seq order: the feed reads past its position, not a window.
func TestAConnectedSubscriberIsSentEveryStoredDelivery(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	st := subscribeFeed(t, s)
	nextBookmark(t, st)

	insertBurst(t, s, osFeedWindow+1)

	for seq := range int64(osFeedWindow + 1) {
		assert.Equal(t, seq+1, nextEvent(t, st).Seq)
	}
}

// With the cap at 3, four committed before the subscriber's next read send the
// newest three, in seq order, and never the first: the cap deleted it.
func TestADeliveryTheCapDeletedIsNeverSent(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, 3)
	st := subscribeFeed(t, s)
	nextBookmark(t, st)

	insertBurst(t, s, 4)

	for _, seq := range []int64{2, 3, 4} {
		assert.Equal(t, seq, nextEvent(t, st).Seq)
	}
	// A negative assertion: the first delivery is gone, so nothing may follow.
	testutil.NoRecv(t, st.Frames, 50*time.Millisecond, "the deleted first delivery")
}

// A read notification is sent again under its id, with read set.
func TestAReadNotificationIsSentAgainAsRead(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id))
	st := subscribeFeed(t, s)
	assert.False(t, nextEvent(t, st).Read)
	nextBookmark(t, st)

	_, err := s.MarkRead(t.Context(), idOf(t, s, id))
	require.NoError(t, err)

	got := nextEvent(t, st)
	assert.Equal(t, idOf(t, s, id), got.ID)
	assert.True(t, got.Read)
}

// A delivery sent unread, then pushed out of the window, is sent again as read
// when one notice both reads it and deletes the newer delivery that pushed it
// out: it re-enters the window with no read sent.
func TestADeliveryReadAsItReentersTheWindowIsSentRead(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	first := appdb.NewID()
	insert(t, s, alerted(first))
	st := subscribeFeed(t, s)
	assert.False(t, nextEvent(t, st).Read)
	nextBookmark(t, st)
	insertBurst(t, s, osFeedWindow)
	for range osFeedWindow {
		nextEvent(t, st)
	}
	// A read the feed sends, so the window it reads next leaves the first out.
	var newest NotificationID
	require.NoError(t, s.db.Read.QueryRow(`SELECT notification_id FROM os_notification_deliveries ORDER BY seq DESC LIMIT 1`).Scan(&newest))
	_, err := s.MarkRead(t.Context(), newest)
	require.NoError(t, err)
	assert.Equal(t, newest, nextEvent(t, st).ID)

	_, err = s.db.Write.Exec(`DELETE FROM notifications WHERE id = ?`, newest)
	require.NoError(t, err)
	markRead(t, s, first, t0)
	s.db.Notify(appdb.KeyNotifications)

	got := nextEvent(t, st)
	assert.Equal(t, idOf(t, s, first), got.ID)
	assert.True(t, got.Read)
}

// A notification with no delivery is never on the feed.
func TestANotificationWithNoDeliveryIsNeverSent(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	_, err := s.db.Write.Exec(settings.UpsertNotificationSetting, settings.NotificationOSEnabledValues(false, 0)...)
	require.NoError(t, err)
	insert(t, s, alerted(appdb.NewID()))

	st := subscribeFeed(t, s)
	nextBookmark(t, st)
	insert(t, s, alerted(appdb.NewID()))
	s.db.Notify(appdb.KeyNotifications)

	// A negative assertion: the row has no delivery, so no frame may follow.
	testutil.NoRecv(t, st.Frames, 50*time.Millisecond, "a notification with no delivery")
}

// With 101 deliveries, a new subscriber's snapshot is the newest 100.
func TestASnapshotIsTheNewest100(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	insertBurst(t, s, osFeedWindow+1)

	st := subscribeFeed(t, s)
	for i := range int64(osFeedWindow) {
		assert.Equal(t, osFeedWindow+1-i, nextEvent(t, st).Seq)
	}
	nextBookmark(t, st)
}

// A notification read while no one subscribes is sent read in the next
// snapshot.
func TestANotificationReadWhileUnsubscribedIsSentRead(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id))
	markRead(t, s, id, t0)

	assert.True(t, nextEvent(t, subscribeFeed(t, s)).Read)
}
