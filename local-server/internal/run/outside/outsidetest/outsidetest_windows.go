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

// Package outsidetest pins, for each site that starts a process through
// outside.Command, that the process and what it started end with the process
// that started them, ended by TerminateProcess, once that process has joined
// its Job Object as Local-Server does.
package outsidetest

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/run/outside"
)

// The variables that make a test binary a starter (the site to start and the
// program it starts) or a leaf (the file its pid goes to).
const (
	siteEnv    = "KUBETAIL_OUTSIDE_SITE"
	programEnv = "KUBETAIL_OUTSIDE_PROGRAM"
	leafEnv    = "KUBETAIL_OUTSIDE_LEAF"
)

// leafBound is how long a leaf lives if nothing ends it, so a failed test
// leaves nothing running for long.
const leafBound = 2 * time.Minute

// Main runs in a test binary's TestMain. A leaf lives until it is killed or
// leafBound passes. A starter joins a Job Object as Local-Server's main does,
// calls the site's start with the program, then lives until its stdin ends or
// it is killed. Elsewhere Main returns.
func Main(sites map[string]func(program string)) {
	if pidFile := os.Getenv(leafEnv); pidFile != "" {
		runLeaf(pidFile) // coverage:ignore runs only in a leaf, whose coverage no run collects
	}
	site := os.Getenv(siteEnv)
	if site == "" {
		return
	}
	// coverage:ignore-start runs only in a starter, whose coverage no run collects
	if err := outside.JoinJobObject(); err != nil {
		fmt.Fprintln(os.Stderr, "outsidetest: JoinJobObject:", err)
		testutil.ExitHelper(2)
	}
	sites[site](os.Getenv(programEnv))
	_, _ = io.Copy(io.Discard, os.Stdin)
	testutil.ExitHelper(1)
	// coverage:ignore-stop
}

// runLeaf writes its pid to pidFile, and makes the orphaned file beside it
// once the program that started it has exited.
func runLeaf(pidFile string) { // coverage:ignore runs only in a leaf, whose coverage no run collects
	// Opened before the pid is written: the test ends nothing until it reads
	// the pid, so a program that cannot be opened has exited by itself.
	parent, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(os.Getppid()))
	writeWhole(pidFile, strconv.Itoa(os.Getpid()))
	go func() {
		if err == nil {
			_, _ = windows.WaitForSingleObject(parent, windows.INFINITE)
		}
		writeWhole(orphanedFile(pidFile), "")
	}()
	time.Sleep(leafBound) // the leaf's lifetime, not a wait for state
	testutil.ExitHelper(0)
}

// writeWhole writes s to path by a rename, so a reader never sees it half
// written.
func writeWhole(path, s string) { // coverage:ignore runs only in a leaf, whose coverage no run collects
	tmp := path + ".tmp"
	if os.WriteFile(tmp, []byte(s), 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

// orphanedFile is the file a leaf whose pid goes to pidFile makes once its
// parent has exited.
func orphanedFile(pidFile string) string { return pidFile + ".orphaned" }

// RequireEndsWithItsStarter starts this test binary as a starter of site,
// with a .cmd program, the shape of az and gcloud, that starts a leaf and then
// either waits for it or exits. Once the leaf is up, and the program has
// exited where it does, it ends the starter with TerminateProcess, and
// requires that the leaf does not outlive it.
func RequireEndsWithItsStarter(t *testing.T, site string) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Run("the program waits", func(t *testing.T) {
		requireEndsWithItsStarter(t, site, false, `"`+exe+`"`)
	})
	t.Run("the program exits", func(t *testing.T) {
		requireEndsWithItsStarter(t, site, true, `start "" /b "`+exe+`"`, "exit /b 0")
	})
}

// requireEndsWithItsStarter is RequireEndsWithItsStarter with a program that
// starts the leaf through lines, and leaves it an orphan when orphans is set.
func requireEndsWithItsStarter(t *testing.T, site string, orphans bool, lines ...string) {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "leaf")
	program := filepath.Join(dir, "program.cmd")
	script := append([]string{
		"@echo off",
		// The leaf inherits the starter's environment: with the site set it
		// would be a starter too.
		"set " + siteEnv + "=",
		`set "` + leafEnv + "=" + pidFile + `"`,
	}, lines...)
	require.NoError(t, os.WriteFile(program, []byte(strings.Join(script, "\r\n")+"\r\n"), 0o600))

	starter := startStarter(t, site, program)
	pid, err := strconv.ParseUint(string(awaitFile(t, pidFile, "the leaf to start")), 10, 32)
	require.NoError(t, err)
	if orphans {
		awaitFile(t, orphanedFile(pidFile), "the program to exit")
	}
	// Opened before the kill, so the pid cannot name another process by the
	// time it is waited on.
	leaf, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = windows.TerminateProcess(leaf, 1)
		_ = windows.CloseHandle(leaf)
	})

	require.NoError(t, starter.Process.Kill())
	_ = starter.Wait()
	ev, err := windows.WaitForSingleObject(leaf, uint32(testutil.Timeout/time.Millisecond))
	require.NoError(t, err)
	require.Equal(t, uint32(windows.WAIT_OBJECT_0), ev, "the leaf outlived its starter")
}

// awaitFile waits for file to be made, and answers what it holds.
func awaitFile(t *testing.T, file, what string) []byte {
	t.Helper()
	var b []byte
	require.Eventually(t, func() bool {
		var err error
		b, err = os.ReadFile(file)
		return err == nil
	}, testutil.Timeout, 10*time.Millisecond, what)
	return b
}

// startStarter starts this test binary as a starter of site with program,
// which lives until it is killed.
func startStarter(t *testing.T, site, program string) *exec.Cmd {
	t.Helper()
	starter := exec.Command(os.Args[0])
	starter.Env = append(os.Environ(), siteEnv+"="+site, programEnv+"="+program)
	// Held open, so the starter lives until it is killed.
	stdin, err := starter.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, starter.Start())
	t.Cleanup(func() { _ = stdin.Close(); _ = starter.Process.Kill(); _ = starter.Wait() })
	return starter
}
