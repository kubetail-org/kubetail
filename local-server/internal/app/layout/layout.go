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

// Package layout places Kubetail's folders: the six roots every component
// keeps its files under, and a release's config, which every build fences. It
// mirrors
// `layout` in src-tauri/src/paths.rs, and local-server/internal/app/layout/testdata/layouts.json pins
// the two to one answer for every platform.
package layout

import (
	"path/filepath"
	"runtime"
	"slices"
)

// Platform is the platform a layout is for. Of is a pure function of it, so
// every platform's layout is tested on every OS.
type Platform string

const (
	Linux   Platform = "linux"
	MacOS   Platform = "macos"
	Windows Platform = "windows"
)

// Current is the platform this build runs on.
func Current() Platform {
	return platformOf(runtime.GOOS)
}

// platformOf is the platform of goos, a pure function so every OS tests every
// arm.
func platformOf(goos string) Platform {
	switch goos {
	case "linux":
		return Linux
	case "darwin":
		return MacOS
	}
	return Windows
}

// Roots are the platform folders Kubetail's own hang off, read by RootsFromEnv.
type Roots struct {
	// Config is empty when the platform names no config root.
	Config    string `json:"config"`
	LocalData string `json:"local_data"`
	Cache     string `json:"cache"`
	Home      string `json:"home"`
	// State is XDG's state root, which only Linux reads.
	State string `json:"state"`
}

// Layout is where each kind of folder sits on one platform, whether or not it
// exists. An empty field is a kind the platform does not have. Its JSON is
// what the Local Server reports to the host before READY.
type Layout struct {
	// App is the folder macOS and Windows keep several kinds in.
	App string `json:"app,omitempty"`
	// AppOnConfigRoot is Windows' app folder on the config root, which holds
	// the config alone. It is App when the config root is the local data root.
	AppOnConfigRoot string `json:"app_on_config_root,omitempty"`
	Data            string `json:"data"`
	Config          string `json:"config,omitempty"`
	State           string `json:"state"`
	Cache           string `json:"cache"`
	Logs            string `json:"logs"`
	// Runtime is Windows' alone: on Unix the host places it under the
	// session's runtime root, which a squatted name can move.
	Runtime string `json:"runtime,omitempty"`

	// A release's config, fenced whatever this build's profile: a person's
	// files there steer Kubetail. HomeConfig is Unix's `~/.config/kubetail`.
	// ReleaseConfig is a release's `<config>`, set only when it is another
	// folder: Windows', and Linux's under an `XDG_CONFIG_HOME`, which can
	// differ between processes. A missing one is made at start (makeFolders).
	HomeConfig    string `json:"home_config,omitempty"`
	ReleaseConfig string `json:"release_config,omitempty"`
}

// ownFields is each of this build's folders, the Local Server's first.
func (l *Layout) ownFields() []*string {
	return []*string{&l.Data, &l.Cache, &l.Logs, &l.Config, &l.State, &l.Runtime, &l.App, &l.AppOnConfigRoot}
}

// fields is every folder of l, this build's first and a release's config
// last.
func (l *Layout) fields() []*string {
	return append(l.ownFields(), &l.HomeConfig, &l.ReleaseConfig)
}

// named is each folder fields names, once, in order.
func named(fields []*string) []string {
	var dirs []string
	for _, dir := range fields {
		if *dir != "" && !slices.Contains(dirs, *dir) {
			dirs = append(dirs, *dir)
		}
	}
	return dirs
}

// Dirs is every folder l names, the Local Server's data and cache first, each once:
// what the file tools and the sandbox fence.
func (l Layout) Dirs() []string {
	return named(l.fields())
}

// Own is each folder of Dirs that is this build's, which it makes.
func (l Layout) Own() []string {
	return named(l.ownFields())
}

// Others is a release's config folders that are not this build's own: fenced,
// and never deleted with this build's.
func (l Layout) Others() []string {
	return l.Dirs()[len(l.Own()):]
}

// appDirName is the leaf each folder takes under its root: the product name,
// and `-<profile>` for a dev build, so a dev run never shares an installed
// release's folders. Linux, like `~/.config` on every OS, names folders in
// lowercase; macOS and Windows show the product name.
func appDirName(platform Platform, profile string) string {
	name := "Kubetail"
	if platform == Linux {
		name = "kubetail"
	}
	if profile != "" {
		name += "-" + profile
	}
	return name
}

// Of places each kind on platform, in a folder of its own:
//
//   - Linux gives every kind a root (XDG's), so each is a leaf on its root.
//   - macOS keeps the cache and the logs in the platform's folders for them,
//     the config in `~/.config` (its root, RootsFromEnv), where a person can
//     type it, and the data and state in one app folder.
//   - Windows keeps every local kind in one app folder under the local data
//     root, the logs in the state, and the config in an app folder on the
//     config root.
//
// Every platform also names a release's config (Layout.HomeConfig).
// profile is the build's (Profile): empty for a release.
func Of(platform Platform, profile string, roots Roots) Layout {
	l := own(platform, profile, roots)
	if platform != Windows {
		l.HomeConfig = joinIf(roots.Home, filepath.Join(".config", appDirName(Linux, "")))
	}
	if release := own(platform, "", roots).Config; release != l.HomeConfig {
		l.ReleaseConfig = release
	}
	return l
}

// own is this build's folders on platform.
func own(platform Platform, profile string, roots Roots) Layout {
	leaf := appDirName(platform, profile)
	app := filepath.Join(roots.LocalData, leaf)
	switch platform {
	case Linux:
		state := filepath.Join(roots.State, leaf)
		return Layout{
			Data:   app,
			Config: joinIf(roots.Config, leaf),
			State:  state,
			Cache:  filepath.Join(roots.Cache, leaf),
			Logs:   filepath.Join(state, "logs"),
		}
	case MacOS:
		return Layout{
			App:    app,
			Data:   filepath.Join(app, "data"),
			Config: joinIf(roots.Config, appDirName(Linux, profile)),
			State:  filepath.Join(app, "state"),
			Cache:  filepath.Join(roots.Cache, leaf),
			Logs:   filepath.Join(roots.Home, "Library", "Logs", leaf),
		}
	}
	appOnConfigRoot := joinIf(roots.Config, leaf)
	return Layout{
		App:             app,
		AppOnConfigRoot: appOnConfigRoot,
		Data:            filepath.Join(app, "data"),
		Config:          joinIf(appOnConfigRoot, "config"),
		State:           filepath.Join(app, "state"),
		Cache:           filepath.Join(app, "cache"),
		Logs:            filepath.Join(app, "state", "logs"),
		Runtime:         filepath.Join(app, "runtime"),
	}
}

// joinIf is name on root, or empty when there is no root.
func joinIf(root, name string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, name)
}
