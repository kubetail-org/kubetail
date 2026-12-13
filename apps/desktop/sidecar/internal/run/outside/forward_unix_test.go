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
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// outsideInit is a started forwarder for a command outside the sandbox in dir,
// with the write end of its control pipe, the read end of its started pipe and
// its stdout.
type outsideInit struct {
	cmd     *exec.Cmd
	control *os.File
	started *os.File
	stdout  io.Reader
	stderr  *bytes.Buffer
}

// startOutside starts the forwarder on argv as Command does.
func startOutside(t *testing.T, dir string, argv ...string) *outsideInit {
	t.Helper()
	controlR, controlW, err := os.Pipe()
	require.NoError(t, err)
	startedR, startedW, err := os.Pipe()
	require.NoError(t, err)
	cmd := exec.Command(os.Args[0], append(forwarderArgs(dir), argv...)...)
	cmd.ExtraFiles = []*os.File{controlR, startedW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	_ = controlR.Close()
	_ = startedW.Close()
	t.Cleanup(func() {
		_ = controlW.Close()
		_ = startedR.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return &outsideInit{cmd: cmd, control: controlW, started: startedR, stdout: stdout, stderr: &stderr}
}

// startedLine is what the forwarder wrote on the started pipe about the start:
// its zero byte, or the line ending the pipe.
func (o *outsideInit) startedLine(t *testing.T) string {
	t.Helper()
	require.NoError(t, o.started.SetReadDeadline(time.Now().Add(testutil.Timeout)))
	b := make([]byte, 1)
	_, err := o.started.Read(b)
	require.NoError(t, err)
	if b[0] == 0 {
		return "\x00"
	}
	rest, err := io.ReadAll(o.started)
	require.NoError(t, err)
	return string(b) + string(rest)
}

// exitLine is what the forwarder wrote on the started pipe after the start.
func (o *outsideInit) exitLine(t *testing.T) string {
	t.Helper()
	require.NoError(t, o.started.SetReadDeadline(time.Now().Add(testutil.Timeout)))
	b, err := io.ReadAll(o.started)
	require.NoError(t, err)
	return string(b)
}

// wait drains stdout, which ends only once nothing of the command's group
// holds it, and answers the forwarder's exit code.
func (o *outsideInit) wait(t *testing.T) int {
	t.Helper()
	drained := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, o.stdout)
		drained <- err
	}()
	require.NoError(t, testutil.Recv(t, drained, "the command's group to let go of stdout"))
	_ = o.cmd.Wait()
	return sandbox.ExitCode(o.cmd.ProcessState)
}

// A command leaves nothing in its group once it exits, and its exit code
// stands: the sleep holding stdout dies, so the run's output ends.
func TestTheForwarderEndsTheGroupItsCommandLeft(t *testing.T) {
	t.Parallel()
	o := startOutside(t, "", "/bin/sh", "-c", "sleep 1000 & exit 3")

	assert.Equal(t, "\x00", o.startedLine(t))
	assert.Equal(t, 3, o.wait(t))
	assert.Equal(t, string(exitedFirst), o.exitLine(t), "nothing stopped it")
}

// The command runs in a group it does not lead, so an interactive shell keeps
// the jobs it starts there.
func TestTheCommandDoesNotLeadItsGroup(t *testing.T) {
	t.Parallel()
	o := startOutside(t, "", "/bin/sh", "-c", `printf '%s %s' $$ "$(ps -o pgid= -p $$)"`)
	require.Equal(t, "\x00", o.startedLine(t))
	out, err := io.ReadAll(o.stdout)
	require.NoError(t, err)
	pid, pgid, ok := strings.Cut(strings.Join(strings.Fields(string(out)), " "), " ")
	require.True(t, ok, "%q", out)
	assert.NotEqual(t, pid, pgid)
	assert.Equal(t, 0, o.wait(t))
}

// A stop reaches the command's group as SIGTERM, which the command can trap.
// The command is ready once its sleep has started, so the stop ends the sleep
// too: bash 3.2, macOS's sh, runs a trap that lands before its wait starts
// only once the wait returns.
func TestTheForwarderRelaysAStop(t *testing.T) {
	t.Parallel()
	ready := filepath.Join(t.TempDir(), "ready")
	o := startOutside(t, "", "/bin/sh", "-c", "trap 'exit 7' TERM; sleep 1000 & : > \"$1\"; "+waitForever, "sh", ready)
	require.Equal(t, "\x00", o.startedLine(t))
	waitForFile(t, ready)

	_, err := o.control.Write([]byte{controlStop})
	require.NoError(t, err)

	assert.Equal(t, 7, o.wait(t))
	assert.Equal(t, string(signalledFirst), o.exitLine(t))
}

// waitForever ends a test command's script: the shell waits on its children,
// and again once they are gone, so it ends only by a signal. On macOS a signal
// sent to a group reaches its members one at a time: the sleep can die first,
// and a plain wait would then end the shell with 0 before the signal reaches
// it.
const waitForever = "while :; do wait; done"

// waitForFile waits for the command to make path.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(path)
		return err == nil
	}, testutil.Timeout, 10*time.Millisecond, "the command to be ready")
}

// A kill, and the control pipe's end, kill the command's group, which cannot
// trap it.
func TestTheForwarderKillsTheGroup(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*os.File) error{
		"a kill":            func(f *os.File) error { _, err := f.Write([]byte{controlKill}); return err },
		"the control's end": func(f *os.File) error { return f.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ready := filepath.Join(t.TempDir(), "ready")
			o := startOutside(t, "", "/bin/sh", "-c", "trap '' TERM; sleep 1000 & : > \"$1\"; "+waitForever, "sh", ready)
			require.Equal(t, "\x00", o.startedLine(t))
			waitForFile(t, ready)

			require.NoError(t, end(o.control))

			assert.Equal(t, 128+int(syscall.SIGKILL), o.wait(t))
		})
	}
}

// A stop or a kill that comes before the command starts is not lost: the
// pipe holds it until the forwarder reads it.
func TestAStopBeforeTheStartIsKept(t *testing.T) {
	t.Parallel()
	controlR, controlW, err := os.Pipe()
	require.NoError(t, err)
	defer controlW.Close()
	_, err = controlW.Write([]byte{controlStop})
	require.NoError(t, err)
	startedR, startedW, err := os.Pipe()
	require.NoError(t, err)
	defer startedR.Close()

	cmd := exec.Command(os.Args[0], append(forwarderArgs(""), "/bin/sh", "-c", "sleep 1000")...)
	cmd.ExtraFiles = []*os.File{controlR, startedW}
	code, _, _ := runInit(t, cmd)
	require.NoError(t, controlR.Close())
	require.NoError(t, startedW.Close())

	assert.Equal(t, 128+int(syscall.SIGTERM), code)
}

// A kill that comes while the command starts is kept until its pid is known,
// then kills its group: the command can run before ForkExec returns.
func TestAKillDuringTheStartKillsTheGroup(t *testing.T) {
	t.Parallel()
	startedR, startedW, err := os.Pipe()
	require.NoError(t, err)
	defer startedR.Close()
	g := &outsideGroup{}
	g.forkExec = func(path string, argv []string, attr *syscall.ProcAttr) (int, error) {
		pid, err := syscall.ForkExec(path, argv, attr)
		g.kill()
		return pid, err
	}
	code := make(chan int, 1)
	go func() {
		code <- g.run("/bin/sh", []string{"/bin/sh", "-c", "sleep 1000"}, startedW, func(string, error) int { return initFailed })
	}()

	assert.Equal(t, 128+int(syscall.SIGKILL), testutil.Recv(t, code, "the command's group to be killed"))
	b, err := io.ReadAll(startedR)
	require.NoError(t, err)
	assert.Equal(t, "\x00"+string(signalledFirst), string(b))
}

// A stop or a kill counts only while the command has yet to exit: one that
// comes once it has exited, before the forwarder has seen the exit, reached
// nothing.
func TestAStopAfterTheExitIsNotSignalled(t *testing.T) {
	t.Parallel()
	for name, send := range map[string]func(*outsideGroup){
		"a stop": (*outsideGroup).stop,
		"a kill": (*outsideGroup).kill,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, c := range []struct {
				command   string
				signalled bool
			}{
				{"exit 0", false},
				{"sleep 1000", true},
			} {
				argv := []string{"/bin/sh", "-c", c.command}
				pid, err := syscall.ForkExec(argv[0], argv, &syscall.ProcAttr{Sys: &syscall.SysProcAttr{Setpgid: true}})
				require.NoError(t, err)
				if !c.signalled {
					require.NoError(t, awaitExited(pid))
				}
				g := &outsideGroup{pgid: pid, pid: pid}
				send(g)
				assert.Equal(t, c.signalled, g.signalled, c.command)
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				_, _ = reap(pid)
			}
		})
	}
}

// A stop taken as the command starts counts only if the command has not
// exited once its pid is known.
func TestAStopDuringTheStartAfterTheExitIsNotSignalled(t *testing.T) {
	t.Parallel()
	startedR, startedW, err := os.Pipe()
	require.NoError(t, err)
	defer startedR.Close()
	defer startedW.Close() // run closes it once the command has started
	g := &outsideGroup{}
	var exitErr error // set on run's goroutine, read once run has returned
	g.forkExec = func(path string, argv []string, attr *syscall.ProcAttr) (int, error) {
		pid, err := syscall.ForkExec(path, argv, attr)
		if err == nil && argv[0] != "sh" { // the command, not the holder
			exitErr = awaitExited(pid)
			g.stop()
		}
		return pid, err
	}
	code := make(chan int, 1)
	go func() {
		code <- g.run("/bin/sh", []string{"/bin/sh", "-c", "exit 0"}, startedW, func(string, error) int { return initFailed })
	}()

	require.Equal(t, 0, testutil.Recv(t, code, "the command to exit"))
	require.NoError(t, exitErr)
	b, err := io.ReadAll(startedR)
	require.NoError(t, err)
	assert.Equal(t, "\x00"+string(exitedFirst), string(b))
}

// A command that cannot start is the forwarder's failure, said on the started
// pipe alone, and the command runs in the directory it names.
func TestTheForwarderSaysWhyACommandCannotStart(t *testing.T) {
	t.Parallel()
	o := startOutside(t, filepath.Join(t.TempDir(), "gone"), "/bin/sh", "-c", "true")

	assert.True(t, strings.HasPrefix(o.startedLine(t), "cannot start /bin/sh: "))
	assert.Equal(t, initFailed, o.wait(t))
	assert.Empty(t, o.stderr.String())

	o = startOutside(t, "", "kubetail-no-such-program")
	assert.True(t, strings.HasPrefix(o.startedLine(t), "cannot start kubetail-no-such-program: "))
	assert.Equal(t, initFailed, o.wait(t))

	dir, err := filepath.EvalSymlinks(t.TempDir()) // macOS's temporary folder is under a link
	require.NoError(t, err)
	o = startOutside(t, dir, "/bin/sh", "-c", "pwd")
	require.Equal(t, "\x00", o.startedLine(t))
	out, err := io.ReadAll(o.stdout)
	require.NoError(t, err)
	assert.Equal(t, dir, filepath.Clean(string(out[:len(out)-1])))
}

// runInit runs cmd, the forwarder, and answers its exit code and output.
func runInit(t *testing.T, cmd *exec.Cmd) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if _, ok := errors.AsType[*exec.ExitError](err); err != nil && !ok {
		require.NoError(t, err)
	}
	return sandbox.ExitCode(cmd.ProcessState), out.String(), errOut.String()
}

// The forwarder's command line parses back to its pipes, the directory when
// one is given, and the command.
func TestForwarderArgsRoundTrip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	args := forwarderArgs(dir)
	require.Equal(t, initSubcommand, args[0])
	got, err := parseInitArgs(append(args[1:], "/bin/sh", "-c", "--dir x"))
	require.NoError(t, err)
	assert.Equal(t, initArgs{control: controlFD, started: startedFD, dir: dir, argv: []string{"/bin/sh", "-c", "--dir x"}}, got)

	got, err = parseInitArgs(append(forwarderArgs("")[1:], "/bin/sh"))
	require.NoError(t, err)
	assert.Equal(t, initArgs{control: controlFD, started: startedFD, argv: []string{"/bin/sh"}}, got)
}

func TestInitArgsRefuseWhatIsMissing(t *testing.T) {
	t.Parallel()

	for name, args := range map[string][]string{
		"no pipes":     {"--", "x"},
		"no started":   {controlFlag, "3", "--", "x"},
		"no control":   {startedFlag, "4", "--", "x"},
		"one pipe":     {controlFlag, "3", startedFlag, "3", "--", "x"},
		"stdin":        {controlFlag, "0", startedFlag, "4", "--", "x"},
		"relative dir": {controlFlag, "3", startedFlag, "4", dirFlag, "home", "--", "x"},
		"empty dir":    {controlFlag, "3", startedFlag, "4", dirFlag, "", "--", "x"},
		"no command":   {controlFlag, "3", startedFlag, "4", "--"},
		"an unknown":   {controlFlag, "3", startedFlag, "4", "--other", "--", "x"},
	} {
		_, err := parseInitArgs(args)
		assert.Error(t, err, name)
	}
}

// Arguments the forwarder cannot read are its own failure: 125, and one line
// saying so on stderr, since there is no started pipe to say it on.
func TestInitRefusesBadArguments(t *testing.T) {
	t.Parallel()

	code, _, stderr := runInit(t, exec.Command(os.Args[0], initSubcommand, controlFlag, "3", "--", "true"))
	assert.Equal(t, initFailed, code)
	assert.True(t, strings.HasPrefix(stderr, "outside-init: bad arguments: "), stderr)
	assert.Equal(t, 1, strings.Count(stderr, "\n"), stderr)
}
