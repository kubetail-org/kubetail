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
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/loginshell"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/envvars"
)

// starting is an environ that only starts the shell, through start, and
// answers a failed start's fault or env.
func starting(env map[string]string) func(context.Context, loginshell.Start) (map[string]string, *loginshell.Fault) {
	return func(ctx context.Context, start loginshell.Start) (map[string]string, *loginshell.Fault) {
		_, cleanup, err := start(ctx, "/bin/sh", nil, nil)
		if err != nil {
			return nil, &loginshell.Fault{Reason: "sandbox refused", ExitCode: -1}
		}
		cleanup()
		return env, nil
	}
}

// The import's read of the login shell runs in the sandbox, under the
// launch's policy: the denied-always list and Kubetail's directories shut.
func TestTheShellImportReadsInTheSandbox(t *testing.T) {
	t.Parallel()

	sb := &refusingSandbox{never: []string{"/never"}}
	kubetailDirs := []string{t.TempDir(), t.TempDir()}
	read := shellEnvReaderUsing(sb, kubetailDirs, nil, filepath.Join(kubetailDirs[1], "tmp"), starting(nil))
	require.NotNil(t, read)

	env, err := read(t.Context())
	require.Nil(t, env)
	require.ErrorContains(t, err, "sandbox refused")
	require.Len(t, sb.runs, 1)
	assert.Equal(t, []string{"/never"}, sb.runs[0].Policy.Always.Deny)
	assert.Equal(t, kubetailDirs, sb.runs[0].Policy.Always.Kubetail)
}

// answeringSandbox starts every command it is handed, confining nothing.
type answeringSandbox struct{ refusingSandbox }

func (s *answeringSandbox) Command(ctx context.Context, r sandbox.Run) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, r.Shell), nil
}

// A Start loginshell.Confined refuses starts no shell for the import.
func TestTheShellImportNeedsAStart(t *testing.T) {
	// It sets HOME, process state, so it stays serial.
	t.Setenv("HOME", "")
	sb := &refusingSandbox{}

	env, err := shellEnvReaderUsing(sb, nil, nil, t.TempDir(), starting(nil))(t.Context())
	require.Nil(t, env)
	require.EqualError(t, err, "no home folder")
	assert.Empty(t, sb.runs)
}

// What the shell exports reaches the import.
func TestTheShellImportAnswersWhatTheShellExports(t *testing.T) {
	t.Parallel()

	read := shellEnvReaderUsing(&answeringSandbox{}, nil, nil, t.TempDir(), starting(map[string]string{"EDITOR": "vi"}))
	env, err := read(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"EDITOR": "vi"}, env)
}

// A shell Environ cannot ask is its own refusal; any other fault is itself.
func TestShellEnvErrNamesAnUnsupportedShell(t *testing.T) {
	t.Parallel()

	assert.Equal(t, envvars.ErrUnsupportedShell, shellEnvErr(&loginshell.Fault{Reason: loginshell.ReasonUnsupportedShell}))
	f := &loginshell.Fault{Reason: "timeout"}
	assert.Equal(t, f, shellEnvErr(f))
}

// With no sandbox the login shell is not read for an import.
func TestTheShellImportNeedsASandbox(t *testing.T) {
	t.Parallel()

	assert.Nil(t, shellEnvReader(nil, nil, nil, t.TempDir()))
}
