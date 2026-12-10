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

package outsidetest

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// RequireDisclaimed starts this test binary as a starter of site, with a
// program that writes its pid and sleeps. It requires that the program is its
// own responsible process for privacy permissions (TCC), started by the
// starter's forwarder, and that the forwarder is still charged as the starter
// is. A site that starts the program through sh -c gets the program itself:
// sh execs a lone command.
func RequireDisclaimed(t *testing.T, site string) {
	t.Helper()
	dir := t.TempDir()
	// The sleep's duration is what tells it from every other sleep.
	marker := strconv.Itoa(100000 + rand.IntN(900000))
	pidFile, program := filepath.Join(dir, "pid"), filepath.Join(dir, "program")
	script := fmt.Sprintf("#!/bin/sh\necho $$ > %[1]s && mv %[1]s %[2]s\nexec sleep %[3]s\n", ShellQuote(pidFile+".tmp"), ShellQuote(pidFile), marker)
	require.NoError(t, os.WriteFile(program, []byte(script), 0o700))

	starter := startStarter(t, site, program, filepath.Join(dir, "returned"))
	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	}, testutil.Timeout, 10*time.Millisecond, "the program to start")

	charged := ResponsibleFor(t, starter.Process.Pid)
	require.Equal(t, ResponsibleFor(t, os.Getpid()), charged, "the starter is charged as the test is")
	assert.Equal(t, pid, ResponsibleFor(t, pid), "the program is charged to itself")
	forwarder := parentOf(t, pid)
	require.Equal(t, starter.Process.Pid, parentOf(t, forwarder), "the forwarder started the disclaimed process")
	assert.Equal(t, charged, ResponsibleFor(t, forwarder), "the forwarder is charged as its starter is")

	require.NoError(t, starter.Process.Kill())
	_ = starter.Wait()
	requireNoProcess(t, "sleep "+marker)
}

// parentOf is pid's parent.
func parentOf(t *testing.T, pid int) int {
	t.Helper()
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	require.NoError(t, err)
	require.NotZero(t, kp.Proc.P_pid, "no process %d", pid)
	return int(kp.Eproc.Ppid)
}
