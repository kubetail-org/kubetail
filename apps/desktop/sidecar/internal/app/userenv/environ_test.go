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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellread"
	"github.com/stretchr/testify/require"
)

// environ is environThrough under testDeadline.
func environ(t *testing.T, find ShellLookup) (map[string]string, *Fault) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	return environThrough(ctx, find)
}

func TestEnvironReadsWhatTheStartupFilesExport(t *testing.T) {
	dir, _ := fixturePlugin(t)
	pre := "export HELM_NAMESPACE=apps\n" +
		"export MULTI='one\ntwo=2'\n" +
		"export EMPTY=\n" +
		"export LANG=C\n"
	find := anyAccountShell(fakeAccount(t, fakeShell(t, dir, pre, "")))

	got, f := environ(t, find)
	require.Nil(t, f)
	require.Equal(t, "apps", got["HELM_NAMESPACE"])
	require.Equal(t, "one\ntwo=2", got["MULTI"], "a value is kept byte for byte")
	require.Contains(t, got, "EMPTY")
	require.NotContains(t, got, "two", "a newline in a value starts no variable")
}

// What Kubetail handed the shell, and what the shell sets for itself, is not
// the user's.
func TestEnvironLeavesOutWhatKubetailGaveTheShell(t *testing.T) {
	dir, _ := fixturePlugin(t)
	find := anyAccountShell(fakeAccount(t, fakeShell(t, dir, "export LANG=C\n", "")))

	got, f := environ(t, find)
	require.Nil(t, f)
	for _, name := range []string{"PATH", "SHELL", "TERM", "DISABLE_AUTO_UPDATE", "HOME", "LANG", "PWD", "OLDPWD", "SHLVL", "_"} {
		require.NotContains(t, got, name)
	}
}

func TestEnvironRefusesNushell(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "nu")
	require.NoError(t, os.WriteFile(shell, []byte("#!/bin/sh\nexit 0\n"), 0o700))
	find := anyAccountShell(fakeAccount(t, shell))

	_, f := environThrough(t.Context(), find)
	require.NotNil(t, f)
	require.Equal(t, ReasonUnsupportedShell, f.Reason)
}

func TestEnvironFailsWithoutAShell(t *testing.T) {
	noShell := func(context.Context) (string, *Fault) { return "", fault(shellread.ReasonNoShell) }

	got, f := environThrough(t.Context(), noShell)
	require.Nil(t, got)
	require.NotNil(t, f)
	require.Equal(t, shellread.ReasonNoShell, f.Reason)
}

func TestEnvironFailsWithoutAnAnswer(t *testing.T) {
	find := anyAccountShell(fakeAccount(t, writeScript(t, "shell", "#!/bin/sh\nexit 3\n")))

	got, f := environ(t, find)
	require.Nil(t, got)
	require.NotNil(t, f)
	require.Equal(t, shellread.ReasonShellExited, f.Reason)
}

// An env that fails, after the opening marker and part of its output, is a
// failed read, never an environment.
func TestEnvironFailsWhenEnvFails(t *testing.T) {
	failing := strings.Replace(environCommand, "/usr/bin/env -0", "/usr/bin/printf 'A=1\\000'; /bin/false", 1)
	require.NotEqual(t, environCommand, failing)
	command := writeScript(t, "command", failing)
	find := anyAccountShell(fakeAccount(t, writeScript(t, "shell", "#!/bin/sh\nexec /bin/sh '"+command+"'\n")))

	got, f := environ(t, find)
	require.Nil(t, got)
	require.NotNil(t, f)
	require.Equal(t, shellread.ReasonShellExited, f.Reason)
}

func TestParseEnvironReadsTheVariablesBetweenTheMarkers(t *testing.T) {
	m := "\x00" + marker + "\x00"
	tests := map[string]struct {
		out  string
		want map[string]string
		ok   bool
	}{
		"variables":          {"noise" + m + "A=1\x00B=x=y\x00" + m + "noise", map[string]string{"A": "1", "B": "x=y"}, true},
		"none":               {m + m, map[string]string{}, true},
		"the last wins":      {m + "A=1\x00A=2\x00" + m, map[string]string{"A": "2"}, true},
		"no closing":         {m + "A=1\x00", nil, false},
		"no opening":         {"A=1\x00", nil, false},
		"an entry with no =": {m + "A\x00" + m, nil, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := parseEnviron([]byte(tc.out))
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}
