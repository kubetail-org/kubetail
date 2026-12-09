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
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// testDeadline bounds a run that should not need it. Every test using it ends
// on the shell's answer or exit, so it is only a backstop.
const testDeadline = testutil.Timeout

// maxOutputBytes is a cap no test's shell reaches.
const maxOutputBytes = 64 << 10

func TestTheShellRunsInASessionOfItsOwn(t *testing.T) {
	// The bug this pins only appears where a controlling terminal exists, which
	// `tauri dev` has and the test binary does not — so assert the detachment
	// itself rather than the hang it prevents.
	cmd := exec.Command("/bin/sh", "-c", "exec cat")
	cmd.SysProcAttr = shellProcAttr()
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})

	sid, err := unix.Getsid(cmd.Process.Pid)
	require.NoError(t, err)
	require.Equal(t, cmd.Process.Pid, sid, "the shell leads its own session")

	ours, err := unix.Getsid(0)
	require.NoError(t, err)
	require.NotEqual(t, ours, sid)
}

func TestLaunchReportsAShellThatWillNotStart(t *testing.T) {
	_, f := launch(t.Context(), plainStart, filepath.Join(t.TempDir(), "gone"), nil, nil, maxOutputBytes, func([]byte, int) bool { return true })
	require.NotNil(t, f)
	require.Equal(t, ReasonNoShell, f.Reason)
	require.Equal(t, -1, f.ExitCode)
}

// A start whose command already writes its output somewhere leaves Launch no
// stream to read: the shell is never started.
func TestLaunchReportsAShellWhoseOutputIsTaken(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	for name, take := range map[string]func(*exec.Cmd){
		"stdout": func(c *exec.Cmd) { c.Stdout = io.Discard },
		"stderr": func(c *exec.Cmd) { c.Stderr = io.Discard },
	} {
		start := func(_ context.Context, shell string, args, _ []string) (*exec.Cmd, func(), error) {
			c := exec.Command(shell, args...)
			take(c)
			return c, func() {}, nil
		}
		_, f := launch(t.Context(), start, "/bin/sh", []string{"-c", ": > '" + marker + "'"}, nil, maxOutputBytes, func([]byte, int) bool { return true })
		require.NotNil(t, f, name)
		require.Equal(t, ReasonNoShell, f.Reason, name)
		require.NoFileExists(t, marker, name)
	}
}

// A Wait that failed without the shell exiting has no status to report.
func TestExitCodeIsUnknownWithoutAnExit(t *testing.T) {
	require.Equal(t, 0, exitCode(nil))
	require.Equal(t, -1, exitCode(os.ErrProcessDone))
}

// writeScript writes an executable script into a fresh temp dir and returns its path.
func writeScript(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o700))
	return path
}

// done is handed the whole read so far and where the latest read began, so a
// caller can look at the new bytes alone.
func TestLaunchHandsDoneWhereTheLatestReadBegan(t *testing.T) {
	shell := writeScript(t, "shell", "#!/bin/sh\nprintf 'one'\nprintf 'two'\nprintf 'END'\nsleep 300\n")
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	var seen int
	out, f := launch(ctx, plainStart, shell, nil, nil, maxOutputBytes, func(buf []byte, from int) bool {
		require.Equal(t, seen, from)
		seen = len(buf)
		return bytes.HasSuffix(buf, []byte("END"))
	})
	require.Nil(t, f)
	require.Equal(t, "onetwoEND", string(out))
}

func TestLaunchKeepsItsCap(t *testing.T) {
	shell := writeScript(t, "shell", "#!/bin/sh\nawk 'BEGIN { printf \"%2000s\", \"\" }'\nsleep 300\n")
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	_, f := launch(ctx, plainStart, shell, nil, nil, 1000, func([]byte, int) bool { return false })
	require.NotNil(t, f)
	require.Equal(t, ReasonOutputLimit, f.Reason)
}

// An answer past the cap is refused even when the read that brings it past
// also brings its end, and one within the cap is read whatever follows it.
func TestReadMarkedKeepsItsCapOnTheLastRead(t *testing.T) {
	out := append(bytes.Repeat([]byte("x"), 1000), "END"...)
	ended := func(buf []byte, _ int) bool { return bytes.HasSuffix(buf, []byte("END")) }

	got := readMarked(bytes.NewReader(out), 1000, ended)
	require.Equal(t, ReasonOutputLimit, got.reason)

	got = readMarked(bytes.NewReader(out), len(out), ended)
	require.Equal(t, out, got.out, "an answer at the cap is read whole")

	// Output after an answer within the cap, in the same read, ends nothing.
	ending := func(buf []byte, _ int) bool { return bytes.Contains(buf, []byte("END")) }
	got = readMarked(bytes.NewReader(append(slices.Clone(out), "!"...)), len(out), ending)
	require.Equal(t, out, got.out, "an answer at the cap, then one more byte")
}

// A caller off this package holds a Fault as an error, its reason the message.
func TestAFaultIsAnError(t *testing.T) {
	var err error = fault(ReasonTimeout)
	require.Equal(t, ReasonTimeout, err.Error())
}

// Launch runs the shell with the arguments and the environment it is handed, and
// nothing of the process's.
func TestLaunchRunsWithWhatItIsGiven(t *testing.T) {
	t.Setenv("KUBETAIL_TEST_PROCESS_VAR", "leaked")
	shell := writeScript(t, "shell", "#!/bin/sh\nprintf '%s|%s|%s|' \"$*\" \"$GIVEN\" \"$KUBETAIL_TEST_PROCESS_VAR\"\nprintf END\nsleep 300\n")
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	out, f := launch(ctx, plainStart, shell, []string{"-l", "-c", "cmd"}, []string{"GIVEN=yes"}, maxOutputBytes, func(buf []byte, _ int) bool {
		return bytes.HasSuffix(buf, []byte("END"))
	})
	require.Nil(t, f)
	require.Equal(t, "-l -c cmd|yes||END", string(out))
}
