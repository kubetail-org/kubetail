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

//go:build ignore

// Deletes a dev profile's data, cache, config and state directories, so the
// next `pnpm tauri:dev` starts from an empty database and default settings,
// and resyncs its caches.
// With -window-state it deletes only the saved window frame, so the next dev
// launch opens at the default size. Run from the sidecar module:
//
//	go -C sidecar run ./scripts/clean-dev-data.go                 # `make clean-desktop-data`
//	go -C sidecar run ./scripts/clean-dev-data.go -window-state   # `make clean-desktop-window`
//
// By default it deletes this worktree's profile (internal/devprofile). -all
// deletes every dev profile, the plain `dev` one of a build made without the
// wrapper included.
//
// The folders are the sidecar's own layout for a dev build, read from the same
// roots (internal/app/layout) by scripts/internal/cleanup, so this deletes
// what the app uses. A dev profile's leaf always holds `-dev`, so an installed
// release's folders are never touched. It is Go rather than shell so it runs
// on Windows too. `make uninstall-desktop` is the release's counterpart. It
// leaves the profiles' keyring entries alone.
//
// It does not check for a running dev app: quit them first. A running app
// keeps the files it has open and may write some back as it quits; on
// Windows its open files cannot be deleted, so the run fails partway. On
// Linux, -window-state needs an absolute HOME even when XDG_STATE_HOME is set.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/layout"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/scripts/internal/cleanup"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/scripts/internal/devprofile"
)

// windowStateFile is src-tauri/src/window_state.rs's FILE_NAME.
const windowStateFile = "window-state.json"

func main() {
	windowState := flag.Bool("window-state", false, "delete only the saved window frame")
	all := flag.Bool("all", false, "clean every dev profile, not only this worktree's")
	flag.Parse()
	if err := run(*windowState, *all); err != nil {
		fmt.Fprintln(os.Stderr, "clean-dev-data:", err)
		os.Exit(1)
	}
}

func run(windowState, all bool) error {
	profiles, err := selected(all)
	if err != nil {
		return err
	}
	if len(profiles) == 0 {
		fmt.Println("no dev profile to clean")
		return nil
	}
	clean := cleanAll
	if windowState {
		clean = cleanWindowState
	}
	var failed []error
	for _, profile := range profiles {
		if err := clean(cleanup.Build{Profile: profile}); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", profile, err))
		}
	}
	return errors.Join(failed...)
}

// selected is the profiles to clean: this worktree's, or every dev profile.
func selected(all bool) ([]string, error) {
	if !all {
		root, err := devprofile.Root()
		if err != nil {
			return nil, err
		}
		return []string{layout.Profile(true, devprofile.ID(root))}, nil
	}
	plain, err := cleanup.PlainDev.Layout(os.Getenv)
	if err != nil {
		return nil, err
	}
	return cleanup.DevProfiles(plain)
}

// stateOnly is the environment with every root but the state's unset, so
// they fall back under the home and a bad one does not stop a cleanup that
// reads the state alone.
func stateOnly(name string) string {
	switch name {
	case "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME":
		return ""
	}
	return os.Getenv(name)
}

// cleanAll deletes every top folder of b's layout.
func cleanAll(b cleanup.Build) error {
	l, err := b.Layout(os.Getenv)
	if err != nil {
		return err
	}
	for _, dir := range cleanup.TopDirs(l) {
		if err := cleanup.RemoveFolder(dir); err != nil {
			return err
		}
	}
	return nil
}

// cleanWindowState deletes b's saved window frame.
func cleanWindowState(b cleanup.Build) error {
	l, err := b.Layout(stateOnly)
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(l.State, windowStateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
