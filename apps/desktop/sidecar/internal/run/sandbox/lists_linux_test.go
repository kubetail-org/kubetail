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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// System reads the system's folders, /etc whole and openSUSE's CA store, with
// /etc's secret files on Never.
func TestLinuxListsReadTheSystemAndHideItsSecrets(t *testing.T) {
	t.Parallel()

	for _, p := range []string{"/usr", "/etc", "/opt", "/nix/store", "/home/linuxbrew/.linuxbrew", "/snap", "/nix/var/nix/profiles", "/run/current-system", "/var/lib/ca-certificates"} {
		assert.Contains(t, platformLists.System, p)
	}
	for _, p := range []string{
		"/etc/ssh", "/etc/sudoers", "/etc/sudoers.d", "/etc/shadow", "/etc/gshadow", "/etc/krb5.conf", "/etc/krb5.keytab",
		"~/.local/share/keyrings", "~/.config/google-chrome", "~/.config/chromium", "~/.mozilla",
	} {
		assert.Contains(t, platformLists.Never, p)
	}
	assert.Equal(t, []string{"/home/linuxbrew/.linuxbrew/var"}, brewVar)
}

func TestLinuxNoWriteHoldsTheUserServices(t *testing.T) {
	t.Parallel()

	got := NoWrite("/home/me")
	for _, p := range []string{
		"/home/me/.config/systemd", "/home/me/.local/share/systemd/user", "/home/me/.config/environment.d", "/home/me/.config/autostart",
	} {
		assert.Contains(t, got, p)
	}
}

// System's Reads leave out every path Never lists, /root among them, as a
// run's policy denies it always: a Read on one would fail the run's check.
func TestAToolchainLinkToRootIsNotRead(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	if _, err := os.Stat("/root"); err != nil {
		t.Skip("no /root")
	}
	base := realpath.Resolved(t.TempDir())
	home := mkdirs(t, base, "home")[0]
	require.NoError(t, os.Symlink("/root", filepath.Join(home, ".nvm")))
	withLists(t, Lists{Toolchain: []Location{{Name: "nvm", Read: []string{"~/.nvm"}}}})
	s := &Sandbox{self: "/usr/bin/true"}

	got := s.System(home, "/bin/sh")

	assert.NotContains(t, got.Files.Read, filepath.Join(home, ".nvm"))
	assert.Equal(t, []ToolchainReads{{Name: "nvm", Folders: []string{filepath.Join(home, ".nvm")}, Read: []string{}}}, got.Reads.Toolchains)
}

// A startup path that leads into /tmp, which every run has its own of, is
// not read, as no grant may name it.
func TestAStartupLinkOntoAFixedMountIsNotRead(t *testing.T) {
	// withLists changes the package's lists, so this test stays serial.
	home := filepath.Join(testutil.GrantableDir(t), "home")
	// /tmp itself, not t.TempDir, which TMPDIR may move off it.
	fixed, err := os.MkdirTemp("/tmp", "kubetail-fixed-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(fixed) })
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".config", "fish"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(fixed, "zshrc"), nil, 0o600))
	require.NoError(t, os.Symlink(fixed, filepath.Join(home, ".config", "fish", "conf.d")))
	require.NoError(t, os.Symlink(filepath.Join(fixed, "zshrc"), filepath.Join(home, ".zshrc")))
	withLists(t, Lists{Startup: []Startup{{Files: []string{"~/.zshrc"}, Folders: []string{"~/.config/fish/conf.d"}}}})
	s := &Sandbox{self: "/usr/bin/true"}

	assert.Empty(t, s.Startup(home, "/bin/zsh"))
}
