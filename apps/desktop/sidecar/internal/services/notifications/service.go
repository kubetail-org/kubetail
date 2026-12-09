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

// Package notifications keeps what the app has to tell the user: a row per
// event, from any producer, and the rows this installation is to show through
// the OS. A producer inserts in the transaction that decides its event and
// notifies appdb.KeyNotifications after the commit; the service holds the cap,
// marks rows read and sweeps the read ones past the retention.
package notifications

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
	"unicode/utf8"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/drain"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlstmt"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
)

// NotificationID identifies one notification: a UUIDv7 minted by appdb.
type NotificationID string

// Severity is how loud a notification is.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityWarning  Severity = "warning"
	SeverityInfo     Severity = "info"
)

// Category is the producer a notification comes from.
type Category string

// EventType is what happened, within its category.
type EventType string

// The producers' names the service accepts: a category, each of its event
// types, and the types of a destination and a source. A new producer adds its
// own here and needs no migration.
const (
	CategoryMonitoring   Category  = "monitoring"
	EventIncidentAlerted EventType = "incident_alerted"
	DestinationIncident            = "incident"
	SourceIncident                 = "incident"
)

// eventTypes is each category's event types.
var eventTypes = map[Category][]EventType{
	CategoryMonitoring: {EventIncidentAlerted},
}

// The bounds, in bytes. None is tighter than a producer's own: the monitor
// bounds each of its labels at 256.
const (
	maxEventKeyBytes = 256
	maxTitleBytes    = 256
	maxBodyBytes     = 1024
	maxLabelBytes    = 256
	maxLabels        = 8
)

// maxNotifications is the most notifications the table holds.
const maxNotifications = 1000

var (
	// ErrInvalid is a notification the service refuses: a name it lacks, a
	// value over a bound, text that is not UTF-8, or one out of shape. It is wrapped with the reason.
	ErrInvalid = errors.New("notifications: invalid notification")
	// ErrNotFound is an id no notification has.
	ErrNotFound = errors.New("notifications: not found")
	// ErrStopping refuses a read once the service is stopping.
	ErrStopping = errors.New("notifications: stopping")
)

// Destination is where a press on a notification goes: a place, never an
// action. Type names it, and its own fields say where.
type Destination struct {
	Type       string `json:"type"`
	IncidentID string `json:"incidentID,omitempty"`
}

// Notification is what a producer inserts, and what the reads serve. SourceType
// and SourceID are both set or both empty; ClusterID is nil for a notification
// of no cluster; Destination is nil for the details alone. The service sets ID,
// CreatedAt and ReadAt, which Insert ignores; a stored row changes only by its
// ReadAt.
type Notification struct {
	ID          NotificationID
	Category    Category
	EventType   EventType
	EventKey    string
	Severity    Severity
	Title       string
	Body        string
	SourceType  string
	SourceID    string
	ClusterID   *apimeta.ClusterID
	Labels      map[string]string
	Destination *Destination
	OccurredAt  time.Time
	CreatedAt   time.Time
	ReadAt      *time.Time
}

// check is why the service refuses n, nil when it accepts it.
func (n Notification) check() error {
	switch {
	case n.EventKey == "" || len(n.EventKey) > maxEventKeyBytes:
		return fmt.Errorf("%w: an event key is 1 to %d bytes", ErrInvalid, maxEventKeyBytes)
	case !slices.Contains(eventTypes[n.Category], n.EventType):
		return fmt.Errorf("%w: no event type %q in category %q", ErrInvalid, n.EventType, n.Category)
	case n.Severity != SeverityCritical && n.Severity != SeverityWarning && n.Severity != SeverityInfo:
		return fmt.Errorf("%w: no severity %q", ErrInvalid, n.Severity)
	case n.Title == "" || len(n.Title) > maxTitleBytes:
		return fmt.Errorf("%w: a title is 1 to %d bytes", ErrInvalid, maxTitleBytes)
	case len(n.Body) > maxBodyBytes:
		return fmt.Errorf("%w: a body is at most %d bytes", ErrInvalid, maxBodyBytes)
	case !utf8.ValidString(n.Title) || !utf8.ValidString(n.Body):
		return fmt.Errorf("%w: a title and a body are UTF-8", ErrInvalid)
	case len(n.Labels) > maxLabels:
		return fmt.Errorf("%w: at most %d labels", ErrInvalid, maxLabels)
	case (n.SourceType == "") != (n.SourceID == ""):
		return fmt.Errorf("%w: a source has a type and an id", ErrInvalid)
	}
	// A label's bound holds as stored only for UTF-8: JSON writes each invalid
	// byte as three.
	for name, value := range n.Labels {
		if name == "" || len(name) > maxLabelBytes || len(value) > maxLabelBytes {
			return fmt.Errorf("%w: a label has a name, and each is at most %d bytes", ErrInvalid, maxLabelBytes)
		}
		if !utf8.ValidString(name) || !utf8.ValidString(value) {
			return fmt.Errorf("%w: a label is UTF-8", ErrInvalid)
		}
	}
	if d := n.Destination; d != nil {
		switch d.Type {
		case DestinationIncident:
			if d.IncidentID == "" {
				return fmt.Errorf("%w: an incident destination names its incident", ErrInvalid)
			}
		default:
			return fmt.Errorf("%w: no destination type %q", ErrInvalid, d.Type)
		}
	}
	return nil
}

type stmtID int

const (
	stmtSelectSettings stmtID = iota
	stmtUpsertSetting
	stmtInsert
	stmtInsertDelivery
	stmtTrimToCap
	stmtLastRowID
	stmtMarkRead
	stmtMarkAllRead
	stmtDeleteExpired
	stmtSelectNotification
	stmtSelectNotifications
	stmtSelectUnreadCounts
	stmtSelectDeliveriesAfter
	stmtSelectNewestDeliveries
	numStmts int = iota
)

// notificationColumns is what scanNotification reads, in its order.
const notificationColumns = `id, category, event_type, event_key, severity, title, body,
  coalesce(source_type, ''), coalesce(source_id, ''), cluster_id, labels_json, destination_json, occurred_at, created_at, read_at`

// osNotificationColumns is what osNotifications scans, in its order, of a
// delivery d joined to its notification n.
const osNotificationColumns = `d.seq, n.id, n.category, n.event_type, n.severity, n.labels_json, n.read_at IS NOT NULL, n.created_at`

var statements = []sqlstmt.Statement{
	stmtSelectSettings: sqlstmt.OnBoth(settings.SelectNotificationSettings),
	stmtUpsertSetting:  sqlstmt.OnWriter(settings.UpsertNotificationSetting),
	stmtInsert: sqlstmt.OnWriter(`INSERT INTO notifications (id, category, event_type, event_key, severity, title, body,
	  source_type, source_id, cluster_id, labels_json, destination_json, occurred_at, created_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (event_key) DO NOTHING`),
	stmtInsertDelivery: sqlstmt.OnWriter(`INSERT INTO os_notification_deliveries (notification_id) VALUES (?)`),
	// The rows stored before the producer's transaction go first (rowid ?1 or
	// less): read ones, then unread ones, each oldest first as the inbox orders
	// them. Its own rows go only past those, first inserted first. A clock set
	// back would make a new row the oldest, and its producer raises it once. The
	// cascade takes each one's delivery.
	stmtTrimToCap: sqlstmt.OnWriter(`DELETE FROM notifications WHERE rowid IN (
	  SELECT rowid FROM notifications
	  ORDER BY rowid > ?1, iif(rowid > ?1, rowid, NULL), read_at IS NULL, created_at, id
	  LIMIT max((SELECT count(*) FROM notifications) - ?2, 0))`),
	stmtLastRowID:           sqlstmt.OnWriter(`SELECT coalesce(max(rowid), 0) FROM notifications`),
	stmtMarkRead:            sqlstmt.OnWriter(`UPDATE notifications SET read_at = ? WHERE id = ? AND read_at IS NULL`),
	stmtMarkAllRead:         sqlstmt.OnWriter(`UPDATE notifications SET read_at = ? WHERE read_at IS NULL`),
	stmtDeleteExpired:       sqlstmt.OnWriter(`DELETE FROM notifications WHERE read_at < ?`),
	stmtSelectNotification:  sqlstmt.OnWriter(`SELECT ` + notificationColumns + ` FROM notifications WHERE id = ?`),
	stmtSelectNotifications: sqlstmt.OnReader(`SELECT ` + notificationColumns + ` FROM notifications ORDER BY created_at, id`),
	stmtSelectUnreadCounts:  sqlstmt.OnReader(`SELECT severity, count(*) FROM notifications WHERE read_at IS NULL GROUP BY severity`),
	stmtSelectDeliveriesAfter: sqlstmt.OnReader(`SELECT ` + osNotificationColumns + `
	FROM os_notification_deliveries d JOIN notifications n ON n.id = d.notification_id WHERE d.seq > ? ORDER BY d.seq`),
	stmtSelectNewestDeliveries: sqlstmt.OnReader(`SELECT ` + osNotificationColumns + `
	FROM os_notification_deliveries d JOIN notifications n ON n.id = d.notification_id ORDER BY d.seq DESC LIMIT ?`),
}

type stmts = sqlstmt.Stmts[stmtID]

// Service owns the notifications and os_notification_deliveries tables.
type Service struct {
	db    *appdb.DB
	set   *sqlstmt.Set[stmtID]
	clock func() time.Time
	// sweepEvery is the retention sweep's cadence.
	sweepEvery time.Duration
	// limit is the cap: maxNotifications, or less in a test.
	limit int

	// ctx ends at the stop, ending every stream; wg joins them and the sweep.
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	mu       sync.Mutex
	stopped  chan struct{}
	stopOnce sync.Once
}

// New is the service over db, sweeping every sweepEvery once started.
func New(db *appdb.DB, sweepEvery time.Duration) (*Service, error) {
	return newService(db, time.Now, sweepEvery, maxNotifications)
}

func newService(db *appdb.DB, clock func() time.Time, sweepEvery time.Duration, limit int) (*Service, error) {
	if len(statements) != numStmts { // coverage:ignore the table is fixed at build time
		return nil, fmt.Errorf("notifications: %d statements for %d ids", len(statements), numStmts)
	}
	set, err := sqlstmt.Prepare[stmtID](context.Background(), db.Write.DB, db.Read.DB, statements)
	if err != nil { // coverage:ignore the statements prepare on the schema app.db was just migrated to
		return nil, fmt.Errorf("notifications: %w", err)
	}
	s := &Service{db: db, set: set, clock: clock, sweepEvery: sweepEvery, limit: limit, stopped: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

// Start runs the retention sweep: once at once, then every sweepEvery. The
// func it returns ends the sweep and every stream, and joins them.
func (s *Service) Start(context.Context) (func(context.Context) error, error) {
	if err := s.enter(); err != nil { // coverage:ignore the runtime starts a service once, before any stop
		return nil, err
	}
	go func() {
		defer s.wg.Done()
		s.sweepLoop(s.ctx)
	}()
	return s.stop, nil
}

func (s *Service) stop(ctx context.Context) error {
	s.stopOnce.Do(func() {
		s.cancel()
		s.mu.Lock()
		close(s.stopped)
		s.mu.Unlock()
	})
	return drain.WithContext(ctx, s.wg.Wait)
}

// enter joins the group stop waits on, ErrStopping once the service is
// stopping. The caller owes the matching wg.Done.
func (s *Service) enter() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stopped:
		return ErrStopping
	default:
		s.wg.Add(1)
		return nil
	}
}

// Close releases the statements.
func (s *Service) Close() error { return s.set.Close() }

func (s *Service) sweepLoop(ctx context.Context) {
	t := time.NewTicker(s.sweepEvery)
	defer t.Stop()
	for {
		deleted, err := s.sweep(ctx)
		switch {
		case err != nil && ctx.Err() == nil: // coverage:ignore a sweep fails only on a closed pool, which outlives the service
			slog.Warn("notifications: the retention sweep failed", "err", err)
		case deleted:
			s.db.Notify(appdb.KeyNotifications)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Inserter inserts into one producer transaction. Its statements are bound to
// the transaction once, and the settings read once: the transaction holds the
// sole writer, so they cannot change under it.
type Inserter struct {
	s        *Service
	st       stmts
	settings *settings.NotificationSettings
	// lastRowID is the highest rowid before the first insert. Each row this
	// transaction inserts is above it: SQLite gives a new row the highest rowid
	// plus one, and the cap deletes the newest row last. Only a rowid at the
	// 64-bit maximum, which no count of inserts reaches, would break this.
	lastRowID int64
}

// On is an Inserter on tx, a producer's write transaction. It reads nothing
// until its first Insert.
func (s *Service) On(tx *sql.Tx) *Inserter { return &Inserter{s: s, st: s.set.On(tx)} }

// Insert writes n in the producer's transaction, and with the OS switch on its
// delivery, then deletes down to the cap. An event key already stored writes
// nothing. It notifies nothing: the producer does, after its commit.
func (in *Inserter) Insert(ctx context.Context, n Notification) error {
	if err := n.check(); err != nil {
		return err
	}
	s, st := in.s, in.st
	if in.settings == nil {
		values, err := s.readSettings(ctx, st)
		if err != nil { // coverage:ignore a read inside the producer's write transaction fails only on a closed pool, which outlives the service
			return err
		}
		if err := st.QueryRow(ctx, stmtLastRowID).Scan(&in.lastRowID); err != nil { // coverage:ignore a read inside the producer's write transaction fails only on a closed pool, which outlives the service
			return fmt.Errorf("read last rowid: %w", err)
		}
		in.settings = &values
	}
	labels, _ := json.Marshal(nonNil(n.Labels)) // a map of strings always marshals
	var destination sql.NullString
	if n.Destination != nil {
		data, _ := json.Marshal(n.Destination) // a struct of strings always marshals
		destination = sql.NullString{String: string(data), Valid: true}
	}
	var cluster sql.NullString
	if n.ClusterID != nil {
		cluster = sql.NullString{String: string(*n.ClusterID), Valid: true}
	}
	id := appdb.NewID()
	res, err := st.Exec(ctx, stmtInsert, id, string(n.Category), string(n.EventType), n.EventKey, string(n.Severity), n.Title, n.Body,
		nullable(n.SourceType), nullable(n.SourceID), cluster, string(labels), destination, n.OccurredAt.UnixMilli(), s.clock().UnixMilli())
	if err != nil {
		return fmt.Errorf("insert notification: %w", err)
	}
	if inserted, _ := res.RowsAffected(); inserted == 0 {
		return nil
	}
	if in.settings.OSEnabled {
		if _, err := st.Exec(ctx, stmtInsertDelivery, id); err != nil { // coverage:ignore the row was just inserted in this transaction
			return fmt.Errorf("insert delivery: %w", err)
		}
	}
	if _, err := st.Exec(ctx, stmtTrimToCap, in.lastRowID, s.limit); err != nil { // coverage:ignore a write in the producer's open transaction fails only on a closed pool
		return fmt.Errorf("trim notifications: %w", err)
	}
	return nil
}

// MarkRead sets id's read_at, if it has none, notifies the change, and answers
// the notification as the collection watch then sends it; ErrNotFound for an
// id no notification has.
func (s *Service) MarkRead(ctx context.Context, id NotificationID) (Notification, error) {
	var marked bool
	var n Notification
	err := s.set.InTx(ctx, func(st stmts) error {
		res, err := st.Exec(ctx, stmtMarkRead, s.clock().UnixMilli(), string(id))
		if err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the service
			return fmt.Errorf("mark read: %w", err)
		}
		changed, _ := res.RowsAffected()
		marked = changed > 0
		n, err = scanNotification(st.QueryRow(ctx, stmtSelectNotification, string(id)))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return Notification{}, err
	}
	if marked {
		s.db.Notify(appdb.KeyNotifications)
	}
	return n, nil
}

// MarkAllRead sets read_at on every notification unread when it runs, notifies
// the change, and answers how many it marked.
func (s *Service) MarkAllRead(ctx context.Context) (int, error) {
	res, err := s.set.Stmts().Exec(ctx, stmtMarkAllRead, s.clock().UnixMilli())
	if err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the service
		return 0, fmt.Errorf("mark all read: %w", err)
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.db.Notify(appdb.KeyNotifications)
	}
	return int(n), nil
}

// sweep deletes every notification read more than the retention's days ago,
// and answers whether it deleted one. An unread one is kept.
func (s *Service) sweep(ctx context.Context) (bool, error) {
	var deleted bool
	err := s.set.InTx(ctx, func(st stmts) error {
		values, err := s.readSettings(ctx, st)
		if err != nil { // coverage:ignore a read on the writer fails only on a closed pool, which outlives the service
			return err
		}
		deleted, err = s.deleteExpired(ctx, st, values.RetentionDays)
		return err
	})
	return deleted, err
}

// deleteExpired deletes, in st's transaction, every notification read more
// than days ago, and answers whether it deleted one.
func (s *Service) deleteExpired(ctx context.Context, st stmts, days int64) (bool, error) {
	before := s.clock().Add(-time.Duration(days) * 24 * time.Hour)
	res, err := st.Exec(ctx, stmtDeleteExpired, before.UnixMilli())
	if err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the service
		return false, fmt.Errorf("sweep notifications: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// readSettings is the notification settings, read in st's transaction.
func (s *Service) readSettings(ctx context.Context, st stmts) (settings.NotificationSettings, error) {
	rows, err := st.Query(ctx, stmtSelectSettings)
	if err != nil { // coverage:ignore a read on the writer fails only on a closed pool, which outlives the service
		return settings.NotificationSettings{}, fmt.Errorf("read notification settings: %w", err)
	}
	return settings.NotificationSettingsOf(rows)
}

// nullable is s, NULL for "".
func nullable(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// nonNil is m, an empty map for nil, so it marshals as {}.
func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// scanner is a row to scan: *sql.Row or *sql.Rows.
type scanner interface{ Scan(dest ...any) error }

// scanNotification reads one row of notificationColumns.
func scanNotification(row scanner) (Notification, error) {
	var n Notification
	var labels string
	var cluster, destination sql.NullString
	var occurredAt, createdAt int64
	var readAt sql.NullInt64
	if err := row.Scan(&n.ID, &n.Category, &n.EventType, &n.EventKey, &n.Severity, &n.Title, &n.Body,
		&n.SourceType, &n.SourceID, &cluster, &labels, &destination, &occurredAt, &createdAt, &readAt); err != nil {
		return Notification{}, err
	}
	// The CHECKs hold labels_json to an object and destination_json to JSON, so each
	// decodes.
	_ = json.Unmarshal([]byte(labels), &n.Labels)
	if cluster.Valid {
		n.ClusterID = new(apimeta.ClusterID(cluster.String))
	}
	if destination.Valid {
		n.Destination = new(Destination)
		_ = json.Unmarshal([]byte(destination.String), n.Destination)
	}
	// UTC, as the GraphQL Time scalar promises: time.UnixMilli answers local time.
	n.OccurredAt, n.CreatedAt = time.UnixMilli(occurredAt).UTC(), time.UnixMilli(createdAt).UTC()
	if readAt.Valid {
		n.ReadAt = new(time.UnixMilli(readAt.Int64).UTC())
	}
	return n, nil
}
