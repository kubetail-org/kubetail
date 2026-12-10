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
	"syscall"

	"golang.org/x/sys/unix"
)

// forwarderTasks is how many tasks a run's process limit holds for the
// forwarder: the kernel counts each of its threads, and with one P its
// runtime keeps them to a handful (TestTheForwarderStaysUnderItsTasks).
const forwarderTasks = 32

// guardMemory makes the forwarder non-dumpable, so nothing under the filter
// can read or write its memory through /proc/<pid>/mem or ptrace: the shell
// has no capability in bwrap's user namespace to override that.
func guardMemory() error { // coverage:ignore only the sandbox's PID 1 calls this, and it writes no coverage
	return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
}

// waitExited returns once the child pid has exited, leaving it unreaped.
func waitExited(pid int) error {
	var info unix.Siginfo
	return unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
}

// outsideAttr starts a process outside the sandbox in group pgid, or as the
// leader of a group of its own for 0, killed if the forwarder dies first.
func outsideAttr(pgid int) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pgid: pgid, Pdeathsig: syscall.SIGKILL}
}
