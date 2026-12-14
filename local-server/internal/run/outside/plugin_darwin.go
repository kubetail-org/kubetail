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
	"path/filepath"
	"slices"

	"k8s.io/client-go/tools/clientcmd/api"
)

// WrapExecPlugin makes a kubeconfig's exec plugin, which client-go starts,
// run through the Local Server, which makes macOS charge the plugin to itself
// rather than to Kubetail for privacy permissions, as Command's forwarder
// does. The plugin's env reaches the Local Server inert, under carrierPrefix, and
// the plugin under its own names.
func WrapExecPlugin(ep *api.ExecConfig) error {
	self, err := os.Executable()
	if err != nil { // coverage:ignore the kernel always knows a running process's own executable
		return err
	}
	prefix := carrierPrefix()
	// client-go sets KUBERNETES_EXEC_INFO last, for each run, so a
	// kubeconfig's never reaches the plugin; carried, it would still count
	// toward the Local Server's start.
	env := slices.DeleteFunc(slices.Clone(ep.Env), func(e api.ExecEnvVar) bool {
		return envName(e.Name+"="+e.Value) == execInfoEnv
	})
	for i := range env {
		env[i].Name = prefix + env[i].Name
	}
	// As client-go cleans it before its lookup.
	ep.Command, ep.Args, ep.Env = self, disclaimArgs(filepath.Clean(ep.Command), ep.Args, prefix), env
	return nil
}
