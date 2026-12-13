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

package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartDetached_StartsAProgramAndReturns(t *testing.T) {
	assert.NoError(t, startDetached(filepath.Join(os.Getenv("SystemRoot"), "System32", "where.exe")))
	assert.Error(t, startDetached(filepath.Join(t.TempDir(), "missing.exe")))
}

func TestFindDesktopExe_TakesTheFirstFolderThatHoldsIt(t *testing.T) {
	empty, user, machine := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{user, machine} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "kubetail-desktop.exe"), nil, 0o600))
	}

	path, err := findDesktopExe("", empty, user, machine)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(user, "kubetail-desktop.exe"), path)

	_, err = findDesktopExe("", empty)
	assert.Error(t, err)
}
