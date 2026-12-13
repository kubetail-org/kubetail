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

package updatecheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noEnv is an environment with nothing set.
func noEnv(string) string { return "" }

// unresolved leaves a directory as it is, so a table of layouts does not
// depend on the test machine's symlinks.
func unresolved(dir string) (string, error) { return dir, nil }

// env returns an environment holding vars.
func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// install writes a program at <prefix>/bin/kubetail, and the marker beside it
// when marker is not nil, and returns the program's path.
func install(t *testing.T, prefix string, marker []byte) string {
	t.Helper()
	exe := filepath.Join(prefix, "bin", "kubetail")
	require.NoError(t, os.MkdirAll(filepath.Dir(exe), 0o755))
	require.NoError(t, os.WriteFile(exe, nil, 0o755))
	if marker != nil {
		path := filepath.Join(prefix, "lib", "kubetail", "install-channel")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, marker, 0o644))
	}
	return exe
}

func TestInstallChannel_ReportsTheMarkersFirstLine(t *testing.T) {
	tests := []struct {
		name   string
		marker string
		want   string
	}{
		{"one line", "aur:kubetail-bin\n", "aur:kubetail-bin"},
		{"no newline", "ppa:kubetail/kubetail", "ppa:kubetail/kubetail"},
		{"lines after the first", "guru:dev-util/kubetail\nmore\n", "guru:dev-util/kubetail"},
		{"a CRLF line", "docker\r\n", "docker"},
		{"an empty line", "\n", Unnamed},
		{"an empty file", "", Unnamed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exe := install(t, t.TempDir(), []byte(tt.marker))

			channel, err := installChannel(exe, noEnv)

			require.NoError(t, err)
			assert.Equal(t, tt.want, channel)
		})
	}
}

func TestInstallChannel_IsDirectWithNoMarkerAndNoManagersDirectory(t *testing.T) {
	exe := install(t, t.TempDir(), nil)

	channel, err := installChannel(exe, noEnv)

	require.NoError(t, err)
	assert.Equal(t, Direct, channel)
}

// A file in the marker's way shows there is no marker, as a missing one does.
func TestInstallChannel_IsDirectWhenAFileSitsWhereTheMarkersDirectoryWouldBe(t *testing.T) {
	prefix := t.TempDir()
	exe := install(t, prefix, nil)
	require.NoError(t, os.WriteFile(filepath.Join(prefix, "lib"), nil, 0o644))

	channel, err := installChannel(exe, noEnv)

	require.NoError(t, err)
	assert.Equal(t, Direct, channel)
}

func TestInstallChannel_AProgramOutsideABinDirectoryHasNoMarker(t *testing.T) {
	prefix := t.TempDir()
	install(t, prefix, []byte("ppa:kubetail/kubetail\n"))
	exe := filepath.Join(prefix, "sbin", "kubetail")
	require.NoError(t, os.MkdirAll(filepath.Dir(exe), 0o755))
	require.NoError(t, os.WriteFile(exe, nil, 0o755))

	channel, err := installChannel(exe, noEnv)

	require.NoError(t, err)
	assert.Equal(t, Direct, channel)
}

func TestInstallChannel_TheMarkerWinsOverAManagersDirectory(t *testing.T) {
	krewRoot := t.TempDir()
	exe := install(t, krewRoot, []byte("aur:kubetail-bin\n"))

	channel, err := installChannel(exe, env(map[string]string{"KREW_ROOT": krewRoot}))

	require.NoError(t, err)
	assert.Equal(t, "aur:kubetail-bin", channel)
}

func TestInstallChannel_ALookupThatFailsIsAnErrorNeverDirect(t *testing.T) {
	t.Run("a program that cannot be resolved", func(t *testing.T) {
		channel, err := installChannel(filepath.Join(t.TempDir(), "bin", "kubetail"), noEnv)

		require.Error(t, err)
		assert.Empty(t, channel)
	})

	t.Run("a marker that is a directory", func(t *testing.T) {
		prefix := t.TempDir()
		exe := install(t, prefix, nil)
		require.NoError(t, os.MkdirAll(filepath.Join(prefix, "lib", "kubetail", "install-channel"), 0o755))

		channel, err := installChannel(exe, noEnv)

		require.ErrorIs(t, err, errBadMarker)
		assert.Empty(t, channel)
	})
}

// The prefix may be a directory others can write: a marker that is not a
// short line of a channel id's characters is refused, not printed.
func TestInstallChannel_RefusesAMarkerOthersCouldAbuse(t *testing.T) {
	tests := []struct {
		name   string
		marker string
	}{
		{"terminal escapes", "\x1b]0;owned\a\n"},
		{"a space", "aur kubetail\n"},
		{"direct, which a marker denies", "direct\n"},
		{"over the size limit", strings.Repeat("a", maxMarker+1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exe := install(t, t.TempDir(), []byte(tt.marker))

			channel, err := installChannel(exe, noEnv)

			require.ErrorIs(t, err, errBadMarker)
			assert.Empty(t, channel)
		})
	}
}

func TestInstallChannel_FindsThisProgram(t *testing.T) {
	_, err := InstallChannel()

	assert.NoError(t, err)
}

// A manager's directory that does not exist holds nothing; one that cannot be
// resolved otherwise leaves the answer unknown.
func TestPathChannel_AManagersDirectoryItCannotResolveIsAnError(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("krew", "store", "kubetail", "kubetail"))
	require.NoError(t, err)
	krewRoot := env(map[string]string{"KREW_ROOT": filepath.Dir(filepath.Dir(filepath.Dir(path)))})

	t.Run("missing", func(t *testing.T) {
		missing := func(dir string) (string, error) {
			return "", &fs.PathError{Op: "lstat", Path: dir, Err: fs.ErrNotExist}
		}

		channel, err := pathChannel(path, krewRoot, missing)

		require.NoError(t, err)
		assert.Equal(t, Direct, channel)
	})

	t.Run("refused", func(t *testing.T) {
		refused := func(dir string) (string, error) {
			return "", &fs.PathError{Op: "lstat", Path: dir, Err: fs.ErrPermission}
		}

		channel, err := pathChannel(path, krewRoot, refused)

		require.ErrorIs(t, err, fs.ErrPermission)
		assert.Empty(t, channel)
	})
}
