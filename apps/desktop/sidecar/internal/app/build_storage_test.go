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

package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/layout"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/filelock"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlitemigrate/sqlitemigratetest"
)

// A data dir that is not a directory fails at the first subsystem that needs
// one: New reports it rather than returning a half-built App.
func TestAppRejectsAnUnusableDataDir(t *testing.T) {
	t.Parallel()

	notADir := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(notADir, []byte("x"), 0o600))

	_, err := New(t.Context(), withDirs(t, Config{Folders: layout.Folders{Data: notADir}}))
	require.Error(t, err)
}

// requireUnlocked fails the test while anything holds the data directory's lock.
func requireUnlocked(t *testing.T, dataDir string) {
	t.Helper()
	f, err := filelock.TryLock(filepath.Join(dataDir, serverDirName, "server.lock"))
	require.NoError(t, err, "the data directory is still locked")
	require.NoError(t, f.Close())
}

// A second app on a data directory is refused, naming the directory, until the
// first closes. The lock is the first part, so it closes after app.db.
func TestASecondAppOnTheDataDirectoryIsRefused(t *testing.T) {
	t.Parallel()

	cfg := withDirs(t, Config{})
	first, err := New(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close() })
	assert.Equal(t, 0, partIndex(t, first, "data directory lock"))

	second := cfg
	second.Folders.Cache, second.Folders.Runtime = t.TempDir(), t.TempDir()
	_, err = New(t.Context(), second)
	require.EqualError(t, err, "another Kubetail is using "+cfg.Folders.Data)

	require.NoError(t, first.Close())
	requireUnlocked(t, cfg.Folders.Data)
}

// A lock file that cannot be opened stops the build before app.db opens.
func TestALockFileThatCannotBeOpenedFailsNew(t *testing.T) {
	t.Parallel()

	cfg := withDirs(t, Config{})
	require.NoError(t, os.Mkdir(filepath.Join(serverDir(t, cfg.Folders.Data), "server.lock"), 0o700))

	_, err := New(t.Context(), cfg)
	require.ErrorContains(t, err, "lock the data directory")
	assert.NoFileExists(t, filepath.Join(cfg.Folders.Data, serverDirName, "app.db"))
}

// The app opens app.db once, right after the lock in parts, so the reverse close
// order releases it after every service. SQLite deletes the -wal beside a database
// when its last connection closes, so the sibling's absence shows the file was released.
func TestAppOwnsTheDatabase(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	a, err := New(t.Context(), withDirs(t, Config{Folders: layout.Folders{Data: dir}}))
	require.NoError(t, err)
	assert.Equal(t, 1, partIndex(t, a, "app.db"))

	wal := filepath.Join(dir, serverDirName, "app.db-wal")
	require.FileExists(t, wal)
	require.NoError(t, a.Close())
	assert.NoFileExists(t, wal)
}

// A subfolder that cannot be made fails the build before any service opens a
// file, and releases the lock.
func TestASubfolderThatCannotBeMadeFailsBeforeAnyService(t *testing.T) {
	t.Parallel()

	cfg := withDirs(t, Config{})
	require.NoError(t, os.WriteFile(filepath.Join(serverDir(t, cfg.Folders.Data), "chats"), nil, 0o600))

	_, err := New(t.Context(), cfg)
	require.ErrorContains(t, err, "chats is not a folder")
	assert.NoFileExists(t, filepath.Join(cfg.Folders.Data, serverDirName, "app.db"))
	requireUnlocked(t, cfg.Folders.Data)
}

// An app.db that cannot open fails the build, saying so.
func TestAnAppDBThatCannotOpenFailsTheBuild(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(serverDir(t, dir), "app.db"), 0o700))

	_, err := build(t.Context(), withDirs(t, Config{Folders: layout.Folders{Data: dir}}))

	assert.ErrorContains(t, err, "open app database")
}

// An app.db a newer build migrated fails the build with the text the start screen
// shows: the file and both versions.
func TestANewerAppDBFailsTheBuildNamingTheVersions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(serverDir(t, dir), "app.db")
	db, err := appdb.Open(path, 0)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	sqlitemigratetest.StampNewer(t, path)

	_, err = build(t.Context(), withDirs(t, Config{Folders: layout.Folders{Data: dir}}))

	require.Error(t, err)
	assert.Regexp(t, `^app\.db was written by a newer Kubetail \(schema 999; this build reads up to \d+\)$`, err.Error())
	requireUnlocked(t, dir)
}

// On a root with no Kubetail folder the build makes the server's folder, then
// takes its lock there, and writes nothing straight into the root.
func TestAFreshDataRootGetsTheServerFolderThenItsLock(t *testing.T) {
	t.Parallel()

	data := t.TempDir()
	cfg := withDirs(t, Config{Folders: layout.Folders{Data: data}})
	a, err := New(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close() })

	assert.FileExists(t, filepath.Join(data, serverDirName, "server.lock"))
	for _, root := range []string{data, cfg.Folders.Cache} {
		entries, err := os.ReadDir(root)
		require.NoError(t, err)
		require.Len(t, entries, 1, "%s holds the server's folder alone", root)
		assert.Equal(t, serverDirName, entries[0].Name())
		assert.True(t, entries[0].IsDir())
	}
}
