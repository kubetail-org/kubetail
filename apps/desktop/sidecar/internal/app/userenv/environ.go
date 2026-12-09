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

//go:build unix

package userenv

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellexec"
)

// maxEnvironBytes caps Environ's stdout. A whole environment is larger than
// Resolve's answer, but past this we are reading something we do not understand.
const maxEnvironBytes = 256 << 10

// environCommand prints the whole environment between two markers, each entry
// ended by a NUL, so a value holding a newline cannot pass for another entry.
// The closing marker follows env only when env succeeds: an env that fails,
// one without -0 among them, leaves the read unfinished, never an empty
// environment.
var environCommand = `/usr/bin/printf '\000` + marker + `\000'; /usr/bin/env -0 && /usr/bin/printf '\000` + marker + `\000'`

// notTheUsers is what Environ leaves out: what scrubbedEnv handed the shell,
// then what a shell sets for itself.
var notTheUsers = slices.Concat(
	copiedEnv,
	[]string{"SHELL", "TERM", "DISABLE_AUTO_UPDATE", "PATH"},
	[]string{"PWD", "OLDPWD", "SHLVL", "_"},
)

// environThrough runs the login shell find answers once, through shells, and
// answers every variable it exports, but those it was handed (scrubbedEnv) and
// those a shell sets for itself. The deadline is ctx's.
func environThrough(ctx context.Context, shells *shellexec.Runner, find ShellLookup) (map[string]string, *Fault) {
	// Before the lookup, as resolveThrough checks it.
	if f := shells.CheckHome(); f != nil {
		return nil, f
	}
	shell, f := findShellOrTimeout(ctx, find)
	if f != nil {
		return nil, f
	}
	if filepath.Base(shell) == "nu" {
		return nil, fault(ReasonUnsupportedShell)
	}
	out, f := shells.Run(ctx, shellexec.Command{Shell: shell, Args: shellexec.InteractiveLogin(environCommand), Env: scrubbedEnv(shell, shells.Relocation()), Limit: maxEnvironBytes, Done: func(buf []byte, _ int) bool {
		_, ok := parseEnviron(buf)
		return ok
	}})
	if f != nil {
		return nil, f
	}
	env, _ := parseEnviron(out)
	for _, name := range notTheUsers {
		delete(env, name)
	}
	return env, nil
}

// parseEnviron reads the entries between the two markers. It reports false
// while the closing marker has not arrived, and for an entry with no `=`,
// which env never prints. The marker cannot occur inside the entries: it
// would need an entry spelled as the marker, which holds no `=`.
func parseEnviron(out []byte) (map[string]string, bool) {
	spans, ok := cut(out, 1)
	if !ok {
		return nil, false
	}
	env := map[string]string{}
	for entry := range bytes.SplitSeq(spans[0], []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		name, value, ok := bytes.Cut(entry, []byte("="))
		if !ok {
			return nil, false
		}
		env[string(name)] = string(value)
	}
	return env, true
}
