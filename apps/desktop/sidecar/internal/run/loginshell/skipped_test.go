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

//go:build unix

package loginshell

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eligibleAll is an Eligible that passes every path and records each it was
// asked about.
func eligibleAll(asked *[]string) func(string) bool {
	return func(p string) bool {
		*asked = append(*asked, p)
		return true
	}
}

// A hidden read that a grant would fix reports the folder holding it.
func TestAHiddenReadReportsItsFolder(t *testing.T) {
	home := t.TempDir()
	script := filepath.Join(home, "work", "shell", "setup.sh")
	var asked []string

	folders := SkippedFolders([]Lookup{{Path: script}}, SkipScope{Home: home, Eligible: eligibleAll(&asked)})

	assert.Equal(t, []string{filepath.Dir(script)}, folders)
	assert.Equal(t, []string{script}, asked)
}

// A lookup on or under a protected path is an expected denial, through an
// alias too, and its path is never checked.
func TestAProtectedLookupIsIgnored(t *testing.T) {
	home := t.TempDir()
	kube, private := filepath.Join(home, ".kube"), filepath.Join(home, "kubetail-data")
	require.NoError(t, os.MkdirAll(kube, 0o700))
	require.NoError(t, os.Symlink(kube, filepath.Join(home, "kube-alias")))
	lookups := []Lookup{
		{Path: kube},
		{Path: filepath.Join(kube, "config")},
		{Path: filepath.Join(home, "kube-alias", "config")},
		{Path: filepath.Join(private, "app.db")},
	}
	var asked []string

	folders := SkippedFolders(lookups, SkipScope{Home: home, Protected: []string{kube, private}, Eligible: eligibleAll(&asked)})

	assert.Empty(t, folders)
	assert.Empty(t, asked)
}

// A PATH folder and a command looked up directly in one are command search;
// a deeper file under the same folder is not. A relative PATH entry names the
// folder the shell was in, which no lookup is compared against, whatever
// this process's own folder.
func TestACommandSearchIsIgnoredButNotItsSubtree(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	bin := filepath.Join(home, "work", "bin")
	deeper := filepath.Join(bin, "lib", "setup.sh")
	relative := filepath.Join(home, "bin", "tool")
	lookups := []Lookup{{Path: bin}, {Path: filepath.Join(bin, "kubectl")}, {Path: deeper}, {Path: relative}}
	var asked []string

	folders := SkippedFolders(lookups, SkipScope{Home: home, Search: []string{"", "bin", "/usr/bin", bin + "/"}, Eligible: eligibleAll(&asked)})

	assert.Equal(t, []string{filepath.Dir(deeper), filepath.Dir(relative)}, folders)
	assert.Equal(t, []string{deeper, relative}, asked)
}

// A write is never a read a grant would fix, and Zsh's dump cache is ignored
// directly in the home or ZDOTDIR alone.
func TestAWriteAndAZshDumpAreIgnored(t *testing.T) {
	home := t.TempDir()
	zdot := filepath.Join(home, ".config", "zsh")
	elsewhere := filepath.Join(home, "work", ".zcompdump")
	lookups := []Lookup{
		{Path: filepath.Join(home, "work", "history"), Write: true},
		{Path: filepath.Join(home, ".zcompdump")},
		{Path: filepath.Join(home, ".zcompdump-host-5.9")},
		{Path: filepath.Join(zdot, ".zcompdump-host-5.9.zwc")},
		{Path: elsewhere},
	}
	var asked []string

	folders := SkippedFolders(lookups, SkipScope{Home: home, ZDotDir: zdot, Eligible: eligibleAll(&asked)})

	assert.Equal(t, []string{filepath.Dir(elsewhere)}, folders)
	assert.Equal(t, []string{elsewhere}, asked)
}

// A folder is offered once, in the order first looked up, at most
// maxSkippedFolders of them; a path Eligible refuses offers nothing, and once
// a folder is offered or the list is full no path is checked for it.
func TestFoldersAreDeduplicatedAndCapped(t *testing.T) {
	home := t.TempDir()
	refused := filepath.Join(home, "refused", "setup.sh")
	lookups := []Lookup{{Path: refused}}
	var want []string
	for i := range maxSkippedFolders + 2 {
		dir := filepath.Join(home, "dir"+strconv.Itoa(i))
		lookups = append(lookups, Lookup{Path: filepath.Join(dir, "a")}, Lookup{Path: filepath.Join(dir, "b")})
		if i < maxSkippedFolders {
			want = append(want, dir)
		}
	}
	var asked []string
	eligible := func(p string) bool {
		asked = append(asked, p)
		return p != refused
	}

	folders := SkippedFolders(lookups, SkipScope{Home: home, Eligible: eligible})

	assert.Equal(t, want, folders)
	assert.Len(t, asked, 1+maxSkippedFolders)
}

// A lookup in a kernel interface is a program probing the machine, as every Go
// program reads /sys/kernel/mm/transparent_hugepage at start, never a startup
// file.
func TestAKernelInterfaceLookupIsIgnored(t *testing.T) {
	home := t.TempDir()
	lookups := []Lookup{
		{Path: "/sys/kernel/mm/transparent_hugepage/hpage_pmd_size"},
		{Path: "/proc/sys/kernel/osrelease"},
		{Path: "/dev/shm/x"},
	}
	var asked []string

	folders := SkippedFolders(lookups, SkipScope{Home: home, Eligible: eligibleAll(&asked)})

	assert.Empty(t, folders)
	assert.Empty(t, asked)
}
