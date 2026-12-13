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
	"runtime"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oauth/browser"
)

// OpenURL opens rawURL in the default browser with an opener that macOS
// charges to itself rather than to Kubetail for privacy permissions. Not
// through Command: the opener hands the URL to LaunchServices and exits, and
// nothing of it needs to end with the sidecar. It returns once the opener has
// started, so an opener that stalls holds up no caller.
func OpenURL(rawURL string) error { // coverage:ignore it opens the real browser, which no test may do
	return openURL(browser.Command, rawURL)
}

// openURL is OpenURL with the opener command picks.
func openURL(command func(goos, rawURL string) (string, []string), rawURL string) error {
	name, args := command(runtime.GOOS, rawURL)
	_, err := startDisclaimed(name, append([]string{name}, args...))
	return err
}
