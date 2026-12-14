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

// disclaimSubcommand replaces the Local Server with a program that macOS charges to
// itself rather than to Kubetail for privacy permissions (TCC), keeping the
// pid, the descriptors and the directory: a kubeconfig's exec plugin, which
// client-go starts, runs through it. Its whole work is the spawn: it reads no
// config and logs nothing of its arguments.
const disclaimSubcommand = "outside-disclaim"

// carrierPrefix is what this Local Server carries a program's own variables
// under, past disclaimSubcommand, inert: the subcommand is the Local Server, still
// charged to Kubetail, and a variable such as DYLD_INSERT_LIBRARIES or PATH
// would act on it. Random, so no variable the Local Server inherits or a
// kubeconfig names is one, and one per process, so client-go, which keys its
// exec authenticators on the config, keeps a plugin's cached credential.
var carrierPrefix = sync.OnceValue(newCarrierPrefix)

// newCarrierPrefix is a carrier prefix none drawn before is.
func newCarrierPrefix() string { return carrierPrefixStart + rand.Text() + "_" }

// carrierPrefixStart is how every carrierPrefix starts.
const carrierPrefixStart = "KUBETAIL_DISCLAIM_"

// execInfoEnv is the variable client-go describes each plugin run in, set
// after the plugin's env: never one the subcommand restores.
const execInfoEnv = "KUBERNETES_EXEC_INFO"

// disclaimArgs is the Local Server's command line, after the executable, that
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

// disclaimMain is disclaimSubcommand on its arguments.
func disclaimMain(args []string) int {
	prefix, argv, err := parseDisclaimArgs(args)
	if err != nil {
		return disclaimFailed("bad arguments", err)
	}
	path, err := exec.LookPath(argv[0])
	if err == nil {
		err = execDisclaimed(path, argv, disclaimEnv(os.Environ(), prefix))
	}
	return disclaimFailed("cannot start "+argv[0], err)
}

// parseDisclaimArgs reads disclaimSubcommand's arguments: [--carried
// <prefix>], -- and the program's argv. It refuses a prefix that is not one
// carrierPrefix could be, which could carry variables no wrap set.
func parseDisclaimArgs(args []string) (prefix string, argv []string, err error) {
	if len(args) >= 2 && args[0] == "--carried" {
		prefix, args = args[1], args[2:]
		random, ok := strings.CutPrefix(prefix, carrierPrefixStart)
		if !ok || len(random) < 2 || !strings.HasSuffix(random, "_") {
			return "", nil, fmt.Errorf("%q is not a carrier prefix", prefix)
		}
	}
	if len(args) < 2 || args[0] != "--" {
		return "", nil, errors.New("no -- and command")
	}
	return prefix, args[1:], nil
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
		name := envName(kv)
		if name == "" || name == execInfoEnv {
			continue
		}
		env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, name+"=") })
		env = append(env, kv)
	}
	return env
}

// envName is kv's variable name as os/exec reads it: up to the first =, but
// for a single leading one, which is part of the name.
func envName(kv string) string {
	name, _, _ := strings.Cut(kv, "=")
	if name == "" && kv != "" {
		rest, _, _ := strings.Cut(kv[1:], "=")
		name = "=" + rest
	}
	return name
}
