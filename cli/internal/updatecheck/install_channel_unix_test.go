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

package updatecheck

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstallChannel_FollowsTheProgramsSymlinks(t *testing.T) {
	exe := install(t, t.TempDir(), []byte("copr:kubetail/kubetail\n"))
	link := filepath.Join(t.TempDir(), "bin", "kubetail")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink(exe, link))

	channel, err := installChannel(link, noEnv)

	require.NoError(t, err)
	assert.Equal(t, "copr:kubetail/kubetail", channel)
}

// The layouts each manager documents, as the program's resolved path.
func TestPathChannel_KnowsEachManagerByItsDirectory(t *testing.T) {
	home := env(map[string]string{"HOME": "/home/u"})
	tests := []struct {
		name string
		path string
		env  func(string) string
		want string
	}{
		{"Homebrew on Apple silicon", "/opt/homebrew/Cellar/kubetail/0.13.0/bin/kubetail", home, "homebrew"},
		{"Homebrew on Intel", "/usr/local/Cellar/kubetail/0.13.0/bin/kubetail", home, "homebrew"},
		{"Homebrew on Linux", "/home/linuxbrew/.linuxbrew/Cellar/kubetail/0.13.0/bin/kubetail", home, "homebrew"},
		{"Nix", "/nix/store/0c1zb1ka2ryk6b6hd8l9f5rk3zrj8bvm-kubetail-0.13.0/bin/kubetail", home, "nix"},
		{"Snap", "/snap/kubetail/42/kubetail", home, "snap"},
		{"krew", "/home/u/.krew/store/kubetail/v0.13.0/kubetail", home, "krew"},
		{"krew under KREW_ROOT", "/opt/krew/store/kubetail/v0.13.0/kubetail", env(map[string]string{"HOME": "/home/u", "KREW_ROOT": "/opt/krew"}), "krew"},
		{"asdf", "/home/u/.asdf/installs/kubetail/0.13.0/bin/kubetail", home, "asdf"},
		{"asdf under ASDF_DATA_DIR", "/opt/asdf/installs/kubetail/0.13.0/bin/kubetail", env(map[string]string{"HOME": "/home/u", "ASDF_DATA_DIR": "/opt/asdf"}), "asdf"},
		{"install.sh", "/usr/local/bin/kubetail", home, Direct},
		{"a user's bin", "/home/u/.local/bin/kubetail", home, Direct},
		{"a directory that starts with a manager's", "/home/u/.krew-old/kubetail", home, Direct},
		{"a file named like a manager's directory", "/home/u/Cellar", home, Direct},
		{"no HOME", "/.krew/store/kubetail/v0.13.0/kubetail", noEnv, Direct},
		{"KREW_ROOT naming the program itself", "/home/u/Downloads/kubetail", env(map[string]string{"KREW_ROOT": "/home/u/Downloads/kubetail"}), Direct},
		{"a relative KREW_ROOT", "/krew/store/kubetail/v0.13.0/kubetail", env(map[string]string{"KREW_ROOT": "krew"}), Direct},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel, err := pathChannel(tt.path, tt.env, unresolved)

			require.NoError(t, err)
			assert.Equal(t, tt.want, channel)
		})
	}
}

func TestInstallChannel_ResolvesAManagersDirectorysSymlinks(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "krew")
	require.NoError(t, os.Symlink(root, link))
	exe := install(t, filepath.Join(root, "store", "kubetail"), nil)

	channel, err := installChannel(exe, env(map[string]string{"KREW_ROOT": link}))

	require.NoError(t, err)
	assert.Equal(t, "krew", channel)
}

// A FIFO would block the read until someone writes to it.
func TestInstallChannel_RefusesAMarkerThatIsAFIFO(t *testing.T) {
	prefix := t.TempDir()
	exe := install(t, prefix, nil)
	marker := filepath.Join(prefix, "lib", "kubetail", "install-channel")
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
	require.NoError(t, syscall.Mkfifo(marker, 0o644))

	channel, err := installChannel(exe, noEnv)

	require.ErrorIs(t, err, errBadMarker)
	assert.Empty(t, channel)
}

// A symlink could point anywhere, so the marker is opened without following
// one.
func TestInstallChannel_RefusesAMarkerThatIsASymlink(t *testing.T) {
	prefix := t.TempDir()
	exe := install(t, prefix, nil)
	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(target, []byte("docker\n"), 0o644))
	marker := filepath.Join(prefix, "lib", "kubetail", "install-channel")
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
	require.NoError(t, os.Symlink(target, marker))

	channel, err := installChannel(exe, noEnv)

	require.Error(t, err)
	assert.Empty(t, channel)
}

func TestInstallChannel_AMarkerItCannotReadIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	tests := []struct {
		name   string
		locked string // under the prefix
	}{
		{"an unreadable marker", "lib/kubetail/install-channel"},
		{"an unreadable directory", "lib/kubetail"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prefix := t.TempDir()
			exe := install(t, prefix, []byte("docker\n"))
			locked := filepath.Join(prefix, filepath.FromSlash(tt.locked))
			require.NoError(t, os.Chmod(locked, 0))
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

			channel, err := installChannel(exe, noEnv)

			require.Error(t, err)
			assert.NotErrorIs(t, err, errBadMarker)
			assert.Empty(t, channel)
		})
	}
}
