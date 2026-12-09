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
	"strings"
)

// sharedLists is what a shell reads as it starts on every platform: each
// shell's startup files, then what any profile commonly loads. Bash reads the
// first of its three login files that exists, and sh and its kin read
// ~/.profile alone.
var sharedLists = []List{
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

// lists is the lists of every platform and of this one.
func lists() []List {
	return slices.Concat(sharedLists, platformLists)
}

// Paths is every list's files and folders, with ~/ under home: what any
// shell may run as it starts, which no folder grant may write. With no home
// it is none.
func Paths(home string) []string {
	var paths []string
	for _, l := range lists() {
		paths = slices.Concat(paths, l.Files, l.Folders)
	}
	if home == "" {
		return nil
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(p, "~/")))
	}
	return out
}

// Reads is what the login shell at shell reads as it starts, beside System:
// the paths for its base name, then every shell's, files before folders, each
// that sb.HomeReads lets a policy read. A run's policy other than the login
// shell's never holds them.
func Reads(sb Sandbox, home, shell string) []string {
	files, folders := forShell(lists(), shell)
	files, folders = sb.HomeReads(home, files, folders)
	return slices.Concat(files, folders)
}

// LinkFolders is the folder each startup file of the shell at shell that is a
// link leads into, as sb.LinkFolders finds it: what Settings suggests a read
// grant for.
func LinkFolders(sb Sandbox, home, shell string) []string {
	files, folders := forShell(lists(), shell)
	return sb.LinkFolders(home, shell, files, folders)
}

// forShell is the files and folders of each of ls for shell's base name, then
// every shell's, in order.
func forShell(ls []List, shell string) (files, folders []string) {
	name := filepath.Base(shell)
	for _, l := range ls {
		if len(l.Shells) == 0 || slices.Contains(l.Shells, name) {
			files = append(files, l.Files...)
			folders = append(folders, l.Folders...)
		}
	}
	return files, folders
}
