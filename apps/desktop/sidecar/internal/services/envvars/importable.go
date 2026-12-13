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

package envvars

import (
	"cmp"
	"slices"
	"unicode/utf8"
)

// importable is what of the shell's env may be offered for every cluster's
// sandboxed commands, by name: what Check passes for the sandbox, is UTF-8 and
// names no variable held. A value that looks like a credential is offered too:
// the user decides what a command may have. A value that is not UTF-8 would
// reach the webview as other text than the one stored. Never nil.
func importable(env map[string]string, held []Var) []Var {
	out := []Var{}
	for name, value := range env {
		_, taken := named(held, name)
		if taken || !utf8.ValidString(value) || Check(name, value, Sandbox) != nil {
			continue
		}
		out = append(out, Var{Name: name, Value: value, Target: Sandbox})
	}
	slices.SortFunc(out, func(a, b Var) int { return cmp.Compare(a.Name, b.Name) })
	return out
}
