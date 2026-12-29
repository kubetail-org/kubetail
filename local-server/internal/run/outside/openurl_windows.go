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
	"os/exec"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/oauth/browser"
)

// OpenURL opens rawURL in the default browser. It returns once the opener has
// started, so an opener that stalls holds up no caller.
func OpenURL(rawURL string) error { // coverage:ignore it opens the real browser, which no test may do
	return opener(rawURL).Start()
}

// opener is the command that opens rawURL, outside Local-Server's Job Object:
// a browser that was not already running is the opener's descendant, and must
// outlive Local-Server.
func opener(rawURL string) *exec.Cmd {
	name, args := browser.Command(runtime.GOOS, rawURL)
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
	return cmd
}
