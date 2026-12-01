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

package sandbox

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
)

// mustNever is s.Never(home), which the test needs to answer.
func mustNever(t *testing.T, s *Sandbox, home string) []string {
	t.Helper()
	never, err := s.Never(home)
	require.NoError(t, err)
	return never
}

// mustSystem is s.System(home, shell), which the test needs to answer.
func mustSystem(t *testing.T, s *Sandbox, home, shell string) System {
	t.Helper()
	sys, err := s.System(home, shell)
	require.NoError(t, err)
	return sys
}

// unnameable is a path the kernel cannot name: one through a name longer than
// any a folder holds, refused at its first lookup.
func unnameable(t *testing.T) string {
	t.Helper()
	return filepath.Join(realpath.Resolved(t.TempDir()), strings.Repeat("x", 256), "svc")
}
