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

package bell

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// fakeSource makes the changes a test asks for, each numbered from bell_seq as a
// source's transaction numbers it, and is new at its last change's severity past
// any mark below that change.
type fakeSource struct {
	db        *appdb.DB
	mu        sync.Mutex
	severity  Severity // what is new past a mark below position
	position  Position // its last change's
	err       error
	listeners []chan struct{}
}

func newFakeSource(db *appdb.DB) *fakeSource { return &fakeSource{db: db} }

func (f *fakeSource) GetBellSection(_ context.Context, mark Position) (Section, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return Section{}, f.err
	}
	var sec Section
	if mark < f.position {
		sec.NewSeverity = f.severity
	}
	return sec, nil
}

func (f *fakeSource) ListenForBellSectionChanges(context.Context) <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan struct{}, 1)
	f.listeners = append(f.listeners, ch)
	return ch
}

// change makes a change of severity at the next position, then notifies.
func (f *fakeSource) change(t *testing.T, severity Severity) {
	t.Helper()
	p := takePosition(t, f.db)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.severity, f.position = severity, p
	f.notify_UNSAFE()
}

// clear leaves nothing new, then notifies.
func (f *fakeSource) clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.severity = ""
	f.notify_UNSAFE()
}

// takePosition takes bell_seq's next position.
func takePosition(t *testing.T, db *appdb.DB) Position {
	t.Helper()
	var p Position
	require.NoError(t, db.Write.QueryRow(TakeSeqSQL).Scan(&p))
	return p
}

// setLastPosition sets bell_seq's last to p.
func setLastPosition(t *testing.T, db *appdb.DB, p Position) {
	t.Helper()
	_, err := db.Write.Exec(`INSERT INTO bell_seq (id, last) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET last = excluded.last`, p)
	require.NoError(t, err)
}

// fail makes every later read fail with err, nil to read again, then notifies.
func (f *fakeSource) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
	f.notify_UNSAFE()
}

// notify_UNSAFE notifies each listener as a source must: never blocking.
func (f *fakeSource) notify_UNSAFE() {
	for _, ch := range f.listeners {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// heldSource holds each read until the test releases it, or until the read's
// context ends unless deaf.
type heldSource struct {
	fakeSource
	entered chan struct{}
	release chan struct{}
	deaf    bool
}

func newHeldSource(deaf bool) *heldSource {
	return &heldSource{entered: make(chan struct{}), release: make(chan struct{}), deaf: deaf}
}

func (h *heldSource) GetBellSection(ctx context.Context, mark Position) (Section, error) {
	h.entered <- struct{}{}
	done := ctx.Done()
	if h.deaf {
		done = nil
	}
	select {
	case <-done:
		return Section{}, ctx.Err()
	case <-h.release:
		return h.fakeSource.GetBellSection(ctx, mark)
	}
}

// newTestService is a service over db and sources, stopped and closed when the
// test ends.
func newTestService(t *testing.T, db *appdb.DB, sources map[string]Source) *Service {
	t.Helper()
	s, err := New(db, sources)
	require.NoError(t, err)
	stop, err := s.Start(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, stop(context.Background()))
		require.NoError(t, s.Close())
	})
	return s
}

// MarkSeen stores bell_seq's last and returns the mark it replaced, 0 before
// the first; the mark outlives the service.
func TestMarkSeenStoresTheLastPositionAndReturnsTheMarkItReplaced(t *testing.T) {
	db := appdbtest.Open(t)
	setLastPosition(t, db, 41)
	s := newTestService(t, db, nil)

	replaced, err := s.MarkSeen(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Position(0), replaced)

	takePosition(t, db)
	replaced, err = s.MarkSeen(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Position(41), replaced)

	again := newTestService(t, db, nil)
	replaced, err = again.MarkSeen(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Position(42), replaced, "the mark survives a restart")
}

// A last position below the mark, which the counter never gives, never lowers
// it.
func TestMarkSeenNeverLowersTheMark(t *testing.T) {
	db := appdbtest.Open(t)
	setLastPosition(t, db, 42)
	s := newTestService(t, db, nil)
	_, err := s.MarkSeen(t.Context())
	require.NoError(t, err)

	setLastPosition(t, db, 10)
	_, err = s.MarkSeen(t.Context())
	require.NoError(t, err)

	replaced, err := s.MarkSeen(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Position(42), replaced)
}

// A MarkSeen that moves the mark notifies KeyBell after its commit.
func TestMarkSeenNotifiesTheBellKey(t *testing.T) {
	db := appdbtest.Open(t)
	setLastPosition(t, db, 1)
	s := newTestService(t, db, nil)
	rx := db.ListenForChanges(appdb.KeyBell)
	defer rx.Close()

	_, err := s.MarkSeen(t.Context())
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	_, err = rx.RecvContext(ctx)
	require.NoError(t, err, "the bell key's notice")
}

// A mark the store refuses fails MarkSeen.
func TestMarkSeenFailsOnARefusedWrite(t *testing.T) {
	db := appdbtest.Open(t)
	setLastPosition(t, db, 1)
	s := newTestService(t, db, nil)
	_, err := db.Write.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON bell_seen BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)

	_, err = s.MarkSeen(t.Context())

	assert.ErrorContains(t, err, "write mark")
}

// A mark the store cannot read fails MarkSeen and ends the watch with the
// error.
func TestAnUnreadableMarkFailsMarkSeenAndEndsTheWatch(t *testing.T) {
	db := appdbtest.Open(t)
	s := newTestService(t, db, map[string]Source{"incidents": newFakeSource(db)})
	_, err := db.Write.Exec(`DROP TABLE bell_seen`)
	require.NoError(t, err)

	_, err = s.MarkSeen(t.Context())
	assert.ErrorContains(t, err, "read mark")

	st, err := s.WatchState(t.Context())
	require.NoError(t, err)
	testutil.WaitClosed(t, st.Frames, "the watch")
	assert.ErrorContains(t, st.Err(), "read mark")
}

// A last position the store cannot read fails MarkSeen.
func TestAnUnreadableLastPositionFailsMarkSeen(t *testing.T) {
	db := appdbtest.Open(t)
	s := newTestService(t, db, nil)
	_, err := db.Write.Exec(`ALTER TABLE bell_seq RENAME TO gone_bell_seq`)
	require.NoError(t, err)

	_, err = s.MarkSeen(t.Context())

	assert.ErrorContains(t, err, "read last position")
}

// New fails on an app.db whose statements it cannot prepare.
func TestNewFailsOnStatementsItCannotPrepare(t *testing.T) {
	db := appdbtest.Open(t)
	_, err := db.Write.Exec(`DROP TABLE bell_seen`)
	require.NoError(t, err)

	_, err = New(db, nil)

	assert.ErrorContains(t, err, "prepare bell statements")
}

// The stop ends a mark in flight, as it does a watch: one that waits on the
// writer returns once the stop ends it.
func TestTheStopEndsAMarkInFlight(t *testing.T) {
	db := appdbtest.Open(t)
	s, err := New(db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	stop, err := s.Start(t.Context())
	require.NoError(t, err)
	writer, err := db.Write.Conn(t.Context())
	require.NoError(t, err)
	defer writer.Close()
	waits := db.Write.Stats().WaitCount
	errs := make(chan error, 1)
	go func() {
		_, err := s.MarkSeen(t.Context())
		errs <- err
	}()
	require.Eventually(t, func() bool { return db.Write.Stats().WaitCount > waits }, testutil.Timeout, time.Millisecond,
		"the mark waits on the writer")

	require.NoError(t, stop(t.Context()))

	assert.ErrorIs(t, testutil.Recv(t, errs, "the mark's end"), context.Canceled)
}

// Close joins a watch opened on a service never started before it releases
// the statements the watch reads.
func TestCloseJoinsAWatchOnAServiceNeverStarted(t *testing.T) {
	src := newHeldSource(true)
	s, err := New(appdbtest.Open(t), map[string]Source{"incidents": src})
	require.NoError(t, err)
	st, err := s.WatchState(t.Context())
	require.NoError(t, err)
	testutil.Recv(t, src.entered, "the watch's read")

	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	// Bounded: Close must wait while the watch reads.
	testutil.NoRecv(t, closed, 50*time.Millisecond, "Close before the watch ends")
	close(src.release)

	assert.NoError(t, testutil.Recv(t, closed, "Close"))
	testutil.WaitClosed(t, st.Frames, "the watch")
}

// After a stop that gave up on a stuck watch, Close does not wait on it again.
func TestCloseAfterATimedOutStopDoesNotWait(t *testing.T) {
	src := newHeldSource(true)
	s, err := New(appdbtest.Open(t), map[string]Source{"incidents": src})
	require.NoError(t, err)
	stop, err := s.Start(t.Context())
	require.NoError(t, err)
	st, err := s.WatchState(t.Context())
	require.NoError(t, err)
	testutil.Recv(t, src.entered, "the watch's read")
	expired, cancel := context.WithCancel(t.Context())
	cancel()

	require.ErrorIs(t, stop(expired), context.Canceled)
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()

	testutil.Recv(t, closed, "Close")
	close(src.release)
	testutil.WaitClosed(t, st.Frames, "the watch")
}
