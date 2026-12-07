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

//go:build unix

package loginshell

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/rundir"
)

// The login shell's TMPDIR needs its folder, its lock and room in the folder;
// lacking any, no TMPDIR is made.
func TestALoginShellTmpDirThatCannotBeMadeIsAnError(t *testing.T) {
	t.Parallel()

	if os.Getuid() == 0 {
		t.Skip("root writes any folder")
	}
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	_, _, err := newTempDir(t.Context(), filepath.Join(file, "tmp"))
	assert.ErrorIs(t, err, syscall.ENOTDIR, "a folder under a file")

	taken := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(taken, strconv.Itoa(os.Getpid())+".lock"), 0o700))
	_, _, err = newTempDir(t.Context(), taken)
	assert.ErrorIs(t, err, syscall.EISDIR, "a folder where the lock goes")

	shut := t.TempDir()
	_, cleanup, err := newTempDir(t.Context(), shut)
	require.NoError(t, err)
	cleanup()
	require.NoError(t, os.Chmod(shut, 0o500))
	t.Cleanup(func() { _ = os.Chmod(shut, 0o700) })
	_, _, err = newTempDir(t.Context(), shut)
	assert.ErrorIs(t, err, os.ErrPermission, "a folder it cannot write, its lock already held")
}

// A login shell's TMPDIR that cannot be removed is left for the next start's
// sweep, and says so.
func TestALoginShellTmpDirThatCannotBeRemovedIsLogged(t *testing.T) {
	// CaptureLogs swaps the process's default logger, so this test stays serial.
	if os.Getuid() == 0 {
		t.Skip("root writes any folder")
	}
	tmp := t.TempDir()
	dir, cleanup, err := newTempDir(t.Context(), tmp)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(tmp, 0o500))
	t.Cleanup(func() { _ = os.Chmod(tmp, 0o700) })
	logs := testutil.CaptureLogs(t)

	cleanup()

	assert.DirExists(t, dir)
	assert.Contains(t, logs.String(), "could not remove the login shell's TMPDIR")
}

// A login shell's TMPDIR is a run's: under the tmp directory, behind the
// sidecar's lock, and gone with the cleanup.
func TestTheLoginShellsTempDirIsARuns(t *testing.T) {
	t.Parallel()

	tmp := filepath.Join(t.TempDir(), "tmp")

	dir, cleanup, err := newTempDir(t.Context(), tmp)

	require.NoError(t, err)
	assert.Equal(t, tmp, filepath.Dir(dir))
	assert.True(t, strings.HasPrefix(filepath.Base(dir), strconv.Itoa(os.Getpid())+"-"))
	assert.FileExists(t, filepath.Join(tmp, strconv.Itoa(os.Getpid())+".lock"))
	rundir.Sweep(tmp)
	assert.DirExists(t, dir, "the lock keeps a sweep off it")
	cleanup()
	assert.NoDirExists(t, dir)
}
