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

package outside

import (
	"context"
	"fmt"
	"os"
	"os/exec"
)

// Cmd is a command outside the sandbox. Windows has no forwarder: a command
// ends with Local-Server through the Job Object Local-Server joined at start
// (JoinJobObject), and a Bash command also ends through a Job Object of its
// own (tools/bash).
type Cmd struct {
	*exec.Cmd
}

// Command is exec.CommandContext's command for name with args in dir, ""
// for Local-Server's own, or the error looking name up.
func Command(ctx context.Context, dir, name string, args ...string) (*Cmd, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	cmd.Dir = dir
	return &Cmd{Cmd: cmd}, nil
}

// initMain refuses: Windows starts no forwarder.
func initMain([]string) int {
	fmt.Fprintf(os.Stderr, "%s: Windows has no forwarder\n", initSubcommand)
	return initFailed
}
