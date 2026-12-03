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
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/userenv"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/safe"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellstartup"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/envvars"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
)

// One run of the login shell answers both readers: its environment is set
// and its PATH handed on.
func TestResolveIsRunOnceAtLaunch(t *testing.T) {
	t.Parallel()

	source := stubUserEnvSource(userenv.Result{Path: []string{"/opt/bin", "/usr/bin"}, Shell: "/bin/zsh"}, nil)
	got := readStartupValues(t.Context(), source)
	require.Equal(t, 1, source.runs)
	require.Equal(t, startupValues{path: []string{"/opt/bin", "/usr/bin"}, shell: "/bin/zsh"}, got)

	got = readStartupValues(t.Context(), stubUserEnvSource(userenv.Result{}, &userenv.Fault{Reason: "timeout", ExitCode: -1}))
	require.Equal(t, startupValues{fault: "timeout"}, got)
}

// A key the login shell set is handed back and registered with the redactor,
// and no log line carries it. It is never set on the process, so a credential
// plugin the sidecar spawns does not inherit it.
func TestAKeyFromTheShellIsRedactedAndNeverInherited(t *testing.T) {
	// t.Setenv sets the process's environment, so this test stays serial.
	const key = "sk-ant-shell-0123456789"
	t.Cleanup(safe.ResetSecrets)
	t.Setenv("ANTHROPIC_API_KEY", "")
	require.NoError(t, os.Unsetenv("ANTHROPIC_API_KEY"))
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))

	source := stubUserEnvSource(userenv.Result{
		Path: []string{"/usr/bin"},
		Env:  map[string]string{},
		Keys: map[string]string{"ANTHROPIC_API_KEY": key},
	}, nil)
	got := readStartupValues(t.Context(), source)

	require.Contains(t, source.asked, "ANTHROPIC_API_KEY")
	require.Equal(t, map[string]string{"ANTHROPIC_API_KEY": key}, got.keys)
	require.NotContains(t, safe.String("key "+key+" here"), key)
	require.NotContains(t, logged.String(), key)
	_, set := os.LookupEnv("ANTHROPIC_API_KEY")
	require.False(t, set, "the key is not on the process")
	out, err := exec.Command("/usr/bin/env").Output()
	require.NoError(t, err)
	require.NotContains(t, string(out), key, "a child does not inherit it")
}

// fakeUserEnvSource answers res and f for Resolve, and env and f for
// Environ. It counts its Resolves and keeps the keys the last one asked for.
type fakeUserEnvSource struct {
	confined bool
	res      userenv.Result
	env      map[string]string
	f        *userenv.Fault
	runs     int
	asked    []string
}

func (s *fakeUserEnvSource) Confined() bool { return s.confined }

func (s *fakeUserEnvSource) Resolve(_ context.Context, keys []string) (userenv.Result, *userenv.Fault) {
	s.runs++
	s.asked = keys
	return s.res, s.f
}

func (s *fakeUserEnvSource) Environ(context.Context) (map[string]string, *userenv.Fault) {
	return s.env, s.f
}

// always is a Config's newUserEnvSource that answers source whatever it is
// handed.
func always(source userEnvSource) func(sandboxer, []string, startupFoldersFunc, shellstartup.Relocation, string, shellLookup) userEnvSource {
	return func(sandboxer, []string, startupFoldersFunc, shellstartup.Relocation, string, shellLookup) userEnvSource {
		return source
	}
}

// stubUserEnvSource is a confined source whose Resolve answers res and f.
// A res with an Env is set process-wide on macOS, so a test that stubs one sets
// each of its names with t.Setenv first.
func stubUserEnvSource(res userenv.Result, f *userenv.Fault) *fakeUserEnvSource {
	return &fakeUserEnvSource{confined: true, res: res, f: f}
}

// Refresh PATH hands back the PATH the login shell answers with.
func TestTheRefreshReturnsTheShellsPath(t *testing.T) {
	t.Parallel()

	refresh := newPathResolver(stubUserEnvSource(userenv.Result{Path: []string{"/opt/bin", "/usr/bin"}}, nil))

	path, err := refresh(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"/opt/bin", "/usr/bin"}, path)

	_, err = newPathResolver(stubUserEnvSource(userenv.Result{}, &userenv.Fault{Reason: "timeout"}))(t.Context())
	require.EqualError(t, err, "timeout")
}

// Settings' Refresh PATH fails with the fault the shell's read ended in.
func TestSettingsRefreshPathReturnsTheShellsFault(t *testing.T) {
	t.Parallel()

	store, err := settings.Open(appdbtest.Open(t))
	require.NoError(t, err)
	source := stubUserEnvSource(userenv.Result{}, &userenv.Fault{Reason: "no home folder"})
	svc := newSettingsService(store, &refusingSandbox{}, nil, sandbox.State{Available: true}, bash.Paths{}, nil, newPathResolver(source), startupValues{})

	require.ErrorContains(t, svc.RefreshPath(t.Context()), "no home folder")
	assert.Equal(t, 1, source.runs)
}

// What the shell exports reaches the import, and so does the fault its read
// ended in.
func TestTheShellImportAnswersWhatTheShellExports(t *testing.T) {
	t.Parallel()

	read := newEnvReader(&fakeUserEnvSource{confined: true, env: map[string]string{"EDITOR": "vi"}})
	env, err := read(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"EDITOR": "vi"}, env)

	read = newEnvReader(&fakeUserEnvSource{confined: true, f: &userenv.Fault{Reason: "no home folder"}})
	env, err = read(t.Context())
	require.Nil(t, env)
	require.EqualError(t, err, "no home folder")
}

// A shell Environ cannot ask is its own refusal; any other fault is itself.
func TestShellEnvErrNamesAnUnsupportedShell(t *testing.T) {
	t.Parallel()

	assert.Equal(t, envvars.ErrUnsupportedShell, shellEnvErr(&userenv.Fault{Reason: userenv.ReasonUnsupportedShell}))
	f := &userenv.Fault{Reason: "timeout"}
	assert.Equal(t, f, shellEnvErr(f))
}

// With no sandbox the login shell is not read for an import.
func TestTheShellImportNeedsASandbox(t *testing.T) {
	t.Parallel()

	assert.Nil(t, newEnvReader(newUserEnvSource(nil, nil, nil, nil, t.TempDir(), accountShell)))
}
