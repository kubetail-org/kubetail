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

package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The server's folder under the data or cache root is refused when it is a
// link, naming it, before the lock is taken in it: Kubetail follows a link only
// at the roots.
func TestALinkedServerFolderFailsTheStartNamingIt(t *testing.T) {
	t.Parallel()

	for _, root := range []string{"data", "cache"} {
		t.Run(root, func(t *testing.T) {
			t.Parallel()

			cfg := withDirs(t, Config{})
			dir := cfg.Folders.Data
			if root == "cache" {
				dir = cfg.Folders.Cache
			}
			target := t.TempDir()
			link := filepath.Join(dir, serverDirName)
			require.NoError(t, os.Symlink(target, link))

			_, err := New(t.Context(), cfg)
			require.EqualError(t, err, link+" is a link; link "+dir+" instead")
			assert.NoFileExists(t, filepath.Join(target, "server.lock"))
			entries, err := os.ReadDir(target)
			require.NoError(t, err)
			assert.Empty(t, entries, "nothing is made where the link leads")
		})
	}
}
