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
	"fmt"
	"sync/atomic"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/deltafold"
)

// Stream is a subscription: its frames, and why they stopped. Frames closes on
// every exit, so Err is what tells a failure from an ordinary teardown. The same
// shape as monitor.Stream.
type Stream[T any] struct {
	Frames <-chan T
	err    atomic.Pointer[error]
}

// Err returns why the stream ended, or nil if it ended cleanly. Read it once
// Frames has closed.
func (s *Stream[T]) Err() error {
	if p := s.err.Load(); p != nil {
		return *p
	}
	return nil
}

// NotificationCollectionWatchFrame is one frame of the collection watch.
// Notification is nil on the Bookmark.
type NotificationCollectionWatchFrame struct {
	Type         apimeta.CollectionWatchFrameType
	Notification *Notification
}

// ID is the item's id, nil on a Bookmark. It rides beside the item, so a frame
// whose item fails to resolve still names it.
func (f NotificationCollectionWatchFrame) ID() *NotificationID {
	if f.Notification == nil {
		return nil
	}
	return &f.Notification.ID
}

// UnreadState is the unread notifications, counted in all and by severity.
type UnreadState struct {
	Total, Critical, Warning, Info int
}

// WatchCollection streams every notification, one Bookmark, then
// each change: a read is a Modified, and a delete a Deleted carrying the row.
func (s *Service) WatchCollection(ctx context.Context) (*Stream[NotificationCollectionWatchFrame], error) {
	return stream(ctx, s, func(ctx context.Context, out chan<- NotificationCollectionWatchFrame) error {
		// Listen, then read: a snapshot taken first would miss a commit in between.
		rx := s.db.ListenForChanges(appdb.KeyNotifications)
		defer rx.Close()

		f := deltafold.New(notificationID, sameNotification, collectionFrame)
		ns, err := s.notifications(ctx)
		if err != nil {
			return err
		}
		if !f.Snapshot(ctx, out, ns) { // coverage:ignore a consumer gone mid-send races the wait on the next notice, and no seam orders them
			return nil
		}
		for {
			if _, err := rx.RecvContext(ctx); err != nil {
				return nil
			}
			ns, err := s.notifications(ctx)
			if err != nil { // coverage:ignore a read fails only on a closed pool, which outlives the service
				return err
			}
			if !f.Diff(ctx, out, ns) { // coverage:ignore a consumer gone mid-send races the wait on the next notice, and no seam orders them
				return nil
			}
		}
	})
}

// WatchUnreadState streams the unread state at once, then again each time it
// changes.
func (s *Service) WatchUnreadState(ctx context.Context) (*Stream[UnreadState], error) {
	return stream(ctx, s, func(ctx context.Context, out chan<- UnreadState) error {
		return pumpState(ctx, s, out, s.unreadState, appdb.KeyNotifications)
	})
}

// WatchSettingsState streams the notification settings at once, then again
// each time a write changes them.
func (s *Service) WatchSettingsState(ctx context.Context) (*Stream[Settings], error) {
	return stream(ctx, s, func(ctx context.Context, out chan<- Settings) error {
		read := func(ctx context.Context) (Settings, error) { return s.readSettings(ctx, s.set.Stmts()) }
		return pumpState(ctx, s, out, read, appdb.KeySettings)
	})
}

// pumpState is a state watch over read: listen on keys, then read, and send
// each value that differs from the last sent.
func pumpState[T comparable](ctx context.Context, s *Service, out chan<- T, read func(context.Context) (T, error), keys ...string) error {
	rx := s.db.ListenForChanges(keys...)
	defer rx.Close()

	var sent *T
	for {
		v, err := read(ctx)
		if err != nil {
			return err
		}
		if sent == nil || v != *sent {
			if !deltafold.Send(ctx, out, v) { // coverage:ignore a consumer gone mid-send races the wait on the next notice, and no seam orders them
				return nil
			}
			sent = &v
		}
		if _, err := rx.RecvContext(ctx); err != nil {
			return nil
		}
	}
}

// stream runs pump on a goroutine stop joins, filing its error on the stream.
func stream[T any](ctx context.Context, s *Service, pump func(context.Context, chan<- T) error) (*Stream[T], error) {
	if err := s.enter(); err != nil {
		return nil, err
	}
	ch := make(chan T, 1)
	st := &Stream[T]{Frames: ch}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	go func() {
		defer s.wg.Done()
		defer close(ch)
		defer stop()
		defer cancel()
		if err := pump(ctx, ch); err != nil && ctx.Err() == nil {
			st.err.Store(&err)
		}
	}()
	return st, nil
}

// notifications is every notification, oldest first.
func (s *Service) notifications(ctx context.Context) ([]Notification, error) {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectNotifications)
	if err != nil {
		return nil, fmt.Errorf("read notifications: %w", err)
	}
	defer rows.Close()
	var out []Notification
	for rows.Next() {
		n, err := scanNotification(rows)
		if err != nil { // coverage:ignore the columns are the types the schema CHECKs
			return nil, fmt.Errorf("read notifications: %w", err)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// unreadState counts the unread notifications by severity.
func (s *Service) unreadState(ctx context.Context) (UnreadState, error) {
	rows, err := s.set.Stmts().Query(ctx, stmtSelectUnreadCounts)
	if err != nil {
		return UnreadState{}, fmt.Errorf("read unread state: %w", err)
	}
	defer rows.Close()
	var state UnreadState
	for rows.Next() {
		var severity Severity
		var n int
		if err := rows.Scan(&severity, &n); err != nil { // coverage:ignore the columns are a CHECKed severity and a count
			return UnreadState{}, fmt.Errorf("read unread state: %w", err)
		}
		state.Total += n
		switch severity {
		case SeverityCritical:
			state.Critical = n
		case SeverityWarning:
			state.Warning = n
		case SeverityInfo:
			state.Info = n
		}
	}
	return state, rows.Err()
}

func notificationID(n Notification) NotificationID { return n.ID }

// sameNotification compares the one field a stored row changes by.
func sameNotification(a, b Notification) bool {
	if a.ReadAt == nil || b.ReadAt == nil {
		return a.ReadAt == b.ReadAt
	}
	return a.ReadAt.Equal(*b.ReadAt)
}

func collectionFrame(t apimeta.CollectionWatchFrameType, n Notification) NotificationCollectionWatchFrame {
	if t == apimeta.CollectionWatchFrameBookmark {
		return NotificationCollectionWatchFrame{Type: t}
	}
	return NotificationCollectionWatchFrame{Type: t, Notification: &n}
}
