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

package app

import (
	"context"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/oskeyring"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
	"github.com/kubetail-org/kubetail/local-server/internal/services/systemtimezone"
)

// builder is one build: the runtime it fills, and what a stage leaves for a
// later one.
type builder struct {
	cfg   Config
	paths paths
	rt    *Runtime

	// sandbox is nil on a machine with none, and sandboxer is then a nil
	// interface: a nil pointer in an interface is not one.
	sandbox   *sandbox.Sandbox
	sandboxer sandboxer
	probed    sandbox.State

	// trusted is which shells may run outside the sandbox; nil, on a machine
	// with none, is every shell.
	trusted func(shell string) bool
	userEnv userEnvSource
	startup startupValues

	settingsStore  *settings.Store
	systemTimezone *systemtimezone.Reader
	keyring        oskeyring.Keyring
}

// build makes every service, a stage at a time, in order. A constructor
// failing closes every part built before it, newest first.
func build(ctx context.Context, cfg Config) (*Runtime, error) {
	b := &builder{cfg: cfg, paths: pathsOf(cfg), rt: &Runtime{}}
	for _, stage := range []func(context.Context) error{
		b.lockDataDirectory,
		b.findSandbox,
		b.readUserEnv,
		b.readProviderEnv,
		b.openStorage,
		b.buildCluster,
		b.buildConnectors,
		b.buildLLM,
		b.buildRun,
		b.buildAgent,
		b.addRunParts,
	} {
		if err := stage(ctx); err != nil {
			b.rt.Close()
			return nil, err
		}
	}
	return b.rt, nil
}
