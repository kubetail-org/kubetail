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

// Package rundir makes and removes the folders a Local Server's runs own, each
// named for the Local Server's pid, and holds the lock that tells a sweep which
// Local Server still runs.
package rundir

import (
	"os"
	"path/filepath"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/rootdir"
)

// Paths is the two folders a Local Server's runs make their own in: RunsDir holds
// each sandboxed run's directory, and TmpDir each one's TMPDIR and the login
// shell's.
type Paths struct {
	RunsDir, TmpDir string
}

// RemoveUnder removes path through a root on its parent, so a link the command
// left in it is removed, never followed.
func RemoveUnder(path string) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	return rootdir.RemoveAll(root, filepath.Base(path))
}
