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

package sandbox

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// System reads the system's folders, /private/etc whole, with its secret
// files on Never under the path System reads them by.
func TestDarwinListsReadTheSystemAndHideItsSecrets(t *testing.T) {
	t.Parallel()

	for _, p := range []string{"/usr", "/private/etc", "/opt", "/Applications", "/nix/store", "/nix/var/nix/profiles", "/run/current-system"} {
		assert.Contains(t, platformLists.System, p)
	}
	for _, p := range []string{
		"/private/etc/ssh", "/private/etc/sudoers", "/private/etc/sudoers.d", "/private/etc/master.passwd",
		"/private/etc/krb5.conf", "/private/etc/krb5.keytab",
		"~/Library/Keychains", "~/Library/Cookies", "~/Library/Application Support/Google/Chrome",
		"~/Library/Application Support/Firefox", "~/Library/Safari",
	} {
		assert.Contains(t, platformLists.Never, p)
	}
	assert.Equal(t, []string{"/opt/homebrew/var", "/usr/local/var"}, brewVar)
}

func TestDarwinNoWriteHoldsLaunchAgents(t *testing.T) {
	t.Parallel()

	assert.Contains(t, NoWrite("/Users/me", nil), "/Users/me/Library/LaunchAgents")
}

// A HOME in another case than the disk's is still the user's own home: it is
// not denied as another user's, so the probe's policy passes its check.
func TestAHomeInAnotherCaseIsNotAnotherUsersHome(t *testing.T) {
	// otherHomesIn changes the package's lists, so this test stays serial.
	parent := canonicalOf(t, t.TempDir())[0]
	d := mkdirs(t, parent, "Me", "other")
	home := filepath.Join(parent, "me")
	skipIfCaseSensitive(t, home)
	otherHomesIn(t, parent)
	s := &Sandbox{self: "/usr/bin/true"}

	assert.Equal(t, []string{d[1]}, otherHomes(home))
	assert.NotContains(t, s.Never(home), d[0])
	require.NoError(t, s.probePolicy("/bin/sh", canonicalOf(t, t.TempDir())[0], home).Check())
}

// A startup link to /dev in another case is not read: the volume folds case,
// so it opens /dev, which every run has its own of.
func TestAStartupLinkToDevInAnotherCaseIsNotRead(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	home := filepath.Join(testutil.GrantableDir(t), "home")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".config", "fish"), 0o700))
	require.NoError(t, os.Symlink("/DEV", filepath.Join(home, ".config", "fish", "conf.d")))
	withLists(t, Lists{Startup: []Startup{{Folders: []string{"~/.config/fish/conf.d"}}}})
	s := &Sandbox{self: "/usr/bin/true"}

	assert.Empty(t, s.Startup(home, "/bin/zsh", nil))
}

// A startup file linked into a folder another startup link reads, spelled in
// another case, suggests no folder: the volume opens both spellings as one.
func TestAStartupLinkIntoAFolderReadInAnotherCaseSuggestsNothing(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	home := filepath.Join(testutil.GrantableDir(t), "home")
	d := mkdirs(t, home, "Dotfiles/zsh")
	require.NoError(t, os.WriteFile(filepath.Join(d[0], "rc"), nil, 0o600))
	require.NoError(t, os.Symlink(filepath.Join(home, "DOTFILES", "zsh", "rc"), filepath.Join(home, ".zshrc")))
	require.NoError(t, os.Symlink(d[0], filepath.Join(home, ".zsh")))
	withLists(t, Lists{Startup: []Startup{{Files: []string{"~/.zshrc"}, Folders: []string{"~/.zsh"}}}})
	s := &Sandbox{self: "/usr/bin/true"}

	assert.Len(t, s.Startup(home, "/bin/zsh", nil), 2)
	assert.Empty(t, s.StartupLinkFolders(home, "/bin/zsh", nil))
}
