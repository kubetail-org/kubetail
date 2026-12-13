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

// Package outsidetest pins, for each site that starts a process through
// outside.Command, that the process and what it left in its group end with
// the process that started them, killed by SIGKILL, and on macOS that the
// process is not charged to its starter for privacy permissions.
package outsidetest

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// The variables that make a test binary a starter: the site to start, the
// program it starts, and the file it makes once the site has returned.
const (
	siteEnv     = "KUBETAIL_OUTSIDE_SITE"
	programEnv  = "KUBETAIL_OUTSIDE_PROGRAM"
	returnedEnv = "KUBETAIL_OUTSIDE_RETURNED"
)

// Main runs in a test binary's TestMain, after outside.Main. In a starter it
// calls the site's start with the program, makes the returned file once start
// returns, then lives until its stdin ends or it is killed; elsewhere it
// returns.
func Main(sites map[string]func(program string)) {
	site := os.Getenv(siteEnv)
	if site == "" {
		return
	}
	// coverage:ignore-start runs only in a starter, whose coverage no run collects
	sites[site](os.Getenv(programEnv))
	_ = os.WriteFile(os.Getenv(returnedEnv), nil, 0o600)
	_, _ = io.Copy(io.Discard, os.Stdin)
	testutil.ExitHelper(1)
	// coverage:ignore-stop
}

// RequireEndsWithItsStarter starts this test binary as a starter of site,
// with a program that leaves a sleep in its process group, and then either
// waits for it or exits. Once the program is up, or once it has exited and the
// site returned, it kills the starter with SIGKILL, and requires that neither
// the program nor the sleep outlives it.
func RequireEndsWithItsStarter(t *testing.T, site string) {
	t.Helper()
	t.Run("the program waits", func(t *testing.T) { requireEndsWithItsStarter(t, site, "wait", "ready") })
	t.Run("the program exits", func(t *testing.T) { requireEndsWithItsStarter(t, site, "exit 0", "ready", "returned") })
}

// requireEndsWithItsStarter is RequireEndsWithItsStarter with a program whose
// last line is last, killing the starter once every file named until is made:
// ready by the program, once it has started the sleep, and returned by the
// starter, once the site has returned.
// ShellQuote is s as one sh word, whatever it holds: a temporary folder's
// path may hold a quote.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// RequireReaped waits until the process whose pid a command wrote to pidFile
// has exited and been reaped: for a command outside the sandbox, until its
// forwarder has said how it exited.
func RequireReaped(t *testing.T, pidFile string) {
	t.Helper()
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}, testutil.Timeout, 10*time.Millisecond, "the process to be reaped")
}

func requireEndsWithItsStarter(t *testing.T, site, last string, until ...string) {
	t.Helper()
	dir := t.TempDir()
	// The sleep's duration is what tells it from every other sleep.
	marker := strconv.Itoa(100000 + rand.IntN(900000))
	ready, returned := filepath.Join(dir, "ready"), filepath.Join(dir, "returned")
	program := filepath.Join(dir, "program")
	script := fmt.Sprintf("#!/bin/sh\nsleep %s &\n: > %s\n%s\n", marker, ShellQuote(ready), last)
	require.NoError(t, os.WriteFile(program, []byte(script), 0o700))

	starter := startStarter(t, site, program, returned)
	for _, name := range until {
		require.Eventually(t, func() bool {
			_, err := os.Stat(filepath.Join(dir, name))
			return err == nil
		}, testutil.Timeout, 10*time.Millisecond, "the starter to reach "+name)
	}
	require.NoError(t, starter.Process.Kill())
	_ = starter.Wait()

	requireNoProcess(t, "sleep "+marker)
	requireNoProcess(t, program)
}

// startStarter starts this test binary as a starter of site with program,
// which makes returned once the site has returned and lives until it is
// killed.
func startStarter(t *testing.T, site, program, returned string) *exec.Cmd {
	t.Helper()
	starter := exec.Command(os.Args[0])
	starter.Env = append(os.Environ(), siteEnv+"="+site, programEnv+"="+program, returnedEnv+"="+returned)
	// Held open, so the starter lives until it is killed.
	stdin, err := starter.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, starter.Start())
	t.Cleanup(func() { _ = stdin.Close(); _ = starter.Process.Kill(); _ = starter.Wait() })
	return starter
}

// requireNoProcess waits for no process's command line to match pattern.
func requireNoProcess(t *testing.T, pattern string) {
	t.Helper()
	pgrep, err := exec.LookPath("pgrep")
	require.NoError(t, err, "the test reads a process's end through pgrep")
	require.Eventually(t, func() bool {
		// pgrep exits 1 for no match alone; any other failure observed nothing.
		err := exec.Command(pgrep, "-f", pattern).Run()
		exit, ok := errors.AsType[*exec.ExitError](err)
		return ok && exit.ExitCode() == 1
	}, testutil.Timeout, 10*time.Millisecond, "the process outlived its starter")
}
