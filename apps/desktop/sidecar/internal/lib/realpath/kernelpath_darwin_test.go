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

package realpath

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// LinkPath names a link as the volume stores it, however the caller spells
// it, and does not follow it.
func TestLinkPathIsTheLinksStoredSpelling(t *testing.T) {
	t.Parallel()
	base, err := KernelPath(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(base, "v2"), 0o700))
	require.NoError(t, os.Symlink("v2", filepath.Join(base, "Current")))
	if _, err := os.Lstat(filepath.Join(base, "current")); err != nil {
		t.Skip("the volume is case-sensitive")
	}

	got, err := LinkPath(filepath.Join(base, "current"))

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(base, "Current"), got)
}
