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

package grpcserver_test

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	grpcserver "github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc/notificationpb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/notifications"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/notifications/notificationstest"
)

// notificationService is a notification service over a fresh app.db holding
// one unread critical notification with its delivery.
func notificationService(t *testing.T) (*notifications.Service, *appdb.DB) {
	t.Helper()
	db := appdbtest.Open(t)
	svc := notificationstest.New(t, db)
	for _, q := range []string{
		`INSERT INTO notifications (id, event_key, category, event_type, severity, title, body, labels, occurred_at, created_at)
		VALUES ('n1', 'monitor:incident:i1', 'monitoring', 'incident_alerted', 'critical', 'Crash loop', 'web on dev',
		  '{"subject":"web","target":"dev","signal":"Crash loop"}', 1000, 2000)`,
		`INSERT INTO os_notification_deliveries (seq, notification_id) VALUES (1, 'n1')`,
	} {
		_, err := db.Write.Exec(q)
		require.NoError(t, err)
	}
	return svc, db
}

// notificationClient is a client of srv's NotificationService, its calls
// bounded by the test's deadline.
func notificationClient(t *testing.T, srv *grpc.Server) (notificationpb.NotificationServiceClient, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	t.Cleanup(cancel)
	return notificationpb.NewNotificationServiceClient(newGRPCTestConn(t, srv)), ctx
}

// A subscriber gets each OS notification with its labels, then the Bookmark,
// then each as it commits; shutdown ends the feed cleanly.
func TestTheOSNotificationFeedSendsEachNotificationAndItsLabels(t *testing.T) {
	streams, endStreams := context.WithCancel(context.Background())
	svc, db := notificationService(t)
	srv := grpcserver.NewServer(streams, nil, nil, nil, svc)
	t.Cleanup(srv.Stop)
	client, ctx := notificationClient(t, srv)
	feed, err := client.SubscribeOSNotificationEventFeed(ctx, &notificationpb.SubscribeOSNotificationEventFeedRequest{})
	require.NoError(t, err)

	f, err := feed.Recv()
	require.NoError(t, err)
	assert.Equal(t, notificationpb.OSNotificationEventFeedFrame_EVENT, f.GetType())
	got := f.GetDelivery()
	assert.Equal(t, "n1", got.GetNotificationId())
	assert.Equal(t, "monitoring", got.GetCategory())
	assert.Equal(t, "incident_alerted", got.GetEventType())
	assert.Equal(t, "critical", got.GetSeverity())
	assert.Equal(t, map[string]string{"subject": "web", "target": "dev", "signal": "Crash loop"}, got.GetLabels())
	assert.False(t, got.GetRead())
	assert.Equal(t, int64(1), got.GetSeq())
	assert.Equal(t, int64(2000), got.GetCreatedAtUnixMs())
	f, err = feed.Recv()
	require.NoError(t, err)
	assert.Equal(t, notificationpb.OSNotificationEventFeedFrame_BOOKMARK, f.GetType())
	assert.Nil(t, f.GetDelivery())

	_, err = db.Write.Exec(`UPDATE notifications SET read_at = 3000`)
	require.NoError(t, err)
	db.Notify(appdb.KeyNotifications)
	f, err = feed.Recv()
	require.NoError(t, err)
	assert.True(t, f.GetDelivery().GetRead())

	endStreams()
	_, err = feed.Recv()
	assert.ErrorIs(t, err, io.EOF, "shutdown ends the feed cleanly")
}

// A subscriber gets the unread state at once and again on each change.
func TestTheUnreadNotificationsWatchSendsTheStateOnEachChange(t *testing.T) {
	svc, db := notificationService(t)
	srv := grpcserver.NewServer(context.Background(), nil, nil, nil, svc)
	t.Cleanup(srv.Stop)
	client, ctx := notificationClient(t, srv)
	w, err := client.WatchUnreadNotificationsState(ctx, &notificationpb.WatchUnreadNotificationsStateRequest{})
	require.NoError(t, err)

	state, err := w.Recv()
	require.NoError(t, err)
	assert.Equal(t, []int32{1, 1, 0, 0}, []int32{state.GetTotal(), state.GetCritical(), state.GetWarning(), state.GetInfo()})

	_, err = db.Write.Exec(`UPDATE notifications SET read_at = 3000`)
	require.NoError(t, err)
	db.Notify(appdb.KeyNotifications)
	state, err = w.Recv()
	require.NoError(t, err)
	assert.Equal(t, int32(0), state.GetTotal())
}

// Each stream ends at once with no service, Internal when its source fails, and
// Unavailable once the service is stopping.
func TestEachNotificationStreamEndsAsItsServiceDoes(t *testing.T) {
	svc, db := notificationService(t)
	// Each opens its stream on srv and answers its first Recv's error.
	firstRecv := map[string]func(srv *grpc.Server) error{
		"feed": func(srv *grpc.Server) error {
			client, ctx := notificationClient(t, srv)
			st, err := client.SubscribeOSNotificationEventFeed(ctx, &notificationpb.SubscribeOSNotificationEventFeedRequest{})
			require.NoError(t, err)
			_, err = st.Recv()
			return err
		},
		"unread": func(srv *grpc.Server) error {
			client, ctx := notificationClient(t, srv)
			st, err := client.WatchUnreadNotificationsState(ctx, &notificationpb.WatchUnreadNotificationsStateRequest{})
			require.NoError(t, err)
			_, err = st.Recv()
			return err
		},
	}

	none := grpcserver.NewServer(context.Background(), nil, nil, nil, nil)
	t.Cleanup(none.Stop)
	failing := grpcserver.NewServer(context.Background(), nil, nil, nil, svc)
	t.Cleanup(failing.Stop)
	for name, recv := range firstRecv {
		assert.ErrorIs(t, recv(none), io.EOF, name)
	}

	_, err := db.Write.Exec(`ALTER TABLE notifications RENAME TO gone`)
	require.NoError(t, err)
	for name, recv := range firstRecv {
		assert.Equal(t, codes.Internal, status.Code(recv(failing)), name)
	}

	stop, err := svc.Start(t.Context())
	require.NoError(t, err)
	require.NoError(t, stop(t.Context()))
	for name, recv := range firstRecv {
		assert.Equal(t, codes.Unavailable, status.Code(recv(failing)), name)
	}
}

// An OS delivery carries its labels alone: the message has no field for a
// producer's title, body or destination.
func TestAnOSDeliveryCarriesItsLabelsAlone(t *testing.T) {
	fields := (&notificationpb.OSNotificationDelivery{}).ProtoReflect().Descriptor().Fields()
	var names []string
	for i := range fields.Len() {
		names = append(names, string(fields.Get(i).Name()))
	}
	assert.ElementsMatch(t, []string{"notification_id", "category", "event_type", "severity", "labels", "read", "seq", "created_at_unix_ms"}, names)
}
