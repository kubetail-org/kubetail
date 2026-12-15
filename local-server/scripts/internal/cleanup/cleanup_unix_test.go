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

package cleanup

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/app/layout"
)

// shortDir is a fresh directory whose socket paths fit sun_path, which
// t.TempDir's may not on macOS.
func shortDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "kt")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestALiveSocketIsRunning(t *testing.T) {
	dir := shortDir(t)
	ln, err := net.Listen("unix", filepath.Join(dir, "server-1-1.sock"))
	require.NoError(t, err)
	defer ln.Close()

	assert.ErrorContains(t, refuseWhileListening([]string{filepath.Join(dir, "missing"), dir}, "server-*.sock"), "quit Kubetail first")
}

// A server run by hand listens in the temp dir under the default name.
func TestALiveDefaultSocketIsRunning(t *testing.T) {
	dir := shortDir(t)
	ln, err := net.Listen("unix", filepath.Join(dir, "kubetail-local-server-1.sock"))
	require.NoError(t, err)
	defer ln.Close()

	assert.ErrorContains(t, refuseWhileListening([]string{dir}, "kubetail-local-server-*.sock"), "quit Kubetail first")
}

// A crashed run leaves its socket file behind, which refuses the dial.
func TestALeftoverSocketIsNotRunning(t *testing.T) {
	dir := shortDir(t)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "server-1-1.sock"), Net: "unix"})
	require.NoError(t, err)
	ln.SetUnlinkOnClose(false)
	require.NoError(t, ln.Close())

	assert.NoError(t, refuseWhileListening([]string{dir}, "server-*.sock"))
}

// A linked profile folder is found, and unlinked rather than followed.
func TestALinkedProfileFolderIsFoundAndUnlinked(t *testing.T) {
	top := t.TempDir()
	target := filepath.Join(top, "elsewhere")
	require.NoError(t, os.MkdirAll(filepath.Join(target, "chats"), 0o700))
	r := layout.Roots{
		Config: filepath.Join(top, "config"), LocalData: filepath.Join(top, "data"),
		Cache: filepath.Join(top, "cache"), Home: filepath.Join(top, "home"), State: filepath.Join(top, "state"),
	}
	plain := layout.Of(layout.Current(), "dev", r)
	link := TopDirs(plain)[0] + "-abc1234"
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o700))
	require.NoError(t, os.Symlink(target, link))

	got, err := DevProfiles(plain)
	require.NoError(t, err)
	assert.Equal(t, []string{"dev-abc1234"}, got)

	require.NoError(t, RemoveFolder(link))
	assert.NoFileExists(t, link)
	assert.DirExists(t, filepath.Join(target, "chats"), "the link's target is kept")
}

func TestOwnedDirsKeepsOnlyThisUsersDirectories(t *testing.T) {
	top := t.TempDir()
	dir := filepath.Join(top, "kubetail-501")
	file := filepath.Join(top, "kubetail-501-aaaaaa")
	link := filepath.Join(top, "kubetail-501-bbbbbb")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.NoError(t, os.Symlink(dir, link))

	assert.Equal(t, []string{dir}, OwnedDirs([]string{dir, file, link, filepath.Join(top, "missing")}))
}

// A linked config is unlinked, and what the link leads to, such as a
// dotfiles repository, is kept.
func TestALinkedConfigIsUnlinkedAndItsTargetKept(t *testing.T) {
	r := testRootsIn(t.TempDir())
	l := layout.Of(layout.Current(), "", r)
	target := t.TempDir()
	theirs := filepath.Join(target, "desktop", "settings.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(theirs), 0o700))
	require.NoError(t, os.WriteFile(theirs, []byte("{}"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(l.Config), 0o700))
	require.NoError(t, os.Symlink(target, l.Config))

	for _, dir := range TopDirs(l) {
		require.NoError(t, RemoveFolder(dir))
	}

	_, err := os.Lstat(l.Config)
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.FileExists(t, theirs)
}
