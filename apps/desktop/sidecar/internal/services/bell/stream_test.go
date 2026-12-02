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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// watch opens the state watch for the test's length.
func watch(t *testing.T, s *Service) *Stream[State] {
	t.Helper()
	st, err := s.WatchState(t.Context())
	require.NoError(t, err)
	return st
}

// The watch sends the state at once, then the highest severity among its
// sources' new items on each change; MarkSeen clears it on every open watch, and
// a change past the mark is new again.
func TestTheWatchSendsTheHighestNewSeverity(t *testing.T) {
	db := appdbtest.Open(t)
	incidents, chats := newFakeSource(db), newFakeSource(db)
	s := newTestService(t, db, map[string]Source{"incidents": incidents, "chats": chats})
	one, two := watch(t, s), watch(t, s)
	assert.Equal(t, State{}, testutil.Recv(t, one.Frames, "the first frame"), "nothing is new on a fresh app.db")
	testutil.Recv(t, two.Frames, "the first frame")

	incidents.change(t, SeverityWarning)
	assert.Equal(t, State{NewSeverity: SeverityWarning}, testutil.Recv(t, one.Frames, "a warning"))
	chats.change(t, SeverityCritical)
	assert.Equal(t, State{NewSeverity: SeverityCritical}, testutil.Recv(t, one.Frames, "the critical beside it"))
	chats.clear()
	assert.Equal(t, State{NewSeverity: SeverityWarning}, testutil.Recv(t, one.Frames, "the warning alone"))
	// The other watch coalesces what it has not read: it reaches the warning in
	// its own time, and must have it before the mark can be seen to clear it.
	recvUntil(t, two.Frames, State{NewSeverity: SeverityWarning}, "the other watch's warning")

	_, err := s.MarkSeen(t.Context())
	require.NoError(t, err)
	assert.Equal(t, State{}, testutil.Recv(t, one.Frames, "the mark clears it"))
	recvUntil(t, two.Frames, State{}, "the mark clears the other watch")

	// A second mark with nothing new in between sends nothing: the next frame is
	// the change after it.
	_, err = s.MarkSeen(t.Context())
	require.NoError(t, err)
	incidents.change(t, SeverityInfo)
	assert.Equal(t, State{NewSeverity: SeverityInfo}, testutil.Recv(t, one.Frames, "a change past the mark"))
}

// recvUntil receives frames until one is want.
func recvUntil(t *testing.T, frames <-chan State, want State, what string) {
	t.Helper()
	for testutil.Recv(t, frames, what) != want {
	}
}

// A source's failed read ends the watch with its error.
func TestASourcesFailedReadEndsTheWatch(t *testing.T) {
	db := appdbtest.Open(t)
	src := newFakeSource(db)
	s := newTestService(t, db, map[string]Source{"incidents": src})
	st := watch(t, s)
	testutil.Recv(t, st.Frames, "the first frame")

	src.fail(errors.New("unreadable"))

	testutil.WaitClosed(t, st.Frames, "the watch")
	assert.ErrorContains(t, st.Err(), "unreadable")
}

// The stop ends every watch cleanly and refuses a new one, and a mark.
func TestTheStopEndsEveryWatch(t *testing.T) {
	db := appdbtest.Open(t)
	s, err := New(db, map[string]Source{"incidents": newFakeSource(db)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	stop, err := s.Start(t.Context())
	require.NoError(t, err)
	st := watch(t, s)
	testutil.Recv(t, st.Frames, "the first frame")

	require.NoError(t, stop(context.Background()))

	testutil.WaitClosed(t, st.Frames, "the watch")
	assert.NoError(t, st.Err())
	_, err = s.WatchState(t.Context())
	assert.ErrorIs(t, err, ErrStopping)
	_, err = s.MarkSeen(t.Context())
	assert.ErrorIs(t, err, ErrStopping, "a stopped bell refuses the mark")
}
