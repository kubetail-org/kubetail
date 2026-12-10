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
	"bytes"
	"fmt"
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
	return runDisclaimed(name, args)
}

// runDisclaimed runs name with args through the sidecar's disclaim
// subcommand and waits for it, which for the opener is until LaunchServices
// has the URL. A program that could not start, or failed, is an error with
// the first line it or the subcommand wrote on stderr.
func runDisclaimed(name string, args []string) error {
	self, err := os.Executable()
	if err != nil { // coverage:ignore the kernel always knows a running process's own executable
		return err
	}
	var stderr bytes.Buffer
	cmd := exec.Command(self, disclaimArgs(name, args)...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		line, _, _ := strings.Cut(stderr.String(), "\n")
		return fmt.Errorf("open %s: %s: %w", name, line, err)
	}
	return nil
}
