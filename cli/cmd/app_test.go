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

package cmd

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeHost is a machine for runApp: what it has installed, and what runApp
// asked it to do.
type fakeHost struct {
	goos      string
	programs  map[string]string
	channel   string
	distro    []string
	bundleOK  bool
	windowsOK bool

	started string
	ran     []string
	opened  string
}

func (f *fakeHost) host() appHost {
	return appHost{
		goos: f.goos,
		lookPath: func(file string) (string, error) {
			if path, ok := f.programs[file]; ok {
				return path, nil
			}
			return "", exec.ErrNotFound
		},
		installChannel: func() (string, error) {
			if f.channel == "" {
				return "", errors.New("lookup failed")
			}
			return f.channel, nil
		},
		distro: func() []string { return f.distro },
		windowsAppPath: func() (string, error) {
			if !f.windowsOK {
				return "", errors.New("not installed")
			}
			return `C:\Program Files\Kubetail\kubetail-desktop.exe`, nil
		},
		openBundle: func(id string) error {
			if !f.bundleOK {
				return errors.New("unable to find application")
			}
			f.started = id
			return nil
		},
		startDetached: func(path string) error {
			f.started = path
			return nil
		},
		run: func(argv []string) error {
			f.ran = argv
			return nil
		},
		openURL: func(url string) error {
			f.opened = url
			return nil
		},
	}
}

func TestRunApp_StartsTheInstalledApp(t *testing.T) {
	tests := []struct {
		name string
		host *fakeHost
		want string
	}{
		{"macOS by its bundle id", &fakeHost{goos: "darwin", bundleOK: true}, "com.kubetail.desktop"},
		{"Windows from the registry", &fakeHost{goos: "windows", windowsOK: true}, `C:\Program Files\Kubetail\kubetail-desktop.exe`},
		{"Linux on PATH", &fakeHost{goos: "linux", programs: map[string]string{"kubetail-desktop": "/usr/bin/kubetail-desktop"}}, "/usr/bin/kubetail-desktop"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			require.NoError(t, runApp(tt.host.host(), strings.NewReader(""), &out, false))
			assert.Equal(t, tt.want, tt.host.started)
			assert.Empty(t, out.String())
		})
	}
}

func TestRunApp_ReturnsTheErrorOfAFailedStart(t *testing.T) {
	f := &fakeHost{goos: "linux", programs: map[string]string{"kubetail-desktop": "/usr/bin/kubetail-desktop"}}
	host := f.host()
	host.startDetached = func(string) error { return errors.New("exec format error") }
	assert.EqualError(t, runApp(host, strings.NewReader(""), &bytes.Buffer{}, true), "exec format error")
}

func TestRunApp_WithoutATerminalListsTheOptionsAndFails(t *testing.T) {
	f := &fakeHost{goos: "darwin", programs: map[string]string{"port": "/opt/local/bin/port"}, channel: "macports:kubetail"}
	var out bytes.Buffer
	err := runApp(f.host(), strings.NewReader("1\n"), &out, false)
	assert.ErrorIs(t, err, errAppNotInstalled)
	assert.Equal(t, `Kubetail Desktop is not installed. Install it with:

  1) MacPorts (recommended: MacPorts installed kubetail)
     sudo port install kubetail-desktop
  2) GitHub release
     https://github.com/kubetail-org/kubetail/releases?q=desktop%2F&expanded=true

`, out.String())
	assert.Nil(t, f.ran, "ran a command without a terminal")
}

func TestRunApp_RunsTheChosenCommandOrOpensThePage(t *testing.T) {
	linux := func() *fakeHost {
		return &fakeHost{goos: "linux", programs: map[string]string{"yay": "/usr/bin/yay", "emerge": "/usr/bin/emerge"}, distro: []string{"gentoo"}}
	}

	f := linux()
	require.NoError(t, runApp(f.host(), strings.NewReader("\n"), &bytes.Buffer{}, true))
	assert.Equal(t, []string{"sh", "-c", `ACCEPT_KEYWORDS="~$(portageq envvar ARCH)" emerge dev-util/kubetail-desktop-bin`}, f.ran, "the recommended one by default")

	f = linux()
	var out bytes.Buffer
	require.NoError(t, runApp(f.host(), strings.NewReader("9\nyay\n1\n"), &out, true))
	assert.Equal(t, []string{"yay", "-S", "kubetail-desktop-bin"}, f.ran)
	assert.Contains(t, out.String(), "\"9\" is not an option.\n")
	assert.Contains(t, out.String(), "\"yay\" is not an option.\n")

	f = linux()
	require.NoError(t, runApp(f.host(), strings.NewReader("3\n"), &bytes.Buffer{}, true))
	assert.Equal(t, desktopReleasesURL, f.opened)
	assert.Nil(t, f.ran)
}

func TestRunApp_FailsWhenNoChoiceIsMade(t *testing.T) {
	f := &fakeHost{goos: "windows"}
	err := runApp(f.host(), strings.NewReader("5\n"), &bytes.Buffer{}, true)
	assert.EqualError(t, err, "no choice was made")
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestRunApp_ReturnsTheErrorOfAFailedRead(t *testing.T) {
	f := &fakeHost{goos: "windows"}
	assert.EqualError(t, runApp(f.host(), failingReader{}, &bytes.Buffer{}, true), "read failed")
}

func TestInstallOptions_ListsTheManagersOnPathForTheOSAndTheReleasePage(t *testing.T) {
	all := map[string]string{"port": "p", "add-apt-repository": "a", "yay": "y", "emerge": "e", "winget": "w", "choco": "c", "brew": "b"}
	names := func(goos string, programs map[string]string) []string {
		var names []string
		for _, option := range installOptions((&fakeHost{goos: goos, programs: programs}).host()) {
			names = append(names, option.name)
		}
		return names
	}
	assert.Equal(t, []string{"MacPorts", "GitHub release"}, names("darwin", all))
	assert.Equal(t, []string{"apt (Ubuntu 24.04 or newer)", "AUR (yay)", "GURU (emerge)", "GitHub release"}, names("linux", all))
	assert.Equal(t, []string{"WinGet", "Chocolatey", "GitHub release"}, names("windows", all))
	assert.Equal(t, []string{"GitHub release"}, names("freebsd", all))
	assert.Equal(t, []string{"GitHub release"}, names("linux", nil))
}

func TestRecommendInstallOption(t *testing.T) {
	tests := []struct {
		name   string
		host   *fakeHost
		want   string
		reason string
	}{
		{
			"the manager that installed the CLI",
			&fakeHost{goos: "windows", programs: map[string]string{"winget": "w", "choco": "c"}, channel: "chocolatey"},
			"Chocolatey", "Chocolatey installed kubetail",
		},
		{
			"the manager that installed the CLI over the distro's",
			&fakeHost{goos: "linux", programs: map[string]string{"add-apt-repository": "a", "yay": "y"}, channel: "aur:kubetail-bin", distro: []string{"ubuntu", "debian"}},
			"AUR (yay)", "AUR (yay) installed kubetail",
		},
		{
			"WinGet on Windows",
			&fakeHost{goos: "windows", programs: map[string]string{"winget": "w", "choco": "c"}, channel: "direct"},
			"WinGet", "the usual package manager on Windows",
		},
		{
			"the distro's own manager",
			&fakeHost{goos: "linux", programs: map[string]string{"add-apt-repository": "a", "yay": "y"}, distro: []string{"pop", "ubuntu", "debian"}},
			"apt (Ubuntu 24.04 or newer)", "the package manager of this distribution",
		},
		{
			"the release page when the CLI's manager is absent",
			&fakeHost{goos: "darwin", channel: "macports:kubetail"},
			"GitHub release", "no package manager here installed kubetail or is usual for this system",
		},
		{
			"the release page on a distro with no manager of its own",
			&fakeHost{goos: "linux", programs: map[string]string{"yay": "y"}, distro: []string{"fedora"}},
			"GitHub release", "no package manager here installed kubetail or is usual for this system",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := tt.host.host()
			options := installOptions(host)
			i, reason := recommendInstallOption(host, options)
			assert.Equal(t, tt.want, options[i].name)
			assert.Equal(t, tt.reason, reason)
		})
	}
}

func TestDistroIDs(t *testing.T) {
	release := "NAME=\"Pop!_OS\"\nID=pop\nID_LIKE=\"ubuntu debian\"\nVERSION_ID=\"24.04\"\n# ID=commented\n"
	assert.Equal(t, []string{"pop", "ubuntu", "debian"}, distroIDs([]byte(release), nil))
	assert.Equal(t, []string{"arch"}, distroIDs([]byte("ID='arch'"), nil))
	assert.Nil(t, distroIDs(nil, errors.New("no such file")))
}
