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

//go:build !windows

package foldercheck

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

func TestCoveringIsTheDeepestFolderAReadWriteOneFirst(t *testing.T) {
	f := newGrantFixture(t)
	home := Folder{Path: f.home, Access: Read}
	svc := Folder{Path: f.in("code/svc"), Access: Write}
	code := Folder{Path: f.in("code"), Access: Write}
	project := Folder{Path: f.in("Documents/project"), Access: Read}
	set := NewSet([]Folder{home, code, svc, project}, f.boundaries)

	got, ok := set.Covering(f.in("code/svc/main.go"))
	assert.True(t, ok)
	assert.Equal(t, svc, got, "the deepest read-write folder")
	got, ok = set.Covering(f.in("Documents/project/a.txt"))
	assert.True(t, ok, "a closed folder above the grant is the grant it opens")
	assert.Equal(t, project, got)
	got, ok = NewSet([]Folder{code, {Path: f.in("code/svc"), Access: Read}}, f.boundaries).Covering(f.in("code/svc/main.go"))
	assert.True(t, ok)
	assert.Equal(t, code, got, "a read-write folder before a deeper read-only one")

	for _, p := range []string{f.in(".ssh/id_ed25519"), f.in("Documents/notes.txt")} {
		_, ok = set.Covering(p)
		assert.False(t, ok, "%s is shut under a granted home", p)
	}
	_, ok = set.Covering(filepath.Join(f.base, "elsewhere"))
	assert.False(t, ok, "a path under no grant")
}

func TestPolicyIsOneRuleAFolderNoneUnderAWriteRule(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, os.Symlink(f.in("code"), f.in("src")))
	got := NewSet([]Folder{
		{Path: f.in("code"), Access: Read}, {Path: f.in("src"), Access: Write}, // one folder, two names
		{Path: f.in("code/svc"), Access: Read}, // under a read-write one
		{Path: f.in("Documents/project"), Access: Read},
	}, f.boundaries).Policy()
	assert.Equal(t, sandbox.FilePolicy{Read: []string{f.in("Documents/project")}, Write: []string{f.in("code")}}, got)
	assert.Zero(t, NewSet(nil, f.boundaries).Policy())
}
