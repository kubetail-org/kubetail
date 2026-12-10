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
	"strconv"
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

// disclaimEnvPrefix carries the program's own variables past
// disclaimSubcommand, inert: the subcommand is the sidecar, still charged to
// Kubetail, and a variable such as DYLD_INSERT_LIBRARIES or PATH would act on
// it. The subcommand looks the program up on its own PATH, as client-go does
// for an exec plugin, then gives the program each variable under its name.
const disclaimEnvPrefix = "KUBETAIL_DISCLAIM_ENV_"

// disclaimStartedFlag names a descriptor the subcommand's starter reads to
// learn whether the program started without waiting for it to end: the spawn
// closes it, and a failure writes its line there first.
const disclaimStartedFlag = "--started"

// disclaimMain is disclaimSubcommand on its arguments: [--started <fd>], --
// and the program's argv.
func disclaimMain(args []string) int {
	started := -1
	if len(args) >= 2 && args[0] == disclaimStartedFlag {
		fd, err := strconv.Atoi(args[1])
		if err != nil || fd < 3 {
			return disclaimFailed(started, "bad arguments", fmt.Errorf("no %s above the standard streams", disclaimStartedFlag))
		}
		started, args = fd, args[2:]
	}
	if len(args) < 2 || args[0] != "--" {
		return disclaimFailed(started, "bad arguments", errors.New("no -- and command"))
	}
	argv := args[1:]
	path, err := exec.LookPath(argv[0])
	if err == nil {
		err = execDisclaimed(path, argv, disclaimEnv(os.Environ()))
	}
	return disclaimFailed(started, "cannot start "+argv[0], err)
}

// disclaimFailed writes the subcommand's one line on stderr, which its
// starter reads as the program's, and on started unless it is -1, and
// answers initFailed.
func disclaimFailed(started int, what string, err error) int {
	line := fmt.Sprintf("%s: %s: %v\n", disclaimSubcommand, what, err)
	fmt.Fprint(os.Stderr, line)
	if started != -1 {
		f := os.NewFile(uintptr(started), "started")
		_, _ = f.WriteString(line)
		_ = f.Close()
	}
	return initFailed
}

// disclaimEnv is environ with each variable disclaimEnvPrefix carries under
// its own name, in place of any the environment holds.
func disclaimEnv(environ []string) []string {
	var env, carried []string
	for _, kv := range environ {
		if v, found := strings.CutPrefix(kv, disclaimEnvPrefix); found {
			carried = append(carried, v)
		} else {
			env = append(env, kv)
		}
	}
	for _, kv := range carried {
		name, _, _ := strings.Cut(kv, "=")
		env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, name+"=") })
		env = append(env, kv)
	}
	return env
}
