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

package outside

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A command runs in the directory it is given, and a program PATH lacks is
// the error.
func TestACommandRunsInItsDirectory(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	cmd, err := Command(t.Context(), dir, "cmd", "/c", "cd")
	require.NoError(t, err)
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.True(t, strings.EqualFold(dir, strings.TrimSpace(string(out))), string(out))

	_, err = Command(t.Context(), dir, "kubetail-no-such-program")
	require.ErrorIs(t, err, exec.ErrNotFound)
}
