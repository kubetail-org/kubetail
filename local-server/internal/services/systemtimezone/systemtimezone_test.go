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

package systemtimezone

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// fakeMachine is a machine whose zone a test sets, and whose watch it fires.
type fakeMachine struct {
	mu      sync.Mutex
	zone    Zone
	changes chan struct{}
	stopped chan struct{}
}

func newFakeMachine(name string) *fakeMachine {
	m := &fakeMachine{changes: make(chan struct{}, 1), stopped: make(chan struct{})}
	m.set(name)
	return m
}

func (m *fakeMachine) set(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	loc, _ := time.LoadLocation(name)
	m.zone = Zone{Name: name, Location: loc, source: name}
}

func (m *fakeMachine) read() Zone {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.zone
}

func (m *fakeMachine) watch() (<-chan struct{}, func(), error) {
	return m.changes, func() { close(m.stopped) }, nil
}

// start starts r and stops it when the test ends.
func start(t *testing.T, r *Reader) {
	t.Helper()
	stop, err := r.Start(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		// t.Context is done by now.
		require.NoError(t, stop(context.Background()))
		require.NoError(t, r.Close())
	})
}

// Each call reads the zone the machine has then.
func TestZoneReadsTheMachineEachCall(t *testing.T) {
	t.Parallel()
	m := newFakeMachine("Europe/Paris")
	r := newReader(m.read, m.watch)
	assert.Equal(t, "Europe/Paris", r.Zone().Name)
	m.set("Asia/Tokyo")
	assert.Equal(t, "Asia/Tokyo", r.Zone().Location.String())
}

// A signal from the OS's watch reads the zone again, and a change notifies
// the listeners once, with the new zone; a signal that moved no zone
// notifies nothing.
func TestTheWatchNotifiesAChangeOnce(t *testing.T) {
	t.Parallel()
	m := newFakeMachine("Europe/Paris")
	r := newReader(m.read, m.watch)
	changes, cancel := r.ListenForChanges()
	defer cancel()
	start(t, r)

	m.changes <- struct{}{}
	// A negative assertion: the zone did not move.
	testutil.NoRecv(t, changes, 20*time.Millisecond, "a signal that moved no zone")

	m.set("Asia/Tokyo")
	m.changes <- struct{}{}
	z := testutil.Recv(t, changes, "the change")
	assert.Equal(t, "Asia/Tokyo", z.Name)
	r.Reread()
	// A negative assertion: the change was already told.
	testutil.NoRecv(t, changes, 20*time.Millisecond, "a second notice of one change")
}

// Reread notifies a change the watch missed.
func TestRereadNotifiesAChangeTheWatchMissed(t *testing.T) {
	t.Parallel()
	m := newFakeMachine("Europe/Paris")
	r := newReader(m.read, m.watch)
	changes, cancel := r.ListenForChanges()
	defer cancel()
	start(t, r)

	m.set("Asia/Tokyo")
	r.Reread()
	assert.Equal(t, "Asia/Tokyo", testutil.Recv(t, changes, "the change").Name)
}

// A zone a caller read counts as told: when the machine moves back, the next
// read notifies, though the watch saw neither change.
func TestAZoneACallerReadCannotChangeBackUnnoticed(t *testing.T) {
	t.Parallel()
	m := newFakeMachine("Europe/Paris")
	r := newReader(m.read, m.watch)
	changes, cancel := r.ListenForChanges()
	defer cancel()
	start(t, r)

	m.set("Asia/Tokyo")
	assert.Equal(t, "Asia/Tokyo", r.Zone().Name)
	assert.Equal(t, "Asia/Tokyo", testutil.Recv(t, changes, "the move to Tokyo").Name)

	m.set("Europe/Paris")
	r.Reread()
	assert.Equal(t, "Europe/Paris", testutil.Recv(t, changes, "the move back to Paris").Name)
}

// A watch the OS refuses leaves Reread to notify a change.
func TestAWatchTheOSRefusesLeavesReread(t *testing.T) {
	t.Parallel()
	m := newFakeMachine("Europe/Paris")
	r := newReader(m.read, func() (<-chan struct{}, func(), error) {
		return nil, nil, assert.AnError
	})
	changes, cancel := r.ListenForChanges()
	defer cancel()
	start(t, r)

	m.set("Asia/Tokyo")
	r.Reread()
	assert.Equal(t, "Asia/Tokyo", testutil.Recv(t, changes, "the change").Name)
}

// Start's stop ends the OS's watch, and a second stop is a no-op; Close ends
// every listener's channel.
func TestStopEndsTheWatchAndCloseTheListeners(t *testing.T) {
	t.Parallel()
	m := newFakeMachine("Europe/Paris")
	r := newReader(m.read, m.watch)
	changes, cancel := r.ListenForChanges()
	defer cancel()
	stop, err := r.Start(t.Context())
	require.NoError(t, err)

	require.NoError(t, stop(t.Context()))
	require.NoError(t, stop(t.Context()))
	testutil.RecvClosed(t, m.stopped, "the watch")

	require.NoError(t, r.Close())
	testutil.RecvClosed(t, changes, "the listener's channel")
}

// The reader of this machine reads a zone and starts its watch.
func TestNewReadsAndWatchesThisMachine(t *testing.T) {
	t.Parallel()
	r := New()
	assert.NotNil(t, r.Zone().Location)
	start(t, r)
}
