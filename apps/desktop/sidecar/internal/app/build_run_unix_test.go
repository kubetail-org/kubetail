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

package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// leaveDeadRunFolders makes the folder a sidecar that is gone left in each of
// cfg's runs and tmp directories, and returns the two.
func leaveDeadRunFolders(t *testing.T, cfg Config) []string {
	t.Helper()
	p := pathsOf(cfg)
	left := []string{filepath.Join(p.Runs.RunsDir, "111-1"), filepath.Join(p.Runs.TmpDir, "111-1")}
	for _, dir := range left {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	return left
}

func requireSwept(t *testing.T, left []string) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, dir := range left {
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				return false
			}
		}
		return true
	}, testutil.Timeout, time.Millisecond, "both of the dead sidecar's folders go")
}

// A start sweeps the runs and tmp directories, on a goroutine of its own.
func TestBuildSweepsADeadSidecarsRunFolders(t *testing.T) {
	t.Parallel()

	cfg := withDirs(t, Config{})
	left := leaveDeadRunFolders(t, cfg)

	rt, err := build(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })

	requireSwept(t, left)
}

// The sweep is the app's, so a machine with no shell for the bash tool still
// loses what a crashed login shell left.
func TestBuildWithNoShellSweepsADeadSidecarsRunFolders(t *testing.T) {
	// t.Setenv sets the process's environment, so this test stays serial.
	t.Setenv("SHELL", "")
	t.Setenv("PATH", t.TempDir())
	cfg := withDirs(t, Config{})
	// A sandbox would fall back on the system's own bash.
	cfg.trustedShell = func(string) bool { return false }
	left := leaveDeadRunFolders(t, cfg)

	rt, err := build(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })
	require.Nil(t, rt.Bash, "no shell was found")

	requireSwept(t, left)
}
