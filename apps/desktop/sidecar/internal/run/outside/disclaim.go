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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// disclaimSubcommand replaces the sidecar with a program that macOS charges to
// itself rather than to Kubetail for privacy permissions (TCC), keeping the
// pid, the descriptors, the environment and the directory: a start the
// sidecar does not make itself, a kubeconfig's exec plugin, which client-go
// starts, runs through it. Its whole work is the spawn: it reads no config and
// logs nothing of its arguments.
const disclaimSubcommand = "outside-disclaim"

// disclaimArgs is the sidecar's command line, after the executable, that
// runs name with args through disclaimSubcommand. name is looked up as exec
// would, against the PATH the subcommand is given.
func disclaimArgs(name string, args []string) []string {
	return append([]string{disclaimSubcommand, "--", name}, args...)
}

// disclaimPathEnv carries the program's own PATH past disclaimSubcommand,
// which looks the program up on its PATH and then gives the program this one.
// A caller that started the program itself would look it up on its own PATH
// and give it another, as client-go does for an exec plugin whose env sets
// PATH.
const disclaimPathEnv = "KUBETAIL_DISCLAIM_PATH"

// disclaimMain is disclaimSubcommand on its arguments: -- and the program's
// argv.
func disclaimMain(args []string) int {
	if len(args) < 2 || args[0] != "--" {
		return disclaimFailed("bad arguments", errors.New("no -- and command"))
	}
	argv := args[1:]
	path, err := exec.LookPath(argv[0])
	if err == nil {
		err = execDisclaimed(path, argv, disclaimEnv(os.Environ()))
	}
	return disclaimFailed("cannot start "+argv[0], err)
}

// disclaimFailed writes the subcommand's one line on stderr, which its
// starter reads as the program's, and answers initFailed.
func disclaimFailed(what string, err error) int {
	fmt.Fprintf(os.Stderr, "%s: %s: %v\n", disclaimSubcommand, what, err)
	return initFailed
}

// disclaimEnv is environ with disclaimPathEnv, where set, as PATH in its place.
func disclaimEnv(environ []string) []string {
	path, ok := "", false
	env := make([]string, 0, len(environ))
	for _, kv := range environ {
		if v, found := strings.CutPrefix(kv, disclaimPathEnv+"="); found {
			path, ok = v, true
			continue
		}
		env = append(env, kv)
	}
	if !ok {
		return env
	}
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "PATH=") })
	return append(env, "PATH="+path)
}
