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
	"fmt"
	"regexp"
)

// DevIDLen is the length of a worktree's dev ID, in hex digits.
const DevIDLen = 7

var devIDPattern = regexp.MustCompile(fmt.Sprintf("^[0-9a-f]{%d}$", DevIDLen))

// IsDevID reports whether id is a worktree's dev ID.
func IsDevID(id string) bool {
	return devIDPattern.MatchString(id)
}

// Profile names whose folders a build uses: empty for a release, `dev` for a
// dev build with no dev ID, and `dev-<id>` for a worktree's dev build. It
// mirrors src-tauri/build.rs's KUBETAIL_DEV_PROFILE.
func Profile(dev bool, devID string) string {
	switch {
	case !dev:
		return ""
	case devID == "":
		return "dev"
	}
	return "dev-" + devID
}

// KeyringService is the keyring service a profile's sign-ins are stored
// under, the product name as the macOS and Windows leaves spell it.
func KeyringService(profile string) string {
	return appDirName(MacOS, profile)
}
