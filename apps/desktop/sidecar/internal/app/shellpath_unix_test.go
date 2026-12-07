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

//go:build unix

package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/loginshell"
)

// A Start loginshell.Confined refuses starts no shell for Refresh PATH.
func TestRefreshPathNeedsAStart(t *testing.T) {
	// It sets HOME, process state, so it stays serial.
	t.Setenv("HOME", "")
	sb := &refusingSandbox{}

	path, err := shellPathResolver(sb, nil, t.TempDir())(t.Context())
	require.Nil(t, path)
	require.EqualError(t, err, "no home folder")
	assert.Empty(t, sb.runs)
}

// Refresh PATH runs the login shell in the sandbox, under the launch's
// policy: the denied-always list, as it stands at each refresh, and Kubetail's
// directories shut.
func TestTheRefreshRunsInTheSandbox(t *testing.T) {
	t.Parallel()

	sb := &refusingSandbox{never: []string{"/never"}}
	kubetailDirs := []string{t.TempDir(), t.TempDir(), t.TempDir()}
	refresh := shellPathResolverWith(sb, kubetailDirs, filepath.Join(kubetailDirs[1], "tmp"), resolveWithoutLookup)

	_, err := refresh(t.Context())
	require.EqualError(t, err, "sandbox refused")
	sb.never = []string{"/never", "/home/new"}
	_, err = refresh(t.Context())
	require.EqualError(t, err, "sandbox refused")

	require.Len(t, sb.runs, 2)
	assert.Equal(t, []string{"/never"}, sb.runs[0].Policy.Always.Deny)
	assert.Equal(t, kubetailDirs, sb.runs[0].Policy.Always.Kubetail)
	assert.Equal(t, []string{"/never", "/home/new"}, sb.runs[1].Policy.Always.Deny)
}

// Refresh PATH hands back the PATH the login shell answers with.
func TestTheRefreshReturnsTheShellsPath(t *testing.T) {
	t.Parallel()

	answer := func(context.Context, loginshell.Start, []string) (loginshell.Result, *loginshell.Fault) {
		return loginshell.Result{Path: []string{"/opt/bin", "/usr/bin"}}, nil
	}
	refresh := shellPathResolverWith(&refusingSandbox{}, nil, t.TempDir(), answer)

	path, err := refresh(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"/opt/bin", "/usr/bin"}, path)
}
