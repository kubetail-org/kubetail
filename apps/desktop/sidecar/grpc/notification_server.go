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

package grpcserver

import (
	"context"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc/notificationpb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/notifications"
)

// NotificationReads is what the host reads of the notifications: the unread
// state and the OS feed.
type NotificationReads interface {
	WatchUnreadState(ctx context.Context) (*notifications.Stream[notifications.UnreadState], error)
	SubscribeOSNotificationEventFeed(ctx context.Context) (*notifications.Stream[notifications.OSNotificationEventFeedFrame], error)
}

// notificationServer implements notificationpb.NotificationServiceServer; a nil
// notifications ends each stream at once.
type notificationServer struct {
	notificationpb.UnimplementedNotificationServiceServer
	notifications NotificationReads
	// streamsCtx ends at shutdown, ending every stream cleanly.
	streamsCtx context.Context
}

// WatchUnreadNotificationsState relays the unread state until the client
// cancels, the sidecar shuts down or the watch ends. A service that is stopping
// refuses it Unavailable; a watch that fails ends it Internal.
func (s *notificationServer) WatchUnreadNotificationsState(_ *notificationpb.WatchUnreadNotificationsStateRequest, out notificationpb.NotificationService_WatchUnreadNotificationsStateServer) error {
	if s.notifications == nil {
		return nil // clean OK
	}
	return relay(out.Context(), s.streamsCtx, notificationStream(s.notifications.WatchUnreadState), toUnreadNotificationsState, out.Send)
}

// SubscribeOSNotificationEventFeed relays the OS feed, as
// WatchUnreadNotificationsState relays its watch.
func (s *notificationServer) SubscribeOSNotificationEventFeed(_ *notificationpb.SubscribeOSNotificationEventFeedRequest, out notificationpb.NotificationService_SubscribeOSNotificationEventFeedServer) error {
	if s.notifications == nil {
		return nil // clean OK
	}
	return relay(out.Context(), s.streamsCtx, notificationStream(s.notifications.SubscribeOSNotificationEventFeed), toOSNotificationFrame, out.Send)
}

// notificationStream is a notification read as an openStream.
func notificationStream[T any](open func(context.Context) (*notifications.Stream[T], error)) openStream[T] {
	return func(ctx context.Context) (<-chan T, func() error, error) {
		st, err := open(ctx)
		if err != nil {
			return nil, nil, err
		}
		return st.Frames, st.Err, nil
	}
}

// toUnreadNotificationsState projects the state to the wire.
func toUnreadNotificationsState(s notifications.UnreadState) *notificationpb.UnreadNotificationsState {
	return &notificationpb.UnreadNotificationsState{
		Total:    int32(s.Total),
		Critical: int32(s.Critical),
		Warning:  int32(s.Warning),
		Info:     int32(s.Info),
	}
}

// toOSNotificationFrame projects a frame to the wire.
func toOSNotificationFrame(f notifications.OSNotificationEventFeedFrame) *notificationpb.OSNotificationEventFeedFrame {
	if f.Delivery == nil {
		return &notificationpb.OSNotificationEventFeedFrame{Type: notificationpb.OSNotificationEventFeedFrame_BOOKMARK}
	}
	d := f.Delivery
	return &notificationpb.OSNotificationEventFeedFrame{
		Type: notificationpb.OSNotificationEventFeedFrame_EVENT,
		Delivery: &notificationpb.OSNotificationDelivery{
			NotificationId:  string(d.ID),
			Category:        string(d.Category),
			EventType:       string(d.EventType),
			Severity:        string(d.Severity),
			Labels:          d.Labels,
			Read:            d.Read,
			Seq:             d.Seq,
			CreatedAtUnixMs: d.CreatedAt.UnixMilli(),
		},
	}
}
