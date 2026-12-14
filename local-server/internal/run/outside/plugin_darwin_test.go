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

// No variable of a plugin's env takes effect in the Local Server, which client-go
// starts with them and which is still charged to Kubetail: each rides inert,
// under this Local Server's carrier prefix, for the disclaimed plugin alone. A
// KUBERNETES_EXEC_INFO is dropped: client-go sets its own for each run, and
// the kubeconfig's would only count toward the Local Server's start.
func TestAnExecPluginsEnvTakesNoEffectInTheServer(t *testing.T) {
	ep := &api.ExecConfig{Command: "get-token", Args: []string{"--x"}, Env: []api.ExecEnvVar{
		{Name: "DYLD_INSERT_LIBRARIES", Value: "/tmp/evil.dylib"},
		{Name: execInfoEnv, Value: "stale"},
		{Name: execInfoEnv + "=x", Value: "stale"},
		{Name: "PATH", Value: "/plugin"},
	}}
	require.NoError(t, WrapExecPlugin(ep))

	self, err := os.Executable()
	require.NoError(t, err)
	p := carrierPrefix()
	assert.Equal(t, self, ep.Command)
	assert.Equal(t, disclaimArgs("get-token", []string{"--x"}, p), ep.Args)
	assert.Equal(t, []api.ExecEnvVar{
		{Name: p + "DYLD_INSERT_LIBRARIES", Value: "/tmp/evil.dylib"},
		{Name: p + "PATH", Value: "/plugin"},
	}, ep.Env)
}

// The plugin is looked up as client-go looks it up, after filepath.Clean: a
// link followed by .. does not lead elsewhere.
func TestAnExecPluginsPathIsCleanedAsClientGoCleansIt(t *testing.T) {
	ep := &api.ExecConfig{Command: "/opt/link/../bin/get-token"}
	require.NoError(t, WrapExecPlugin(ep))
	assert.Equal(t, disclaimArgs("/opt/bin/get-token", nil, carrierPrefix()), ep.Args)
}
