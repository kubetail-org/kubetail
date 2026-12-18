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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// critical is alerted(id) at the critical severity.
func critical(id string) Notification {
	n := alerted(id)
	n.Severity = SeverityCritical
	return n
}

// info is alerted(id) at the info severity.
func info(id string) Notification {
	n := alerted(id)
	n.Severity = SeverityInfo
	return n
}

// watchCollection opens the collection watch for the test's length.
func watchCollection(t *testing.T, s *Service) *Stream[NotificationCollectionWatchFrame] {
	t.Helper()
	st, err := s.WatchCollection(t.Context())
	require.NoError(t, err)
	return st
}

// nextFrame is the notification of the watch's next frame, which must be of
// type typ: nil on the Bookmark.
func nextFrame(t *testing.T, st *Stream[NotificationCollectionWatchFrame], typ apimeta.CollectionWatchFrameType) *Notification {
	t.Helper()
	f := testutil.Recv(t, st.Frames, "a "+string(typ)+" frame")
	require.Equal(t, typ, f.Type)
	return f.Notification
}

// An empty table's snapshot is the Bookmark alone.
func TestAnEmptyCollectionWatchSendsTheBookmarkAlone(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)

	assert.Nil(t, nextFrame(t, watchCollection(t, s), apimeta.CollectionWatchFrameBookmark))
}

// The snapshot is one Added per notification, as stored, then one Bookmark.
func TestTheCollectionWatchSendsEachNotificationThenTheBookmark(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	first, second := appdb.NewID(), appdb.NewID()
	insert(t, s, alerted(first), critical(second))

	st := watchCollection(t, s)
	got := nextFrame(t, st, apimeta.CollectionWatchFrameAdded)
	assert.Equal(t, idOf(t, s, first), got.ID)
	assert.Equal(t, CategoryMonitoring, got.Category)
	assert.Equal(t, EventIncidentAlerted, got.EventType)
	assert.Equal(t, SeverityWarning, got.Severity)
	assert.Equal(t, "Crash loop", got.Title)
	assert.Equal(t, "web on dev", got.Body)
	assert.Equal(t, &Destination{Type: DestinationIncident, IncidentID: first}, got.Destination)
	assert.Equal(t, t0, got.OccurredAt)
	assert.Equal(t, t0, got.CreatedAt)
	assert.Nil(t, got.ReadAt)
	assert.Equal(t, idOf(t, s, second), nextFrame(t, st, apimeta.CollectionWatchFrameAdded).ID)
	nextFrame(t, st, apimeta.CollectionWatchFrameBookmark)
}

// A read is a Modified carrying its read_at.
func TestAReadIsAModified(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id))
	st := watchCollection(t, s)
	nextFrame(t, st, apimeta.CollectionWatchFrameAdded)
	nextFrame(t, st, apimeta.CollectionWatchFrameBookmark)
	c.now = t0.Add(time.Minute)

	_, err := s.MarkRead(t.Context(), idOf(t, s, id))
	require.NoError(t, err)

	got := nextFrame(t, st, apimeta.CollectionWatchFrameModified)
	require.NotNil(t, got.ReadAt)
	assert.Equal(t, t0.Add(time.Minute), *got.ReadAt)

	// The read row, re-read unchanged, sends nothing: the next frame is the
	// new row's.
	other := appdb.NewID()
	insert(t, s, alerted(other))
	s.db.Notify(appdb.KeyNotifications)
	assert.Equal(t, idOf(t, s, other), nextFrame(t, st, apimeta.CollectionWatchFrameAdded).ID)
}

// The sweep's delete is a Deleted carrying the row.
func TestTheSweepsDeleteIsADeleted(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id))
	markRead(t, s, id, t0)
	stored := idOf(t, s, id)
	st := watchCollection(t, s)
	nextFrame(t, st, apimeta.CollectionWatchFrameAdded)
	nextFrame(t, st, apimeta.CollectionWatchFrameBookmark)
	c.now = t0.Add(31 * 24 * time.Hour)

	deleted, err := s.sweep(t.Context())
	require.NoError(t, err)
	require.True(t, deleted)
	s.db.Notify(appdb.KeyNotifications)

	got := nextFrame(t, st, apimeta.CollectionWatchFrameDeleted)
	assert.Equal(t, stored, got.ID)
	assert.NotNil(t, got.ReadAt)
}

// A watch opened straight after a burst past the cap sends the cap's count.
func TestAWatchAfterABurstPastTheCapSendsTheCap(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	insertBurst(t, s, maxNotifications+5)

	st := watchCollection(t, s)
	for range maxNotifications {
		nextFrame(t, st, apimeta.CollectionWatchFrameAdded)
	}
	nextFrame(t, st, apimeta.CollectionWatchFrameBookmark)
}

// The unread state is sent at once, all zero with nothing unread.
func TestTheUnreadStateIsSentAtOnce(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	st, err := s.WatchUnreadState(t.Context())
	require.NoError(t, err)

	assert.Equal(t, UnreadState{}, testutil.Recv(t, st.Frames, "the first state"))
}

// The unread state counts each severity, and a read takes its row out.
func TestTheUnreadStateCountsEachSeverity(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	loud := appdb.NewID()
	insert(t, s, critical(loud), info(appdb.NewID()), info(appdb.NewID()), info(appdb.NewID()))
	st, err := s.WatchUnreadState(t.Context())
	require.NoError(t, err)
	assert.Equal(t, UnreadState{Total: 4, Critical: 1, Info: 3}, testutil.Recv(t, st.Frames, "the first state"))

	_, err = s.MarkRead(t.Context(), idOf(t, s, loud))
	require.NoError(t, err)
	assert.Equal(t, UnreadState{Total: 3, Info: 3}, testutil.Recv(t, st.Frames, "the state after the read"))

	insert(t, s, alerted(appdb.NewID()))
	s.db.Notify(appdb.KeyNotifications)
	assert.Equal(t, UnreadState{Total: 4, Warning: 1, Info: 3}, testutil.Recv(t, st.Frames, "the state with a warning"))
}

// A notice that changes no count sends no frame.
func TestTheUnreadStateSendsNoFrameForNoChange(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	st, err := s.WatchUnreadState(t.Context())
	require.NoError(t, err)
	testutil.Recv(t, st.Frames, "the first state")

	s.db.Notify(appdb.KeyNotifications)

	// A negative assertion: the notice changes nothing, so no frame may follow.
	testutil.NoRecv(t, st.Frames, 50*time.Millisecond, "a frame for no change")
}

// Each watch ends when its ctx does, cleanly.
func TestEachWatchEndsWithItsContext(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	ctx, cancel := context.WithCancel(t.Context())
	collection, err := s.WatchCollection(ctx)
	require.NoError(t, err)
	unread, err := s.WatchUnreadState(ctx)
	require.NoError(t, err)
	feed, err := s.SubscribeOSNotificationEventFeed(ctx)
	require.NoError(t, err)
	settingsWatch, err := s.WatchSettingsState(ctx)
	require.NoError(t, err)

	cancel()

	drainFrames(t, collection.Frames)
	drainFrames(t, unread.Frames)
	drainFrames(t, feed.Frames)
	drainFrames(t, settingsWatch.Frames)
	assert.NoError(t, collection.Err())
	assert.NoError(t, unread.Err())
	assert.NoError(t, feed.Err())
	assert.NoError(t, settingsWatch.Err())
}

// A watch whose source fails ends with the error.
func TestAWatchWhoseReadFailsEndsWithItsError(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	_, err := s.db.Write.Exec(`ALTER TABLE notifications RENAME TO gone`)
	require.NoError(t, err)

	collection, err := s.WatchCollection(t.Context())
	require.NoError(t, err)
	unread, err := s.WatchUnreadState(t.Context())
	require.NoError(t, err)
	feed, err := s.SubscribeOSNotificationEventFeed(t.Context())
	require.NoError(t, err)

	drainFrames(t, collection.Frames)
	drainFrames(t, unread.Frames)
	drainFrames(t, feed.Frames)
	assert.Error(t, collection.Err(), "collection")
	assert.Error(t, unread.Err(), "unread")
	assert.Error(t, feed.Err(), "feed")
}

// A settings watch whose read fails ends with the error.
func TestASettingsWatchWhoseReadFailsEndsWithItsError(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	_, err := s.db.Write.Exec(`ALTER TABLE settings RENAME TO gone`)
	require.NoError(t, err)

	st, err := s.WatchSettingsState(t.Context())
	require.NoError(t, err)
	drainFrames(t, st.Frames)
	assert.Error(t, st.Err())
}

// After the stop, a watch is refused ErrStopping, and an open one ends.
func TestAfterTheStopAWatchIsRefused(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	open, err := s.WatchCollection(t.Context())
	require.NoError(t, err)
	stop, err := s.Start(t.Context())
	require.NoError(t, err)

	require.NoError(t, stop(t.Context()))

	drainFrames(t, open.Frames)
	assert.NoError(t, open.Err())
	_, err = s.WatchCollection(t.Context())
	assert.ErrorIs(t, err, ErrStopping)
	_, err = s.WatchUnreadState(t.Context())
	assert.ErrorIs(t, err, ErrStopping)
	_, err = s.SubscribeOSNotificationEventFeed(t.Context())
	assert.ErrorIs(t, err, ErrStopping)
	_, err = s.WatchSettingsState(t.Context())
	assert.ErrorIs(t, err, ErrStopping)
}

// drainFrames reads ch until it closes.
func drainFrames[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	closed := make(chan struct{}, 1)
	go func() {
		for range ch {
		}
		closed <- struct{}{}
	}()
	testutil.Recv(t, closed, "the stream's end")
}

func TestNotificationCollectionWatchFrameIDIsItsNotifications(t *testing.T) {
	t.Parallel()

	assert.Nil(t, NotificationCollectionWatchFrame{Type: apimeta.CollectionWatchFrameBookmark}.ID())
	frame := NotificationCollectionWatchFrame{Type: apimeta.CollectionWatchFrameAdded, Notification: &Notification{ID: "n1"}}
	assert.Equal(t, new(NotificationID("n1")), frame.ID())
}
