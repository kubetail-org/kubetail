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
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// controlFlag and startedFlag name the descriptors the forwarder's pipes
// arrive on: controlFD and startedFD, the first and second of
// exec.Cmd.ExtraFiles.
const (
	controlFlag = "--control"
	controlFD   = 3
	startedFlag = "--started"
	startedFD   = 4
)

// controlStop and controlKill are what the control pipe carries: a stop
// (SIGTERM) and a kill (SIGKILL) of the command's group. Its EOF is a kill.
const (
	controlStop = 's'
	controlKill = 'k'
)

// exitedFirst and signalledFirst are what the started pipe carries after its
// zero byte, as the command exits: whether it exited before any stop or kill
// reached it. A pipe that ends without either says nothing.
const (
	exitedFirst    = 'e'
	signalledFirst = 's'
)

// dirFlag names the command's directory, which the forwarder changes into for
// it, so a stalled mount holds the forwarder and never a fork of the Local Server.
const dirFlag = "--dir"

// forwarderArgs is the forwarder's command line, after the executable:
// initSubcommand, the control pipe's read end on controlFD and the started
// pipe's write end on startedFD, the directory dir unless it is empty, and the
// -- the command follows.
func forwarderArgs(dir string) []string {
	args := []string{initSubcommand, controlFlag, strconv.Itoa(controlFD), startedFlag, strconv.Itoa(startedFD)}
	if dir != "" {
		args = append(args, dirFlag, dir)
	}
	return append(args, "--")
}

// initArgs is outside-init's command line.
type initArgs struct {
	control, started int      // the pipes' descriptors
	dir              string   // the command's directory, empty for the forwarder's
	argv             []string // the command
}

// parseInitArgs reads --control <fd> --started <fd> [--dir <path>] --
// <argv…>; flag stops at the --, so argv is never read as flags.
func parseInitArgs(args []string) (initArgs, error) {
	var a initArgs
	fs := flag.NewFlagSet(initSubcommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.IntVar(&a.control, controlFlag[2:], -1, "")
	fs.IntVar(&a.started, startedFlag[2:], -1, "")
	fs.StringVar(&a.dir, dirFlag[2:], "", "")
	if err := fs.Parse(args); err != nil {
		return initArgs{}, err
	}
	a.argv = fs.Args()
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	switch {
	case !set[controlFlag[2:]] || !set[startedFlag[2:]]:
		return initArgs{}, errors.New("no --control and --started")
	case a.control < 3 || a.started < 3 || a.control == a.started:
		return initArgs{}, errors.New("no --control and --started above the standard streams and apart")
	case set[dirFlag[2:]] && !filepath.IsAbs(a.dir):
		return initArgs{}, errors.New("no absolute --dir")
	case len(a.argv) == 0:
		return initArgs{}, errors.New("no command")
	}
	return a, nil
}

// initMain is outside-init, given the arguments after the subcommand. It
// reads the control pipe before anything that can stall, so a stop or a kill
// is never lost, and starts the command in a process group of its own, which
// a holder leads. It writes one zero byte on the started pipe once the
// command has started, or the line saying why it could not, there alone: a
// full stderr nobody reads yet never holds it back. A started command's exit
// then writes exitedFirst or signalledFirst there. On macOS the command is
// its own responsible process for privacy permissions, and the forwarder
// stays Kubetail's (forkExecOutside). It answers the process's exit code.
func initMain(args []string) int {
	a, err := parseInitArgs(args)
	if err != nil {
		return fail(os.Stderr, initSubcommand, "bad arguments", err)
	}
	started := os.NewFile(uintptr(a.started), "started")
	// No outside-init prefix: the line is the starter's error.
	failed := func(what string, err error) int {
		fmt.Fprintf(started, "%s: %v\n", what, err)
		_ = started.Close()
		return initFailed
	}
	g := &outsideGroup{forkExec: forkExecOutside}
	if err := g.watch(a.control); err != nil {
		return failed("cannot read the control pipe", err) // coverage:ignore only a descriptor the starter left closed reaches it
	}
	if _, err := unix.FcntlInt(uintptr(a.started), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		return failed("cannot keep the started pipe", err) // coverage:ignore only a descriptor the starter left closed reaches it
	}
	dropStops()
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil { // coverage:ignore lowering the core size to zero never fails
		return failed("cannot set the core size", err)
	}
	// Here, not in the child: a directory on a stalled mount holds the
	// forwarder, which a kill ends at once, and never a started child.
	if a.dir != "" {
		if err := os.Chdir(a.dir); err != nil {
			return failed("cannot start "+a.argv[0], err)
		}
	}
	path, err := exec.LookPath(a.argv[0])
	if err != nil {
		return failed("cannot start "+a.argv[0], err)
	}
	code := g.run(path, a.argv, started, failed)
	if g.status.Signaled() && g.status.Signal() == syscall.SIGKILL {
		// Killed as the command was, so its starter tells a kill from an
		// exit of 137. macOS can return from the kill before it lands, and an
		// exit would then win.
		// coverage:ignore-start a forwarder dies here, before it writes its coverage
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		for {
			time.Sleep(time.Minute)
		}
		// coverage:ignore-stop
	}
	return code
}

// outsideGroup is a command outside the sandbox, in a process group of its
// own, which the forwarder signals by its id. The id is the holder's pid, so
// it names no other group until the holder is reaped: the forwarder signals
// it only while pgid is set, under mu, and reaps the holder last, after
// killing what the command left there.
type outsideGroup struct {
	mu        sync.Mutex
	pgid      int                // the holder's pid, 0 before the command starts and once reaped
	pid       int                // the command's, set with pgid
	starting  bool               // the fork and exec are under way
	reaped    bool               // set with pgid back to 0
	stopped   bool               // a stop came before the command started
	killed    bool               // a kill came as the command started
	signalled bool               // a stop or a kill was taken while the command ran
	status    syscall.WaitStatus // the reaped command's

	forkExec func(string, []string, *syscall.ProcAttr) (int, error) // forkExecOutside
}

// watch reads the control pipe on fd until it ends, which is a kill: the
// Local Server's end closes when the Local Server ends, however it ends.
func (g *outsideGroup) watch(fd int) error {
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		return err // coverage:ignore only a descriptor the starter left closed reaches it
	}
	f := os.NewFile(uintptr(fd), "control")
	go func() {
		b := make([]byte, 1)
		for {
			if _, err := f.Read(b); err != nil {
				// coverage:ignore-start a forwarder its control pipe ends dies by its own kill, before it writes its coverage
				g.kill()
				return
				// coverage:ignore-stop
			}
			switch b[0] {
			case controlStop:
				g.stop()
			case controlKill:
				g.kill()
			}
		}
	}()
	return nil
}

// stop sends SIGTERM to the command's group, or to the command as it starts.
func (g *outsideGroup) stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.signalled = g.signalled || g.running()
	if g.pgid != 0 {
		_ = syscall.Kill(-g.pgid, syscall.SIGTERM)
	} else {
		g.stopped = true
	}
}

// kill sends SIGKILL to the command's group. Before the fork it exits at
// once, under mu so no fork follows it: a change into a directory on a stalled
// mount ends with the forwarder. During the fork and exec it is kept until
// the command's pid is known: the command can run before forkExec returns.
func (g *outsideGroup) kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.signalled = g.signalled || g.running()
	switch {
	case g.pgid != 0:
		_ = syscall.Kill(-g.pgid, syscall.SIGKILL)
	case g.starting:
		g.killed = true
	case !g.reaped:
		os.Exit(initFailed)
	}
}

// running reports whether the command has started and not yet exited; under
// mu. It asks the kernel, since run learns of the exit only once waitExited
// returns. A stop or a kill taken before the start is judged once the
// command's pid is known. The command can still exit on its own between this
// answer and the signal.
func (g *outsideGroup) running() bool {
	return g.pgid != 0 && !exited(g.pid)
}

// run starts the holder and the command in its group, tells started, waits
// for the command to exit, tells started whether a stop or a kill came first,
// kills the group, then reaps the command and the holder, keeps the command's
// status and answers how it ended.
//
// The holder, /bin/sh reading a pipe that never carries anything, leads the
// group so the command does not: on macOS an interactive shell that leads its
// group turns job control on and moves each job it starts to a group of its
// own, out of the kill's reach. The group's id is the holder's pid, which
// names no other group until the holder is reaped, last.
func (g *outsideGroup) run(path string, argv []string, started *os.File, failed func(string, error) int) int {
	// Pdeathsig follows the thread that forks; this one ends with the process.
	runtime.LockOSThread()
	g.mu.Lock()
	g.starting = true
	g.mu.Unlock()
	holder, hold, err := g.startHolder()
	if err != nil { // coverage:ignore only a failed fork, or a system with no /bin/sh, reaches it
		g.mu.Lock()
		g.starting = false
		g.mu.Unlock()
		return failed("cannot start "+argv[0], err)
	}
	defer hold.Close()
	pid, err := g.forkExec(path, argv, &syscall.ProcAttr{Env: os.Environ(), Files: []uintptr{0, 1, 2}, Sys: outsideAttr(holder)})
	g.mu.Lock()
	g.starting = false
	if err != nil {
		g.mu.Unlock()
		_ = syscall.Kill(holder, syscall.SIGKILL)
		_, _ = reap(holder)
		return failed("cannot start "+argv[0], err)
	}
	g.pgid, g.pid = holder, pid
	if g.killed || g.stopped {
		g.signalled = g.running()
	}
	switch {
	case g.killed:
		_ = syscall.Kill(-holder, syscall.SIGKILL)
	case g.stopped:
		_ = syscall.Kill(-holder, syscall.SIGTERM)
	}
	g.mu.Unlock()
	_, _ = started.Write([]byte{0})
	if err := awaitExited(pid); err != nil { // coverage:ignore only a pid that is not this process's child reaches it
		return fail(os.Stderr, initSubcommand, "cannot wait for the child", err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	exit := byte(exitedFirst)
	if g.signalled {
		exit = signalledFirst
	}
	_, _ = started.Write([]byte{exit})
	_ = started.Close()
	_ = syscall.Kill(-holder, syscall.SIGKILL)
	g.pgid, g.reaped = 0, true
	ws, err := reap(pid)
	if err != nil { // coverage:ignore only a pid that is not this process's child reaches it
		return fail(os.Stderr, initSubcommand, "cannot wait for the child", err)
	}
	_, _ = reap(holder)
	g.status = ws
	return codeOf(ws)
}

// startHolder starts the holder as the leader of a group of its own and
// answers its pid and the pipe's write end, whose close ends it.
func (g *outsideGroup) startHolder() (int, *os.File, error) {
	r, w, err := os.Pipe()
	if err != nil { // coverage:ignore only a failed pipe(2) reaches it
		return 0, nil, err
	}
	defer r.Close()
	// Not the forwarder's stdout or stderr, the command's output, which the
	// holder would hold open.
	null, err := os.Open(os.DevNull)
	if err != nil { // coverage:ignore only a system with no /dev/null reaches it
		_ = w.Close()
		return 0, nil, err
	}
	defer null.Close()
	pid, err := g.forkExec("/bin/sh", []string{"sh"}, &syscall.ProcAttr{Files: []uintptr{r.Fd(), null.Fd(), null.Fd()}, Sys: outsideAttr(0)})
	if err != nil { // coverage:ignore only a failed fork, or a system with no /bin/sh, reaches it
		_ = w.Close()
		return 0, nil, err
	}
	return pid, w, nil
}

// awaitExited is waitExited, retried through EINTR.
func awaitExited(pid int) error {
	for {
		err := waitExited(pid)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// reap waits for pid to end and answers its status.
func reap(pid int) (syscall.WaitStatus, error) {
	for {
		var ws syscall.WaitStatus
		_, err := syscall.Wait4(pid, &ws, 0, nil)
		if !errors.Is(err, syscall.EINTR) {
			return ws, err
		}
	}
}

// dropStops catches and drops SIGTERM, SIGINT and SIGHUP, which reach the
// forwarder through the Local Server's process group. Caught, never ignored: an
// ignored signal stays ignored across exec. A caught one is reset to its
// default in the command.
func dropStops() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
}

// codeOf is how a process ended as a shell reports it: 128 plus the signal
// that killed it, else its exit status.
func codeOf(ws syscall.WaitStatus) int {
	if ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ws.ExitStatus()
}

// fail writes the subcommand's one line on stderr and answers initFailed.
func fail(stderr io.Writer, command, what string, err error) int {
	fmt.Fprintf(stderr, "%s: %s: %v\n", command, what, err)
	return initFailed
}
