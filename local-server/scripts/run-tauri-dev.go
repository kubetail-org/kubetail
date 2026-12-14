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

// Runs `tauri dev` under this worktree's dev profile, so the dev build of
// each worktree runs beside every other one and beside an installed release.
// `pnpm tauri:dev`, in apps/desktop/, runs it, and passes on its arguments:
//
//	go -C ../../local-server run ./scripts/run-tauri-dev.go [tauri dev arguments]
//
// The profile is `dev-<id>`, the ID a hash of the worktree's root
// (internal/devprofile). It reaches three places:
//
//   - the host, in KUBETAIL_DEV_ID, which src-tauri/build.rs bakes in for its
//     folders and keyring service, and the host passes to the Local Server as
//     --dev-id;
//   - Tauri, in a --config overlay (devprofile.Overlay): the profile's own
//     identifier, and so its own single-instance lock, and the dev server's
//     address;
//   - Vite, in KUBETAIL_DEV_PORT (vite.config.ts).
//
// It refuses to start while something answers on the dev server's port, and
// refuses the arguments that would undo the profile
// (devprofile.CheckTauriFlags).
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"

	"github.com/kubetail-org/kubetail/local-server/internal/app/layout"
	"github.com/kubetail-org/kubetail/local-server/scripts/internal/devprofile"
)

func main() {
	err := run(os.Args[1:])
	// tauri has reported its own failure; only its exit code is passed on.
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		os.Exit(exit.ExitCode())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "run-tauri-dev:", err)
		os.Exit(1)
	}
}

// run runs `tauri dev` with args until it exits.
func run(args []string) error {
	root, err := devprofile.Root()
	if err != nil {
		return err
	}
	if err := devprofile.CheckTauriFlags(args); err != nil {
		return err
	}
	id := devprofile.ID(root)
	profile := layout.Profile(true, id)

	port := devprofile.Port(id)
	if devprofile.Answers(port) {
		return fmt.Errorf("something answers on port %d, perhaps another worktree's dev build; quit it first", port)
	}
	overlay, err := writeOverlay(id, port)
	if err != nil {
		return err
	}
	defer os.Remove(overlay)

	fmt.Fprintf(os.Stderr, "run-tauri-dev: profile %s for %s, dev server on port %d\n", profile, root, port)
	// node runs the Tauri CLI's script: pnpm's Windows shim would pass the
	// arguments through cmd.exe again.
	tauri := filepath.Join("node_modules", "@tauri-apps", "cli", "tauri.js")
	cmd := exec.Command("node", append([]string{tauri, "dev", "--config", overlay}, args...)...)
	cmd.Dir = filepath.Join("..", "apps", "desktop")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(),
		"KUBETAIL_DEV_ID="+id,
		"KUBETAIL_DEV_PORT="+strconv.Itoa(port),
	)
	// Worktrees may share an absolute CARGO_TARGET_DIR, where a build of one
	// would replace the host and Local Server binaries another's running app
	// starts. A target folder set in a Cargo config file stays shared.
	if target := os.Getenv("CARGO_TARGET_DIR"); filepath.IsAbs(target) {
		cmd.Env = append(cmd.Env, "CARGO_TARGET_DIR="+filepath.Join(target, profile))
	}
	// Ctrl-C reaches tauri too; this waits for it to stop, then removes the
	// overlay.
	signal.Ignore(os.Interrupt)
	return cmd.Run()
}

// writeOverlay writes devprofile.Overlay to a temporary file, since a file is
// what `--config` takes on every platform without quoting.
func writeOverlay(id string, port int) (string, error) {
	conf, err := os.ReadFile(filepath.Join("..", "apps", "desktop", "src-tauri", "tauri.conf.json"))
	if err != nil {
		return "", err
	}
	overlay, err := devprofile.Overlay(conf, id, port)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "kubetail-tauri-dev-*.json")
	if err != nil {
		return "", err
	}
	if _, err := f.Write(overlay); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), f.Close()
}
