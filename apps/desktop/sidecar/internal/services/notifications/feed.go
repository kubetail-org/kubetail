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
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/deltafold"
)

// osFeedWindow is how many deliveries the OS feed's snapshot carries, and how
// many it watches for a read.
const osFeedWindow = 100

// OSNotificationDelivery is a notification queued for the OS, which the host
// decides whether to show: its labels alone, which the host words itself, never
// its title, body or destination.
type OSNotificationDelivery struct {
	ID        NotificationID
	Category  Category
	EventType EventType
	Severity  Severity
	Labels    map[string]string
	Read      bool
	// Seq is its delivery's place in commit order, from 1, never given again.
	Seq       int64
	CreatedAt time.Time
}

// OSNotificationEventFeedFrameType is what an OS feed frame carries.
type OSNotificationEventFeedFrameType string

const (
	OSNotificationEventFeedFrameEvent    OSNotificationEventFeedFrameType = "EVENT"
	OSNotificationEventFeedFrameBookmark OSNotificationEventFeedFrameType = "BOOKMARK"
)

// OSNotificationEventFeedFrame is one frame of the OS feed. Delivery is nil on
// the Bookmark.
type OSNotificationEventFeedFrame struct {
	Type     OSNotificationEventFeedFrameType
	Delivery *OSNotificationDelivery
}

// SubscribeOSNotificationEventFeed streams the newest osFeedWindow deliveries,
// newest first, one Bookmark, then every delivery past the newest sent, in seq
// order, and again each of the newest whose read changed. A delivery deleted
// before a read is a gap in seq it never sends.
func (s *Service) SubscribeOSNotificationEventFeed(ctx context.Context) (*Stream[OSNotificationEventFeedFrame], error) {
	return stream(ctx, s, s.pumpOSNotifications)
}

// pumpOSNotifications reads every delivery past its position on each notice,
// so a burst larger than the window loses none of what is stored. The window
// serves only to resend a read.
func (s *Service) pumpOSNotifications(ctx context.Context, out chan<- OSNotificationEventFeedFrame) error {
	rx := s.db.ListenForChanges(appdb.KeyNotifications)
	defer rx.Close()

	send := func(d OSNotificationDelivery) bool {
		return deltafold.Send(ctx, out, OSNotificationEventFeedFrame{Type: OSNotificationEventFeedFrameEvent, Delivery: &d})
	}
	newest, err := s.osDeliveries(ctx, stmtSelectNewestDeliveries, osFeedWindow)
	if err != nil {
		return err
	}
	var position int64
	if len(newest) > 0 {
		position = newest[0].Seq
	}
	// sentRead is each windowed delivery's read as last sent.
	sentRead := map[NotificationID]bool{}
	for _, n := range newest {
		sentRead[n.ID] = n.Read
		if !send(n) { // coverage:ignore a consumer gone mid-send races the wait on the next notice, and no seam orders them
			return nil
		}
	}
	if !deltafold.Send(ctx, out, OSNotificationEventFeedFrame{Type: OSNotificationEventFeedFrameBookmark}) { // coverage:ignore a consumer gone mid-send races the wait on the next notice, and no seam orders them
		return nil
	}
	for {
		if _, err := rx.RecvContext(ctx); err != nil {
			return nil
		}
		// The window is read before what is past the position, so every
		// delivery it holds above the position is sent below, in seq order,
		// and never first as a read change.
		window, err := s.osDeliveries(ctx, stmtSelectNewestDeliveries, osFeedWindow)
		if err != nil { // coverage:ignore a read fails only on a closed pool, which outlives the service
			return err
		}
		// Oldest first, so a resend keeps seq order. One with no read sent is
		// sent again once read: it re-entered the window when a newer one was
		// deleted, and was sent unread before it left.
		slices.Reverse(window)
		inWindow := make(map[NotificationID]bool, len(window))
		for _, n := range window {
			if n.Seq > position {
				continue
			}
			inWindow[n.ID] = n.Read
			was, ok := sentRead[n.ID]
			if (ok && was != n.Read || !ok && n.Read) && !send(n) { // coverage:ignore a consumer gone mid-send races the wait on the next notice, and no seam orders them
				return nil
			}
		}
		sentRead = inWindow
		past, err := s.osDeliveries(ctx, stmtSelectDeliveriesAfter, position)
		if err != nil { // coverage:ignore a read fails only on a closed pool, which outlives the service
			return err
		}
		for _, n := range past {
			position, sentRead[n.ID] = n.Seq, n.Read
			if !send(n) { // coverage:ignore a consumer gone mid-send races the wait on the next notice, and no seam orders them
				return nil
			}
		}
	}
}

// osDeliveries is the deliveries statement id reads, one of
// osNotificationColumns, with its one argument.
func (s *Service) osDeliveries(ctx context.Context, id stmtID, arg int64) ([]OSNotificationDelivery, error) {
	rows, err := s.set.Stmts().Query(ctx, id, arg)
	if err != nil {
		return nil, fmt.Errorf("read deliveries: %w", err)
	}
	defer rows.Close()
	var out []OSNotificationDelivery
	for rows.Next() {
		var n OSNotificationDelivery
		var labels string
		var createdAt int64
		if err := rows.Scan(&n.Seq, &n.ID, &n.Category, &n.EventType, &n.Severity, &labels, &n.Read, &createdAt); err != nil { // coverage:ignore the columns are the types the schema CHECKs
			return nil, fmt.Errorf("read deliveries: %w", err)
		}
		_ = json.Unmarshal([]byte(labels), &n.Labels) // the CHECK holds labels_json to an object
		n.CreatedAt = time.UnixMilli(createdAt).UTC()
		out = append(out, n)
	}
	return out, rows.Err()
}
