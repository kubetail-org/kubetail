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

	assert.Contains(t, NoWrite("/Users/me"), "/Users/me/Library/LaunchAgents")
}

// A HOME in another case than the disk's is still the user's own home: the
// probe's policy passes its check.
func TestAHomeInAnotherCaseIsTheUsersOwn(t *testing.T) {
	t.Parallel()
	parent := canonicalOf(t, t.TempDir())[0]
	mkdirs(t, parent, "Me")
	home := filepath.Join(parent, "me")
	skipIfCaseSensitive(t, home)
	s := &Sandbox{self: "/usr/bin/true"}

	require.NoError(t, s.probePolicy("/bin/sh", canonicalOf(t, t.TempDir())[0], home).Check())
}

// With no grant a run reads no file of another account's folder under
// /Users, by that name or by the data volume's, /System/Volumes/Data/Users:
// /Users/Shared stands in for a sibling's home, since a test can write there.
func TestASiblingsFileIsUnreadableThroughEitherSpellingOfUsers(t *testing.T) {
	t.Parallel()
	s := confining(t)
	f, err := os.CreateTemp("/Users/Shared", "kubetail-test-*")
	if err != nil {
		t.Skipf("no file can be made in /Users/Shared: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	_, err = f.WriteString("secret")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	onData := filepath.Join("/System/Volumes/Data", f.Name())
	if _, err := os.Stat(onData); err != nil {
		t.Skip("no data volume at /System/Volumes/Data")
	}
	home := mkdirs(t, canonicalOf(t, t.TempDir())[0], "home")[0]
	r := Run{
		Shell: "/bin/sh", Args: []string{"-c", "cat '" + f.Name() + "' '" + onData + "' 2>/dev/null; echo started"},
		Dir: "/", Env: []string{"PATH=/usr/bin:/bin"},
		Policy: Policy{Files: s.System(home, "/bin/sh").Files, Always: AlwaysPolicy{Deny: s.Never(home)}},
	}

	out, err := command(t, s, t.Context(), r).Output()

	require.NoError(t, err)
	assert.Equal(t, "started\n", withoutCoverWarning(out))
}
