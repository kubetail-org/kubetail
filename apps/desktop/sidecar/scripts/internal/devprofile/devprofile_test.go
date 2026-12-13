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

package devprofile

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/layout"
)

// The ID is pinned: a change to how it is derived would orphan every
// worktree's profile.
func TestIDIsAShortHashOfTheRoot(t *testing.T) {
	id := ID("/Users/x/src/kubetail")
	assert.Equal(t, "cf5832e", id)
	assert.True(t, layout.IsDevID(id), id)
	assert.NotEqual(t, id, ID("/Users/x/src/kubetail-2"))
}

func TestRootIsThreeFoldersAboveTheSidecarModule(t *testing.T) {
	// t.Chdir changes the process's working directory, so this test stays
	// serial.
	root := t.TempDir()
	sidecar := filepath.Join(root, "apps", "desktop", "sidecar")
	require.NoError(t, os.MkdirAll(sidecar, 0o700))
	t.Chdir(sidecar)

	got, err := Root()
	require.NoError(t, err)
	want, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// The port is pinned: a change to how it is derived would move every
// worktree's webview to another origin, and so to an empty localStorage.
func TestThePortIsTheIDs(t *testing.T) {
	assert.Equal(t, 20000, Port("0000000"))
	assert.Equal(t, 26494, Port("cf5832e"))
	assert.Equal(t, 25455, Port("fffffff"))
}

func TestAnswersWhileSomethingListens(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	assert.True(t, Answers(port))

	require.NoError(t, ln.Close())
	assert.False(t, Answers(port))
}
