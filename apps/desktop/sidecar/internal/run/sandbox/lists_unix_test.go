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
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
)

// listPaths is every path the lists name, each once per list it is on.
func listPaths() [][]string {
	var toolchain []string
	for _, l := range slices.Concat(sharedLists.Toolchain, platformLists.Toolchain) {
		toolchain = append(toolchain, l.Read...)
	}
	return [][]string{
		slices.Concat(sharedLists.System, platformLists.System),
		toolchain,
		slices.Concat(sharedLists.Never, platformLists.Never),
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

// keepLists restores the lists and brewVar when the test ends, so the test
// may change them. A probe's policy build can outlive the test that started
// it, still reading them, so each swap first waits it out.
func keepLists(t *testing.T) {
	t.Helper()
	boundedCalls.Wait()
	shared, platform, brew := sharedLists, platformLists, brewVar
	t.Cleanup(func() {
		boundedCalls.Wait()
		sharedLists, platformLists, brewVar = shared, platform, brew
	})
}

// Never is the Never paths with ~/ under the home, and with no home the
// absolute ones alone, since a ~/ path would be relative.
func TestNeverWithNoHomeIsTheAbsolutePaths(t *testing.T) {
	// keepLists changes the package's lists, so this test stays serial.
	keepLists(t)
	platformLists.Never = append(slices.Clone(platformLists.Never), "/etc/kubetail-secret")
	var s *Sandbox

	for _, p := range s.Never("") {
		assert.True(t, filepath.IsAbs(p), p)
	}
	assert.Contains(t, s.Never(""), "/etc/kubetail-secret")
	assert.Contains(t, s.Never("/home/ana"), "/home/ana/.kube")
	assert.Contains(t, s.Never("/home/ana"), "/etc/kubetail-secret")
}

// Never names no other user's home and lists no folder: it is the same
// whatever homes sit beside the user's, so nothing reads the folder they
// sit in. System reads none of them.
func TestNeverNamesNoOtherHome(t *testing.T) {
	t.Parallel()
	parent := realpath.Resolved(t.TempDir())
	d := mkdirs(t, parent, "ana", "bo")
	s := &Sandbox{self: "/usr/bin/true"}
	before := s.Never(d[0])

	mkdirs(t, parent, "cy")

	assert.Equal(t, before, s.Never(d[0]))
	for _, p := range before {
		assert.False(t, realpath.Under(p, parent) && !realpath.Under(p, d[0]), p)
	}
	for _, p := range s.System(d[0]).Files.Read {
		assert.False(t, realpath.Under(p, d[1]) || realpath.Under(p, filepath.Join(parent, "cy")), p)
	}
}

// A home nested in a folder beside other homes keeps its own reads.
func TestANestedHomeKeepsItsReads(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	parent := realpath.Resolved(t.TempDir())
	d := mkdirs(t, parent, "company/alice/.nvm", "bo")
	home := filepath.Dir(d[0])
	withLists(t, Lists{Toolchain: []Location{{Name: "nvm", Read: []string{"~/.nvm"}}}})
	s := &Sandbox{self: "/usr/bin/true"}

	assert.Contains(t, s.System(home).Files.Read, d[0])
}

// A Never path on or above the home is dropped, so a home inside a denied
// folder does not deny itself. The home need not exist.
func TestANeverPathAboveTheHomeIsDropped(t *testing.T) {
	// keepLists changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	keepLists(t)
	platformLists.Never = append(slices.Clone(platformLists.Never), filepath.Join(base, "never"))
	var s *Sandbox

	home := filepath.Join(base, "never", "ana")

	assert.NotContains(t, s.Never(home), filepath.Join(base, "never"))
	assert.Contains(t, s.Never(home), filepath.Join(home, ".ssh"))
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

// System reads the System folders, each Toolchain folder that exists and this
// executable at its resolved path, and denies
// Homebrew's var and the Closed folders. Its Env is each found location's,
// and Asdf says whether asdf's was found. A missing location adds nothing.
func TestSystemReadsTheBoundaries(t *testing.T) {
	// It changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	mkdirs(t, base, "usr")
	d := mkdirs(t, home, "bins", ".asdf", "late")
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
	})
	brewVar = []string{filepath.Join(base, "usr", "var")}
	s := &Sandbox{self: filepath.Join(base, "self-link")}

	got := s.System(home)

	assert.Equal(t, FilePolicy{
		Read: []string{filepath.Join(base, "usr"), self, d[0], d[1], d[2]},
		Deny: []string{filepath.Join(base, "usr", "var")},
	}, got.Files)
	assert.Equal(t, []string{"ASDF_DATA_DIR=" + d[1], "ASDF_HOME_TEST=" + d[1]}, got.Env)
	assert.True(t, got.Asdf)

	withLists(t, Lists{Toolchain: []Location{{Name: "asdf", Read: []string{"~/none"}, Env: map[string]string{"ASDF_DIR": "~/none"}}}})
	got = s.System(home)
	assert.Empty(t, got.Env)
	assert.False(t, got.Asdf)
}

// System's Reads are its Read rules by where each comes from: the System
// folders and this executable, each Toolchain location with every folder it
// looks in and those it reads. A
// folder no run may read is in no group, nor a System folder this machine
// does not have.
func TestSystemGroupsItsReads(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	mkdirs(t, base, "usr")
	d := mkdirs(t, home, "bins", ".docker/bin")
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

	got := s.System(home).Reads

	assert.Equal(t, Reads{
		System: []string{filepath.Join(base, "usr"), realpath.Resolved(s.self)},
		Toolchains: []ToolchainReads{
			{Name: "bins", Folders: []string{d[0], filepath.Join(home, "missing")}, Read: []string{d[0]}},
			{Name: "docker", Folders: []string{d[1]}, Read: []string{}},
			{Name: "gone", Folders: []string{filepath.Join(home, "gone")}, Read: []string{}},
		},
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
		sys := s.System(h)
		union := slices.Clone(sys.Reads.System)
		for _, tool := range sys.Reads.Toolchains {
			union = append(union, tool.Read...)
		}
		assert.ElementsMatch(t, Reads{System: sys.Files.Read}.enforced(sys.Files.Deny).System, union, "home %q", h)
	}
}

// A toolchain folder that links to a closed folder, such as Homebrew's var,
// is not read, since the Deny on that folder wins the tie; one inside a
// closed folder is, since the deeper rule wins.
func TestAToolchainLinkToAClosedFolderIsNotRead(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	home := filepath.Join(base, "home")
	d := mkdirs(t, home, "var/tools")
	require.NoError(t, os.Symlink(filepath.Join(home, "var"), filepath.Join(home, ".nvm")))
	withLists(t, Lists{
		Toolchain: []Location{{Name: "nvm", Read: []string{"~/.nvm"}}, {Name: "tools", Read: []string{"~/var/tools"}}},
	})
	brewVar = []string{filepath.Join(home, "var")}
	s := &Sandbox{self: "/usr/bin/true"}

	got := s.System(home)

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

	got := s.System(home)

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

	got := s.System("")

	assert.Equal(t, append(systemFolders(), realpath.Resolved("/usr/bin/true")), got.Files.Read)
	assert.Equal(t, brewVar, got.Files.Deny)
	assert.Empty(t, got.Env)
	assert.False(t, got.Asdf)
	assert.NoError(t, s.probePolicy(realpath.Resolved(t.TempDir()), "").Check())
}

// A shell runs outside the sandbox only where the user, and so a sandboxed
// run, can change nothing of it: a native binary in a System folder, with the
// program and every folder on the way to it out of the user's reach.
func TestTrustedShellTrustsOnlyAShellTheUserCannotChange(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	base := realpath.Resolved(t.TempDir())
	mkdirs(t, base, "usr/bin", "usr/cellar", "usr/front", "usr/var", "usr/chain", "usr/secret", "usr/mine/deep", "srv/hop", "home/.local/bin", "site")
	at := func(names ...string) string { return filepath.Join(append([]string{base}, names...)...) }
	withLists(t, Lists{
		System:    []string{at("usr"), at("bin")},
		Toolchain: []Location{{Name: "user binaries", Read: []string{"~/.local/bin"}}},
		Never:     []string{at("usr", "secret")},
	})
	brewVar = []string{at("usr", "var")}
	// The test's folders are all the user's, so which they can write is told.
	theirs := []string{at("srv"), at("home"), at("usr", "mine"), at("usr", "bin", "owned")}
	writable := func(path string) bool { return realpath.WithinAny(path, theirs) }
	program := func(path string) {
		require.NoError(t, os.WriteFile(path, []byte(nativeMagics[0]), 0o700))
	}
	link := func(target, path string) {
		require.NoError(t, os.Symlink(target, path))
	}
	program(at("usr", "bin", "zsh"))
	program(at("usr", "bin", "owned"))
	program(at("usr", "cellar", "fish"))
	program(at("usr", "var", "zsh"))
	program(at("usr", "secret", "zsh"))
	program(at("usr", "mine", "zsh"))
	program(at("usr", "mine", "deep", "zsh"))
	program(at("srv", "zsh"))
	program(at("home", ".local", "bin", "nu"))
	link("../cellar/fish", at("usr", "bin", "fish"))
	// A system folder that is a link, as /bin is.
	link("usr/bin", at("bin"))
	// Links in a folder the user writes, to a program they cannot.
	link(at("usr", "bin", "zsh"), at("usr", "mine", "alias"))
	link(at("usr", "bin", "zsh"), at("srv", "hop", "zsh"))
	link(at("srv", "hop", "zsh"), at("usr", "bin", "hopped"))
	// A spelling outside the System folders, which no sandbox draws, and a
	// link there or in a folder no run reads, on the way from inside them.
	link(at("usr", "bin", "zsh"), at("site", "zsh"))
	link(at("site", "zsh"), at("usr", "bin", "sited"))
	link(at("usr", "bin", "zsh"), at("usr", "secret", "alias"))
	link(at("usr", "secret", "alias"), at("usr", "bin", "secreted"))
	// A .. after a name climbs from a folder the walk does not check.
	link("../bin/../bin/zsh", at("usr", "front", "zsh"))
	link(at("usr", "bin", "gone"), at("usr", "bin", "dangling"))
	// A script runs its interpreter, wherever that is.
	require.NoError(t, os.WriteFile(at("usr", "bin", "wrapper"), []byte("#!"+at("srv", "zsh")+"\n"), 0o700))
	require.NoError(t, os.WriteFile(at("usr", "bin", "empty"), nil, 0o700))
	require.NoError(t, os.WriteFile(at("usr", "bin", "unread"), []byte(nativeMagics[0]), 0o100))
	// More links than one lookup of some kernels follows.
	program(at("usr", "chain", "0"))
	for i := 1; i <= 41; i++ {
		link(strconv.Itoa(i-1), at("usr", "chain", strconv.Itoa(i)))
	}

	for shell, want := range map[string]bool{
		at("usr", "bin", "zsh"):           true,
		at("usr", "bin", "fish"):          true,
		at("bin", "zsh"):                  true,
		at("usr", "chain", "41"):          true,
		at("usr", "bin", "owned"):         false,
		at("usr", "mine", "zsh"):          false,
		at("usr", "mine", "deep", "zsh"):  false,
		at("usr", "mine", "alias"):        false,
		at("usr", "bin", "hopped"):        false,
		at("srv", "zsh"):                  false,
		at("site", "zsh"):                 false,
		at("usr", "bin", "sited"):         false,
		at("usr", "bin", "secreted"):      false,
		at("home", ".local", "bin", "nu"): false,
		at("usr", "front", "zsh"):         false,
		at("usr", "bin", "dangling"):      false,
		at("usr", "var", "zsh"):           false,
		at("usr", "secret", "zsh"):        false,
		at("usr", "bin", "wrapper"):       false,
		at("usr", "bin", "empty"):         false,
		at("usr", "bin", "unread"):        false,
		at("usr", "bin"):                  false,
		at("usr", "bin") + "/../bin/zsh":  false,
		at("usr", "bin") + "//zsh":        false,
		"zsh":                             false,
	} {
		assert.Equal(t, want, trustedShell(shell, writable), shell)
	}
}

// A file's mode tells who may write it, whatever a read-only mount answers:
// its owner always, its group's members when it says so, and anyone when it
// says that.
func TestAFilesModeTellsWhoMayWriteIt(t *testing.T) {
	t.Parallel()
	const user, staff, wheel = 501, 20, 0
	for _, c := range []struct {
		name     string
		mode     os.FileMode
		uid, gid uint32
		want     bool
	}{
		{"root's, closed", 0o755, 0, wheel, false},
		{"the user's, read-only", 0o555, user, wheel, true},
		{"writable by a group of the user's", 0o775, 0, staff, true},
		{"writable by another group", 0o775, 0, wheel, false},
		{"writable by anyone but the user's group", 0o757, 0, staff, false},
		{"writable by anyone", 0o1777, 0, wheel, true},
	} {
		assert.Equal(t, c.want, modeWritable(c.mode, c.uid, c.gid, user, []int{staff}), c.name)
	}
}

// The user can change what they own, whatever its mode, and what the kernel
// lets them write; what cannot be read counts as theirs. So the system's own
// shell is trusted and one in a folder of theirs is not, unless they are root.
func TestTheUserCanWriteWhatTheyOwn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	own := filepath.Join(dir, "fish")
	require.NoError(t, os.WriteFile(own, []byte(nativeMagics[0]), 0o500))
	root := os.Geteuid() == 0

	assert.True(t, userWritable(own))
	assert.True(t, userWritable(filepath.Join(dir, "missing")))
	assert.Equal(t, root, userWritable("/"))
	assert.Equal(t, !root, TrustedShell("/bin/sh"))
	assert.False(t, TrustedShell(own))
}

// A link's target may climb from the link's own folder alone: a .. after a
// name climbs from a folder that can become a link.
func TestALinksTargetClimbsOnlyFromItsOwnFolder(t *testing.T) {
	t.Parallel()
	assert.True(t, climbsFirst("../../Cellar/fish/bin/fish"))
	assert.True(t, climbsFirst("/usr/bin/zsh"))
	assert.False(t, climbsFirst("/usr/../srv/zsh"))
	assert.False(t, climbsFirst("bin/../zsh"))
}

// System closes no folder of the home, so ~/Documents, ~/Desktop and
// ~/Downloads are granted whole like any other.
func TestSystemClosesNoFolderOfTheHome(t *testing.T) {
	t.Parallel()

	home := realpath.Resolved(t.TempDir())
	mkdirs(t, home, "Documents", "Desktop", "Downloads")
	s := &Sandbox{self: "/usr/bin/true"}

	for _, p := range s.System(home).Files.Deny {
		assert.False(t, realpath.Within(p, home), p)
	}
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

	got := s.System(home).Files

	assert.NotContains(t, got.Read, d[0])
	assert.Contains(t, got.Read, d[1])
	assert.NoError(t, Policy{Files: got, Always: AlwaysPolicy{Deny: s.Never(home)}}.Check())
}

func TestNoWriteIsUnderTheHome(t *testing.T) {
	t.Parallel()

	got := NoWrite("/home/me")
	for _, p := range []string{
		"/home/me/.zshrc", "/home/me/.bashrc", "/home/me/.profile", "/home/me/.zshenv", "/home/me/.oh-my-zsh",
		"/home/me/.config/fish", "/home/me/.config/direnv",
	} {
		assert.Contains(t, got, p)
	}
	for _, p := range got {
		assert.True(t, strings.HasPrefix(p, "/home/me/"), p)
	}
	assert.Empty(t, NoWrite(""), "with no home there is nothing under it")
}

// With no grant a run reads no file of a sibling home: not one there at
// launch, not one made after it, and not with a homes' folder the user can
// pass through but not list, as /home at 0711 is to a user who does not own
// it. The run starts all the same.
func TestWithNoGrantASiblingHomeIsUnreadable(t *testing.T) {
	t.Parallel()
	s := confining(t)
	homes := realpath.Resolved(t.TempDir())

	p := systemPolicy(t, s, homes, FilePolicy{}, AlwaysPolicy{})
	assert.Equal(t, map[string]access{"bo/notes": none, "home/notes": none}, accessUnder(t, s, homes, p, "bo/notes", "home/notes"))
	assert.Equal(t, map[string]access{"cy/notes": none}, accessUnder(t, s, homes, p, "cy/notes"), "a home made after the policy")

	if os.Getuid() == 0 {
		return // root lists a folder whatever its mode
	}
	require.NoError(t, os.Chmod(homes, 0o311))
	t.Cleanup(func() { _ = os.Chmod(homes, 0o700) })
	_, err := os.ReadDir(homes)
	require.Error(t, err, "the homes' folder cannot be listed")

	p = systemPolicy(t, s, homes, FilePolicy{}, AlwaysPolicy{})
	assert.Equal(t, map[string]access{"bo/notes": none, "dee/notes": none}, accessUnder(t, s, homes, p, "bo/notes", "dee/notes"), "a policy built while the homes' folder cannot be listed")
}

// A grant of the folder the homes sit in is a grant like any other: it
// reads what the user may read there, a sibling's file included, and the
// user's own denied-always paths stay shut under it.
func TestAGrantOfTheHomesFolderKeepsTheUsersNeverPathsShut(t *testing.T) {
	t.Parallel()
	s := confining(t)
	homes := realpath.Resolved(t.TempDir())

	got := accessOf(t, s, homes, FilePolicy{Read: []string{homes}}, AlwaysPolicy{}, "bo/notes", "home/notes", "home/.ssh/id_ed25519", "home/.kube/config")

	assert.Equal(t, map[string]access{"bo/notes": readOnly, "home/notes": readOnly, "home/.ssh/id_ed25519": none, "home/.kube/config": none}, got)
}
