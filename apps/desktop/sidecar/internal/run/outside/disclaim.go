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
// pid, the descriptors and the directory: a kubeconfig's exec plugin, which
// client-go starts, runs through it. Its whole work is the spawn: it reads no
// config and logs nothing of its arguments.
const disclaimSubcommand = "outside-disclaim"

// disclaimEnvPrefix carries the program's own variables past
// disclaimSubcommand, inert: the subcommand is the sidecar, still charged to
// Kubetail, and a variable such as DYLD_INSERT_LIBRARIES or PATH would act on
// it. The subcommand looks the program up on its own PATH, as client-go does
// for an exec plugin, then gives the program each variable its --env names.
const disclaimEnvPrefix = "KUBETAIL_DISCLAIM_ENV_"

// execInfoEnv is the variable client-go describes each plugin run in, set
// after the plugin's env: never one the subcommand restores.
const execInfoEnv = "KUBERNETES_EXEC_INFO"

// disclaimArgs is the sidecar's command line, after the executable, that
// runs name with args through disclaimSubcommand, with each of carried, held
// under disclaimEnvPrefix, restored under its own name. name is looked up as
// exec would, against the PATH the subcommand is given.
func disclaimArgs(name string, args, carried []string) []string {
	cl := []string{disclaimSubcommand}
	for _, v := range carried {
		cl = append(cl, "--env", v)
	}
	return append(append(cl, "--", name), args...)
}

// checkCarried refuses a name the subcommand cannot restore as itself: one
// with = would become another variable, and KUBERNETES_EXEC_INFO is
// client-go's for each run.
func checkCarried(name string) error {
	if name == "" || strings.Contains(name, "=") || name == execInfoEnv {
		return fmt.Errorf("%q is not a variable an exec plugin may set", name)
	}
	return nil
}

// disclaimMain is disclaimSubcommand on its arguments: --env <name> for each
// carried variable, -- and the program's argv.
func disclaimMain(args []string) int {
	var carried []string
	for len(args) >= 2 && args[0] == "--env" {
		if err := checkCarried(args[1]); err != nil {
			return disclaimFailed("bad arguments", err)
		}
		carried, args = append(carried, args[1]), args[2:]
	}
	if len(args) < 2 || args[0] != "--" {
		return disclaimFailed("bad arguments", errors.New("no -- and command"))
	}
	argv := args[1:]
	path, err := exec.LookPath(argv[0])
	if err == nil {
		err = execDisclaimed(path, argv, disclaimEnv(os.Environ(), carried))
	}
	return disclaimFailed("cannot start "+argv[0], err)
}

// disclaimFailed writes the subcommand's one line on stderr, which its
// starter reads as the program's, and answers initFailed.
func disclaimFailed(what string, err error) int {
	fmt.Fprintf(os.Stderr, "%s: %s: %v\n", disclaimSubcommand, what, err)
	return initFailed
}

// disclaimEnv is environ without any variable under disclaimEnvPrefix, and
// with each of carried that one held, under its own name in place of any the
// environment holds. A variable carried by another starter, inherited, is
// dropped, never restored.
func disclaimEnv(environ, carried []string) []string {
	held := map[string]string{}
	var env []string
	for _, kv := range environ {
		if v, found := strings.CutPrefix(kv, disclaimEnvPrefix); found {
			name, value, _ := strings.Cut(v, "=")
			held[name] = value
		} else {
			env = append(env, kv)
		}
	}
	for _, name := range carried {
		value, ok := held[name]
		if !ok {
			continue
		}
		env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
		env = append(env, name+"="+value)
	}
	return env
}
