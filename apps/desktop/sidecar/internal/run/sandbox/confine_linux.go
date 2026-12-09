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

package sandbox

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// confineMain is sandbox-confine, given the arguments after the subcommand: it
// installs the filter, sets the run's limits and execs the command under
// both, so they hold the command and everything it starts. It answers only if
// it cannot.
func confineMain(args []string) int {
	a, err := parseConfineArgs(args)
	if err != nil {
		return fail(os.Stderr, confineSubcommand, "bad arguments", err)
	}
	path, err := exec.LookPath(a.argv[0])
	if err != nil {
		return fail(os.Stderr, confineSubcommand, "cannot start "+a.argv[0], err)
	}
	// no_new_privs holds for the calling thread alone, and seccomp refuses a
	// thread without it; the exec below runs on this one.
	// coverage:ignore-start only sandbox-confine runs this, in a child that writes no coverage
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fail(os.Stderr, confineSubcommand, "cannot set no_new_privs", err)
	}
	if err := install(filter()); err != nil {
		return fail(os.Stderr, confineSubcommand, "cannot install the filter", err)
	}
	if err := setTimeAndFiles(a); err != nil {
		return fail(os.Stderr, confineSubcommand, "cannot set limits", err)
	}
	if a.memory > 0 || a.processes > 0 {
		return execLimited(path, a)
	}
	err = unix.Exec(path, a.argv, os.Environ())
	return fail(os.Stderr, confineSubcommand, "cannot start "+a.argv[0], err)
	// coverage:ignore-stop
}

// execLimited execs path under a's process and memory limits. Past the
// address-space limit an allocation is a runtime crash, so everything the
// exec needs, its failure line included, is built first, the collector is
// off, and nothing from the last limit to the exit allocates. It answers only
// if it cannot set the limits.
func execLimited(path string, a confineArgs) int { // coverage:ignore only sandbox-confine runs this, in a child that writes no coverage
	debug.SetGCPercent(-1)
	pathp, err1 := syscall.BytePtrFromString(path)
	argvp, err2 := syscall.SlicePtrFromStrings(a.argv)
	envp, err3 := syscall.SlicePtrFromStrings(os.Environ())
	if err := errors.Join(err1, err2, err3); err != nil {
		return fail(os.Stderr, confineSubcommand, "cannot start "+a.argv[0], err)
	}
	prefix := "sandbox-confine: cannot start " + a.argv[0] + ": errno "
	line := append(make([]byte, 0, len(prefix)+24), prefix...)

	if a.processes > 0 {
		if err := setClamped(unix.RLIMIT_NPROC, a.processes, 0); err != nil {
			return fail(os.Stderr, confineSubcommand, "cannot set limits", err)
		}
	}
	if a.memory > 0 {
		as, err := clamped(unix.RLIMIT_AS, a.memory, 0)
		if err != nil {
			return fail(os.Stderr, confineSubcommand, "cannot set limits", err)
		}
		// The scheduler allocates when it starts a thread, which it can do on
		// preempting this goroutine, or to look for work for an idle
		// processor. With one processor there is no idle one, and the yield
		// restarts the time slice and leaves an idle thread for a preemption
		// to reuse; the raw syscall is not one the scheduler sees.
		runtime.GOMAXPROCS(1)
		runtime.Gosched()
		if _, _, errno := unix.RawSyscall6(unix.SYS_PRLIMIT64, 0, unix.RLIMIT_AS, uintptr(unsafe.Pointer(&as)), 0, 0, 0); errno != 0 {
			return fail(os.Stderr, confineSubcommand, "cannot set limits", errno)
		}
	}
	_, _, errno := unix.RawSyscall(unix.SYS_EXECVE,
		uintptr(unsafe.Pointer(pathp)), uintptr(unsafe.Pointer(&argvp[0])), uintptr(unsafe.Pointer(&envp[0])))
	line = strconv.AppendUint(line, uint64(errno), 10)
	line = append(line, '\n')
	_, _, _ = unix.RawSyscall(unix.SYS_WRITE, 2, uintptr(unsafe.Pointer(&line[0])), uintptr(len(line)))
	_, _, _ = unix.RawSyscall(unix.SYS_EXIT_GROUP, initFailed, 0, 0)
	return initFailed
}
