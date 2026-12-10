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
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
)

// Never is the paths no run on this machine can read, whatever its policy
// grants: the Never lists with ~/ under home and, on Linux, the rootless
// container sockets. A path on or above home, compared canonical, is left
// out, so a home inside a denied folder does not deny itself.
func (s *Sandbox) Never(home string) []string {
	return never(home)
}

func never(home string) []string {
	paths := slices.Concat(neverPaths(home), runtimeNever())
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

// NoWrite is the NoWrite lists with ~/ under home: what something outside
// the sandbox runs, which no folder grant may write.
func NoWrite(home string) []string {
	return inHome(home, slices.Concat(sharedLists.NoWrite, platformLists.NoWrite))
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

// System is what every sandboxed run on this machine starts from, from one
// look at home. It reads the System folders, this executable at its resolved
// path and each Toolchain folder that exists and is not broad (broadDirs), and
// denies Homebrew's var. It holds no Read on or inside a path Never lists, and
// none over a fixed mount. Its Reads are what a run's policy enforces of them
// (enforced). A location's Env is set when its first folder exists.
func (s *Sandbox) System(home string) System {
	return system(home, realpath.Resolved(s.self))
}

// system is System with self as this executable, or none when "".
func system(home, self string) System {
	var sys System
	neverDirs := realpath.ResolveDirs(never(home))
	// readable is paths less each no Read rule may name.
	readable := func(paths []string) []string {
		return rulesOutside(neverDirs, slices.DeleteFunc(slices.Clone(paths), overFixedMount))
	}
	folders := systemFolders()
	if self != "" {
		folders = append(folders, self)
	}
	sys.Reads.System = readable(folders)
	if home != "" {
		broad := broadDirs(home)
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
	deny := slices.Clone(brewVar)
	sys.Files = FilePolicy{Read: sys.Reads.all(), Deny: deny}
	sys.Reads = sys.Reads.enforced(deny)
	return sys
}

// TrustedShell reports whether shell may run outside the sandbox: whether no
// sandboxed run can change what it runs. A run has at most the user's access
// to a file, so shell is trusted when the user can write neither its program
// nor any folder on the way to it (userWritable), whatever a grant, a second
// name or another mount says. The program is a native binary, not a script,
// whose interpreter is what runs. It is spelled in a System folder, as each
// link on the way is, and lies in one outside what no run reads, so the
// sandbox runs it too. A walk that fails trusts nothing. It reads the disk.
func TrustedShell(shell string) bool {
	return trustedShell(shell, userWritable)
}

// trustedShell is TrustedShell over the paths writable says the user can
// write.
func trustedShell(shell string, writable func(path string) bool) bool {
	if !filepath.IsAbs(shell) || filepath.Clean(shell) != shell {
		return false
	}
	system, unread := systemFolders(), slices.Concat(never(""), brewVar)
	// What the sandbox draws: each System folder where its links lead, and no
	// other spelling of it.
	var drawn []string
	for _, folder := range system {
		drawn = append(drawn, realpath.Resolved(folder))
	}
	program, links, err := realpath.Followed(shell)
	if err != nil || !realpath.WithinAny(shell, system) || !realpath.WithinAny(program, drawn) || realpath.UnderAny(program, unread) {
		return false
	}
	if writable(program) || !nativeBinary(program) {
		return false
	}
	// Every folder a name is looked up in: those above the program and above
	// each link.
	dirs := []string{filepath.Dir(program)}
	for _, l := range links {
		if target, err := os.Readlink(l.Name); err != nil || !climbsFirst(target) {
			return false
		}
		// A run meets a link only where the sandbox draws one: inside a System
		// folder it reads, or where the link is one.
		if !slices.Contains(system, l.Name) && (!realpath.WithinAny(l.Parent, drawn) || realpath.UnderAny(l.Parent, unread)) {
			return false
		}
		dirs = append(dirs, l.Parent)
	}
	for _, dir := range dirs {
		for {
			if writable(dir) {
				return false
			}
			if dir == filepath.Dir(dir) {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	return true
}

// climbsFirst reports whether every .. of a link's target leads it, so each
// climbs from the link's own folder, which is checked, and none from a folder
// the target names.
func climbsFirst(target string) bool {
	names := strings.Split(target, "/")
	if !filepath.IsAbs(target) {
		for len(names) > 0 && names[0] == ".." {
			names = names[1:]
		}
	}
	return !slices.Contains(names, "..")
}

// userWritable reports whether the user can change path: they own it, so can
// give themselves the permission, its mode lets them write it, the kernel
// does now, or it carries an ACL, which may let them. The mode and the ACL are
// read apart from the kernel's answer, which a read-only mount turns to no
// though another mount of the file is writable. A path or a group list that
// cannot be read counts as writable.
func userWritable(path string) bool {
	return writableBy(path, os.Geteuid())
}

// writableBy is userWritable for the user euid, the process's own in all but
// who owns path.
func writableBy(path string, euid int) bool {
	info, err := os.Stat(path)
	groups, groupsErr := os.Getgroups()
	if err != nil || groupsErr != nil {
		return true
	}
	st := info.Sys().(*syscall.Stat_t)
	return modeWritable(info.Mode(), st.Uid, st.Gid, euid, append(groups, os.Getegid())) || syscall.Access(path, 2) == nil || hasACL(path)
}

// modeWritable reports whether a file of mode, owned by uid and gid, is one
// the user euid in groups owns or may write by its mode: by the group's bits
// for a member, else by everyone's.
func modeWritable(mode os.FileMode, uid, gid uint32, euid int, groups []int) bool {
	switch {
	case uid == uint32(euid):
		return true
	case slices.Contains(groups, int(gid)):
		return mode&0o020 != 0
	}
	return mode&0o002 != 0
}

// nativeBinary reports whether program starts with one of the platform's
// executable formats (nativeMagics).
func nativeBinary(program string) bool {
	f, err := os.Open(program)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return slices.Contains(nativeMagics, string(magic[:]))
}

// broadDirs is what no toolchain folder may be or hold: /, and with a home,
// the home and appDataDirs under it.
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

// systemFolders is the System folders every run on this platform reads.
func systemFolders() []string {
	return slices.Concat(sharedLists.System, platformLists.System)
}
