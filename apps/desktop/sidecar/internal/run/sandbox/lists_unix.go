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

//go:build !windows

package sandbox

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
)

// Never is the paths no run on this machine can read, whatever its policy
// grants: the Never lists with ~/ under home, /root and, on Linux, the
// rootless container sockets. A path on or above home, compared canonical,
// is left out, so a home of /root does not deny itself. Other users' homes
// are not listed: no location System or Startup finds reaches one
// (reachesOtherHomes), and no grant holds the homes' folder.
func (s *Sandbox) Never(home string) []string {
	paths := slices.Concat(neverPaths(home), []string{"/root"}, runtimeNever())
	if home == "" {
		return paths
	}
	return notAbove(home, paths)
}

// notAbove is each of paths that is not on or above home, compared as files:
// a home the disk spells in another case is still home.
func notAbove(home string, paths []string) []string {
	return slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return realpath.Under(home, p) })
}

// NoWrite is the NoWrite lists and every Startup path, where each shell
// reads it by default and where r moves it, with ~/ under home: what
// something outside the sandbox runs, which no folder grant may write.
func NoWrite(home string, r Relocation) []string {
	paths := slices.Concat(sharedLists.NoWrite, platformLists.NoWrite)
	for _, l := range startupLists() {
		paths = slices.Concat(paths, l.files(nil), l.folders(nil))
		if r[l.Var] != "" {
			paths = slices.Concat(paths, l.files(r), l.folders(r))
		}
	}
	return inHome(home, paths)
}

// HomesParent is the folder the users' homes sit in.
func HomesParent() string { return homesParent }

// HoldsOtherHomes reports whether home is the folder the users' homes sit
// in, or holds it, so that reading home whole would read every account's.
func (s *Sandbox) HoldsOtherHomes(home string) bool {
	return realpath.Under(homesParent, home)
}

// startupLists is the Startup lists of every platform and of this one.
func startupLists() []Startup {
	return slices.Concat(sharedLists.Startup, platformLists.Startup)
}

// Startup is what the login shell at shell reads as it starts, beside
// System: the Startup paths for its base name, then every shell's, under
// home or where r moves them, files before folders, each that is what its
// list names it, on no fixed mount, that no Read rule may name and that
// reaches no other user's home, and no folder that is broad (broadDirs). A
// relocation outside home opens nothing there, and a home that holds the
// homes' folder follows none, since a relocation under it may be another
// account's. A run's policy other than the login shell's never holds them.
func (s *Sandbox) Startup(home, shell string, r Relocation) []string {
	return slices.Concat(s.startup(home, shell, r))
}

// startup is Startup's files and folders apart: each a regular file or a
// folder where it leads, so a file's place never opens a folder whole, and a
// folder's place never opens the home or an app-data folder.
func (s *Sandbox) startup(home, shell string, r Relocation) (files, folders []string) {
	if home == "" {
		return nil, nil
	}
	if s.HoldsOtherHomes(home) {
		r = nil
	}
	name := filepath.Base(shell)
	for _, l := range startupLists() {
		if len(l.Shells) > 0 && !slices.Contains(l.Shells, name) {
			continue
		}
		if root := r[l.Var]; root != "" && !realpath.Under(root, home) {
			continue
		}
		files = append(files, l.files(r)...)
		folders = append(folders, l.folders(r)...)
	}
	never := realpath.ResolveDirs(s.Never(home))
	isFile := func(info os.FileInfo) bool { return info.Mode().IsRegular() }
	isFolder := func(info os.FileInfo) bool { return info.IsDir() }
	keep := func(paths []string, kind func(os.FileInfo) bool) []string {
		found := slices.DeleteFunc(existing(inHome(home, paths), kind), func(p string) bool { return reachesOtherHomes(home, p) })
		return rulesOutside(never, found)
	}
	broad := broadDirs(home)
	folders = slices.DeleteFunc(keep(folders, isFolder), func(p string) bool { return isBroad(p, broad) })
	return keep(files, isFile), folders
}

// existing is each of paths that exists and, where it leads, is kind and on
// no mount every run has its own of (FixedMount), which no grant may name.
// Where it leads is the kernel's spelling, since a volume that folds case
// opens /DEV as /dev.
func existing(paths []string, kind func(os.FileInfo) bool) []string {
	return slices.DeleteFunc(paths, func(p string) bool {
		info, err := os.Stat(p)
		if err != nil || !kind(info) {
			return true
		}
		target, err := realpath.KernelPath(p)
		return err != nil || FixedMount(target)
	})
}

// StartupLinkFolders is the folder each Startup file that is a link leads
// into, once each, but for a target another Startup path or System reads
// already: what a read grant would add beside the one file the link opens. A
// linked Startup folder is read whole already, so it adds none.
func (s *Sandbox) StartupLinkFolders(home, shell string, r Relocation) []string {
	files, folders := s.startup(home, shell, r)
	var targets []string
	for _, p := range slices.Concat(files, folders) {
		targets = append(targets, realpath.Resolved(p))
	}
	system := realpath.ResolveDirs(s.System(home, shell).Files.Read)
	var out []string
	for i, target := range targets[:len(files)] {
		if target == filepath.Clean(files[i]) || system.Holds(target) {
			continue
		}
		others := slices.Delete(slices.Clone(targets), i, i+1)
		dir := filepath.Dir(target)
		if !realpath.UnderAny(target, others) && !slices.ContainsFunc(out, func(o string) bool { return realpath.Same(o, dir) }) {
			out = append(out, dir)
		}
	}
	return out
}

// neverPaths is the Never lists with ~/ under home.
func neverPaths(home string) []string {
	return inHome(home, slices.Concat(sharedLists.Never, platformLists.Never))
}

// inHome is paths with ~/ replaced by home. With no home it is the absolute
// paths alone: there is no home for a ~/ path to lie under.
func inHome(home string, paths []string) []string {
	var out []string
	for _, p := range paths {
		rel, under := strings.CutPrefix(p, "~/")
		switch {
		case !under:
			out = append(out, p)
		case home != "":
			out = append(out, filepath.Join(home, filepath.FromSlash(rel)))
		}
	}
	return out
}

// reachesOtherHomes reports whether p, a location Kubetail found rather than
// one the user granted, reaches past the user's home at its resolved path: it
// holds the homes' folder, or lies under it outside home and homesTools
// (toolPrefixHolds). A path that passes through a link in the homes' folder
// outside home reaches past it wherever it leads (linkedInOtherHomes). A
// home that holds the homes'
// folder qualifies p only when no link on p's way below home leads elsewhere,
// so sharing that folder qualifies nothing.
func reachesOtherHomes(home, p string) bool {
	target := realpath.Resolved(p)
	switch {
	case realpath.Under(homesParent, target):
		return true
	case linkedInOtherHomes(home, p):
		return true
	case !realpath.Under(target, homesParent) || slices.ContainsFunc(homesTools, func(t string) bool { return toolPrefixHolds(t, target) }):
		return false
	case home == "" || !realpath.Under(target, home):
		return true
	case !realpath.Under(homesParent, home):
		return false
	}
	rel, err := filepath.Rel(home, p)
	return err != nil || !filepath.IsLocal(rel) || target != filepath.Join(realpath.Resolved(home), rel)
}

// linkedInOtherHomes reports whether a link on p's way (realpath.Followed)
// sits in the homes' folder outside home, compared as files, since whoever
// owns that part of the folder points the link. A path Followed cannot walk,
// such as a link to nothing, qualifies too.
func linkedInOtherHomes(home, p string) bool {
	_, links, err := realpath.Followed(p)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(links, func(l realpath.Link) bool {
		return realpath.Under(l.Parent, homesParent) && (home == "" || !realpath.Under(l.Parent, home))
	})
}

// toolPrefixHolds reports whether prefix, a homesTools entry, holds target,
// a resolved path. A prefix that is a link, or lies through one, holds
// nothing, since it could lead into a home.
func toolPrefixHolds(prefix, target string) bool {
	return realpath.Resolved(prefix) == prefix && realpath.Under(target, prefix)
}

// System is what every sandboxed run on this machine starts from, from one
// look at home. It reads the System folders, this executable at its resolved
// path, each Toolchain folder that exists and is not broad (broadDirs) and
// shell's folders (shellReads), and denies Homebrew's var and the Closed
// folders. It holds no Read on or inside a path Never lists, none that
// reaches another user's home (reachesOtherHomes) and none over a fixed
// mount. Its Reads are what a run's policy enforces of them (enforced).
// A location's Env is set when its first folder exists.
func (s *Sandbox) System(home, shell string) System {
	var sys System
	never := realpath.ResolveDirs(s.Never(home))
	// readable is paths less each no Read rule may name.
	readable := func(paths []string) []string {
		return rulesOutside(never, slices.DeleteFunc(slices.Clone(paths), func(p string) bool {
			return overFixedMount(p) || reachesOtherHomes(home, p)
		}))
	}
	// This executable is read wherever it is installed: no run starts without it.
	sys.Reads.System = append(readable(systemFolders()), rulesOutside(never, []string{realpath.Resolved(s.self)})...)
	broad := broadDirs(home)
	if home != "" {
		present := func(p string) bool {
			_, err := os.Stat(p)
			return err == nil && !isBroad(p, broad)
		}
		for _, l := range slices.Concat(sharedLists.Toolchain, platformLists.Toolchain) {
			folders := inHome(home, l.Read)
			found := slices.DeleteFunc(slices.Clone(folders), func(p string) bool { return !present(p) })
			sys.Reads.Toolchains = append(sys.Reads.Toolchains, ToolchainReads{Name: l.Name, Folders: folders, Read: readable(found)})
			if !present(folders[0]) {
				continue
			}
			for _, name := range slices.Sorted(maps.Keys(l.Env)) {
				sys.Env = append(sys.Env, name+"="+inHome(home, []string{l.Env[name]})[0])
			}
			sys.Asdf = sys.Asdf || l.Env["ASDF_DATA_DIR"] != ""
		}
	}
	others := sys.Reads.all()
	var shellOnly []string
	for _, p := range shellReads(home, shell, broad) {
		if !slices.Contains(others, p) && !slices.Contains(shellOnly, p) {
			shellOnly = append(shellOnly, p)
		}
	}
	sys.Reads.Shell = readable(shellOnly)
	deny := slices.Concat(brewVar, inHome(home, slices.Concat(sharedLists.Closed, platformLists.Closed)))
	sys.Files = FilePolicy{Read: sys.Reads.all(), Deny: deny}
	sys.Reads = sys.Reads.enforced(deny)
	return sys
}

// broadDirs is what no toolchain or shell folder may be or hold: /, and with a
// home, the home and appDataDirs under it.
func broadDirs(home string) []string {
	if home == "" {
		return []string{"/"}
	}
	return append(inHome(home, appDataDirs), home, "/")
}

// isBroad reports whether p is or holds one of broad, compared as files.
func isBroad(p string, broad []string) bool {
	return slices.ContainsFunc(broad, func(b string) bool { return realpath.Under(b, p) })
}

// maxHops is how many links the kernel follows in one lookup.
const maxHops = 40

// shellReads is what System reads for shell and for each link on its way to
// the program, which the kernel reads to run it: the folder shellFolder
// names, or the program alone where that folder is broad.
func shellReads(home, shell string, broad []string) []string {
	var reads []string
	p := shell
	for range maxHops {
		if dir := shellFolder(home, p); isBroad(dir, broad) {
			reads = append(reads, p)
		} else {
			reads = append(reads, dir)
		}
		target, err := os.Readlink(p)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(p), target)
		}
		p = target
	}
	return reads
}

// shellFolder is the folder System reads for shell. A folder named bin
// outside the home reads its parent, so a shell under a prefix such as
// /opt/zsh reaches its own share, unless the parent is / or holds the home.
// Under the home the folder is read alone, since a parent there can hold
// every app's data.
func shellFolder(home, shell string) string {
	dir := filepath.Dir(shell)
	underHome := home != "" && realpath.Under(dir, home)
	parent := filepath.Dir(dir)
	holdsHome := home != "" && realpath.Under(home, parent)
	if filepath.Base(dir) == "bin" && !underHome && parent != "/" && !holdsHome {
		return parent
	}
	return dir
}

// systemFolders is the System folders every run on this platform reads.
func systemFolders() []string {
	return slices.Concat(sharedLists.System, platformLists.System)
}
