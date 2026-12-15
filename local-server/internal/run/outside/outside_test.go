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
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
)

// outside-init as the first argument runs the forwarder, whose own arguments
// come after it; anything else is the caller's. Serial: the forwarder sets
// GOMAXPROCS, which the cleanup restores before any parallel test runs.
func TestMainRunsTheForwarder(t *testing.T) {
	procs := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(procs) })

	code, ok := Main([]string{"kubetail-local-server", initSubcommand})
	assert.True(t, ok)
	assert.Equal(t, initFailed, code)
	for _, argv := range [][]string{
		{"kubetail-local-server"}, {"kubetail-local-server", "sandbox-init"}, {"kubetail-local-server", "--kubeconfig", initSubcommand},
	} {
		_, ok := Main(argv)
		assert.False(t, ok, argv)
	}
}
