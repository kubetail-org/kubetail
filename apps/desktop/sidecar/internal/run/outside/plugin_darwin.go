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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"k8s.io/client-go/tools/clientcmd/api"
)

// WrapExecPlugin makes a kubeconfig's exec plugin, which client-go starts,
// run through the sidecar, which makes macOS charge the plugin to itself
// rather than to Kubetail for privacy permissions, as Command's forwarder
// does. The plugin's env reaches the sidecar inert, under disclaimEnvPrefix,
// and the plugin under its own names.
//
// A plugin the sidecar cannot find is an error here, with the kubeconfig's
// install hint, as client-go would report it: client-go sees only the
// sidecar, which it can always start.
func WrapExecPlugin(ep *api.ExecConfig) error {
	self, err := os.Executable()
	if err != nil { // coverage:ignore the kernel always knows a running process's own executable
		return err
	}
	// As client-go cleans it before its lookup.
	name := filepath.Clean(ep.Command)
	if _, err := exec.LookPath(name); err != nil {
		if ep.InstallHint == "" {
			return fmt.Errorf("exec: executable %s not found", name)
		}
		return fmt.Errorf("exec: executable %s not found\n\n%s", name, ep.InstallHint)
	}
	// client-go sets KUBERNETES_EXEC_INFO after the plugin's env, for each
	// run, so the kubeconfig's own never reaches the plugin.
	env := slices.DeleteFunc(slices.Clone(ep.Env), func(e api.ExecEnvVar) bool { return e.Name == execInfoEnv })
	carried := make([]string, 0, len(env))
	for i := range env {
		if err := checkCarried(env[i].Name); err != nil {
			return fmt.Errorf("exec plugin %s: %w", name, err)
		}
		carried = append(carried, env[i].Name)
		env[i].Name = disclaimEnvPrefix + env[i].Name
	}
	ep.Command, ep.Args, ep.Env = self, disclaimArgs(name, ep.Args, carried), env
	return nil
}
