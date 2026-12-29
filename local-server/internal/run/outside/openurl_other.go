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

//go:build !darwin && !windows

package outside

import "github.com/kubetail-org/kubetail/local-server/internal/lib/oauth/browser"

// OpenURL opens rawURL in the default browser with the plain opener: nothing
// here charges it to Kubetail or ends it with Local-Server.
func OpenURL(rawURL string) error { // coverage:ignore it opens the real browser, which no test may do
	return browser.Open(rawURL)
}
