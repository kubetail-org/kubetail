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

package cleanup

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/layout"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/filelock"
)

// testRoots are every root, under one fake top.
func testRoots() layout.Roots {
	return testRootsIn(filepath.FromSlash("/r"))
}

// testRootsIn are every root, under top.
func testRootsIn(top string) layout.Roots {
	return layout.Roots{
		Config:    filepath.Join(top, "config"),
		LocalData: filepath.Join(top, "data"),
		Cache:     filepath.Join(top, "cache"),
		Home:      filepath.Join(top, "home"),
		State:     filepath.Join(top, "state"),
	}
}

// Each platform's top folders hold every folder of the build's own, the
// config among them, and none holds another.
func TestTopDirsAreEachRootsOwnFolder(t *testing.T) {
	r := testRoots()
	j := filepath.Join
	cases := []struct {
		platform layout.Platform
		profile  string
		want     []string
	}{
		{layout.Linux, "", []string{j(r.LocalData, "kubetail"), j(r.Cache, "kubetail"), j(r.Config, "kubetail"), j(r.State, "kubetail")}},
		{layout.Linux, "dev", []string{j(r.LocalData, "kubetail-dev"), j(r.Cache, "kubetail-dev"), j(r.Config, "kubetail-dev"), j(r.State, "kubetail-dev")}},
		{layout.MacOS, "", []string{j(r.Cache, "Kubetail"), j(r.Home, "Library", "Logs", "Kubetail"), j(r.Config, "kubetail"), j(r.LocalData, "Kubetail")}},
		{layout.Windows, "", []string{j(r.LocalData, "Kubetail"), j(r.Config, "Kubetail")}},
	}
	for _, c := range cases {
		t.Run(string(c.platform), func(t *testing.T) {
			l := layout.Of(c.platform, c.profile, r)
			tops := TopDirs(l)
			assert.Equal(t, c.want, tops)
			for _, dir := range l.Own() {
				held := slices.ContainsFunc(tops, func(top string) bool { return dir == top || under(top, dir) })
				assert.True(t, held, dir)
			}
		})
	}
}

// Every dev profile on the roots is found, whichever kind of folder it has
// left, and nothing that only looks like one.
func TestDevProfilesFindsEachDevProfilesFolders(t *testing.T) {
	top := t.TempDir()
	r := layout.Roots{
		Config:    filepath.Join(top, "config"),
		LocalData: filepath.Join(top, "data"),
		Cache:     filepath.Join(top, "cache"),
		Home:      filepath.Join(top, "home"),
		State:     filepath.Join(top, "state"),
	}
	plain := layout.Of(layout.Current(), "dev", r)
	tops := TopDirs(plain)
	mkdir := func(dir string) { require.NoError(t, os.MkdirAll(dir, 0o700)) }

	none, err := DevProfiles(plain)
	require.NoError(t, err)
	assert.Empty(t, none, "no root exists yet")

	mkdir(tops[0])
	mkdir(tops[0] + "-abc1234")
	mkdir(tops[len(tops)-1] + "-1234567")
	mkdir(tops[0] + "-notanid")
	mkdir(filepath.Join(filepath.Dir(tops[0]), "unrelated"))
	require.NoError(t, os.WriteFile(tops[0]+"-fedcba9", nil, 0o600))
	release := layout.Of(layout.Current(), "", r)
	mkdir(TopDirs(release)[0])

	got, err := DevProfiles(plain)
	require.NoError(t, err)
	assert.Equal(t, []string{"dev", "dev-1234567", "dev-abc1234"}, got)
}

// A profile's top folder is deleted; a file that only has its name is not
// Kubetail's, and is left.
func TestRemoveFolderLeavesWhatIsNoFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kubetail-dev-abc1234")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "chats"), 0o700))
	require.NoError(t, RemoveFolder(dir))
	assert.NoDirExists(t, dir)

	file := filepath.Join(t.TempDir(), "kubetail-dev-abc1234")
	require.NoError(t, os.WriteFile(file, []byte("keep"), 0o600))
	require.NoError(t, RemoveFolder(file))
	assert.FileExists(t, file)

	require.NoError(t, RemoveFolder(filepath.Join(t.TempDir(), "missing")))
}

func TestUnderIsStrictlyBelowByName(t *testing.T) {
	parent := filepath.FromSlash("/a/b")
	assert.True(t, under(parent, filepath.FromSlash("/a/b/c")))
	assert.False(t, under(parent, parent))
	assert.False(t, under(parent, filepath.FromSlash("/a/b/../b")))
	assert.False(t, under(parent, filepath.FromSlash("/a/bc")))
	assert.False(t, under(parent, filepath.FromSlash("/a")))
}

func TestTheRuntimeDirIsUnderXDGWhenItIsADirectory(t *testing.T) {
	xdg := t.TempDir()
	dirs, err := runtimeDirs("kubetail", xdg, t.TempDir(), 501)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(xdg, "kubetail")}, dirs)
}

// Without XDG's, the host takes <leaf>-<uid> under the temp dir, or a
// sibling with mkdtemp's suffix when that name was refused.
func TestTheRuntimeDirsUnderTheTempDirIncludeEachFreshSibling(t *testing.T) {
	temp := t.TempDir()
	base := filepath.Join(temp, "kubetail-501")
	require.NoError(t, os.Mkdir(base+"-abc123", 0o700))
	require.NoError(t, os.Mkdir(base+"-toolong1", 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(temp, "kubetail-dev-501-abc123"), 0o700))

	dirs, err := runtimeDirs("kubetail", filepath.Join(temp, "missing"), temp, 501)
	require.NoError(t, err)
	assert.Equal(t, []string{base, base + "-abc123"}, dirs)
}

func TestARuntimeRootHoldingDotDotIsRefused(t *testing.T) {
	_, err := runtimeDirs("kubetail", "", "/tmp/../tmp", 501)
	assert.ErrorContains(t, err, "TMPDIR")
}

// lockIn is where the server's lock goes in the data directory data, its
// folder made.
func lockIn(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(data, lockFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	return path
}

func TestNoLockIsNotRunning(t *testing.T) {
	assert.NoError(t, refuseWhileLocked(filepath.Join(t.TempDir(), lockFile)))
}

func TestAFreeLockIsNotRunning(t *testing.T) {
	path := lockIn(t, t.TempDir())
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	assert.NoError(t, refuseWhileLocked(path))
}

func TestAHeldLockIsRunning(t *testing.T) {
	path := lockIn(t, t.TempDir())
	lock, err := filelock.TryLock(path)
	require.NoError(t, err)
	defer lock.Close()

	assert.ErrorContains(t, refuseWhileLocked(path), "quit Kubetail first")
}

// The lock is the server's, in its own folder of the data directory.
func TestTheLockIsTheServersInItsFolder(t *testing.T) {
	assert.Equal(t, filepath.Join("server", "server.lock"), lockFile)
}

// A profile with nothing left but its config is still found, though its
// config is not deleted whole.
func TestDevProfilesFindsAProfileWithOnlyItsConfigLeft(t *testing.T) {
	r := testRootsIn(t.TempDir())
	l := layout.Of(layout.Current(), "dev-abc1234", r)
	require.NoError(t, os.MkdirAll(filepath.Join(l.Config, "desktop"), 0o700))

	got, err := DevProfiles(layout.Of(layout.Current(), "dev", r))

	require.NoError(t, err)
	assert.Equal(t, []string{"dev-abc1234"}, got)
}

// Opening it could make a file wherever it points, so it is never opened.
func TestALockThatIsNotAFileIsRefused(t *testing.T) {
	path := lockIn(t, t.TempDir())
	require.NoError(t, os.Mkdir(path, 0o700))
	assert.ErrorContains(t, refuseWhileLocked(path), "not a file")
}

func TestRemoveDeletesAFolderWithAReadOnlyOneInside(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Kubetail")
	locked := filepath.Join(dir, "chats", "workspace")
	require.NoError(t, os.MkdirAll(locked, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(locked, "f"), nil, 0o600))
	require.NoError(t, os.Chmod(locked, 0o500))

	require.NoError(t, Remove(dir))
	assert.NoDirExists(t, dir)
	assert.NoError(t, Remove(dir), "a missing folder is already gone")
}

// A dev build's cleanup deletes its own folders alone: a release's config is
// not among them.
func TestTopDirsNameNoReleasesConfigForADevBuild(t *testing.T) {
	r := testRoots()
	for _, platform := range []layout.Platform{layout.Linux, layout.MacOS, layout.Windows} {
		l := layout.Of(platform, "dev", r)
		require.NotEmpty(t, l.Others(), platform)
		for _, other := range l.Others() {
			assert.NotContains(t, TopDirs(l), other, platform)
		}
	}
}
