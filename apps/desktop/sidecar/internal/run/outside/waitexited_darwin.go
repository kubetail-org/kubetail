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

//go:build darwin && cgo

package outside

// #include <sys/wait.h>
import "C"

// waitExited returns once the child pid has exited, leaving it unreaped.
func waitExited(pid int) error {
	var info C.siginfo_t
	if r, err := C.waitid(C.P_PID, C.id_t(pid), &info, C.WEXITED|C.WNOWAIT); r != 0 {
		return err // coverage:ignore waitid fails only for a pid that is not an unreaped child
	}
	return nil
}

// exited reports whether the child pid has exited, leaving it unreaped.
func exited(pid int) bool {
	var info C.siginfo_t
	r, _ := C.waitid(C.P_PID, C.id_t(pid), &info, C.WEXITED|C.WNOWAIT|C.WNOHANG)
	return r == 0 && info.si_signo == C.SIGCHLD
}
