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

package bash

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A scratch directory's Root makes the folder when asked, and says why it could
// not.
func TestAScratchDirectorysRootMakesTheFolder(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	_, err := scratchDir(filepath.Join(file, "scratch")).Root(true)
	assert.Error(t, err)

	dir := scratchDir(filepath.Join(t.TempDir(), "scratch"))
	root, err := dir.Root(true)
	require.NoError(t, err)
	require.NoError(t, root.Close())
	assert.DirExists(t, dir.Path())
}

// A scratch directory os.MkdirTemp refuses is an error, and nothing is made.
func TestAScratchDirectoryThatCannotBeMadeIsAnError(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	_, err := newScratchDir(t.Context(), tmpDir, "a/b", nil)
	require.Error(t, err)
	assert.Empty(t, scratchDirsIn(t, tmpDir))
}

// scratchDirsIn names the scratch directories under tmpDir: every entry but
// the Local Server's lock.
func scratchDirsIn(t *testing.T, tmpDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(tmpDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs
}

// A context's end becomes the setup's cause only once the setup's own bound
// has passed; any other error, or a dependency's deadline while the setup is
// live, is kept.
func TestSetupErrNamesTheSetupOnlyOnceItEnded(t *testing.T) {
	t.Parallel()

	cause := errors.New("the setup ran out")
	live, cancel := withTimer(t.Context(), nil, cause)
	defer cancel()
	fired := make(chan time.Time)
	close(fired)
	ended, cancelEnded := withTimer(t.Context(), fired, cause)
	defer cancelEnded()
	<-ended.Done()
	other := errors.New("refused")

	assert.ErrorIs(t, setupErr(live, cause, context.DeadlineExceeded), context.DeadlineExceeded)
	assert.ErrorIs(t, setupErr(ended, cause, context.DeadlineExceeded), cause)
	assert.ErrorIs(t, setupErr(ended, cause, context.Canceled), cause)
	assert.ErrorIs(t, setupErr(ended, cause, other), other)
}
