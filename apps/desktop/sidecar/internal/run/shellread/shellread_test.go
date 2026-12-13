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

package shellread

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// orphanEnv names the file a helper's shell writes once it has started a
// sleep, after which the helper waits to be killed.
const orphanEnv = "KUBETAIL_SHELLREAD_ORPHAN"

// TestMain answers the forwarder Read starts the shell under, and runs the
// helper TestAShellEndsWithItsSidecar kills.
func TestMain(m *testing.M) {
	if code, ok := sandbox.Main(os.Args); ok {
		testutil.ExitHelper(code)
	}
	if code, ok := outside.Main(os.Args); ok {
		testutil.ExitHelper(code)
	}
	if ready := os.Getenv(orphanEnv); ready != "" {
		Read(context.Background(), Command{
			Shell: "/bin/sh", Args: []string{"-c", "sleep " + os.Getenv(orphanEnv+"_MARKER") + " & echo > " + ready + "; wait"},
			Limit: maxOutputBytes, Done: func([]byte, int) bool { return false },
		})
		testutil.ExitHelper(1)
	}
	os.Exit(m.Run())
}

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

func TestRunReportsAShellThatWillNotStart(t *testing.T) {
	_, f := Read(t.Context(), Command{Shell: filepath.Join(t.TempDir(), "gone"), Limit: maxOutputBytes, Done: func([]byte, int) bool { return true }})
	require.NotNil(t, f)
	require.Equal(t, ReasonNoShell, f.Reason)
	require.Equal(t, -1, f.ExitCode)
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
func TestRunHandsDoneWhereTheLatestReadBegan(t *testing.T) {
	shell := writeScript(t, "shell", "#!/bin/sh\nprintf 'one'\nprintf 'two'\nprintf 'END'\nsleep 300\n")
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	var seen int
	out, f := Read(ctx, Command{Shell: shell, Limit: maxOutputBytes, Done: func(buf []byte, from int) bool {
		require.Equal(t, seen, from)
		seen = len(buf)
		return bytes.HasSuffix(buf, []byte("END"))
	}})
	require.Nil(t, f)
	require.Equal(t, "onetwoEND", string(out))
}

func TestRunKeepsItsCap(t *testing.T) {
	shell := writeScript(t, "shell", "#!/bin/sh\nawk 'BEGIN { printf \"%2000s\", \"\" }'\nsleep 300\n")
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	_, f := Read(ctx, Command{Shell: shell, Limit: 1000, Done: func([]byte, int) bool { return false }})
	require.NotNil(t, f)
	require.Equal(t, ReasonOutputLimit, f.Reason)
	require.Equal(t, -1, f.ExitCode, "the shell Read killed never exited on its own")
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

// Read runs the shell in the home, with the arguments and the environment it is
// given and nothing of the process's.
func TestRunRunsTheShellWithWhatItIsGiven(t *testing.T) {
	// It sets HOME and a variable, process state, so it stays serial.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KUBETAIL_TEST_PROCESS_VAR", "leaked")
	shell := writeScript(t, "shell", "#!/bin/sh\nprintf '%s|' \"$@\" \"$GIVEN\" \"$KUBETAIL_TEST_PROCESS_VAR\" \"$(/bin/pwd)\"\nprintf END\nsleep 300\n")
	// macOS's temporary directories sit under a link, which /bin/pwd resolves.
	dir, err := filepath.EvalSymlinks(home)
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		env   []string
		given string
	}{
		"an environment": {env: []string{"GIVEN=yes"}, given: "yes"},
		"none":           {},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
			defer cancel()

			out, f := Read(ctx, Command{Shell: shell, Args: InteractiveLogin("dump"), Env: tc.env, Limit: maxOutputBytes, Done: func(buf []byte, _ int) bool {
				return bytes.HasSuffix(buf, []byte("END"))
			}})

			require.Nil(t, f)
			require.Equal(t, "-i|-l|-c|dump|"+tc.given+"||"+dir+"|END", string(out))
		})
	}
}

// runLogin runs /bin/sh as an interactive login shell in home and answers what
// command printed between the markers. The machine's own profile may print
// first.
func runLogin(t *testing.T, home, command string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	const begin, end = "KUBETAIL_BEGIN\n", "KUBETAIL_END\n"
	out, f := Read(ctx, Command{
		Shell: "/bin/sh", Args: InteractiveLogin("echo KUBETAIL_BEGIN; " + command + "; echo KUBETAIL_END"),
		Env: []string{"HOME=" + home, "PATH=" + DefaultPath}, Limit: maxOutputBytes,
		Done: func(buf []byte, _ int) bool { return bytes.Contains(buf, []byte(end)) },
	})
	require.Nil(t, f)
	_, text, _ := strings.Cut(string(out), begin)
	text, _, _ = strings.Cut(text, end)
	return text
}

// A startup file that writes the home succeeds, as it does in the user's
// terminal.
func TestAStartupFileWritesTheHome(t *testing.T) {
	home := t.TempDir()
	// It sets HOME, process state, so it stays serial.
	t.Setenv("HOME", home)
	require.NoError(t, os.WriteFile(filepath.Join(home, ".profile"), []byte("touch \"$HOME/.zcompdump\"\n"), 0o600))

	runLogin(t, home, "true")

	require.FileExists(t, filepath.Join(home, ".zcompdump"))
}

// Read's kill reaches a child the command left behind in the shell's group.
func TestRunKillsTheShellsProcessGroup(t *testing.T) {
	marker := strconv.Itoa(100000 + rand.IntN(900000))

	out := runLogin(t, t.TempDir(), "sleep "+marker+" & echo started")

	require.Equal(t, "started\n", out)
	requireNoProcess(t, "sleep "+marker)
}

// requireNoProcess requires that, within the wait's bound, no process's
// command line holds pattern.
func requireNoProcess(t *testing.T, pattern string) {
	t.Helper()
	pgrep, err := exec.LookPath("pgrep")
	require.NoError(t, err, "the test reads a process's end through pgrep")
	gone := func() bool {
		// pgrep exits 1 for no match alone; any other failure observed nothing.
		err := exec.Command(pgrep, "-f", pattern).Run()
		exit, ok := errors.AsType[*exec.ExitError](err)
		return ok && exit.ExitCode() == 1
	}
	if !assert.Eventually(t, gone, testutil.Timeout, 10*time.Millisecond, "the process outlived the kill") {
		// Which group and session the survivor is in, and its parent, say how
		// it left the kill's reach.
		pids, _ := exec.Command(pgrep, "-f", pattern).Output()
		for pid := range strings.FieldsSeq(string(pids)) {
			ps, _ := exec.Command("ps", "-o", "pid,ppid,pgid,sess,stat,command", "-p", pid).CombinedOutput()
			t.Log(string(ps))
		}
		t.FailNow()
	}
}

// Without an absolute home Read starts no shell, so no startup file runs in
// the sidecar's working directory.
func TestRunNeedsAnAbsoluteHome(t *testing.T) {
	for _, home := range []string{"", "relative"} {
		t.Run(home, func(t *testing.T) {
			// It sets HOME, process state, so it stays serial.
			t.Setenv("HOME", home)
			marker := filepath.Join(t.TempDir(), "ran")

			_, f := Read(t.Context(), Command{Shell: "/bin/sh", Args: []string{"-c", ": > '" + marker + "'"}, Limit: maxOutputBytes, Done: func([]byte, int) bool { return true }})

			require.Equal(t, fault(ReasonNoHome), f)
			require.NoFileExists(t, marker)
		})
	}
}

// A context that has ended starts no shell.
func TestRunStartsNoShellOnceItsContextEnds(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, f := Read(ctx, Command{Shell: "/bin/sh", Args: []string{"-c", ": > '" + marker + "'"}, Limit: maxOutputBytes, Done: func([]byte, int) bool { return true }})

	require.Equal(t, fault(ReasonTimeout), f)
	require.NoFileExists(t, marker)
}

// A start held past the deadline, as by a stalled mount under the home, is
// answered when the deadline passes, and the shell is killed once it starts.
func TestAStartThatOutlastsTheDeadlineIsATimeout(t *testing.T) {
	marker := strconv.Itoa(100000 + rand.IntN(900000))
	entered, release := make(chan struct{}), make(chan struct{})
	started := make(chan error, 1)
	// Start, not StartContext: this start is one ctx cannot cut short.
	stalled := func(cmd *outside.Cmd, _ context.Context) error {
		close(entered)
		<-release
		err := cmd.Start()
		started <- err
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	answered := make(chan *Fault, 1)
	go func() {
		_, f := read(ctx, Command{Shell: "/bin/sh", Args: []string{"-c", "exec sleep " + marker}, Limit: maxOutputBytes, Done: func([]byte, int) bool { return false }}, stalled)
		answered <- f
	}()

	testutil.Wait(t, entered, "the start")
	cancel()
	require.Equal(t, fault(ReasonTimeout), testutil.Recv(t, answered, "Read's answer while the start is stalled"))
	close(release)
	require.NoError(t, testutil.Recv(t, started, "the late start"))
	requireNoProcess(t, "sleep "+marker)
}

// A run cancelled before it starts leaves no descriptor open.
func TestACancelledRunLeavesNoDescriptor(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	before := openDescriptors(t)

	for range 100 {
		_, f := Read(ctx, Command{Shell: "/bin/sh", Limit: maxOutputBytes, Done: func([]byte, int) bool { return true }})
		require.Equal(t, fault(ReasonTimeout), f)
	}

	require.Equal(t, before, openDescriptors(t))
}

// openDescriptors counts the process's open descriptors.
func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	require.NoError(t, err)
	return len(entries)
}

// A shell outlives no sidecar: killed mid-run, the sidecar leaves nothing of
// the shell's group running.
func TestAShellEndsWithItsSidecar(t *testing.T) {
	t.Parallel()
	marker := strconv.Itoa(100000 + rand.IntN(900000))
	ready := filepath.Join(t.TempDir(), "ready")
	helper := exec.Command(os.Args[0])
	helper.Env = append(os.Environ(), orphanEnv+"="+ready, orphanEnv+"_MARKER="+marker)
	require.NoError(t, helper.Start())
	t.Cleanup(func() { _ = helper.Process.Kill(); _ = helper.Wait() })

	require.Eventually(t, func() bool {
		_, err := os.Stat(ready)
		return err == nil
	}, testutil.Timeout, 10*time.Millisecond, "the helper's shell to start")
	require.NoError(t, helper.Process.Kill())
	_ = helper.Wait()

	requireNoProcess(t, "sleep "+marker)
}

// A shell that cannot start, as a script whose interpreter is gone, is no
// shell, never a shell that exited; so is a start that fails.
func TestAShellThatCannotStartIsNoShell(t *testing.T) {
	script := filepath.Join(t.TempDir(), "shell")
	require.NoError(t, os.WriteFile(script, []byte("#!/nonexistent/interpreter\n"), 0o700))
	never := func([]byte, int) bool { return false }

	_, f := Read(t.Context(), Command{Shell: script, Limit: maxOutputBytes, Done: never})
	require.Equal(t, fault(ReasonNoShell), f)

	_, f = read(t.Context(), Command{Shell: "/bin/sh", Limit: maxOutputBytes, Done: never}, func(*outside.Cmd, context.Context) error { return errors.New("no fork") })
	require.Equal(t, fault(ReasonNoShell), f)
}
