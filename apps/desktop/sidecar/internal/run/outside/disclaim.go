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
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
)

// disclaimSubcommand replaces the sidecar with a program that macOS charges to
// itself rather than to Kubetail for privacy permissions (TCC), keeping the
// pid, the descriptors and the directory: a kubeconfig's exec plugin, which
// client-go starts, runs through it. Its whole work is the spawn: it reads no
// config and logs nothing of its arguments.
const disclaimSubcommand = "outside-disclaim"

// carrierPrefix is what this sidecar carries a program's own variables
// under, past disclaimSubcommand, inert: the subcommand is the sidecar, still
// charged to Kubetail, and a variable such as DYLD_INSERT_LIBRARIES or PATH
// would act on it. Random, so no variable the sidecar inherits or a
// kubeconfig names is one, and one per process, so client-go, which keys its
// exec authenticators on the config, keeps a plugin's cached credential.
var carrierPrefix = sync.OnceValue(func() string { return "KUBETAIL_DISCLAIM_" + rand.Text() + "_" })

// carrierPrefixStart is how every carrierPrefix starts.
const carrierPrefixStart = "KUBETAIL_DISCLAIM_"

// execInfoEnv is the variable client-go describes each plugin run in, set
// after the plugin's env: never one the subcommand restores.
const execInfoEnv = "KUBERNETES_EXEC_INFO"

// disclaimArgs is the sidecar's command line, after the executable, that
// runs name with args through disclaimSubcommand, with each variable held
// under prefix, if not empty, restored under its own name. name is looked up
// as exec would, against the PATH the subcommand is given.
func disclaimArgs(name string, args []string, prefix string) []string {
	cl := []string{disclaimSubcommand}
	if prefix != "" {
		cl = append(cl, "--carried", prefix)
	}
	return append(append(cl, "--", name), args...)
}

// disclaimMain is disclaimSubcommand on its arguments: [--carried <prefix>],
// -- and the program's argv.
func disclaimMain(args []string) int {
	prefix := ""
	if len(args) >= 2 && args[0] == "--carried" {
		prefix, args = args[1], args[2:]
		if !strings.HasPrefix(prefix, carrierPrefixStart) || !strings.HasSuffix(prefix, "_") || len(prefix) <= len(carrierPrefixStart)+1 {
			return disclaimFailed("bad arguments", fmt.Errorf("%q is not a carrier prefix", prefix))
		}
	}
	if len(args) < 2 || args[0] != "--" {
		return disclaimFailed("bad arguments", errors.New("no -- and command"))
	}
	argv := args[1:]
	path, err := exec.LookPath(argv[0])
	if err == nil {
		err = execDisclaimed(path, argv, disclaimEnv(os.Environ(), prefix))
	}
	return disclaimFailed("cannot start "+argv[0], err)
}

// disclaimFailed writes the subcommand's one line on stderr, which its
// starter reads as the program's, and answers initFailed.
func disclaimFailed(what string, err error) int {
	fmt.Fprintf(os.Stderr, "%s: %s: %v\n", disclaimSubcommand, what, err)
	return initFailed
}

// disclaimEnv is environ with each variable held under prefix restored
// under its own name, in place of any the environment holds, as client-go
// would have set it. Every other variable passes as it is. KUBERNETES_EXEC_INFO
// stays client-go's, set for this run.
func disclaimEnv(environ []string, prefix string) []string {
	if prefix == "" {
		return environ
	}
	var env, carried []string
	for _, kv := range environ {
		if v, found := strings.CutPrefix(kv, prefix); found {
			carried = append(carried, v)
		} else {
			env = append(env, kv)
		}
	}
	for _, kv := range carried {
		name, _, _ := strings.Cut(kv, "=")
		if name == "" || name == execInfoEnv {
			continue
		}
		env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, name+"=") })
		env = append(env, kv)
	}
	return env
}
