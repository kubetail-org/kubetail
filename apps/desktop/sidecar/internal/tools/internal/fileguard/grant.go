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

package fileguard

import (
	"context"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/session"
)

// Hidden is what the sandbox keeps shut under any grant, each path as the
// sandbox lists it: Never, the denied-always list with Kubetail's directories,
// and Closed, the closed folders a grant inside one opens. A file tool skips
// no request for a path in it; it is never made, and a path in it that does
// not exist matches nothing. It is resolved each time it is compared, so a
// link on the list that is retargeted is caught at its target now.
type Hidden struct {
	Never, Closed []string
}

// resolvePaths is realpath.ResolvedAll, or a test's stand-in.
var resolvePaths = realpath.ResolvedAll

// resolved is h with every path's links followed. It reads the disk.
func (h Hidden) resolved() Hidden {
	return Hidden{Never: resolvePaths(h.Never), Closed: resolvePaths(h.Closed)}
}

// WithHidden is f knowing what the sandbox keeps shut: hidden answers it, read
// from a snapshot, so asking touches no disk.
func (f Fence) WithHidden(hidden func() (never, closed []string)) Fence {
	f.hidden = hidden
	return f
}

// Hidden is what f knows the sandbox keeps shut, and false for a fence that
// knows nothing, which skips no request.
func (f Fence) Hidden() (Hidden, bool) {
	if f.hidden == nil {
		return Hidden{}, false
	}
	never, closed := f.hidden()
	return Hidden{Never: never, Closed: closed}, true
}

// Granted is the folder path is under, and false for a path under none or one
// the sandbox keeps shut there, as foldercheck.Set.Covering answers over paths
// read now, each through its deepest folder that exists. Resolving reads the
// disk, which a dead network mount can hold in a syscall no context reaches,
// so it runs on a goroutine abandoned when ctx ends first, and the call then
// answers false: the tool asks.
func (f Fence) Granted(ctx context.Context, folders []session.Folder, path string) (session.Folder, bool) {
	h, ok := f.Hidden()
	if !ok || len(folders) == 0 {
		return session.Folder{}, false
	}
	type match struct {
		folder session.Folder
		ok     bool
	}
	matched := make(chan match, 1)
	go func() {
		folder, ok := h.resolved().set(folders).Covering(resolvePaths([]string{path})[0])
		matched <- match{folder, ok}
	}()
	select {
	case m := <-matched:
		return m.folder, m.ok
	case <-ctx.Done():
		return session.Folder{}, false
	}
}

// set is folders over h.
func (h Hidden) set(folders []session.Folder) foldercheck.Set {
	return foldercheck.NewSet(folders, foldercheck.Boundaries{Never: h.Never, Open: sandbox.FilePolicy{Deny: h.Closed}})
}
