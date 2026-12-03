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

package shellstartup

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// fakeSandbox reads every path it is asked about, and leads no link anywhere.
type fakeSandbox struct {
	asked      [][]string
	holdsHomes bool
}

func (f *fakeSandbox) HomeReads(_ string, files, folders []string) ([]string, []string) {
	f.asked = append(f.asked, files, folders)
	return files, folders
}

func (f *fakeSandbox) LinkFolders(_, _ string, files, folders []string) []string {
	f.asked = append(f.asked, files, folders)
	return nil
}

func (f *fakeSandbox) System(string, string) sandbox.System { return sandbox.System{} }

func (f *fakeSandbox) HoldsOtherHomes(string) bool { return f.holdsHomes }

// forShell is the shell's own lists, by its base name, then every shell's,
// in the lists' order.
func TestForShellIsTheShellsOwnThenEveryShells(t *testing.T) {
	t.Parallel()

	ls := []List{
		{Shells: []string{"bash"}, Files: []string{"~/.bash_profile", "~/.bash_login"}},
		{Shells: []string{"sh", "bash"}, Files: []string{"~/.profile"}},
		{Shells: []string{"zsh"}, Files: []string{"~/.zshrc"}, Folders: []string{"~/.zsh"}},
		{Files: []string{"~/.cargo/env"}, Folders: []string{"~/.config/direnv"}},
	}
	files, folders := forShell(ls, "/home/ana", "/bin/bash", nil)
	assert.Equal(t, []string{"~/.bash_profile", "~/.bash_login", "~/.profile", "~/.cargo/env"}, files)
	assert.Equal(t, []string{"~/.config/direnv"}, folders)

	files, folders = forShell(ls, "/home/ana", "/usr/bin/zsh", nil)
	assert.Equal(t, []string{"~/.zshrc", "~/.cargo/env"}, files)
	assert.Equal(t, []string{"~/.zsh", "~/.config/direnv"}, folders)

	files, _ = forShell(ls, "/home/ana", "/usr/bin/fish", nil)
	assert.Equal(t, []string{"~/.cargo/env"}, files)
}

// Reads and LinkFolders ask the sandbox about the shell's paths alone, and
// Reads is its files, then its folders.
func TestReadsAsksTheSandboxAboutTheShellsPaths(t *testing.T) {
	t.Parallel()

	files, folders := forShell(lists(), "/home/ana", "/bin/zsh", nil)
	sb := &fakeSandbox{}

	assert.Equal(t, slices.Concat(files, folders), Reads(sb, "/home/ana", "/bin/zsh", nil))
	assert.Empty(t, LinkFolders(sb, "/home/ana", "/bin/zsh", nil))
	assert.Equal(t, [][]string{files, folders, files, folders}, sb.asked)
}

// Paths is every list's paths under the home, and none with no home.
func TestPathsIsEveryShellsUnderTheHome(t *testing.T) {
	t.Parallel()

	got := Paths("/home/ana", nil)
	for _, p := range []string{".bash_profile", ".profile", ".zshrc", ".oh-my-zsh", ".config/fish/config.fish", ".cargo/env"} {
		assert.Contains(t, got, filepath.Join("/home/ana", p))
	}
	assert.Empty(t, Paths("", nil))
}

func TestNoPathIsOnTwoLists(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for _, p := range Paths("/home/ana", nil) {
		assert.False(t, seen[p], "%s is on two lists, or twice on one", p)
		seen[p] = true
	}
}

// A relocation moves a shell's startup files with it: inside the home, the
// shell reads the named entries there and not the default's; outside it,
// none. Either way, no write grant may reach them.
func TestARelocationMovesTheStartupFiles(t *testing.T) {
	t.Parallel()

	ls := []List{
		{Shells: []string{"zsh"}, Var: "ZDOTDIR", Default: "~", Files: []string{".zshrc"}},
		{Shells: []string{"fish"}, Var: "XDG_CONFIG_HOME", Default: "~/.config", Files: []string{"fish/config.fish"}},
	}
	home := "/home/ana"
	files := func(shell string, r Relocation) []string {
		f, _ := forShell(ls, home, shell, r)
		return f
	}

	assert.Equal(t, []string{"~/.zshrc"}, files("/bin/zsh", nil))
	assert.Equal(t, []string{"/home/ana/zdot/.zshrc"}, files("/bin/zsh", Relocation{"ZDOTDIR": "/home/ana/zdot"}))
	assert.Empty(t, files("/bin/zsh", Relocation{"ZDOTDIR": "/srv/zdot"}))
	assert.Equal(t, []string{"/home/ana/cfg/fish/config.fish"}, files("/bin/fish", Relocation{"XDG_CONFIG_HOME": "/home/ana/cfg"}))
	assert.Equal(t, []string{"~/.config/fish/config.fish"}, files("/bin/fish", Relocation{"ZDOTDIR": "/home/ana/zdot"}))

	paths := Paths(home, Relocation{"ZDOTDIR": "/srv/zdot"})
	assert.Contains(t, paths, "/home/ana/.zshrc")
	assert.Contains(t, paths, "/srv/zdot/.zshrc")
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

// A home that is the homes' folder follows no relocation, since one under it
// may be another account's: the shell's files are read where they are by
// default, never in that account.
func TestAHomeThatIsTheHomesFolderFollowsNoRelocation(t *testing.T) {
	t.Parallel()

	moved := Relocation{"ZDOTDIR": "/home/bo/zdot"}
	sb := &fakeSandbox{holdsHomes: true}

	assert.Contains(t, Reads(sb, "/home", "/bin/zsh", moved), "~/.zshrc")
	assert.NotContains(t, Reads(sb, "/home", "/bin/zsh", moved), "/home/bo/zdot/.zshrc")
	assert.Contains(t, Reads(&fakeSandbox{}, "/home", "/bin/zsh", moved), "/home/bo/zdot/.zshrc")
}
