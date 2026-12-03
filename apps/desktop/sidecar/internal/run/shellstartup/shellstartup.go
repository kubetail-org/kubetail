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

// Package shellstartup names the files and folders each shell reads as it
// starts. The sandbox lets the login shell read them, and no folder grant
// write them, since the host runs them too.
package shellstartup

import (
	"cmp"
	"path/filepath"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// List is files and folders that shells read as they start. A path starting
// with ~/ is under the user's home. A path is read only as what its list
// names it: a file must be a regular file, so a folder in a file's place is
// never read whole. With Var, Files and Folders are names under the folder
// Var holds, else under Default.
type List struct {
	Shells  []string // the shells' base names; none is every shell
	Var     string   // a RelocatingVars name, or none
	Default string
	Files   []string
	Folders []string
}

// files and folders are l's Files and Folders: under r's folder for l.Var,
// else under l.Default.
func (l List) files(r Relocation) []string   { return l.under(r, l.Files) }
func (l List) folders(r Relocation) []string { return l.under(r, l.Folders) }

func (l List) under(r Relocation, names []string) []string {
	if l.Var == "" {
		return names
	}
	root := cmp.Or(r[l.Var], l.Default)
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = root + "/" + name
	}
	return out
}

// RelocatingVars is the variables that move a shell's startup files: zsh's
// ZDOTDIR, and the config root fish and Nushell read.
var RelocatingVars = []string{"ZDOTDIR", "XDG_CONFIG_HOME"}

// Relocation is each RelocatingVars variable the login environment sets, by
// name, to an absolute, clean path.
type Relocation map[string]string

// RelocationOf is getenv's Relocation: a value that is not an absolute,
// clean path is left out, so a shell would read its default. The app reads it
// once per launch and hands that one value to the shell, its sandbox and the
// grant checks, so all of them look in the same place.
func RelocationOf(getenv func(string) string) Relocation {
	r := Relocation{}
	for _, name := range RelocatingVars {
		if v := getenv(name); filepath.IsAbs(v) && filepath.Clean(v) == v {
			r[name] = v
		}
	}
	return r
}

// Sandbox is what checks the startup paths a policy may read.
type Sandbox interface {
	HomeReads(home string, files, folders []string) (readFiles, readFolders []string)
	LinkFolders(home, shell string, files, folders []string) []string
	System(home, shell string) sandbox.System
	HoldsOtherHomes(home string) bool
}
