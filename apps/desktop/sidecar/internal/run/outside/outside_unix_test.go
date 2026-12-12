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

package outside

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside/outsidetest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// TestMain answers the forwarder Command starts, and the starter
// TestACommandEndsWithItsStarter kills.
func TestMain(m *testing.M) {
	if gate := os.Getenv(gateEnv); gate != "" {
		holdAtGate(gate)
	}
	if code, ok := Main(os.Args); ok {
		testutil.ExitHelper(code)
	}
	outsidetest.Main(map[string]func(string){
		"command": func(program string) {
			cmd, err := Command(context.Background(), "", program)
			if err == nil {
				_ = cmd.Run()
			}
		},
	})
	os.Exit(m.Run())
}

// A command runs in the directory and environment it is given, under the
// forwarder, which holds its pipes in a process group of its own.
func TestACommandRunsInItsDirectoryAndEnvironment(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	cmd, err := Command(t.Context(), dir, "sh", "-c", `printf '%s %s' "$GIVEN" "$(pwd -P)"`)
	require.NoError(t, err)
	assert.Empty(t, cmd.Dir, "the forwarder changes into the directory, not the fork")
	assert.True(t, cmd.SysProcAttr.Setpgid)
	cmd.Env = []string{"GIVEN=yes", "PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, "yes "+dir, string(out))

	cmd, err = Command(t.Context(), "", "pwd")
	require.NoError(t, err)
	out, err = cmd.Output()
	require.NoError(t, err)
	wd, err := os.Getwd()
	require.NoError(t, err)
	assert.Equal(t, wd, strings.TrimSpace(string(out)), "no directory is the sidecar's")
}

// One writer for stdout and stderr gets both through one pipe, in order, and
// CombinedOutput and Output refuse a stream already set, as exec's do.
func TestOneWriterTakesBothOutputs(t *testing.T) {
	cmd, err := Command(t.Context(), "", "sh", "-c", "echo out; echo err >&2; echo out")
	require.NoError(t, err)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err)
	assert.Equal(t, "out\nerr\nout\n", string(out))

	var set bytes.Buffer
	for _, c := range []struct {
		stdout, stderr io.Writer
		output         func(*Cmd) ([]byte, error)
		err            string
	}{
		{&set, nil, (*Cmd).CombinedOutput, "exec: Stdout already set"},
		{nil, &set, (*Cmd).CombinedOutput, "exec: Stderr already set"},
		{&set, nil, (*Cmd).Output, "exec: Stdout already set"},
	} {
		cmd, err := Command(t.Context(), "", "true")
		require.NoError(t, err)
		cmd.Stdout, cmd.Stderr = c.stdout, c.stderr
		_, err = c.output(cmd)
		require.EqualError(t, err, c.err)
	}
}

// A program that is missing is the error, as exec.Command's is; one the
// forwarder cannot start, as a script whose interpreter is gone, or a
// directory that is gone, is Start's error alone.
func TestACommandThatCannotStart(t *testing.T) {
	dir := t.TempDir()

	_, err := Command(t.Context(), dir, "kubetail-no-such-program")
	require.ErrorIs(t, err, exec.ErrNotFound)
	_, err = Command(t.Context(), dir, filepath.Join(dir, "missing"))
	require.ErrorIs(t, err, fs.ErrNotExist)

	script := filepath.Join(dir, "script")
	require.NoError(t, os.WriteFile(script, []byte("#!/nonexistent/interpreter\n"), 0o700))
	for _, args := range [][]string{{dir, script}, {filepath.Join(dir, "gone"), "/bin/sh"}} {
		cmd, err := Command(t.Context(), args[0], args[1])
		require.NoError(t, err)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err = cmd.Run()
		require.Error(t, err)
		assert.True(t, strings.HasPrefix(err.Error(), "cannot start "+args[1]), err.Error())
		assert.Empty(t, stderr.String())
		assert.Equal(t, sandbox.InitFailed, sandbox.ExitCode(cmd.ProcessState))
	}
}

// ctx ending kills the command's whole group, so what it left there does not
// hold its output open.
func TestACancelledCommandEndsItsGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cmd, err := Command(ctx, "", "/bin/sh", "-c", "sleep 1000 & echo up; wait")
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	up := make([]byte, 3)
	_, err = stdout.Read(up)
	require.NoError(t, err)
	require.Equal(t, "up\n", string(up))

	cancel()
	rest := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, stdout)
		rest <- err
	}()
	require.NoError(t, testutil.Recv(t, rest, "the group to let go of its stdout"))
	assert.Error(t, cmd.Wait())
}

// A command outlives no sidecar: its starter killed, nothing of its group
// runs on.
func TestACommandEndsWithItsStarter(t *testing.T) {
	t.Parallel()
	outsidetest.RequireEndsWithItsStarter(t, "command")
}

// A stop or a kill once the forwarder has exited sends nothing, and leaves
// the command's exit status standing.
func TestAStopAfterTheExitSendsNothing(t *testing.T) {
	cmd, err := Command(t.Context(), "", "true")
	require.NoError(t, err)
	require.NoError(t, cmd.Run())

	assert.ErrorIs(t, cmd.Cancel(), os.ErrProcessDone)
	assert.ErrorIs(t, cmd.Stop(), os.ErrProcessDone)
}

// A command killed reads as killed, as exec reports a signal, and one that
// exits 137 as that exit.
func TestAKillIsToldFromAnExitOf137(t *testing.T) {
	cmd, err := Command(t.Context(), "", "sleep", "1000")
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	require.NoError(t, cmd.Kill())
	_ = cmd.Wait()
	assert.Equal(t, -1, cmd.ProcessState.ExitCode())
	assert.Equal(t, 137, sandbox.ExitCode(cmd.ProcessState))

	cmd, err = Command(t.Context(), "", "/bin/sh", "-c", "exit 137")
	require.NoError(t, err)
	_ = cmd.Run()
	assert.Equal(t, 137, cmd.ProcessState.ExitCode())
}

// A stop reaches the started command as SIGTERM, which it traps, and the
// forwarder's exit code is the command's.
func TestAStopReachesTheCommand(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	cmd, err := Command(t.Context(), "", "/bin/sh", "-c", `trap 'exit 7' TERM; : > "$1"; sleep 1000 & wait`, "sh", ready)
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Kill(); _ = cmd.Wait() })
	require.Eventually(t, func() bool {
		_, err := os.Stat(ready)
		return err == nil
	}, testutil.Timeout, 10*time.Millisecond, "the command to trap SIGTERM")

	require.NoError(t, cmd.Stop())
	_ = cmd.Wait()

	assert.Equal(t, 7, sandbox.ExitCode(cmd.ProcessState))
	assert.False(t, cmd.ExitedFirst())
}

// A command that exits on its own exited first, and stays so though a stop
// reaches its forwarder after the exit.
func TestACommandThatExitsOnItsOwnExitedFirst(t *testing.T) {
	cmd, err := Command(t.Context(), "", "true")
	require.NoError(t, err)
	assert.False(t, cmd.ExitedFirst(), "nothing is known before Wait")
	require.NoError(t, cmd.Run())
	assert.True(t, cmd.ExitedFirst())

	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd, err = Command(t.Context(), "", "/bin/sh", "-c", `echo $$ > "$1"`, "sh", pidFile)
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	outsidetest.RequireReaped(t, pidFile)
	_ = cmd.Stop() // the forwarder may have exited too
	require.NoError(t, cmd.Wait())
	assert.True(t, cmd.ExitedFirst())
}

// A start that ctx outlasts kills the command, and is ctx's error at once,
// whether ctx bounds the start alone or the command; Wait then waits for the
// forwarder's reap. The command's ctx waits for the forwarder's answer, and
// an answer that comes with the cancel is a start, which the kill ends. A ctx
// already ended starts nothing.
func TestAStartCutShortIsTheContexts(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cmd, err := Command(t.Context(), "", "true")
	require.NoError(t, err)
	assert.ErrorIs(t, cmd.StartContext(ctx), context.Canceled)
	assert.Nil(t, cmd.Process)

	for name, bound := range map[string]bool{"the start": true, "the command": false} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			commandCtx, startCtx := ctx, context.Background()
			if bound {
				commandCtx, startCtx = t.Context(), ctx
			}
			cmd, err := Command(commandCtx, "", "sleep", "1000")
			require.NoError(t, err)
			cmd.Stdout = io.Discard // a copy of its own, which the cut ends
			reached, release := gateForwarder(t, cmd)
			started := make(chan error, 1)
			go func() { started <- cmd.StartContext(startCtx) }()
			pid := reached()

			cancel()
			if bound {
				assert.ErrorIs(t, testutil.Recv(t, started, "the start to end"), context.Canceled)
				release()
				assert.NoError(t, cmd.Wait())
			} else {
				// The command's ctx waits for the forwarder's answer.
				release()
				err := testutil.Recv(t, started, "the start to end")
				if err == nil {
					// The answer came with the cancel and outranks it: the
					// command started, and its ctx kills it.
					_ = cmd.Wait()
					assert.Equal(t, 137, sandbox.ExitCode(cmd.ProcessState))
				} else {
					assert.ErrorIs(t, err, context.Canceled)
					assert.NoError(t, cmd.Wait())
				}
			}
			assert.Error(t, syscall.Kill(pid, 0), "the forwarder is reaped")
		})
	}
}

// The command's ctx ending during the start runs the caller's Cancel, once,
// though Start and exec both see the end, so a caller that records its stops
// sees this one: exec's own call can come once the forwarder has exited. The
// Cancel stops rather than kills, so the outcome is the same whether the
// forwarder reads it before or after the fork.
func TestAStartTheCommandsContextEndsRunsItsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd, err := Command(ctx, "", "sleep", "1000")
	require.NoError(t, err)
	calls := make(chan struct{}, 2)
	cmd.Cancel = func() error {
		calls <- struct{}{}
		return cmd.Stop()
	}
	start := newBackgroundStart(t, cmd)
	reached, release := gateForwarder(t, cmd)
	start.begin()
	reached()

	cancel()
	testutil.Recv(t, calls, "the cancel")
	release()
	require.NoError(t, start.result())
	_ = cmd.Wait()
	assert.Equal(t, 128+int(syscall.SIGTERM), sandbox.ExitCode(cmd.ProcessState))
	assert.Empty(t, calls, "the cancel ran once")
}

// With no Cancel, the command's ctx ending during the start kills the
// command. The forwarder is released only once the kill is on its control
// pipe, so the start sees the end before any answer.
func TestAStartTheCommandsContextEndsKillsWithNoCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd, err := Command(ctx, "", "sleep", "1000")
	require.NoError(t, err)
	cmd.Cancel = nil
	start := newBackgroundStart(t, cmd)
	reached, controlled, release := gateForwarderOnControl(t, cmd)
	start.begin()
	reached()

	cancel()
	controlled()
	release()
	if err := start.result(); err == nil {
		// The fork came before the kill was read: the command started, and
		// the kill ends it.
		_ = cmd.Wait()
		assert.Equal(t, 137, sandbox.ExitCode(cmd.ProcessState))
	} else {
		assert.ErrorIs(t, err, context.Canceled)
		assert.NoError(t, cmd.Wait())
	}
}

// backgroundStart is cmd's Start on a goroutine of its own, whose result the
// test takes with result.
type backgroundStart struct {
	t      *testing.T
	cmd    *Cmd
	done   chan error
	begun  bool
	waited bool
}

// newBackgroundStart is a start of cmd. At cleanup, one begun whose result
// the test did not take is waited for, and a command it started is killed
// and reaped. Make it before gateForwarder, whose cleanup releases the
// forwarder first.
func newBackgroundStart(t *testing.T, cmd *Cmd) *backgroundStart {
	t.Helper()
	s := &backgroundStart{t: t, cmd: cmd, done: make(chan error, 1)}
	t.Cleanup(func() {
		if s.begun && !s.waited && testutil.Recv(t, s.done, "the start to end") == nil {
			_ = cmd.Kill()
			_ = cmd.Wait()
		}
	})
	return s
}

// begin starts the command.
func (s *backgroundStart) begin() {
	s.begun = true
	go func() { s.done <- s.cmd.Start() }()
}

// result waits for the start to end and answers its error.
func (s *backgroundStart) result() error {
	err := testutil.Recv(s.t, s.done, "the start to end")
	s.waited = true
	return err
}

// A start that fails leaves no copy of the output writing to the caller's
// writer.
func TestAFailedStartEndsItsCopies(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cmd, err := Command(ctx, "", "true")
	require.NoError(t, err)
	cancel()

	out, err := cmd.Output()
	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, out)
}

// A forwarder killed before it says anything is Wait's error.
func TestAForwarderKilledBeforeTheStartIsWaitsError(t *testing.T) {
	cmd, err := Command(t.Context(), "", "sleep", "1000")
	require.NoError(t, err)
	reached, _ := gateForwarder(t, cmd)
	started := make(chan error, 1)
	go func() { started <- cmd.Start() }()
	require.NoError(t, syscall.Kill(reached(), syscall.SIGKILL))

	err = testutil.Recv(t, started, "the start to end")
	_, ok := errors.AsType[*exec.ExitError](err)
	assert.True(t, ok, "%v", err)
}

// gateEnv names the fifo a forwarder of this test binary waits at before it
// runs, once it has written its pid beside it. With gateControlEnv set too, it
// first waits for something on its control pipe, which it leaves unread, and
// writes its pid to a second file.
const (
	gateEnv        = "KUBETAIL_OUTSIDE_GATE"
	gateControlEnv = "KUBETAIL_OUTSIDE_GATE_CONTROL"
)

// holdAtGate writes this process's pid to gate's pid file, then waits until
// the test opens gate.
func holdAtGate(gate string) {
	// coverage:ignore-start runs only in a gated forwarder, whose coverage no run collects
	writePid(gate + ".pid")
	if os.Getenv(gateControlEnv) != "" {
		fds := []unix.PollFd{{Fd: controlFD, Events: unix.POLLIN}}
		for {
			if _, err := unix.Poll(fds, -1); !errors.Is(err, unix.EINTR) {
				break
			}
		}
		writePid(gate + ".control")
	}
	f, err := os.Open(gate)
	if err == nil {
		_, _ = io.Copy(io.Discard, f)
		_ = f.Close()
	}
	// coverage:ignore-stop
}

// writePid writes this process's pid to path, whole or not at all.
func writePid(path string) {
	// coverage:ignore-start runs only in a gated forwarder, whose coverage no run collects
	tmp := path + ".tmp"
	_ = os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	_ = os.Rename(tmp, path)
	// coverage:ignore-stop
}

// gateForwarder holds cmd's forwarder before it runs. reached waits for it to
// get there and answers its pid; release lets it run.
func gateForwarder(t *testing.T, cmd *Cmd) (reached func() int, release func()) {
	t.Helper()
	gate := newGate(t, cmd)
	return func() int { return readPid(t, gate+".pid") }, func() { releaseGate(t, gate) }
}

// gateForwarderOnControl is gateForwarder whose forwarder, once there, waits
// at the gate only once something is on its control pipe. controlled waits
// for that.
func gateForwarderOnControl(t *testing.T, cmd *Cmd) (reached, controlled, release func()) {
	t.Helper()
	gate := newGate(t, cmd)
	cmd.Env = append(cmd.Env, gateControlEnv+"=1")
	return func() { readPid(t, gate+".pid") }, func() { readPid(t, gate+".control") }, func() { releaseGate(t, gate) }
}

// newGate makes the gate cmd's forwarder waits at. At cleanup it releases a
// forwarder still there, as one a failed test left is; with none there it
// opens nothing, since an open with no reader would block.
func newGate(t *testing.T, cmd *Cmd) string {
	t.Helper()
	gate := filepath.Join(t.TempDir(), "gate")
	require.NoError(t, unix.Mkfifo(gate, 0o600))
	cmd.Env = append(os.Environ(), gateEnv+"="+gate)
	t.Cleanup(func() {
		if f, err := os.OpenFile(gate, os.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
	})
	return gate
}

// releaseGate lets the forwarder at gate run.
func releaseGate(t *testing.T, gate string) {
	t.Helper()
	f, err := os.OpenFile(gate, os.O_WRONLY, 0)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

// Output a descendant that left the group holds open is waited for no longer
// than WaitDelay, or than ctx, and the wait says so.
func TestAnOutputHeldOpenIsWaitedForNoLonger(t *testing.T) {
	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("no perl to start a child in a group of its own")
	}
	for name, waitDelay := range map[string]time.Duration{"WaitDelay": 50 * time.Millisecond, "ctx": 0} {
		t.Run(name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "pid")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cmd, err := Command(ctx, "", "/bin/sh", "-c",
				// The child writes its pid once it has left the group, and the
				// command exits only then.
				`perl -e 'setpgrp(0, 0); open(F, ">", $ARGV[0]); print F "$$\n"; close(F); exec "sleep", 600' "$1" &
				until [ -s "$1" ]; do :; done`, "sh", pidFile)
			require.NoError(t, err)
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.WaitDelay = waitDelay
			require.NoError(t, cmd.Start())
			pid := readPid(t, pidFile)
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			waited := make(chan error, 1)
			go func() { waited <- cmd.Wait() }()
			// Once the forwarder has exited, so that only the copy holds Wait.
			require.Eventually(t, func() bool { return syscall.Kill(-cmd.Process.Pid, 0) != nil },
				testutil.Timeout, 10*time.Millisecond, "the forwarder to exit")
			if waitDelay == 0 {
				cancel()
			}

			err = testutil.Recv(t, waited, "the wait, past the held output")
			if name == "WaitDelay" {
				assert.ErrorIs(t, err, exec.ErrWaitDelay)
			} else {
				assert.ErrorIs(t, err, context.Canceled)
			}
		})
	}
}

// readPid waits for the command to write a pid to path.
func readPid(t *testing.T, path string) int {
	t.Helper()
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(path)
		return err == nil && strings.HasSuffix(string(b), "\n")
	}, testutil.Timeout, 10*time.Millisecond, "the command's pid")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	require.NoError(t, err)
	return pid
}

// A writer that refuses the output fails the wait, and the command writing
// past it gets a broken pipe rather than blocking on a full one.
func TestAWriterThatRefusesTheOutputFailsTheWait(t *testing.T) {
	cmd, err := Command(t.Context(), "", "/bin/sh", "-c", "while :; do echo yes || exit 9; done")
	require.NoError(t, err)
	cmd.Stdout = refusing{}
	err = cmd.Run()
	require.Error(t, err)
	assert.NotEqual(t, 0, sandbox.ExitCode(cmd.ProcessState))
}

// refusing refuses every write.
type refusing struct{}

func (refusing) Write([]byte) (int, error) { return 0, errors.New("refused") }
