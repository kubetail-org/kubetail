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

//go:build unix

package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Start loginshell.Confined refuses starts no shell for Refresh PATH.
func TestRefreshPathNeedsAStart(t *testing.T) {
	// It sets HOME, process state, so it stays serial.
	t.Setenv("HOME", "")
	sb := &refusingSandbox{}

	path, err := shellPathResolver(sb, nil, nil, t.TempDir())(t.Context())
	require.Nil(t, path)
	require.EqualError(t, err, "no home folder")
	assert.Empty(t, sb.runs)
}
