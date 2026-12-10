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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside/outsidetest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellread"
)

// anyAccountShell is AccountShell trusting every shell: a test's shell is in a
// temporary folder, which no run reads.
func anyAccountShell(ctx context.Context) (string, *Fault) {
	return AccountShell(func(string) bool { return true })(ctx)
}

// A record's shell that is no trusted shell never runs outside the sandbox:
// the platform's own runs in its place, and the record's is named as passed
// over.
func TestAccountShellPassesOverAnUntrustedShell(t *testing.T) {
	record := writeScript(t, "fish", "#!/bin/sh\nexit 0\n")
	platform := writeScript(t, "sh", "#!/bin/sh\nexit 0\n")
	useAccountShell(t, record)
	defer func(shells []string) { defaultShells = shells }(defaultShells)
	defaultShells = []string{platform}
	trusted := func(shell string) bool { return shell == platform }

	got, f := AccountShell(trusted)(t.Context())
	require.Nil(t, f)
	require.Equal(t, platform, got)
	require.Equal(t, record, UntrustedShell(t.Context(), trusted))

	require.Empty(t, UntrustedShell(t.Context(), func(string) bool { return true }), "a trusted record's shell")
	useAccountShell(t, "")
	require.Empty(t, UntrustedShell(t.Context(), trusted), "no record's shell")
}

// A record's shell passed over gives way to the system's shell of the same
// name, which reads the same startup files.
func TestAccountShellFallsBackToTheSystemsShellOfTheSameName(t *testing.T) {
	record := writeScript(t, "sh", "#!/bin/sh\nexit 0\n")
	useAccountShell(t, record)
	defer func(shells []string) { defaultShells = shells }(defaultShells)
	defaultShells = nil

	got, f := AccountShell(func(shell string) bool { return shell == "/bin/sh" })(t.Context())

	require.Nil(t, f)
	require.Equal(t, "/bin/sh", got)
}

// The account record's shell is taken when it names an executable file.
func TestAccountShellTakesTheRecordsShell(t *testing.T) {
	shell := writeScript(t, "zsh", "#!/bin/sh\nexit 0\n")
	useAccountShell(t, shell)

	got, f := anyAccountShell(t.Context())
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
	defer func(shells []string) { defaultShells = shells }(defaultShells)

	for name, record := range map[string]string{
		"nothing":        "",
		"relative":       "myshell",
		"missing":        filepath.Join(t.TempDir(), "gone"),
		"not executable": notExecutable,
	} {
		t.Run(name, func(t *testing.T) {
			useAccountShell(t, record)
			defaultShells = []string{first, second}
			got, f := anyAccountShell(t.Context())
			require.Nil(t, f)
			require.Equal(t, second, got)

			defaultShells = []string{first}
			_, f = anyAccountShell(t.Context())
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

// An account lookup outlives no sidecar: killed mid-run, the sidecar leaves
// nothing of its group running.
func TestAnAccountLookupEndsWithTheSidecar(t *testing.T) {
	outsidetest.RequireEndsWithItsStarter(t, "account lookup")
}
