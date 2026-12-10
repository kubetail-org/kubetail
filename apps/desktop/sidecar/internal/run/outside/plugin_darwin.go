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

	"k8s.io/client-go/tools/clientcmd/api"
)

// WrapExecPlugin makes a kubeconfig's exec plugin, which client-go starts,
// run through the sidecar, which makes macOS charge the plugin to itself
// rather than to Kubetail for privacy permissions, as Command's forwarder
// does. client-go looks the plugin up on the sidecar's PATH, so a PATH the
// plugin's env sets reaches it under disclaimPathEnv.
func WrapExecPlugin(ep *api.ExecConfig) error {
	self, err := os.Executable()
	if err != nil { // coverage:ignore the kernel always knows a running process's own executable
		return err
	}
	ep.Command, ep.Args = self, disclaimArgs(ep.Command, ep.Args)
	for i := range ep.Env {
		if ep.Env[i].Name == "PATH" {
			ep.Env[i].Name = disclaimPathEnv
		}
	}
	return nil
}
