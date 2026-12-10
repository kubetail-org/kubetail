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

package outside

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oauth/browser"
)

// OpenURL opens rawURL in the default browser, through the sidecar, which
// makes macOS charge the opener to itself rather than to Kubetail for privacy
// permissions. Not through Command: the opener hands the URL to
// LaunchServices and exits, and nothing of it needs to end with the sidecar.
func OpenURL(rawURL string) error { // coverage:ignore it opens the real browser, which no test may do
	name, args := browser.Command(runtime.GOOS, rawURL)
	_, err := startDisclaimed(name, args)
	return err
}

// startDisclaimed starts name with args through the sidecar's disclaim
// subcommand and returns once the program has started, never waiting for it
// to end: a program that could not start is the subcommand's line as an
// error. It reaps the program once it exits.
func startDisclaimed(name string, args []string) (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil { // coverage:ignore the kernel always knows a running process's own executable
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil { // coverage:ignore only a failed pipe(2) reaches it
		return nil, err
	}
	defer r.Close()
	// The first of ExtraFiles is descriptor 3.
	cmd := exec.Command(self, append([]string{disclaimSubcommand, disclaimStartedFlag, "3", "--", name}, args...)...)
	cmd.ExtraFiles = []*os.File{w}
	err = cmd.Start()
	_ = w.Close()
	if err != nil { // coverage:ignore only a failed fork of the sidecar reaches it
		return nil, err
	}
	// The pipe ends once the spawn closes the subcommand's end, or once the
	// subcommand exits.
	line, _ := io.ReadAll(r)
	if len(line) > 0 {
		_ = cmd.Wait()
		return nil, errors.New(strings.TrimSpace(string(line)))
	}
	go func() { _ = cmd.Wait() }()
	return cmd, nil
}
