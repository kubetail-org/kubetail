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
	"slices"
	"strings"
)

// sharedLists is what a shell reads as it starts on every platform: each
// shell's startup files, then what any profile commonly loads. Bash reads the
// first of its three login files that exists, and sh and its kin read
// ~/.profile alone.
var sharedLists = []list{
	{Shells: []string{"bash"}, Files: []string{"~/.bash_profile", "~/.bash_login"}},
	{Shells: []string{"bash", "sh", "dash", "ksh", "mksh"}, Files: []string{"~/.profile"}},
	{Shells: []string{"bash"}, Files: []string{"~/.bashrc"}, Folders: []string{"~/.bashrc.d"}},
	// A home .zshenv may set ZDOTDIR to ~/.config/zsh itself.
	{Shells: []string{"zsh"}, Files: []string{
		"~/.zshenv", "~/.zprofile", "~/.zshrc", "~/.zlogin", "~/.zlogout",
		"~/.config/zsh/.zshenv", "~/.config/zsh/.zprofile", "~/.config/zsh/.zshrc", "~/.config/zsh/.zlogin", "~/.config/zsh/.zlogout",
	}, Folders: []string{"~/.zsh", "~/.oh-my-zsh"}},
	{Shells: []string{"fish"}, Files: []string{
		"~/.config/fish/config.fish", "~/.config/fish/fish_variables", "~/.config/fish/fish_plugins",
	}, Folders: []string{"~/.config/fish/conf.d", "~/.config/fish/functions", "~/.config/fish/completions"}},
	{Files: []string{"~/.cargo/env"}, Folders: []string{"~/.config/direnv", "~/.sdkman/bin", "~/.sdkman/src", "~/.sdkman/ext"}},
}

// configFolders is each shell's config folder, whole: a shell may come to run
// any file in one, beyond those a list names.
var configFolders = []string{"~/.config/zsh", "~/.config/fish", "~/.config/nushell"}

// lists is the lists of every platform and of this one.
func lists() []list {
	return slices.Concat(sharedLists, platformLists)
}

// Paths is every list's files and folders, then each shell's config folder,
// with ~/ under home: what any shell may run as it starts. With no home it is
// none.
func Paths(home string) []string {
	if home == "" {
		return nil
	}
	var paths []string
	for _, l := range lists() {
		paths = slices.Concat(paths, l.Files, l.Folders)
	}
	paths = append(paths, configFolders...)
	for i, p := range paths {
		paths[i] = filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(p, "~/")))
	}
	return paths
}

// ForShell is what the shell at shell reads as it starts: the files and
// folders of each list for its base name, then every shell's, in order, each
// as its list spells it.
func ForShell(shell string) (files, folders []string) {
	return forShell(lists(), shell)
}

// forShell is ForShell over ls.
func forShell(ls []list, shell string) (files, folders []string) {
	name := filepath.Base(shell)
	for _, l := range ls {
		if len(l.Shells) == 0 || slices.Contains(l.Shells, name) {
			files = append(files, l.Files...)
			folders = append(folders, l.Folders...)
		}
	}
	return files, folders
}
