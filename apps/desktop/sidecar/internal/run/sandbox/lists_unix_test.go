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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// listPaths is every path the lists name, each once per list it is on.
func listPaths() [][]string {
	var toolchain []string
	for _, l := range slices.Concat(sharedLists.Toolchain, platformLists.Toolchain) {
		toolchain = append(toolchain, l.Read...)
	}
	var startup []string
	for _, l := range slices.Concat(sharedLists.Startup, platformLists.Startup) {
		startup = slices.Concat(startup, l.files(nil), l.folders(nil))
	}
	return [][]string{
		slices.Concat(sharedLists.System, platformLists.System),
		toolchain,
		startup,
		slices.Concat(sharedLists.Never, platformLists.Never),
		slices.Concat(sharedLists.Closed, platformLists.Closed),
		slices.Concat(sharedLists.NoWrite, platformLists.NoWrite),
	}
}

func TestNoPathIsInTwoLists(t *testing.T) {
	t.Parallel()

	lists := listPaths()
	seen := map[string]bool{}
	for _, list := range lists {
		for _, p := range list {
			assert.False(t, seen[p], "%s is on two lists, or twice on one", p)
			seen[p] = true
		}
	}
}

func TestEveryListPathIsAbsoluteOrInTheHome(t *testing.T) {
	t.Parallel()

	for _, p := range slices.Concat(listPaths()...) {
		assert.True(t, strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~/"), p)
	}
}

// otherHomesIn makes parent the folder the users' homes sit in for the rest
// of the test.
func otherHomesIn(t *testing.T, parent string) {
	t.Helper()
	keepLists(t)
	homesParent = parent
}

// keepLists restores the lists, homesParent, homesTools and brewVar when the test ends,
// so the test may change them. A probe's policy build can outlive the test
// that started it, still reading them, so each swap first waits it out.
func keepLists(t *testing.T) {
	t.Helper()
	boundedCalls.Wait()
	shared, platform, parent, tools, brew := sharedLists, platformLists, homesParent, homesTools, brewVar
	t.Cleanup(func() {
		boundedCalls.Wait()
		sharedLists, platformLists, homesParent, homesTools, brewVar = shared, platform, parent, tools, brew
	})
}

// Never is the Never paths with ~/ under the home, and with no home the
// absolute ones alone, since a ~/ path would be relative.
func TestNeverWithNoHomeIsTheAbsolutePaths(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	otherHomesIn(t, t.TempDir())
	keepLists(t)
	platformLists.Never = append(slices.Clone(platformLists.Never), "/etc/kubetail-secret")
	var s *Sandbox

	for _, p := range s.Never("") {
		assert.True(t, filepath.IsAbs(p), p)
	}
	assert.Contains(t, s.Never(""), "/etc/kubetail-secret")
	assert.Contains(t, s.Never(""), "/root")
	assert.Contains(t, s.Never("/home/ana"), "/home/ana/.kube")
	assert.Contains(t, s.Never("/home/ana"), "/etc/kubetail-secret")
}

// No run reads another user's home: a location Kubetail finds, at its
// resolved path, is read under the homes' folder only inside the user's own
// home or a named tool prefix there, and never when it holds the homes'
// folder. Never lists no home, so nothing lists the homes' folder.
func TestSystemReadsNoOtherHome(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	parent := realpath.Resolved(t.TempDir())
	d := mkdirs(t, parent, "ana/.nvm", "ana/.cargo", "bo/.cargo", "brew/.brew/bin", "bo/opt/zsh/bin")
	home := filepath.Join(parent, "ana")
	require.NoError(t, os.Remove(d[1]))
	require.NoError(t, os.Symlink(d[2], d[1]))
	otherHomesIn(t, parent)
	homesTools = []string{filepath.Dir(d[3])}
	withLists(t, Lists{
		System:    []string{filepath.Dir(d[3]), parent},
		Toolchain: []Location{{Name: "nvm", Read: []string{"~/.nvm"}}, {Name: "cargo", Read: []string{"~/.cargo"}}},
	})
	s := &Sandbox{self: "/usr/bin/true"}

	read := s.System(home, filepath.Join(d[4], "zsh")).Files.Read

	assert.Contains(t, read, d[0])
	assert.Contains(t, read, filepath.Dir(d[3]), "a named tool prefix under the homes' folder")
	assert.NotContains(t, read, d[1], "a link into another home")
	assert.NotContains(t, read, parent)
	assert.NotContains(t, read, filepath.Dir(d[4]), "a shell in another home")
	assert.NotContains(t, s.Never(home), filepath.Join(parent, "bo"))
}

// A startup file that links into another home is not read; one in the home is.
func TestStartupReadsNoOtherHome(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	parent := testutil.GrantableDir(t)
	d := mkdirs(t, parent, "ana", "bo")
	otherHomesIn(t, parent)
	withLists(t, Lists{Startup: []Startup{{Files: []string{"~/.profile", "~/.zshrc"}}}})
	require.NoError(t, os.WriteFile(filepath.Join(d[0], ".profile"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(d[1], ".zshrc"), nil, 0o600))
	require.NoError(t, os.Symlink(filepath.Join(d[1], ".zshrc"), filepath.Join(d[0], ".zshrc")))
	var s *Sandbox

	assert.Equal(t, []string{filepath.Join(d[0], ".profile")}, s.Startup(d[0], "/bin/zsh", nil))
}

// A home that is the homes' folder reads its named entries there, never one
// that reaches another home through a link, from inside the home or out.
func TestAHomeThatIsTheHomesFolderReadsOnlyItsOwnEntries(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	d := mkdirs(t, base, "homes/.nvm", "homes/bo/.cargo", "homes/bo/opt")
	parent := filepath.Dir(d[0])
	require.NoError(t, os.Symlink(d[1], filepath.Join(parent, ".cargo")))
	require.NoError(t, os.Symlink(d[2], filepath.Join(base, "opt")))
	otherHomesIn(t, parent)
	withLists(t, Lists{
		System:    []string{filepath.Join(base, "opt")},
		Toolchain: []Location{{Name: "nvm", Read: []string{"~/.nvm"}}, {Name: "cargo", Read: []string{"~/.cargo"}}},
	})
	s := &Sandbox{self: "/usr/bin/true"}

	read := s.System(parent, "/bin/sh").Files.Read

	assert.Contains(t, read, d[0])
	assert.NotContains(t, read, filepath.Join(parent, ".cargo"))
	assert.NotContains(t, read, d[1])
	assert.NotContains(t, read, filepath.Join(base, "opt"), "a link from outside the home into another")
}

// A tool prefix that is a link reads nothing through it, whether it leads
// into another home or out of the homes' folder.
func TestALinkedToolPrefixReadsNothingThroughIt(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	parent := realpath.Resolved(t.TempDir())
	outside := mkdirs(t, realpath.Resolved(t.TempDir()), "team/bin")[0]
	d := mkdirs(t, parent, "ana", "bo/bin", "linuxbrew")
	brew := filepath.Join(d[2], ".linuxbrew")
	team := filepath.Join(d[2], ".team")
	require.NoError(t, os.Symlink(filepath.Dir(d[1]), brew))
	require.NoError(t, os.Symlink(filepath.Dir(outside), team))
	otherHomesIn(t, parent)
	homesTools = []string{brew, team}
	withLists(t, Lists{System: []string{brew, filepath.Join(brew, "bin"), team, filepath.Join(team, "bin")}})
	s := &Sandbox{self: "/usr/bin/true"}

	read := s.System(d[0], "/bin/sh").Files.Read

	for _, p := range []string{brew, filepath.Join(brew, "bin"), team, filepath.Join(team, "bin")} {
		assert.NotContains(t, read, p)
	}
}

// A System folder that is a link to nothing is not read: no walk shows
// where it would lead.
func TestASystemLinkToNothingIsNotRead(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	parent := realpath.Resolved(t.TempDir())
	d := mkdirs(t, parent, "ana")
	gone := filepath.Join(realpath.Resolved(t.TempDir()), "gone")
	require.NoError(t, os.Symlink(filepath.Join(parent, "nothing"), gone))
	otherHomesIn(t, parent)
	withLists(t, Lists{System: []string{gone}})
	s := &Sandbox{self: "/usr/bin/true"}

	assert.NotContains(t, s.System(d[0], "/bin/sh").Files.Read, gone)
}

// A home that is the homes' folder follows no relocation, since one under it
// may be another account's: the shell's files are read where they are by
// default, never in that account.
func TestAHomeThatIsTheHomesFolderFollowsNoRelocation(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	parent := testutil.GrantableDir(t)
	d := mkdirs(t, parent, ".config/fish", "bo/.config/fish")
	otherHomesIn(t, parent)
	withLists(t, Lists{Startup: []Startup{{Shells: []string{"fish"}, Var: "XDG_CONFIG_HOME", Default: "~/.config", Files: []string{"fish/config.fish"}}}})
	for _, dir := range d {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config.fish"), nil, 0o600))
	}
	var s *Sandbox

	moved := Relocation{"XDG_CONFIG_HOME": filepath.Join(parent, "bo", ".config")}
	assert.Equal(t, []string{filepath.Join(d[0], "config.fish")}, s.Startup(parent, "/usr/bin/fish", moved))
}

// A home nested in a folder of the homes parent keeps its own reads.
func TestANestedHomeIsNotAnotherUsersHome(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	parent := realpath.Resolved(t.TempDir())
	d := mkdirs(t, parent, "company/alice/.nvm", "bo")
	home := filepath.Dir(d[0])
	otherHomesIn(t, parent)
	withLists(t, Lists{Toolchain: []Location{{Name: "nvm", Read: []string{"~/.nvm"}}}})
	s := &Sandbox{self: "/usr/bin/true"}

	read := s.System(home, filepath.Join(home, "bin", "bash")).Files.Read

	assert.Contains(t, read, d[0])
	assert.Contains(t, read, filepath.Join(home, "bin"))
}

// A Never path on or above the home is dropped, so a home of /root or one
// inside a denied folder does not deny itself. The home need not exist.
func TestANeverPathAboveTheHomeIsDropped(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	otherHomesIn(t, t.TempDir())
	base := realpath.Resolved(t.TempDir())
	keepLists(t)
	platformLists.Never = append(slices.Clone(platformLists.Never), filepath.Join(base, "never"))
	var s *Sandbox

	assert.NotContains(t, s.Never("/root"), "/root")
	assert.Contains(t, s.Never("/root"), "/root/.ssh")
	assert.NotContains(t, s.Never(filepath.Join(base, "never", "ana")), filepath.Join(base, "never"))
}

// addRoot makes dir one of the system roots for the rest of the test.
func addRoot(t *testing.T, dir string) {
	t.Helper()
	keepLists(t)
	platformLists.System = append(slices.Clone(platformLists.System), dir)
}

// addToolchain makes read a Toolchain location for the rest of the test.
func addToolchain(t *testing.T, read ...string) {
	t.Helper()
	keepLists(t)
	sharedLists.Toolchain = append(slices.Clone(sharedLists.Toolchain), Location{Name: "test", Read: read})
}

// withLists makes l the shared lists, with no platform lists and no
// Homebrew var, for the rest of the test.
func withLists(t *testing.T, l Lists) {
	t.Helper()
	keepLists(t)
	sharedLists, platformLists, brewVar = l, Lists{}, nil
}

// System reads the System folders, each Toolchain folder that exists, the
// shell's folder and this executable at its resolved path, and denies
// Homebrew's var and the Closed folders. Its Env is each found location's,
// and Asdf says whether asdf's was found. A missing location adds nothing.
func TestSystemReadsTheZones(t *testing.T) {
	// It changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	mkdirs(t, base, "usr")
	d := mkdirs(t, home, "bins", ".asdf", "shells", "late")
	self := filepath.Join(mkdirs(t, base, "app")[0], "kubetail-sidecar")
	require.NoError(t, os.WriteFile(self, nil, 0o700))
	require.NoError(t, os.Symlink(self, filepath.Join(base, "self-link")))
	withLists(t, Lists{
		System: []string{filepath.Join(base, "usr")},
		Toolchain: []Location{
			{Name: "bins", Read: []string{"~/bins", "~/missing"}},
			{Name: "asdf", Read: []string{"~/.asdf"}, Env: map[string]string{"ASDF_DATA_DIR": "~/.asdf", "ASDF_HOME_TEST": "~/.asdf"}},
			{Name: "gone", Read: []string{"~/gone", "~/late"}, Env: map[string]string{"GONE": "~/gone"}},
		},
		Closed: []string{"~/Documents"},
	})
	brewVar = []string{filepath.Join(base, "usr", "var")}
	s := &Sandbox{self: filepath.Join(base, "self-link")}

	got := s.System(home, filepath.Join(d[2], "zsh"))

	assert.Equal(t, FilePolicy{
		Read: []string{filepath.Join(base, "usr"), self, d[0], d[1], d[3], d[2]},
		Deny: []string{filepath.Join(base, "usr", "var"), filepath.Join(home, "Documents")},
	}, got.Files)
	assert.Equal(t, []string{"ASDF_DATA_DIR=" + d[1], "ASDF_HOME_TEST=" + d[1]}, got.Env)
	assert.True(t, got.Asdf)

	withLists(t, Lists{Toolchain: []Location{{Name: "asdf", Read: []string{"~/none"}, Env: map[string]string{"ASDF_DIR": "~/none"}}}})
	got = s.System(home, "/bin/sh")
	assert.Empty(t, got.Env)
	assert.False(t, got.Asdf)
}

// System's Reads are its Read rules by where each comes from: the System
// folders and this executable, each Toolchain location with every folder it
// looks in and those it reads, and the shell's folders not read already. A
// folder no run may read is in no group, nor a System folder this machine
// does not have.
func TestSystemGroupsItsReads(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	mkdirs(t, base, "usr")
	d := mkdirs(t, home, "bins", ".docker/bin", "shells")
	withLists(t, Lists{
		System: []string{filepath.Join(base, "usr"), filepath.Join(base, "nix", "store")},
		Toolchain: []Location{
			{Name: "bins", Read: []string{"~/bins", "~/missing"}},
			{Name: "docker", Read: []string{"~/.docker/bin"}},
			{Name: "gone", Read: []string{"~/gone"}},
		},
		Never: []string{"~/.docker"},
	})
	s := &Sandbox{self: "/usr/bin/true"}

	got := s.System(home, filepath.Join(d[2], "zsh")).Reads

	assert.Equal(t, Reads{
		System: []string{filepath.Join(base, "usr"), realpath.Resolved(s.self)},
		Toolchains: []ToolchainReads{
			{Name: "bins", Folders: []string{d[0], filepath.Join(home, "missing")}, Read: []string{d[0]}},
			{Name: "docker", Folders: []string{d[1]}, Read: []string{}},
			{Name: "gone", Folders: []string{filepath.Join(home, "gone")}, Read: []string{}},
		},
		Shell: []string{d[2]},
	}, got)
}

// Settings draws the groups as what a sandboxed run reads, so together they
// are System's Read rules less those a run's policy drops, on this machine's
// own lists and home.
func TestTheReadGroupsAddUpToWhatEveryRunReads(t *testing.T) {
	t.Parallel()

	home, err := os.UserHomeDir()
	require.NoError(t, err)
	s := &Sandbox{self: "/usr/bin/true"}
	for _, h := range []string{home, ""} {
		sys := s.System(h, "/bin/sh")
		union := slices.Concat(sys.Reads.System, sys.Reads.Shell)
		for _, tool := range sys.Reads.Toolchains {
			union = append(union, tool.Read...)
		}
		assert.ElementsMatch(t, Reads{System: sys.Files.Read}.enforced(sys.Files.Deny).System, union, "home %q", h)
	}
}

// A toolchain folder that links to a Closed folder is not read, since the Deny
// on that folder wins the tie; one inside a Closed folder is, since the deeper
// rule wins.
func TestAToolchainLinkToAClosedFolderIsNotRead(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	d := mkdirs(t, home, "Documents/tools")
	require.NoError(t, os.Symlink(filepath.Join(home, "Documents"), filepath.Join(home, ".nvm")))
	withLists(t, Lists{
		Toolchain: []Location{{Name: "nvm", Read: []string{"~/.nvm"}}, {Name: "tools", Read: []string{"~/Documents/tools"}}},
		Closed:    []string{"~/Documents"},
	})
	s := &Sandbox{self: "/usr/bin/true"}

	got := s.System(home, "/bin/sh")

	assert.Equal(t, []ToolchainReads{
		{Name: "nvm", Folders: []string{filepath.Join(home, ".nvm")}, Read: []string{}},
		{Name: "tools", Folders: d, Read: d},
	}, got.Reads.Toolchains)
	assert.Contains(t, got.Files.Read, filepath.Join(home, ".nvm"), "a run is told it, and the Deny wins")
}

// A toolchain folder that is, or links to, the home, a folder above it, or a
// folder of every app's data under it, is not read: it would read all of it.
// A link to another folder under the home is read.
func TestAToolchainLinkToABroadFolderIsNotRead(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	d := mkdirs(t, home, ".config/x", ".local/share/x", "Library", "dotfiles/bin")
	links := map[string]string{
		"bin": home, ".nvm": base, ".krew": filepath.Join(home, ".config"), ".pyenv": filepath.Join(home, ".local"),
		".rbenv": filepath.Join(home, ".local", "share"), ".volta": filepath.Join(home, "Library"), "go": d[3],
	}
	// The first folder decides whether Env is set, so it is one not read.
	read := []string{"~/bin"}
	for name, target := range links {
		require.NoError(t, os.Symlink(target, filepath.Join(home, name)))
		if name != "bin" {
			read = append(read, "~/"+name)
		}
	}
	withLists(t, Lists{Toolchain: []Location{{Name: "links", Read: read, Env: map[string]string{"X": "~/bin"}}}})
	s := &Sandbox{self: "/usr/bin/true"}

	got := s.System(home, "/bin/sh")

	for name, target := range links {
		if target == d[3] {
			assert.Contains(t, got.Files.Read, filepath.Join(home, name))
			continue
		}
		assert.NotContains(t, got.Files.Read, filepath.Join(home, name), name)
	}
	assert.Empty(t, got.Env, "a location whose first folder is not read sets no variable")
}

// With no home, System holds no Toolchain or Closed rule and no Env, and a
// probe's policy over it passes Check.
func TestWithNoHomeSystemHoldsNoHomeRule(t *testing.T) {
	t.Parallel()

	s := &Sandbox{self: "/usr/bin/true"}

	got := s.System("", "/bin/sh")

	assert.Equal(t, append(systemFolders(), realpath.Resolved("/usr/bin/true")), got.Files.Read)
	assert.Equal(t, brewVar, got.Files.Deny)
	assert.Empty(t, got.Env)
	assert.False(t, got.Asdf)
	assert.NoError(t, s.probePolicy("/bin/sh", realpath.Resolved(t.TempDir()), "").Check())
}

// A shell installed under a prefix outside the home reads the prefix, so it
// reaches its own share. Under the home, or where the prefix holds the home
// or is /, its folder is read alone. One in the homes' folder outside the
// home, another user's home included, adds nothing.
func TestTheShellsPrefixIsReadButNeverTheHome(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	homes := mkdirs(t, base, "users")[0]
	home := mkdirs(t, homes, "ana")[0]
	other := mkdirs(t, homes, "bo/bin")[0]
	otherHomesIn(t, homes)
	withLists(t, Lists{})
	s := &Sandbox{self: "/usr/bin/true"}
	read := func(shell string) []string {
		return slices.DeleteFunc(s.System(home, shell).Files.Read, func(p string) bool { return p == realpath.Resolved(s.self) })
	}

	assert.Equal(t, []string{filepath.Join(base, "opt", "zsh")}, read(filepath.Join(base, "opt", "zsh", "bin", "zsh")))
	for _, bin := range []string{".local/bin", "opt/zsh/bin", "bin"} {
		assert.Equal(t, []string{filepath.Join(home, bin)}, read(filepath.Join(home, bin, "zsh")), bin)
	}
	assert.Equal(t, []string{filepath.Join(base, "bin")}, read(filepath.Join(base, "bin", "zsh")))
	assert.Empty(t, read(filepath.Join(homes, "bin", "zsh")))
	assert.Equal(t, []string{"/bin"}, read("/bin/zsh"))
	assert.Equal(t, []string{"/bin"}, read("/bin/bash"))
	assert.Empty(t, read(filepath.Join(other, "zsh")))
}

// A shell whose folder is broad — the home, a folder of every app's data
// under it, or / — reads the program alone, never the folder.
func TestAShellInABroadFolderReadsOnlyItself(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := mkdirs(t, base, "home/.config")[0]
	home = filepath.Dir(home)
	otherHomesIn(t, t.TempDir())
	withLists(t, Lists{})
	s := &Sandbox{self: "/usr/bin/true"}

	for _, shell := range []string{filepath.Join(home, "bash"), filepath.Join(home, ".config", "bash"), "/sh"} {
		read := s.System(home, shell).Files.Read
		assert.Contains(t, read, shell)
		assert.NotContains(t, read, filepath.Dir(shell))
	}
}

// A shell's folders that are not there are no group's, as a run's policy
// drops them, though a run is still told them: a versioned shell removed
// while the sidecar runs leaves its prefix listed.
func TestARemovedShellPrefixIsNotRead(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := mkdirs(t, base, "home")[0]
	otherHomesIn(t, t.TempDir())
	withLists(t, Lists{})
	s := &Sandbox{self: "/usr/bin/true"}
	prefix := filepath.Join(base, "opt", "zsh-5.9")
	shell := filepath.Join(prefix, "bin", "zsh")

	got := s.System(home, shell)
	assert.Contains(t, got.Files.Read, prefix)
	assert.Empty(t, got.Reads.Shell)

	mkdirs(t, base, "opt/zsh-5.9")
	assert.Equal(t, []string{prefix}, s.System(home, shell).Reads.Shell)
}

// A shell that is a link reads where each link on its way leads, so the
// program it names runs, and nothing wider than shellFolder would read.
func TestAShellLinkReadsWhereItLeads(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	d := mkdirs(t, home, ".local/bin", "links", "shell-install/bin")
	require.NoError(t, os.WriteFile(filepath.Join(d[2], "bash"), nil, 0o700))
	require.NoError(t, os.Symlink("../shell-install/bin/bash", filepath.Join(d[1], "bash")))
	require.NoError(t, os.Symlink(filepath.Join(d[1], "bash"), filepath.Join(d[0], "bash")))
	otherHomesIn(t, t.TempDir())
	withLists(t, Lists{})
	s := &Sandbox{self: "/usr/bin/true"}

	read := s.System(home, filepath.Join(d[0], "bash")).Files.Read

	assert.Equal(t, []string{realpath.Resolved(s.self), d[0], d[1], d[2]}, read)
}

// A Toolchain folder inside a Never path makes no rule, so a policy of
// System and Never passes Check.
func TestSystemLeavesOutTheNeverPaths(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	d := mkdirs(t, home, ".docker/bin", "apps")
	withLists(t, Lists{
		Toolchain: []Location{{Name: "docker", Read: []string{"~/.docker/bin"}}, {Name: "apps", Read: []string{"~/apps"}}},
		Never:     []string{"~/.docker"},
	})
	s := &Sandbox{self: "/usr/bin/true"}

	got := s.System(home, "/bin/sh").Files

	assert.NotContains(t, got.Read, d[0])
	assert.Contains(t, got.Read, d[1])
	assert.NoError(t, Policy{Files: got, Always: AlwaysPolicy{Deny: s.Never(home)}}.Check())
}

func TestNoWriteIsUnderTheHome(t *testing.T) {
	t.Parallel()

	got := NoWrite("/home/me", nil)
	for _, p := range []string{
		"/home/me/.zshrc", "/home/me/.bashrc", "/home/me/.profile", "/home/me/.zshenv", "/home/me/.oh-my-zsh",
		"/home/me/.config/fish", "/home/me/.config/direnv",
	} {
		assert.Contains(t, got, p)
	}
	for _, p := range got {
		assert.True(t, strings.HasPrefix(p, "/home/me/"), p)
	}
	assert.Empty(t, NoWrite("", nil), "with no home there is nothing under it")
}

// No folder grant may write what a login shell runs as it starts: every
// startup path, and each shell's config folder whole.
func TestNoWriteHoldsEveryStartupPath(t *testing.T) {
	t.Parallel()

	home := "/home/ana"
	noWrite := NoWrite(home, nil)

	for _, l := range slices.Concat(sharedLists.Startup, platformLists.Startup) {
		for _, p := range inHome(home, slices.Concat(l.files(nil), l.folders(nil))) {
			assert.Contains(t, noWrite, p)
		}
	}
	for _, dir := range []string{".config/zsh", ".config/fish", ".config/nushell"} {
		assert.Contains(t, noWrite, filepath.Join(home, dir))
	}
}

// Startup is what the shell, by its name, reads as it starts, then what every
// shell does: each that exists, in the lists' order, and none the
// denied-always list holds or with no home.
func TestStartupReadsTheShellsOwnFiles(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	home := filepath.Join(testutil.GrantableDir(t), "home")
	withLists(t, Lists{
		Startup: []Startup{
			{Shells: []string{"bash"}, Files: []string{"~/.bash_profile", "~/.bash_login"}},
			{Shells: []string{"sh", "bash"}, Files: []string{"~/.profile"}},
			{Shells: []string{"zsh"}, Files: []string{"~/.zshrc"}},
			{Files: []string{"~/.cargo/env", "~/.kube/init.sh"}},
		},
		Never: []string{"~/.kube"},
	})
	for _, name := range []string{".bash_profile", ".profile", ".zshrc", ".cargo/env", ".kube/init.sh"} {
		path := filepath.Join(home, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, nil, 0o600))
	}
	s := &Sandbox{self: "/usr/bin/true"}
	in := func(names ...string) []string { return inHome(home, names) }

	assert.Equal(t, in("~/.bash_profile", "~/.profile", "~/.cargo/env"), s.Startup(home, "/bin/bash", nil))
	assert.Equal(t, in("~/.zshrc", "~/.cargo/env"), s.Startup(home, "/usr/bin/zsh", nil))
	assert.Equal(t, in("~/.cargo/env"), s.Startup(home, "/usr/bin/fish", nil))
	assert.Empty(t, s.Startup("", "/bin/bash", nil))
}

// A startup path is read only as what its list names it, where it leads: a
// folder, or a link to one, in a file's place is not read, so it never opens
// a folder whole, and a file in a folder's place is not read either.
func TestAStartupPathIsReadOnlyAsItsKind(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	home := filepath.Join(testutil.GrantableDir(t), "home")
	d := mkdirs(t, home, ".zshrc", ".oh-my-zsh", "dotfiles/zsh")
	withLists(t, Lists{Startup: []Startup{{
		Files:   []string{"~/.zshrc", "~/.zprofile", "~/.zshenv"},
		Folders: []string{"~/.zsh", "~/.oh-my-zsh", "~/.zfunc"},
	}}})
	require.NoError(t, os.Symlink(d[2], filepath.Join(home, ".zprofile")))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".zshenv"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".zsh"), nil, 0o600))
	require.NoError(t, os.Symlink(d[2], filepath.Join(home, ".zfunc")))
	s := &Sandbox{self: "/usr/bin/true"}

	assert.Equal(t, inHome(home, []string{"~/.zshenv", "~/.oh-my-zsh", "~/.zfunc"}), s.Startup(home, "/bin/zsh", nil))
}

// A startup folder that leads to a broad folder, the home or an app-data
// folder, is not read, so a link cannot open the home whole.
func TestAStartupFolderLinkToABroadFolderIsNotRead(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	home := filepath.Join(testutil.GrantableDir(t), "home")
	d := mkdirs(t, home, ".config/fish", ".local/share", "dotfiles/conf.d")
	withLists(t, Lists{Startup: []Startup{{Folders: []string{"~/.config/fish/conf.d", "~/.zsh", "~/.oh-my-zsh", "~/.bashrc.d"}}}})
	links := map[string]string{".config/fish/conf.d": home, ".zsh": filepath.Dir(d[0]), ".oh-my-zsh": d[1], ".bashrc.d": d[2]}
	for name, target := range links {
		require.NoError(t, os.Symlink(target, filepath.Join(home, name)))
	}
	s := &Sandbox{self: "/usr/bin/true"}

	assert.Equal(t, inHome(home, []string{"~/.bashrc.d"}), s.Startup(home, "/bin/zsh", nil))
}

// A startup file that is a link stays a startup read, which compiles where it
// leads, the target alone; one leading into the denied-always list is none.
// StartupLinkFolders is the folder each target sits in, but for a target
// another startup read or System holds, and for a linked startup folder,
// which is read whole already.
func TestALinkedStartupFileLeadsToItsFolder(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := testutil.GrantableDir(t)
	home := filepath.Join(base, "home")
	d := mkdirs(t, base, "dotfiles", "usr", "home/.kube", "home/.config/zsh", "dotfiles/fish/conf.d", "home/.config/fish")
	// The fixture sits in the real home; the machine's homes' folder holds it.
	otherHomesIn(t, t.TempDir())
	withLists(t, Lists{
		System: []string{d[1]},
		Startup: []Startup{{
			Files:   []string{"~/.zshrc", "~/.zprofile", "~/.zshenv", "~/.config/zsh/.zshenv", "~/.bashrc", "~/.profile"},
			Folders: []string{"~/.config/fish/conf.d"},
		}},
		Never: []string{"~/.kube"},
	})
	links := map[string]string{
		".zshrc":    filepath.Join(d[0], "zshrc"),
		".zprofile": filepath.Join(d[0], "zprofile"),
		".zshenv":   filepath.Join(home, ".config", "zsh", ".zshenv"),
		".bashrc":   filepath.Join(d[2], "bashrc"),
		".profile":  filepath.Join(d[1], "profile"),
	}
	for name, target := range links {
		require.NoError(t, os.WriteFile(target, nil, 0o600))
		require.NoError(t, os.Symlink(target, filepath.Join(home, name)))
	}
	require.NoError(t, os.Symlink(d[4], filepath.Join(home, ".config", "fish", "conf.d")))
	s := &Sandbox{self: "/usr/bin/true"}
	in := func(names ...string) []string { return inHome(home, names) }

	assert.Equal(t, in("~/.zshrc", "~/.zprofile", "~/.zshenv", "~/.config/zsh/.zshenv", "~/.profile", "~/.config/fish/conf.d"), s.Startup(home, "/bin/zsh", nil))
	assert.Equal(t, []string{d[0]}, s.StartupLinkFolders(home, "/bin/zsh", nil))
	assert.Empty(t, s.StartupLinkFolders("", "/bin/zsh", nil))
}

// A relocation moves a shell's startup files with it: inside the home, the
// shell reads the named entries there and not the default's; outside it,
// none. Either way, no write grant may reach them.
func TestStartupFollowsARelocationInsideTheHome(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := testutil.GrantableDir(t)
	home := filepath.Join(base, "home")
	withLists(t, Lists{Startup: []Startup{
		{Shells: []string{"zsh"}, Var: "ZDOTDIR", Default: "~", Files: []string{".zshrc"}},
		{Shells: []string{"fish"}, Var: "XDG_CONFIG_HOME", Default: "~/.config", Files: []string{"fish/config.fish"}},
	}})
	var files []string
	for _, name := range []string{"home/.zshrc", "home/zdot/.zshrc", "home/cfg/fish/config.fish", "home/.config/fish/config.fish", "outside/.zshrc"} {
		path := filepath.Join(base, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		files = append(files, path)
	}
	outside := filepath.Join(base, "outside")
	s := &Sandbox{self: "/usr/bin/true"}

	assert.Equal(t, files[:1], s.Startup(home, "/bin/zsh", nil))
	assert.Equal(t, files[1:2], s.Startup(home, "/bin/zsh", Relocation{"ZDOTDIR": filepath.Join(home, "zdot")}))
	assert.Empty(t, s.Startup(home, "/bin/zsh", Relocation{"ZDOTDIR": outside}))
	assert.Equal(t, files[2:3], s.Startup(home, "/bin/fish", Relocation{"XDG_CONFIG_HOME": filepath.Join(home, "cfg")}))
	assert.Equal(t, files[3:4], s.Startup(home, "/bin/fish", Relocation{"ZDOTDIR": filepath.Join(home, "zdot")}))

	noWrite := NoWrite(home, Relocation{"ZDOTDIR": outside})
	assert.Contains(t, noWrite, files[0])
	assert.Contains(t, noWrite, files[4])
}

// A relocation keeps a variable that moves startup files only when its value
// is an absolute, clean path.
func TestRelocationOfKeepsAnAbsoluteFolder(t *testing.T) {
	t.Parallel()

	env := map[string]string{"ZDOTDIR": "/home/ana/zsh", "XDG_CONFIG_HOME": "cfg", "HOME": "/home/ana"}
	assert.Equal(t, Relocation{"ZDOTDIR": "/home/ana/zsh"}, RelocationOf(func(k string) string { return env[k] }))

	env = map[string]string{"ZDOTDIR": "/home/ana/../bo", "XDG_CONFIG_HOME": "/home/ana/cfg"}
	assert.Equal(t, Relocation{"XDG_CONFIG_HOME": "/home/ana/cfg"}, RelocationOf(func(k string) string { return env[k] }))
}

// A home that is the folder the users' homes sit in, or holds it, holds
// other users' homes; one inside it does not.
func TestAHomeAboveTheHomesParentHoldsOtherHomes(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	parent := realpath.Resolved(t.TempDir())
	ana := mkdirs(t, parent, "ana")[0]
	otherHomesIn(t, parent)
	var s *Sandbox

	assert.True(t, s.HoldsOtherHomes(parent))
	assert.True(t, s.HoldsOtherHomes(filepath.Dir(parent)))
	assert.False(t, s.HoldsOtherHomes(ana))
}
