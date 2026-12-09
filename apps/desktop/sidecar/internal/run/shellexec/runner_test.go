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

package shellexec

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// requirePolicy requires run to shut never and kubetailDirs and to
// write one folder under tmpDir, with no network.
func requirePolicy(t *testing.T, run sandbox.Run, never, kubetailDirs []string, tmpDir string) {
	t.Helper()
	p := run.Policy
	assert.Equal(t, never, p.Always.Deny)
	assert.Equal(t, kubetailDirs, p.Always.Kubetail)
	require.Len(t, p.Always.Write, 1)
	assert.Equal(t, tmpDir, filepath.Dir(p.Always.Write[0]))
	assert.Zero(t, p.Network)
}

// Run shuts the denied-always list, as it stands at each run, and Kubetail's
// directories; a refused policy runs no shell.
func TestRunShutsTheNeverList(t *testing.T) {
	sb := &neverCommander{err: errors.New("refused"), never: []string{"/never"}}
	kubetailDirs := []string{t.TempDir(), t.TempDir(), t.TempDir()}
	tmpDir := filepath.Join(kubetailDirs[1], "tmp")
	r := New(sb, kubetailDirs, nil, nil, tmpDir)
	require.True(t, r.Confined())

	_, f := r.Run(t.Context(), Command{Shell: "/bin/sh", Limit: maxOutputBytes})
	require.Equal(t, fault(ReasonSandboxRefused), f)
	sb.never = []string{"/never", "/home/new"}
	_, f = r.Run(t.Context(), Command{Shell: "/bin/sh", Limit: maxOutputBytes})
	require.Equal(t, fault(ReasonSandboxRefused), f)

	require.Len(t, sb.runs, 2)
	requirePolicy(t, sb.runs[0], []string{"/never"}, kubetailDirs, tmpDir)
	requirePolicy(t, sb.runs[1], []string{"/never", "/home/new"}, kubetailDirs, tmpDir)
}

// Run starts no shell without the home's own denials.
func TestRunNeedsAHome(t *testing.T) {
	// It sets HOME, process state, so it stays serial.
	t.Setenv("HOME", "")
	sb := &neverCommander{}

	_, f := New(sb, nil, nil, nil, t.TempDir()).Run(t.Context(), Command{Shell: "/bin/sh", Limit: maxOutputBytes})

	require.Equal(t, fault(ReasonNoHome), f)
	assert.Empty(t, sb.runs)
}

// CheckHome answers Run's fault for a home that does not resolve, and nothing
// with no sandbox.
func TestCheckHomeAnswersRunsFault(t *testing.T) {
	// It sets HOME, process state, so it stays serial.
	confined := New(&neverCommander{}, nil, nil, nil, t.TempDir())
	require.Nil(t, confined.CheckHome())

	t.Setenv("HOME", "")
	require.Equal(t, fault(ReasonNoHome), confined.CheckHome())
	require.Nil(t, New(nil, nil, nil, nil, "").CheckHome())
}

// With no sandbox Run runs the shell unconfined, with what it is given.
func TestWithNoSandboxRunIsUnconfined(t *testing.T) {
	shell := writeScript(t, "shell", "#!/bin/sh\nprintf '%s|' \"$@\" \"$GIVEN\"\nprintf END\n")
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	r := New(nil, nil, nil, nil, "")
	require.False(t, r.Confined())

	out, f := r.Run(ctx, Command{Shell: shell, Args: []string{"-l"}, Env: []string{"GIVEN=yes"}, Limit: maxOutputBytes, Done: func(buf []byte, _ int) bool {
		return bytes.HasSuffix(buf, []byte("END"))
	}})

	require.Nil(t, f)
	assert.Equal(t, "-l|yes|END", string(out))
}

// A run that reads the denied-always list still has Kubetail's directories
// shut to it.
func TestARunThatReadsTheNeverListKeepsKubetailsDirectoriesShut(t *testing.T) {
	sb := &neverCommander{never: []string{"/never"}}
	kubetailDirs := []string{t.TempDir()}
	tmpDir := t.TempDir()
	shell := writeScript(t, "shell", "#!/bin/sh\nprintf '%s|' \"$@\" \"$GIVEN\"\nprintf END\n")
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()

	out, f := New(sb, kubetailDirs, nil, nil, tmpDir).Run(ctx, Command{
		Shell: shell, Args: InteractiveLogin("dump"), Env: []string{"GIVEN=yes"}, ReadsNever: true, Limit: maxOutputBytes,
		Done: func(buf []byte, _ int) bool { return bytes.HasSuffix(buf, []byte("END")) },
	})

	require.Nil(t, f)
	assert.Equal(t, "-i|-l|-c|dump|yes|END", string(out))
	require.Len(t, sb.runs, 1)
	requirePolicy(t, sb.runs[0], nil, kubetailDirs, tmpDir)
}
