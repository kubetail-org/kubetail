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

//go:build linux || darwin

package systemtimezone

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// relink points dir's localtime link at target, as a zone change does: a new
// link renamed over the old.
func relink(t *testing.T, dir, target string) {
	t.Helper()
	tmp := filepath.Join(dir, ".localtime.tmp")
	require.NoError(t, os.Symlink(target, tmp))
	require.NoError(t, os.Rename(tmp, filepath.Join(dir, "localtime")))
}

// watchFor watches dir until the test ends.
func watchFor(t *testing.T, dir string) <-chan struct{} {
	t.Helper()
	changes, stop, err := watchDir(dir)
	require.NoError(t, err)
	t.Cleanup(stop)
	return changes
}

// A replaced localtime link signals, each time.
func TestTheWatchSignalsAReplacedLink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.Symlink("/usr/share/zoneinfo/Europe/Paris", filepath.Join(dir, "localtime")))
	changes := watchFor(t, dir)

	relink(t, dir, "/usr/share/zoneinfo/Asia/Tokyo")
	testutil.Recv(t, changes, "the first change")
	relink(t, dir, "/usr/share/zoneinfo/Europe/Lisbon")
	testutil.Recv(t, changes, "the second change")
}

// A folder that is not there cannot be watched.
func TestTheWatchOfAMissingFolderFails(t *testing.T) {
	t.Parallel()
	_, _, err := watchDir(filepath.Join(t.TempDir(), "missing"))
	assert.Error(t, err)
}
