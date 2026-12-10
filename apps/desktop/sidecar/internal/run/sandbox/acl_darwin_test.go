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

//go:build darwin && cgo

package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An ACL entry that allows may let the user write a file, or change its
// permissions, whatever its mode says. A deny entry lets them do nothing.
func TestAFileWithAnAllowACLCountsAsWritable(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "zsh")
	require.NoError(t, os.WriteFile(file, nil, 0o500))
	chmod := func(args ...string) {
		out, err := exec.Command("/bin/chmod", append(args, file)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	require.False(t, hasACL(file))
	// The file is the test's own, so it is judged as another user's.
	other := os.Geteuid() + 1
	if os.Geteuid() != 0 { // root writes any file
		require.False(t, writableBy(file, other))
	}
	// A deny of delete would keep the temp folder from being removed.
	t.Cleanup(func() { chmod("-N") })

	chmod("+a", "everyone deny delete")
	assert.False(t, hasACL(file))

	chmod("+a", "everyone allow writesecurity")
	assert.True(t, hasACL(file))
	assert.True(t, writableBy(file, other))
}

// The system's own shells and the folders above them carry no ACL entry that
// allows, or no shell would be trusted.
func TestTheSystemsShellsCarryNoAllowACL(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/", "/bin", "/bin/sh", "/bin/zsh", "/bin/bash"} {
		assert.False(t, hasACL(path), path)
	}
}
