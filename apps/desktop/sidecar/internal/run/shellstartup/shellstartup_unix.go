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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
)

// sharedLists is what a shell reads as it starts on every platform: each
// shell's startup files, then what any profile commonly loads. Bash reads the
// first of its three login files that exists, and sh and its kin read
// ~/.profile alone.
var sharedLists = []List{
	{Shells: []string{"bash"}, Files: []string{"~/.bash_profile", "~/.bash_login"}},
	{Shells: []string{"bash", "sh", "dash", "ksh", "mksh"}, Files: []string{"~/.profile"}},
	{Shells: []string{"bash"}, Files: []string{"~/.bashrc"}, Folders: []string{"~/.bashrc.d"}},
	// ZDOTDIR moves zsh's files, and a home .zshenv may set it to
	// ~/.config/zsh itself.
	{Shells: []string{"zsh"}, Var: "ZDOTDIR", Default: "~", Files: []string{".zshenv", ".zprofile", ".zshrc", ".zlogin", ".zlogout"}},
	{Shells: []string{"zsh"}, Files: []string{
		"~/.config/zsh/.zshenv", "~/.config/zsh/.zprofile", "~/.config/zsh/.zshrc", "~/.config/zsh/.zlogin", "~/.config/zsh/.zlogout",
	}, Folders: []string{"~/.zsh", "~/.oh-my-zsh"}},
	{Shells: []string{"fish"}, Var: "XDG_CONFIG_HOME", Default: "~/.config", Files: []string{
		"fish/config.fish", "fish/fish_variables", "fish/fish_plugins",
	}, Folders: []string{"fish/conf.d", "fish/functions", "fish/completions"}},
	{Files: []string{"~/.cargo/env"}, Folders: []string{"~/.config/direnv", "~/.sdkman/bin", "~/.sdkman/src", "~/.sdkman/ext"}},
}

// lists is the lists of every platform and of this one.
func lists() []List {
	return slices.Concat(sharedLists, platformLists)
}

// Paths is every list's files and folders, where each shell reads them by
// default and where r moves them, with ~/ under home: what any shell may run
// as it starts, which no folder grant may write. With no home it is none.
func Paths(home string, r Relocation) []string {
	var paths []string
	for _, l := range lists() {
		paths = slices.Concat(paths, l.files(nil), l.folders(nil))
		if r[l.Var] != "" {
			paths = slices.Concat(paths, l.files(r), l.folders(r))
		}
	}
	if home == "" {
		return nil
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		if rel, under := strings.CutPrefix(p, "~/"); under {
			p = filepath.Join(home, filepath.FromSlash(rel))
		}
		out[i] = p
	}
	return out
}

// Reads is what the login shell at shell reads as it starts, beside System:
// the paths for its base name, then every shell's, under home or where r
// moves them, files before folders, each that sb.HomeReads lets a policy
// read. A relocation outside home opens nothing there, and a home that holds
// the homes' folder follows none, since a relocation under it may be another
// account's. A run's policy other than the login shell's never holds them.
func Reads(sb Sandbox, home, shell string, r Relocation) []string {
	files, folders := forShell(lists(), home, shell, followed(sb, home, r))
	files, folders = sb.HomeReads(home, files, folders)
	return slices.Concat(files, folders)
}

// LinkFolders is the folder each startup file of the shell at shell that is a
// link leads into, as sb.LinkFolders finds it: what Settings suggests a read
// grant for.
func LinkFolders(sb Sandbox, home, shell string, r Relocation) []string {
	files, folders := forShell(lists(), home, shell, followed(sb, home, r))
	return sb.LinkFolders(home, shell, files, folders)
}

// followed is r, or none for a home that holds the homes' folder.
func followed(sb Sandbox, home string, r Relocation) Relocation {
	if sb.HoldsOtherHomes(home) {
		return nil
	}
	return r
}

// forShell is the files and folders of each of ls for shell's base name, then
// every shell's, in order, where r moves them; a list r moves outside home
// adds none.
func forShell(ls []List, home, shell string, r Relocation) (files, folders []string) {
	name := filepath.Base(shell)
	for _, l := range ls {
		if len(l.Shells) > 0 && !slices.Contains(l.Shells, name) {
			continue
		}
		if root := r[l.Var]; root != "" && !realpath.Under(root, home) {
			continue
		}
		files = append(files, l.files(r)...)
		folders = append(folders, l.folders(r)...)
	}
	return files, folders
}
