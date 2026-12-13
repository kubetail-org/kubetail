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
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// The layouts each manager documents, as the program's resolved path.
func TestPathChannel_KnowsEachManagerByItsDirectory(t *testing.T) {
	user := env(map[string]string{`USERPROFILE`: `C:\Users\u`, `ProgramData`: `C:\ProgramData`})
	tests := []struct {
		name string
		path string
		env  func(string) string
		want string
	}{
		{"krew", `C:\Users\u\.krew\store\kubetail\v0.13.0\kubetail.exe`, user, "krew"},
		{"krew under KREW_ROOT", `D:\krew\store\kubetail\v0.13.0\kubetail.exe`, env(map[string]string{"KREW_ROOT": `D:\krew`}), "krew"},
		{"KREW_ROOT naming the program itself", `C:\Users\u\Downloads\kubetail.exe`, env(map[string]string{"KREW_ROOT": `C:\Users\u\Downloads\kubetail.exe`}), Direct},
		{"krew in another case", `c:\users\U\.KREW\store\kubetail\v0.13.0\kubetail.exe`, user, "krew"},
		{"WinGet per user", `C:\Users\u\AppData\Local\Microsoft\WinGet\Packages\Kubetail.Kubetail_Microsoft.Winget.Source_8wekyb3d8bbwe\kubetail.exe`, user, "winget"},
		{"WinGet per machine", `C:\Program Files\WinGet\Packages\Kubetail.Kubetail_Microsoft.Winget.Source_8wekyb3d8bbwe\kubetail.exe`, user, "winget"},
		{"WinGet in another case", `C:\Users\u\AppData\Local\Microsoft\winget\packages\Kubetail.Kubetail_x\kubetail.exe`, user, "winget"},
		{"Chocolatey", `C:\ProgramData\chocolatey\lib\kubetail\tools\kubetail.exe`, user, "chocolatey"},
		{"Chocolatey under ChocolateyInstall", `D:\choco\lib\kubetail\tools\kubetail.exe`, env(map[string]string{"ChocolateyInstall": `D:\choco`}), "chocolatey"},
		{"Scoop per user", `C:\Users\u\scoop\apps\kubetail\0.13.0\kubetail.exe`, user, "scoop"},
		{"Scoop per user under SCOOP", `D:\scoop\apps\kubetail\0.13.0\kubetail.exe`, env(map[string]string{"SCOOP": `D:\scoop`}), "scoop"},
		{"Scoop global", `C:\ProgramData\scoop\apps\kubetail\0.13.0\kubetail.exe`, user, "scoop"},
		{"Scoop global under SCOOP_GLOBAL", `D:\scoop-global\apps\kubetail\0.13.0\kubetail.exe`, env(map[string]string{"SCOOP_GLOBAL": `D:\scoop-global`}), "scoop"},
		{"a downloaded binary", `C:\Users\u\Downloads\kubetail.exe`, user, Direct},
		{"WinGet's directories apart", `C:\WinGet\x\Packages\kubetail.exe`, user, Direct},
		{"no USERPROFILE", `C:\scoop\apps\kubetail\0.13.0\kubetail.exe`, noEnv, Direct},
		{"a relative SCOOP", `C:\scoop\apps\kubetail\0.13.0\kubetail.exe`, env(map[string]string{"SCOOP": "scoop"}), Direct},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel, err := pathChannel(tt.path, tt.env, unresolved)

			require.NoError(t, err)
			assert.Equal(t, tt.want, channel)
		})
	}
}

// junction makes, in dir, link a junction to the directory target, as Scoop
// makes its apps\<app>\current. A junction needs no privilege, unlike a
// symlink. The names are relative, so cmd parses no part of dir.
func junction(t *testing.T, dir, link, target string) {
	t.Helper()
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// Scoop runs the program through apps\kubetail\current, a junction to the
// installed version.
func TestInstallChannel_KnowsScoopThroughItsCurrentJunction(t *testing.T) {
	scoop := t.TempDir()
	app := filepath.Join(scoop, "apps", "kubetail")
	require.NoError(t, os.MkdirAll(filepath.Join(app, "0.18.3"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(app, "0.18.3", "kubetail.exe"), nil, 0o755))
	junction(t, app, "current", "0.18.3")

	channel, err := installChannel(filepath.Join(app, "current", "kubetail.exe"), env(map[string]string{"SCOOP": scoop}))

	require.NoError(t, err)
	assert.Equal(t, "scoop", channel)
}

func TestResolvePath_FollowsAJunction(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "target"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "target", "kubetail.exe"), nil, 0o755))
	junction(t, dir, "link", "target")
	want, err := resolvePath(filepath.Join(dir, "target", "kubetail.exe"))
	require.NoError(t, err)

	got, err := resolvePath(filepath.Join(dir, "link", "kubetail.exe"))

	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestResolvePath_AMissingPathDoesNotExist(t *testing.T) {
	_, err := resolvePath(filepath.Join(t.TempDir(), "missing", "kubetail.exe"))

	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestResolvePath_RefusesAPathWithANul(t *testing.T) {
	_, err := resolvePath("C:\\kube\x00tail.exe")

	require.Error(t, err)
}

// A removed share holds nothing; a share that refuses the user leaves the
// answer unknown.
func TestNotExist_CountsAMissingShareAsMissing(t *testing.T) {
	assert.ErrorIs(t, notExist(windows.ERROR_BAD_NET_NAME), fs.ErrNotExist)
	assert.ErrorIs(t, notExist(windows.ERROR_BAD_NET_NAME), windows.ERROR_BAD_NET_NAME)
	assert.ErrorIs(t, notExist(windows.ERROR_PATH_NOT_FOUND), fs.ErrNotExist)
	assert.NotErrorIs(t, notExist(windows.ERROR_ACCESS_DENIED), fs.ErrNotExist)
}
