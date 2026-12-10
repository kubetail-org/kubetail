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

import "syscall"

// forwarderTasks is how many processes a run's process limit holds for the
// forwarder: itself, since macOS counts processes, never threads.
const forwarderTasks = 1

// guardMemory has nothing to do: the forwarder is never a PID namespace's
// first process on macOS.
func guardMemory() error { return nil }

// outsideAttr starts a process outside the sandbox in group pgid, or as the
// leader of a group of its own for 0. macOS has no Pdeathsig.
func outsideAttr(pgid int) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
}
