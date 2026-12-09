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

package userenv

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellexec"
)

// unconfined runs each shell with no sandbox.
var unconfined = shellexec.New(nil, nil, nil, nil, "")

// testReader is New over AccountShell, with no folder grants, with
// testDeadline for its timeout.
func testReader(sb shellexec.Sandboxer, kubetailDirs []string, tmpDir string) *Reader {
	return testReaderWith(sb, kubetailDirs, nil, tmpDir)
}

// testReaderWith is testReader reading the folders startupFolders reads.
func testReaderWith(sb shellexec.Sandboxer, kubetailDirs []string, startupFolders shellexec.StartupFolders, tmpDir string) *Reader {
	r := New(sb, kubetailDirs, startupFolders, nil, tmpDir, AccountShell)
	r.timeout = testDeadline
	return r
}

// fakeCommander records each Run it is handed and builds it unconfined, or
// answers err, or, with cancel set, calls it, waits for ctx to end and answers
// its error: a deadline that passes while the sandbox builds the run.
type fakeCommander struct {
	err    error
	cancel context.CancelFunc
	runs   []sandbox.Run
}

func (f *fakeCommander) Command(ctx context.Context, r sandbox.Run) (*exec.Cmd, error) {
	f.runs = append(f.runs, r)
	if f.cancel != nil {
		f.cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.err != nil {
		return nil, f.err
	}
	cmd := exec.CommandContext(ctx, r.Shell, r.Args...)
	cmd.Dir, cmd.Env = r.Dir, r.Env
	return cmd, nil
}

// neverCommander is a fakeCommander whose Never list is never.
type neverCommander struct {
	fakeCommander
	never []string
}

func (n *neverCommander) Never(string) []string { return n.never }

func (*neverCommander) System(string, string) sandbox.System { return sandbox.System{} }

func (*neverCommander) HomeReads(string, []string, []string) ([]string, []string) { return nil, nil }

func (*neverCommander) LinkFolders(string, string, []string, []string) []string { return nil }

func (*neverCommander) HoldsOtherHomes(string) bool { return false }

// requireAccountPolicy requires run to shut never and kubetailDirs and to
// write one folder under tmpDir, with no network.
func requireAccountPolicy(t *testing.T, run sandbox.Run, never, kubetailDirs []string, tmpDir string) {
	t.Helper()
	p := run.Policy
	assert.Equal(t, never, p.Always.Deny)
	assert.Equal(t, kubetailDirs, p.Always.Kubetail)
	require.Len(t, p.Always.Write, 1)
	assert.Equal(t, tmpDir, filepath.Dir(p.Always.Write[0]))
	assert.Zero(t, p.Network)
}

// Resolve runs in the sandbox, its answer leaving it, so the denied-always
// list, as it stands at each run, and Kubetail's directories are shut to it
// and it reads the startup folders, not the machine; a refused policy runs no
// shell. Serial: it swaps the account lookup.
func TestResolveRunsInTheSandbox(t *testing.T) {
	useAccountShell(t, "/bin/sh")
	sb := &neverCommander{err: errors.New("refused"), never: []string{"/never"}}
	kubetailDirs := []string{t.TempDir(), t.TempDir(), t.TempDir()}
	tmpDir := filepath.Join(kubetailDirs[1], "tmp")
	scripts := testutil.GrantableDir(t)
	startupFolders := func(context.Context) ([]string, error) { return []string{scripts}, nil }
	r := testReaderWith(sb, kubetailDirs, startupFolders, tmpDir)
	require.True(t, r.Confined())

	_, f := r.Resolve(t.Context(), nil)
	require.Equal(t, fault(shellexec.ReasonSandboxRefused), f)
	sb.never = []string{"/never", "/home/new"}
	_, f = r.Resolve(t.Context(), nil)
	require.Equal(t, fault(shellexec.ReasonSandboxRefused), f)

	require.Len(t, sb.runs, 2)
	requireAccountPolicy(t, sb.runs[0], []string{"/never"}, kubetailDirs, tmpDir)
	requireAccountPolicy(t, sb.runs[1], []string{"/never", "/home/new"}, kubetailDirs, tmpDir)
	assert.Contains(t, sb.runs[0].Policy.Files.Read, scripts)
	assert.NotContains(t, sb.runs[0].Policy.Files.Read, "/")
}

// Environ runs in the sandbox under Resolve's policy. Serial: it swaps the
// account lookup.
func TestEnvironRunsInTheSandbox(t *testing.T) {
	useAccountShell(t, "/bin/sh")
	sb := &neverCommander{err: errors.New("refused"), never: []string{"/never"}}
	kubetailDirs := []string{t.TempDir(), t.TempDir()}
	tmpDir := filepath.Join(kubetailDirs[1], "tmp")

	env, f := testReader(sb, kubetailDirs, tmpDir).Environ(t.Context())

	require.Nil(t, env)
	require.Equal(t, fault(shellexec.ReasonSandboxRefused), f)
	require.Len(t, sb.runs, 1)
	requireAccountPolicy(t, sb.runs[0], []string{"/never"}, kubetailDirs, tmpDir)
}

// Neither read of the account's shell runs without the home's own denials,
// and neither looks the shell up first: a stalled lookup would hold the
// refusal back until the deadline.
func TestTheAccountsShellNeedsAHome(t *testing.T) {
	// It sets HOME, process state, so it stays serial.
	t.Setenv("HOME", "")
	lookups := 0
	sb := &neverCommander{}
	r := testReader(sb, nil, t.TempDir())
	r.findShell = func(context.Context) (string, *Fault) {
		lookups++
		return "/bin/sh", nil
	}

	_, f := r.Resolve(t.Context(), nil)
	require.Equal(t, fault(shellexec.ReasonNoHome), f)
	_, f = r.Environ(t.Context())
	require.Equal(t, fault(shellexec.ReasonNoHome), f)
	assert.Zero(t, lookups)
	assert.Empty(t, sb.runs)
}

// With no sandbox Resolve runs the shell unconfined and Environ runs none.
// Serial: it swaps the account lookup.
func TestWithNoSandboxResolveRunsUnconfinedAndEnvironDoesNotRun(t *testing.T) {
	dir, _ := fixturePlugin(t)
	useAccountShell(t, fakeShell(t, dir, "", ""))
	r := testReader(nil, nil, "")
	require.False(t, r.Confined())

	res, f := r.Resolve(t.Context(), nil)
	require.Nil(t, f)
	assert.Contains(t, res.Path, dir)

	env, f := r.Environ(t.Context())
	require.Nil(t, env)
	require.Equal(t, fault(reasonNoSandbox), f)
}

// Environ answers what the shell exports. Serial: it swaps the account lookup.
func TestEnvironAnswersThroughTheSandbox(t *testing.T) {
	dir, _ := fixturePlugin(t)
	useAccountShell(t, fakeShell(t, dir, "export HELM_NAMESPACE=apps\n", ""))
	sb := &neverCommander{}

	env, f := testReader(sb, nil, t.TempDir()).Environ(t.Context())

	require.Nil(t, f)
	assert.Equal(t, "apps", env["HELM_NAMESPACE"])
	assert.Len(t, sb.runs, 1)
}
