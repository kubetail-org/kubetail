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

//go:build !windows

package rundir

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// The run directories of a Local Server that no longer holds its lock are swept,
// with the lock, and nothing else: a live Local Server's, a link, and an entry no
// run is named as.
func TestAGoneServersRunsAreSwept(t *testing.T) {
	t.Parallel()

	runs := t.TempDir()
	gone := filepath.Join(runs, "111-1")
	lockless := filepath.Join(runs, "333-1")
	live := filepath.Join(runs, "222-2")
	for _, dir := range []string{gone, lockless, live} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "tmp"), 0o700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(runs, lockName(111)), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(runs, lockName(444)), nil, 0o600))
	require.NoError(t, HoldLock(t.Context(), runs, 222))
	unreadable := filepath.Join(runs, "777-1")
	require.NoError(t, os.Mkdir(unreadable, 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(runs, lockName(777)), 0o700))
	other := filepath.Join(runs, "notes")
	require.NoError(t, os.WriteFile(other, nil, 0o600))
	link := filepath.Join(runs, "111-3")
	require.NoError(t, os.Symlink(live, link))

	Sweep(runs)

	assert.NoDirExists(t, gone)
	assert.NoDirExists(t, lockless, "a server takes its lock before it makes a run")
	assert.NoFileExists(t, filepath.Join(runs, lockName(111)))
	assert.NoFileExists(t, filepath.Join(runs, lockName(444)), "a lock with no run goes too")
	assert.DirExists(t, filepath.Join(live, "tmp"))
	assert.FileExists(t, filepath.Join(runs, lockName(222)))
	assert.DirExists(t, unreadable, "a lock the sweep cannot open says nothing")
	assert.FileExists(t, other)
	_, err := os.Lstat(link)
	assert.NoError(t, err, "a link is not a run's directory")
}

// A pid a later process took, this one included, keeps nothing: the lock
// died with the Local Server that made the run.
func TestAReusedPidsRunsAreSwept(t *testing.T) {
	t.Parallel()

	runs := t.TempDir()
	left := filepath.Join(runs, strconv.Itoa(os.Getpid())+"-1")
	require.NoError(t, os.Mkdir(left, 0o700))

	Sweep(runs)

	assert.NoDirExists(t, left)
}

// A Local Server taking its lock while a sweep holds it and removes the file ends
// holding the file named at the path, whichever went first: a lock on a
// removed file would guard nothing.
func TestALockASweepRemovesIsTakenAgain(t *testing.T) {
	t.Parallel()

	runs := t.TempDir()
	path := filepath.Join(runs, lockName(666))
	sweep, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(sweep.Fd()), syscall.LOCK_EX))
	taken := make(chan error, 1)
	go func() { taken <- HoldLock(t.Context(), runs, 666) }()

	require.NoError(t, os.Remove(path))
	require.NoError(t, sweep.Close())
	require.NoError(t, testutil.Recv(t, taken, "the lock"))

	root, err := os.OpenRoot(runs)
	require.NoError(t, err)
	defer root.Close()
	_, free := freeLock(root, 666)
	assert.False(t, free, "the file at the path is the one held")
}

// A caller waiting while another holds heldLocks, as one whose flock stalls
// does, returns when its context ends, so it gives its bounded slot back.
func TestALockWaiterGivesUpWithItsContext(t *testing.T) {
	// Holding heldLocks.turn stalls every run's directory in the process, so
	// this test stays serial.
	heldLocks.turn <- struct{}{}
	defer func() { <-heldLocks.turn }()

	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan error, 1)
	go func() { waiting <- HoldLock(ctx, t.TempDir(), 778) }()
	cancel()
	assert.ErrorIs(t, testutil.Recv(t, waiting, "the waiter's answer"), context.Canceled)
}

// A caller that has gone by the time the turn is free starts no lock: it
// answers its context's error, never the error of a flock it began.
func TestAGoneCallerTakesNoLock(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	missing := filepath.Join(t.TempDir(), "missing")
	assert.ErrorIs(t, HoldLock(ctx, missing, 779), context.Canceled)
}

// A Local Server takes its lock once, so its next run finds the lock held rather
// than waiting on itself.
func TestTheLockIsTakenOnce(t *testing.T) {
	t.Parallel()

	runs := t.TempDir()
	require.NoError(t, HoldLock(t.Context(), runs, 555))
	require.NoError(t, HoldLock(t.Context(), runs, 555))

	Sweep(runs)

	assert.FileExists(t, filepath.Join(runs, lockName(555)))
}

// A runs directory that is not there yet has nothing to sweep, and one the
// sweep cannot remove from is left as it is for the next start.
func TestTheSweepLeavesWhatItCannotRemove(t *testing.T) {
	// CaptureLogs swaps the process's default logger, so this test stays serial.
	if os.Getuid() == 0 {
		t.Skip("root removes a read-only directory's entries")
	}
	logs := testutil.CaptureLogs(t)
	Sweep(filepath.Join(t.TempDir(), "gone"))
	assert.Empty(t, logs.String())

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	Sweep(file)
	assert.Contains(t, logs.String(), "could not open a directory to sweep run directories")

	runs := t.TempDir()
	dead := filepath.Join(runs, "111-1")
	require.NoError(t, os.Mkdir(dead, 0o700))
	require.NoError(t, os.Chmod(runs, 0o500))
	t.Cleanup(func() { _ = os.Chmod(runs, 0o700) })

	Sweep(runs)
	assert.DirExists(t, dead)
}
