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
	"slices"

	"k8s.io/client-go/tools/clientcmd/api"
)

// execInfoEnv is the variable client-go describes each plugin run in.
const execInfoEnv = "KUBERNETES_EXEC_INFO"

// WrapExecPlugin makes a kubeconfig's exec plugin, which client-go starts,
// run through the sidecar, which makes macOS charge the plugin to itself
// rather than to Kubetail for privacy permissions, as Command's forwarder
// does. The plugin's env reaches the sidecar inert, under disclaimEnvPrefix,
// and the plugin under its own names.
func WrapExecPlugin(ep *api.ExecConfig) error {
	self, err := os.Executable()
	if err != nil { // coverage:ignore the kernel always knows a running process's own executable
		return err
	}
	ep.Command, ep.Args = self, disclaimArgs(ep.Command, ep.Args)
	// client-go sets KUBERNETES_EXEC_INFO after the plugin's env, for each
	// run, so the kubeconfig's own never reaches the plugin.
	ep.Env = slices.DeleteFunc(ep.Env, func(e api.ExecEnvVar) bool { return e.Name == execInfoEnv })
	for i := range ep.Env {
		ep.Env[i].Name = disclaimEnvPrefix + ep.Env[i].Name
	}
	return nil
}
