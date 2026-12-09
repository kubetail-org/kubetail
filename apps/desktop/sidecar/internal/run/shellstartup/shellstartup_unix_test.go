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
type fakeSandbox struct{ asked [][]string }

func (f *fakeSandbox) HomeReads(_ string, files, folders []string) ([]string, []string) {
	f.asked = append(f.asked, files, folders)
	return files, folders
}

func (f *fakeSandbox) LinkFolders(_, _ string, files, folders []string) []string {
	f.asked = append(f.asked, files, folders)
	return nil
}

func (f *fakeSandbox) System(string, string) sandbox.System { return sandbox.System{} }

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
	files, folders := forShell(ls, "/bin/bash")
	assert.Equal(t, []string{"~/.bash_profile", "~/.bash_login", "~/.profile", "~/.cargo/env"}, files)
	assert.Equal(t, []string{"~/.config/direnv"}, folders)

	files, folders = forShell(ls, "/usr/bin/zsh")
	assert.Equal(t, []string{"~/.zshrc", "~/.cargo/env"}, files)
	assert.Equal(t, []string{"~/.zsh", "~/.config/direnv"}, folders)

	files, _ = forShell(ls, "/usr/bin/fish")
	assert.Equal(t, []string{"~/.cargo/env"}, files)
}

// Reads and LinkFolders ask the sandbox about the shell's paths alone, and
// Reads is its files, then its folders.
func TestReadsAsksTheSandboxAboutTheShellsPaths(t *testing.T) {
	t.Parallel()

	files, folders := forShell(lists(), "/bin/zsh")
	sb := &fakeSandbox{}

	assert.Equal(t, slices.Concat(files, folders), Reads(sb, "/home/ana", "/bin/zsh"))
	assert.Empty(t, LinkFolders(sb, "/home/ana", "/bin/zsh"))
	assert.Equal(t, [][]string{files, folders, files, folders}, sb.asked)
}

// Paths is every list's paths under the home, and none with no home.
func TestPathsIsEveryShellsUnderTheHome(t *testing.T) {
	t.Parallel()

	got := Paths("/home/ana")
	for _, p := range []string{".bash_profile", ".profile", ".zshrc", ".oh-my-zsh", ".config/fish/config.fish", ".cargo/env"} {
		assert.Contains(t, got, filepath.Join("/home/ana", p))
	}
	assert.Empty(t, Paths(""))
}

func TestNoPathIsOnTwoLists(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for _, p := range Paths("/home/ana") {
		assert.False(t, seen[p], "%s is on two lists, or twice on one", p)
		seen[p] = true
	}
}
