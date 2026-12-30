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
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/run/outside/outsidetest"
	"github.com/kubetail-org/kubetail/local-server/internal/run/shellread"
)

// anyAccountShell is the lookup of a's shell trusting every shell: a test's
// shell is in a temporary folder, which no run reads.
func anyAccountShell(a account) ShellLookup {
	return accountShell(a, func(string) bool { return true })
}

// A record's shell that is no trusted shell never runs outside the sandbox:
// the platform's own runs in its place, and the record's is named as passed
// over.
func TestAccountShellPassesOverAnUntrustedShell(t *testing.T) {
	record := writeScript(t, "fish", "#!/bin/sh\nexit 0\n")
	platform := writeScript(t, "sh", "#!/bin/sh\nexit 0\n")
	a := fakeAccount(t, record)
	a.shells = []string{platform}
	trusted := func(shell string) bool { return shell == platform }

	got, f := accountShell(a, trusted)(t.Context())
	require.Nil(t, f)
	require.Equal(t, platform, got)
	require.Equal(t, record, untrustedShell(t.Context(), a, trusted))

	require.Empty(t, untrustedShell(t.Context(), a, func(string) bool { return true }), "a trusted record's shell")
	require.Empty(t, untrustedShell(t.Context(), fakeAccount(t, ""), trusted), "no record's shell")
}

// With no sandbox no shell is judged, so the record's runs though the user can
// change it.
func TestAccountShellTakesAnyRecordsShellWithNothingToJudgeIt(t *testing.T) {
	record := writeScript(t, "fish", "#!/bin/sh\nexit 0\n")

	got, f := accountShell(fakeAccount(t, record), nil)(t.Context())

	require.Nil(t, f)
	require.Equal(t, record, got)
}

// A record's shell passed over gives way to the system's shell of the same
// name, which reads the same startup files.
func TestAccountShellFallsBackToTheSystemsShellOfTheSameName(t *testing.T) {
	record := writeScript(t, "sh", "#!/bin/sh\nexit 0\n")
	a := fakeAccount(t, record)
	a.shells = nil

	got, f := accountShell(a, func(shell string) bool { return shell == "/bin/sh" })(t.Context())

	require.Nil(t, f)
	require.Equal(t, "/bin/sh", got)
}

// The account record's shell is taken when it names an executable file.
func TestAccountShellTakesTheRecordsShell(t *testing.T) {
	shell := writeScript(t, "zsh", "#!/bin/sh\nexit 0\n")
	got, f := anyAccountShell(fakeAccount(t, shell))(t.Context())
	require.Nil(t, f)
	require.Equal(t, shell, got)
}

// A record naming nothing executable falls back to the platform's own shells,
// in order, and to no shell when none is there.
func TestAccountShellFallsBack(t *testing.T) {
	// A name the system has no shell of, so no record leads to one.
	notExecutable := filepath.Join(t.TempDir(), "myshell")
	require.NoError(t, os.WriteFile(notExecutable, nil, 0o600))
	first := filepath.Join(t.TempDir(), "missing")
	second := writeScript(t, "sh", "#!/bin/sh\nexit 0\n")

	for name, record := range map[string]string{
		"nothing":        "",
		"relative":       "myshell",
		"missing":        filepath.Join(t.TempDir(), "gone"),
		"not executable": notExecutable,
	} {
		t.Run(name, func(t *testing.T) {
			a := fakeAccount(t, record)
			a.shells = []string{first, second}
			got, f := anyAccountShell(a)(t.Context())
			require.Nil(t, f)
			require.Equal(t, second, got)

			a.shells = []string{first}
			_, f = anyAccountShell(a)(t.Context())
			require.NotNil(t, f)
			require.Equal(t, shellread.ReasonNoShell, f.Reason)
		})
	}
}

// Finding the account's shell can stat a dead network mount, which no context
// interrupts, so the resolution's deadline bounds the wait for it.
func TestResolveBoundsShellDiscovery(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	stalled := func(context.Context) (string, *Fault) {
		<-release
		return "", nil
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	_, f := resolveThrough(ctx, stalled, nil)
	require.NotNil(t, f)
	require.Equal(t, shellread.ReasonTimeout, f.Reason)
}

// An account lookup outlives no Local-Server: killed mid-run, Local-Server leaves
// nothing of its group running.
func TestAnAccountLookupEndsWithTheServer(t *testing.T) {
	outsidetest.RequireEndsWithItsStarter(t, "account lookup")
}
