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

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// initOutside is sandbox-init for a command outside the sandbox
// (OutsideArgs). It reads the control pipe before anything that can stall, so
// a stop or a kill is never lost, and starts the command in a process group
// of its own, which a holder leads. It writes one zero byte on the started
// pipe once the command has started, or the line saying why it could not,
// there alone: a full stderr nobody reads yet never holds it back.
func initOutside(a initArgs) int {
	started := os.NewFile(uintptr(a.started), "started")
	// No sandbox-init prefix: the line is the starter's error, and a command
	// outside the sandbox has no sandbox to blame.
	failed := func(what string, err error) int {
		fmt.Fprintf(started, "%s: %v\n", what, err)
		_ = started.Close()
		return InitFailed
	}
	g := &outsideGroup{forkExec: syscall.ForkExec}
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
	mu       sync.Mutex
	pgid     int                // the holder's pid, 0 before the command starts and once reaped
	starting bool               // the fork and exec are under way
	reaped   bool               // set with pgid back to 0
	stopped  bool               // a stop came before the command started
	killed   bool               // a kill came as the command started
	status   syscall.WaitStatus // the reaped command's

	forkExec func(string, []string, *syscall.ProcAttr) (int, error) // syscall.ForkExec
}

// watch reads the control pipe on fd until it ends, which is a kill: the
// sidecar's end closes when the sidecar ends, however it ends.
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
			case ControlStop:
				g.stop()
			case ControlKill:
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
	if g.pgid != 0 {
		_ = syscall.Kill(-g.pgid, syscall.SIGTERM)
	} else {
		g.stopped = true
	}
}

// kill sends SIGKILL to the command's group. Before the fork it exits at
// once, under mu so no fork follows it: a change into a directory on a stalled
// mount ends with the forwarder. During the fork and exec it is kept until
// the command's pid is known: the command can run before ForkExec returns.
func (g *outsideGroup) kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.pgid != 0:
		_ = syscall.Kill(-g.pgid, syscall.SIGKILL)
	case g.starting:
		g.killed = true
	case !g.reaped:
		os.Exit(InitFailed)
	}
}

// run starts the holder and the command in its group, tells started, waits
// for the command to exit, kills the group, then reaps the command and the
// holder, keeps the command's status and answers how it ended.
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
	g.pgid = holder
	switch {
	case g.killed:
		_ = syscall.Kill(-holder, syscall.SIGKILL)
	case g.stopped:
		_ = syscall.Kill(-holder, syscall.SIGTERM)
	}
	g.mu.Unlock()
	_, _ = started.Write([]byte{0})
	_ = started.Close()
	for {
		err := waitExited(pid)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EINTR) { // coverage:ignore only a pid that is not this process's child reaches it
			return fail(os.Stderr, initSubcommand, "cannot wait for the child", err)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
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
