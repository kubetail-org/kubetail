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

package bash

import (
	"log/slog"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/session"
)

// grantRules is the session's folders as Files rules: each checked again
// against the boundaries this run enforces, since a folder can move or become a
// link after the session's builder checked it, and one that fails is left
// out. It reads the disk.
func (t *Tool) grantRules(folders []session.Folder, open sandbox.FilePolicy, never, noWrite []string) sandbox.FilePolicy {
	if len(folders) == 0 {
		return sandbox.FilePolicy{}
	}
	boundaries := foldercheck.NewBoundaries(never, t.denied, open, t.home, t.relocation, t.links)
	var passed []session.Folder
	for _, f := range folders {
		if err := foldercheck.CheckStored(f.Path, f.Access, boundaries, noWrite); err != nil {
			slog.Info("folder grant left out of a run", "folder", f.Path, "reason", err.Error())
			continue
		}
		passed = append(passed, f)
	}
	return foldercheck.NewSet(passed, boundaries).Policy()
}
