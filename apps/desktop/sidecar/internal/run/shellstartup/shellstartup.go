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

// Package shellstartup names the files and folders each shell reads as it
// starts. The sandbox lets the login shell read them, and no folder grant
// write them, since the host runs them too.
package shellstartup

import "github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"

// List is files and folders that shells read as they start. A path starting
// with ~/ is under the user's home. A path is read only as what its list
// names it: a file must be a regular file, so a folder in a file's place is
// never read whole.
type List struct {
	Shells  []string // the shells' base names; none is every shell
	Files   []string
	Folders []string
}

// Sandbox is what checks the startup paths a policy may read.
type Sandbox interface {
	HomeReads(home string, files, folders []string) (readFiles, readFolders []string)
	LinkFolders(home, shell string, files, folders []string) []string
	System(home, shell string) sandbox.System
}
