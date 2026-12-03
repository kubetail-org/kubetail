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

package loginshell

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
)

// A Lookup is a path the login shell, or a process under it, asked for and its
// sandbox hid.
type Lookup struct {
	Path  string // absolute, as the host names it
	Write bool   // opened to write or create, which no read grant fixes
}

// SkipScope is what decides whether a hidden lookup is one a folder grant
// would fix.
type SkipScope struct {
	Home    string
	ZDotDir string // the ZDOTDIR the shell ran with, "" for none
	// Protected is what the shell is denied by design: the denied-always
	// list and Kubetail's directories.
	Protected []string
	// Search is every folder the shell's PATH held while it ran: a lookup of
	// one, or of a name directly in one, is command search.
	Search []string
	// Eligible reports whether the user can read path outside the sandbox
	// and a read-only Always grant could name its folder. It reads the disk,
	// so it runs only for a lookup no exclusion drops.
	Eligible func(path string) bool
}

// kernelInterfaces are where programs probe the machine, never where a
// startup file lives.
var kernelInterfaces = []string{"/sys", "/proc", "/dev"}

// maxSkippedFolders caps the folders offered: past a few, a startup file
// is reading far more than a grant of each folder should fix.
const maxSkippedFolders = 5

// SkippedFolders is the folders to offer the user for lookups: the folder of
// each hidden lookup a grant would fix, once each, in the order first looked
// up, at most maxSkippedFolders. Every exclusion is applied before Eligible
// reads the disk.
func SkippedFolders(lookups []Lookup, s SkipScope) []string {
	protected := realpath.ResolveDirs(s.Protected)
	var folders []string
	for _, l := range lookups {
		if len(folders) == maxSkippedFolders {
			break
		}
		dir := filepath.Dir(l.Path)
		if !slices.Contains(folders, dir) && !s.expected(l, protected) && s.Eligible(l.Path) {
			folders = append(folders, dir)
		}
	}
	return folders
}

// expected reports whether l is a lookup the sandbox hides by design or one
// no grant should answer: a write, a kernel interface, a protected path,
// command search, or Zsh's dump cache.
func (s SkipScope) expected(l Lookup, protected realpath.Dirs) bool {
	return l.Write || realpath.WithinAny(l.Path, kernelInterfaces) || protected.Holds(l.Path) || s.searched(l.Path) || s.zshDump(l.Path)
}

// searched reports whether p is a Search folder or a name directly in one. A
// relative entry is the folder the shell was in, which this process cannot
// name, so it matches nothing.
func (s SkipScope) searched(p string) bool {
	return slices.ContainsFunc(s.Search, func(dir string) bool {
		return filepath.IsAbs(dir) && (realpath.Same(p, dir) || realpath.Same(filepath.Dir(p), dir))
	})
}

// zshDump reports whether p is Zsh's completion cache, which it keeps
// directly in the home or ZDOTDIR as .zcompdump, with a suffix or a compiled
// .zwc beside it.
func (s SkipScope) zshDump(p string) bool {
	if !strings.HasPrefix(filepath.Base(p), ".zcompdump") {
		return false
	}
	dir := filepath.Dir(p)
	return realpath.Same(dir, s.Home) || s.ZDotDir != "" && realpath.Same(dir, s.ZDotDir)
}
