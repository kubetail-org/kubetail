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

package kubeconfig

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// watchedLinkDirs is the folders l watches.
func watchedLinkDirs(l *linkDirs) []string {
	return slices.Sorted(maps.Keys(l.stops))
}

// Only a link's folder is watched, once, and kept after the link is gone.
func TestLinkDirsWatchEachLinksFolder(t *testing.T) {
	root := t.TempDir()
	linkDir, plainDir := filepath.Join(root, "links"), filepath.Join(root, "plain")
	require.NoError(t, os.MkdirAll(linkDir, 0o700))
	require.NoError(t, os.MkdirAll(plainDir, 0o700))
	link, plain := filepath.Join(linkDir, "config"), filepath.Join(plainDir, "config")
	require.NoError(t, os.Symlink(plain, link))
	writeKubeconfig(t, plain, "prod")

	l := newLinkDirs()
	defer l.close()
	precedence := []string{link, plain, filepath.Join(root, "absent", "config")}
	l.sync(precedence)
	assert.Equal(t, []string{linkDir}, watchedLinkDirs(l))

	// `ln -sfn` part-way through: no link, and the folder stays watched.
	require.NoError(t, os.Remove(link))
	l.sync(precedence)
	assert.Equal(t, []string{linkDir}, watchedLinkDirs(l))

	l.close()
	assert.Empty(t, watchedLinkDirs(l))
}

// A folder the kernel will not open is skipped, and the poll covers it.
func TestLinkDirsSkipAnUnwatchableFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kube")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	link := filepath.Join(dir, "config")
	require.NoError(t, os.Symlink("/nowhere", link))
	// Search alone: the link still reads, the folder does not open.
	require.NoError(t, os.Chmod(dir, 0o100))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	l := newLinkDirs()
	defer l.close()
	l.sync([]string{link})
	assert.Empty(t, watchedLinkDirs(l))
}
