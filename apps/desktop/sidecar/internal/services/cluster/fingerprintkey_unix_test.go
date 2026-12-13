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

package cluster

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A key that could not be saved would fingerprint under a key the next start does not have. Unix
// alone: a folder Windows cannot write into is not one a test can make.
func TestAFingerprintKeyThatCannotBeSavedIsNotUsed(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	// A process that overrides file permissions, such as root, can still write here.
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0o600); err == nil {
		t.Skip("the test process can write into a read-only folder")
	}

	assert.Nil(t, loadFingerprintKey(filepath.Join(dir, "fingerprint-key.json")).fingerprinter)
}

// A key restored from a backup may keep a mode others can read; it is used once made owner-only.
// Unix alone: Windows has no such mode.
func TestAFingerprintKeyFileOthersCanReadIsMadeOwnerOnly(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "fingerprint-key.json")
	require.NotNil(t, loadedKey(t, path))
	key := savedKey(t, path)
	require.NoError(t, os.Chmod(path, 0o644))

	require.NotNil(t, loadedKey(t, path))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Equal(t, key, savedKey(t, path), "the key was kept")
}

// The path is checked before it is opened: a link is not followed, so the file it names keeps its
// mode, and a FIFO is not opened, so start does not wait for a writer.
func TestAFingerprintKeyPathThatIsNotARegularFileIsLeft(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	other := filepath.Join(dir, "other")
	require.NoError(t, os.WriteFile(other, []byte("not a key"), 0o644))
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(other, link))
	fifo := filepath.Join(dir, "fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))

	for _, path := range []string{link, fifo} {
		assert.Nil(t, loadedKey(t, path), path)
	}
	info, err := os.Stat(other)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
	target, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, other, target, "the link was not replaced")
}
