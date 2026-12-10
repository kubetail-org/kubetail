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

package userenv

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testReader is New over AccountShell with testDeadline for its timeout.
func testReader() *Reader {
	r := New(anyAccountShell)
	r.timeout = testDeadline
	return r
}

// Resolve reads the PATH and a provider key the login shell exports. Serial:
// it swaps the account lookup.
func TestResolveReadsTheLoginShell(t *testing.T) {
	dir, _ := fixturePlugin(t)
	useAccountShell(t, fakeShell(t, dir, "export ANTHROPIC_API_KEY=sk-from-the-shell\n", ""))

	res, f := testReader().Resolve(t.Context(), []string{"ANTHROPIC_API_KEY"})

	require.Nil(t, f)
	assert.Contains(t, res.Path, dir)
	assert.Equal(t, "sk-from-the-shell", res.Keys["ANTHROPIC_API_KEY"])
}

// Environ answers what the login shell exports. Serial: it swaps the account
// lookup.
func TestEnvironAnswersWhatTheShellExports(t *testing.T) {
	dir, _ := fixturePlugin(t)
	useAccountShell(t, fakeShell(t, dir, "export HELM_NAMESPACE=apps\n", ""))

	env, f := testReader().Environ(t.Context())

	require.Nil(t, f)
	assert.Equal(t, "apps", env["HELM_NAMESPACE"])
}
