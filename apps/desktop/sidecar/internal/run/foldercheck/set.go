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

package foldercheck

import (
	"slices"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// Set is a run's folder grants, each already checked, over the boundaries that
// keep a path shut under any grant: Never, and the closed folders (Open's
// Deny paths). It is how overlapping grants resolve, as the sandbox's deepest
// rule decides and a read-write grant covers what lies under it. Paths are
// compared as files (realpath.Under), each as given.
type Set struct {
	folders       []Folder
	never, closed []string
}

// NewSet is folders over b.
func NewSet(folders []Folder, b Boundaries) Set {
	return Set{folders: folders, never: b.Never, closed: b.Open.Deny}
}

// Covering is the folder that grants path, and false for a path under none
// or one shut there. The deepest folder covering path answers, a read-write
// one first where one covers it.
func (s Set) Covering(path string) (Folder, bool) {
	var best Folder
	found := false
	for _, g := range s.folders {
		if !realpath.Under(path, g.Path) {
			continue
		}
		write, bestWrite := g.Access == Write, best.Access == Write
		if !found || write && !bestWrite || write == bestWrite && len(g.Path) > len(best.Path) {
			best, found = g, true
		}
	}
	if !found || s.hides(best, path) {
		return Folder{}, false
	}
	return best, true
}

// hides reports whether p is shut under grant: under a Never path, or under a
// closed folder that lies inside the grant. One over the grant is the folder
// the grant opens.
func (s Set) hides(grant Folder, p string) bool {
	if realpath.UnderAny(p, s.never) {
		return true
	}
	return slices.ContainsFunc(s.closed, func(c string) bool {
		return !realpath.Same(c, grant.Path) && realpath.Under(c, grant.Path) && realpath.Under(p, c)
	})
}

// Policy is s as Files rules. A folder granted twice, under any name, is one
// rule with the wider access, and one under a read-write folder is dropped,
// since that rule covers it and sandbox.Policy.Check refuses any rule beneath
// a Write rule. The sandbox keeps the boundaries shut itself, so they add no rule.
func (s Set) Policy() sandbox.FilePolicy {
	var paths []string
	writable := map[string]bool{}
	for _, f := range s.folders {
		// One folder under two names is one rule: a policy naming it twice
		// is refused.
		path := f.Path
		if i := slices.IndexFunc(paths, func(p string) bool { return realpath.Same(p, path) }); i >= 0 {
			path = paths[i]
		} else {
			paths = append(paths, path)
		}
		writable[path] = writable[path] || f.Access == Write
	}
	var rules sandbox.FilePolicy
	for _, p := range paths {
		underWrite := slices.ContainsFunc(paths, func(w string) bool { return w != p && writable[w] && realpath.Under(p, w) })
		switch {
		case underWrite:
		case writable[p]:
			rules.Write = append(rules.Write, p)
		default:
			rules.Read = append(rules.Read, p)
		}
	}
	return rules
}
