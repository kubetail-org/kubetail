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

package layout

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixture is testdata/layouts.json, which src-tauri/src/paths.rs reads
// too, so the host's layout and this one cannot drift.
type fixture struct {
	Name     string   `json:"name"`
	Platform Platform `json:"platform"`
	Profile  string   `json:"profile"`
	Roots    Roots    `json:"roots"`
	Layout   Layout   `json:"layout"`
}

func readFixture(t *testing.T) []fixture {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "layouts.json"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	dec := json.NewDecoder(f)
	// A kind the fixture names and this side does not fails here.
	dec.DisallowUnknownFields()
	var cases []fixture
	require.NoError(t, dec.Decode(&cases))
	return cases
}

// slashed spells every folder with `/`, as the fixture does.
func slashed(l Layout) Layout {
	for _, dir := range l.fields() {
		*dir = filepath.ToSlash(*dir)
	}
	return l
}

func TestEachPlatformsLayoutIsTheFixtures(t *testing.T) {
	cases := readFixture(t)
	platforms := map[Platform]bool{}
	for _, c := range cases {
		platforms[c.Platform] = true
		t.Run(c.Name, func(t *testing.T) {
			assert.Equal(t, c.Layout, slashed(Of(c.Platform, c.Profile, c.Roots)))
		})
	}
	assert.Equal(t, map[Platform]bool{Linux: true, MacOS: true, Windows: true}, platforms)
}

func TestTheRunningOSTakesItsOwnLayout(t *testing.T) {
	assert.Equal(t, platformOf(runtime.GOOS), Current())
}

func TestEachGOOSMapsToItsPlatform(t *testing.T) {
	want := map[string]Platform{"linux": Linux, "darwin": MacOS, "windows": Windows}
	for goos, platform := range want {
		assert.Equal(t, platform, platformOf(goos), goos)
	}
}

// Dirs is what the Local Server fences, so the expected folders come from the
// fixture's own fields, not from the list Dirs reads: a kind left out of it
// fails here.
func TestDirsIsEveryFolderTheLayoutNames(t *testing.T) {
	f, err := os.ReadFile(filepath.Join("testdata", "layouts.json"))
	require.NoError(t, err)
	var raw []struct {
		Layout map[string]string `json:"layout"`
	}
	require.NoError(t, json.Unmarshal(f, &raw))

	for i, c := range readFixture(t) {
		var want []string
		for _, dir := range raw[i].Layout {
			if dir != "" && !slices.Contains(want, dir) {
				want = append(want, dir)
			}
		}
		l := slashed(Of(c.Platform, c.Profile, c.Roots))
		assert.ElementsMatch(t, want, l.Dirs(), c.Name)
		assert.Equal(t, []string{l.Data, l.Cache}, l.Dirs()[:2], "%s: the server's own come first", c.Name)
	}
}

func TestDirsDropsAnExactDuplicate(t *testing.T) {
	l := Layout{Data: "/d", Cache: "/c", State: "/s", Logs: "/s", App: "/d"}
	assert.Equal(t, []string{"/d", "/c", "/s"}, l.Dirs())
}

// The leaf is the only thing a dev profile changes in the build's own folders.
func TestADevBuildTakesTheDevLeaf(t *testing.T) {
	for _, c := range readFixture(t) {
		l := slashed(Of(c.Platform, c.Profile, c.Roots))
		for _, dir := range l.Dirs() {
			if slices.Contains(l.Others(), dir) {
				continue
			}
			assert.Equal(t, c.Profile != "", strings.Contains(dir, "-"+c.Profile), "%s: %s", c.Name, dir)
		}
	}
}

// Every build, a dev build included, fences a release's config: its name does
// not take the build's profile.
func TestEveryBuildFencesTheReleasesConfig(t *testing.T) {
	for _, c := range readFixture(t) {
		release := slashed(Of(c.Platform, "", c.Roots)).Config
		if release == "" {
			continue
		}
		dirs := slashed(Of(c.Platform, c.Profile, c.Roots)).Dirs()
		assert.Contains(t, dirs, release, c.Name)
		if c.Platform != Windows {
			assert.Contains(t, dirs, c.Roots.Home+"/.config/kubetail", c.Name)
		}
	}
}

// On Linux the variable can differ between processes, so with
// XDG_CONFIG_HOME set both of a release's config folders are fenced.
func TestLinuxFencesTheReleasesConfigUnderXDGConfigHomeAndTheHome(t *testing.T) {
	roots := Roots{Config: "/x/xdg", LocalData: "/x/data", Cache: "/x/cache", State: "/x/state", Home: "/home/x"}
	dirs := slashed(Of(Linux, "dev", roots)).Dirs()
	assert.Contains(t, dirs, "/x/xdg/kubetail")
	assert.Contains(t, dirs, "/home/x/.config/kubetail")

	roots.Config = "/home/x/.config"
	assert.Empty(t, Of(Linux, "dev", roots).ReleaseConfig, "unset, it names the home's folder")
}

// A Windows release keeps its config under %APPDATA%, so a dev build fences
// that folder, and none under the home, which nothing on Windows reads.
func TestAWindowsDevBuildFencesTheReleasesConfig(t *testing.T) {
	roots := Roots{Config: "/r/roaming", LocalData: "/r/local", Cache: "/r/local", Home: "/r/home"}
	release := slashed(Of(Windows, "", roots)).Config

	others := slashed(Of(Windows, "dev", roots)).Others()

	assert.Equal(t, "/r/roaming/Kubetail/config", release)
	assert.Equal(t, []string{release}, others)
}

// Others is a release's config where it is not the build's own.
func TestOthersLeaveOutTheBuildsOwnFolders(t *testing.T) {
	roots := Roots{Config: "/home/x/.config", LocalData: "/home/x/.local/share", Cache: "/home/x/.cache", State: "/home/x/.local/state", Home: "/home/x"}
	assert.Empty(t, slashed(Of(Linux, "", roots)).Others(), "a release's config is its own")
	assert.Equal(t, []string{"/home/x/.config/kubetail"}, slashed(Of(Linux, "dev", roots)).Others())
}
