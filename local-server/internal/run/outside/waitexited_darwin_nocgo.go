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

//go:build darwin && !cgo

package outside

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// pPID is <sys/wait.h>'s P_PID, waitid's idtype for one process.
const pPID = 1

// waitExited returns once the child pid has exited, leaving it unreaped. The
// released macOS Local Server is built with cgo and calls libSystem's waitid
// (waitexited_darwin.go); this build without cgo makes the system call.
func waitExited(pid int) error {
	var info [128]byte // a siginfo_t, 104 bytes on macOS, never read
	//lint:ignore SA1019 a build without cgo has no libSystem waitid to call, and no release is one (scripts/build-server.go).
	_, _, errno := unix.Syscall6(unix.SYS_WAITID, pPID, uintptr(pid), uintptr(unsafe.Pointer(&info[0])), unix.WEXITED|unix.WNOWAIT, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// exited reports whether the child pid has exited, leaving it unreaped.
func exited(pid int) bool {
	var info [128]byte // a siginfo_t, whose first field is si_signo
	//lint:ignore SA1019 a build without cgo has no libSystem waitid to call, and no release is one (scripts/build-server.go).
	_, _, errno := unix.Syscall6(unix.SYS_WAITID, pPID, uintptr(pid), uintptr(unsafe.Pointer(&info[0])), unix.WEXITED|unix.WNOWAIT|unix.WNOHANG, 0, 0)
	return errno == 0 && *(*int32)(unsafe.Pointer(&info[0])) == int32(unix.SIGCHLD)
}
