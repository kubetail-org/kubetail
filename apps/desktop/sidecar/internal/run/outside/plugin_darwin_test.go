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
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd/api"
)

// No variable of a plugin's env takes effect in the sidecar, which client-go
// starts with them and which is still charged to Kubetail: each rides inert,
// for the disclaimed plugin alone. KUBERNETES_EXEC_INFO is left out: the
// plugin gets the one client-go sets for each run, as it would unwrapped.
func TestAnExecPluginsEnvTakesNoEffectInTheSidecar(t *testing.T) {
	ep := &api.ExecConfig{Command: "get-token", Args: []string{"--x"}, Env: []api.ExecEnvVar{
		{Name: "DYLD_INSERT_LIBRARIES", Value: "/tmp/evil.dylib"},
		{Name: execInfoEnv, Value: "stale"},
		{Name: "PATH", Value: "/plugin"},
	}}
	require.NoError(t, WrapExecPlugin(ep))

	self, err := os.Executable()
	require.NoError(t, err)
	assert.Equal(t, self, ep.Command)
	assert.Equal(t, disclaimArgs("get-token", []string{"--x"}), ep.Args)
	assert.Equal(t, []api.ExecEnvVar{
		{Name: disclaimEnvPrefix + "DYLD_INSERT_LIBRARIES", Value: "/tmp/evil.dylib"},
		{Name: disclaimEnvPrefix + "PATH", Value: "/plugin"},
	}, ep.Env)
}
