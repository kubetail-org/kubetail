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

package shellfiles

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// forShell is the shell's own lists, by its base name, then every shell's,
// in the lists' order.
func TestForShellIsTheShellsOwnThenEveryShells(t *testing.T) {
	t.Parallel()

	ls := []list{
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

// ForShell reads the lists of every platform and of this one.
func TestForShellReadsThisPlatformsLists(t *testing.T) {
	t.Parallel()

	files, folders := ForShell("/bin/zsh")
	assert.Contains(t, files, "~/.zshrc")
	assert.Contains(t, files, "~/.cargo/env")
	assert.NotContains(t, files, "~/.bashrc")
	assert.Contains(t, folders, "~/.oh-my-zsh")
}

// Paths is every list's paths and each shell's config folder under the home,
// and none with no home.
func TestPathsIsEveryShellsUnderTheHome(t *testing.T) {
	t.Parallel()

	got := Paths("/home/ana")
	for _, p := range []string{".bash_profile", ".profile", ".zshrc", ".oh-my-zsh", ".config/fish/config.fish", ".cargo/env", ".config/zsh", ".config/fish", ".config/nushell"} {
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
