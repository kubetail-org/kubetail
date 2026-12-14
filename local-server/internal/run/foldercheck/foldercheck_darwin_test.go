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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// macOS's filesystems open a folder under any casing of its name, and the
// boundaries are compared by text, so a grant spelled in another case is refused
// with the disk's spelling, and a stored one has moved.
func TestAFolderSpelledInAnotherCaseIsRefused(t *testing.T) {
	f := newGrantFixture(t)
	upper := func(p string) string { return filepath.Join(filepath.Dir(p), strings.ToUpper(filepath.Base(p))) }
	if _, err := os.Stat(upper(f.home)); err != nil {
		t.Skip("the filesystem is case-sensitive")
	}
	for path, canonical := range map[string]string{
		upper(f.home):                          f.home,
		upper(f.in("code/svc")):                f.in("code/svc"),
		filepath.Join(upper(f.home), ".local"): f.in(".local"),
	} {
		err := Check(path, Write, f.boundaries, nil)
		var r Refusal
		require.ErrorAs(t, err, &r, path)
		assert.Equal(t, RuleSpelling, r.Rule, path)
		assert.Equal(t, canonical, r.Target, path)
		assert.Equal(t, "moved", ruleOf(t, CheckStored(path, Write, f.boundaries, nil)), path)
	}
	assert.Equal(t, "home", ruleOf(t, Check(f.home, Write, f.boundaries, nil)), "spelled as listed, the home's own rule answers")
	assert.Equal(t, "home", ruleOf(t, Check(f.home, Write, Boundaries{Home: upper(f.home)}, nil)), "a boundary in another case is canonical too")
}

// The folder the homes sit in is granted read-only like any other folder:
// no rule refuses it for the homes it holds. Its data volume spelling is
// refused with the one the volume names it by.
func TestTheHomesFolderCanBeGrantedReadOnly(t *testing.T) {
	f := newGrantFixture(t)
	assert.NoError(t, Check("/Users", Read, f.boundaries, nil))
	if _, err := os.Stat("/System/Volumes/Data/Users"); err == nil {
		assert.Equal(t, "spelling", ruleOf(t, Check("/System/Volumes/Data/Users", Read, f.boundaries, nil)))
	}
}
