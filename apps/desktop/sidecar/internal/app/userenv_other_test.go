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

//go:build unix && !darwin

package app

import (
	"context"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/userenv"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellstartup"
)

// Only a macOS GUI launch is handed an environment that lacks what the user's
// shell builds, so nothing is set elsewhere.
func TestSetShellEnvIsANoOpOffDarwin(t *testing.T) {
	// t.Setenv sets the process's environment, so this test stays serial.
	t.Setenv("PATH", "/usr/bin:/bin")

	setShellEnv(map[string]string{"PATH": "/opt/bin"})

	require.Equal(t, "/usr/bin:/bin", os.Getenv("PATH"))
}

// On Linux with no sandbox nothing reads the launch's PATH, so the login shell
// is not run.
func TestLinuxSkipsTheResolutionWithNoSandbox(t *testing.T) {
	t.Parallel()

	source := stubUserEnvSource(userenv.Result{Path: []string{"/usr/bin"}}, nil)
	source.confined = false

	require.Equal(t, startupValues{}, readStartupValues(t.Context(), source))
	require.Zero(t, source.runs)
}

// A probe that finds no sandbox hands the source none, never a nil
// *sandbox.Sandbox, which the source would take for a sandbox; on Linux the
// login shell is then not run.
func TestNewWithNoSandboxRunsNoLoginShell(t *testing.T) {
	t.Parallel()

	var handed sandboxer
	built := false
	lookups := new(atomic.Int32)
	cfg := withDirs(t, Config{
		RunLoginShell: true,
		probeSandbox: func(context.Context) (*sandbox.Sandbox, sandbox.State, error) {
			return nil, sandbox.State{Reason: "no sandbox"}, nil
		},
		findShell: func(context.Context) (string, *userenv.Fault) {
			lookups.Add(1)
			return "/bin/sh", nil
		},
		newUserEnvSource: func(sb sandboxer, kubetailDirs []string, startupFolders startupFoldersFunc, relocation shellstartup.Relocation, tmpDir string, findShell shellLookup) userEnvSource {
			handed, built = sb, true
			return newUserEnvSource(sb, kubetailDirs, startupFolders, relocation, tmpDir, findShell)
		},
	})

	a, err := New(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	require.True(t, built)
	// == nil, not assert.Nil, which takes a nil pointer in the interface for nil.
	assert.True(t, handed == nil, "the source was handed %#v", handed)
	assert.Zero(t, lookups.Load(), "the login shell ran")
}
