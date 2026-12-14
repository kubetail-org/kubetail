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
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A folder goes with what it holds, and a link in it goes without its target.
func TestALinkInARemovedFolderKeepsItsTarget(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "run")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o700))
	keep := filepath.Join(t.TempDir(), "keep")
	require.NoError(t, os.WriteFile(keep, nil, 0o600))
	require.NoError(t, os.Symlink(keep, filepath.Join(dir, "sub", "link")))

	require.NoError(t, RemoveUnder(dir))

	assert.NoDirExists(t, dir)
	assert.FileExists(t, keep)
}

// A folder whose parent went is an error to remove.
func TestAFolderUnderAGoneParentIsAnError(t *testing.T) {
	t.Parallel()

	assert.ErrorIs(t, RemoveUnder(filepath.Join(t.TempDir(), "gone", "run")), fs.ErrNotExist)
}
