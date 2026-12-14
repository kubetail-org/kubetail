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
// and resyncs its caches. `make clean-desktop-data` runs it from the sidecar
// module:
//
//	go -C sidecar run ./scripts/clean-dev-data.go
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
// It refuses while a dev server runs, whichever profile's, and deletes
// nothing: every dev profile shares one runtime directory, so a socket there
// does not say whose it is.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/layout"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/scripts/internal/cleanup"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/scripts/internal/devprofile"
)

func main() {
	all := flag.Bool("all", false, "clean every dev profile, not only this worktree's")
	flag.Parse()
	if err := run(*all); err != nil {
		fmt.Fprintln(os.Stderr, "clean-dev-data:", err)
		os.Exit(1)
	}
}

func run(all bool) error {
	profiles, err := selected(all)
	if err != nil {
		return err
	}
	if len(profiles) == 0 {
		fmt.Println("no dev profile to clean")
		return nil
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

// clean deletes every top folder of b's layout.
func clean(b cleanup.Build) error {
	l, err := b.Layout(os.Getenv)
	if err != nil {
		return err
	}
	if err := b.RefuseWhileRunning(l); err != nil {
		return err
	}
	for _, dir := range cleanup.TopDirs(l) {
		if err := cleanup.RemoveFolder(dir); err != nil {
			return err
		}
	}
	return nil
}
