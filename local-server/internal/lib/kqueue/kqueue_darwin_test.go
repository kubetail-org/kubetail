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

package kqueue

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// watchFor watches dir until the test ends.
func watchFor(t *testing.T, dir string) <-chan struct{} {
	t.Helper()
	changes := make(chan struct{}, 1)
	stop, err := ListenForDirChanges(dir, changes)
	require.NoError(t, err)
	t.Cleanup(stop)
	return changes
}

// kqueue names no entry, so a change of any entry of the folder signals.
func TestAnyEntrySignals(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	changes := watchFor(t, dir)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "hosts"), []byte("127.0.0.1 localhost\n"), 0o600))
	testutil.Recv(t, changes, "a new entry")
}

// Both ways a link is re-pointed signal: a new link renamed over the old, and
// the old one unlinked before the new one is made, as `ln -sfn` does.
func TestARepointedLinkSignals(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	link := filepath.Join(dir, "config")
	require.NoError(t, os.Symlink("/nowhere/a", link))
	changes := watchFor(t, dir)

	tmp := link + ".tmp"
	require.NoError(t, os.Symlink("/nowhere/b", tmp))
	require.NoError(t, os.Rename(tmp, link))
	testutil.Recv(t, changes, "the rename")

	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink("/nowhere/c", link))
	testutil.Recv(t, changes, "the unlink and symlink")
}

// Watches may share a channel.
func TestWatchesShareAChannel(t *testing.T) {
	t.Parallel()
	first, second := t.TempDir(), t.TempDir()
	changes := make(chan struct{}, 1)
	for _, dir := range []string{first, second} {
		stop, err := ListenForDirChanges(dir, changes)
		require.NoError(t, err)
		t.Cleanup(stop)
	}

	require.NoError(t, os.WriteFile(filepath.Join(second, "f"), nil, 0o600))
	testutil.Recv(t, changes, "a change in the second folder")
}

// A change that finds the channel full is dropped, so a reader that is behind
// holds up neither the watch nor its stop.
func TestAFullChannelDropsTheSignal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	changes := make(chan struct{}, 1)
	changes <- struct{}{}
	stop, err := ListenForDirChanges(dir, changes)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "f"), nil, 0o600))
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	testutil.RecvClosed(t, stopped, "the stop")
	assert.Len(t, changes, 1)
}

// A folder that is not there cannot be watched.
func TestAMissingFolderFails(t *testing.T) {
	t.Parallel()
	_, err := ListenForDirChanges(filepath.Join(t.TempDir(), "missing"), make(chan struct{}, 1))
	assert.Error(t, err)
}
