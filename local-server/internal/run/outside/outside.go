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

// Package outside starts a process outside the sandbox: the user's own
// programs (the login shell, az, gh, gcloud, a credential_process) and the
// Bash tool's commands that run outside it. Every such start goes through
// Command, so each ends with Local-Server however Local-Server dies: on Unix
// through Command's forwarder, on Windows through the Job Object Local-Server
// joins at start (JoinJobObject), which every process it starts inherits. A
// process inside the sandbox starts through sandbox.Sandbox.Command instead.
package outside

import "runtime"

// initSubcommand is the subcommand that makes this executable the forwarder
// of a command outside the sandbox.
const initSubcommand = "outside-init"

// initFailed is the forwarder's own failure. A command can exit 125 itself,
// so the forwarder's line is what tells the two apart.
const initFailed = 125

// Main runs this executable as the forwarder of a command outside the
// sandbox when its first argument is outside-init, or as the program it
// starts disclaimed for outside-disclaim, and answers the exit code.
// ok is false for any other command line, which is the caller's own. Every
// binary that starts a command through Command calls it first: Local-Server,
// and each test binary whose tests do.
func Main(argv []string) (code int, ok bool) {
	if len(argv) < 2 {
		return 0, false
	}
	switch argv[1] {
	case initSubcommand:
		// The forwarder only waits: it needs no parallelism.
		runtime.GOMAXPROCS(1)
		return initMain(argv[2:]), true
	case disclaimSubcommand:
		return disclaimMain(argv[2:]), true // coverage:ignore runs only in a process the exec replaces, which writes no coverage
	}
	return 0, false
}
