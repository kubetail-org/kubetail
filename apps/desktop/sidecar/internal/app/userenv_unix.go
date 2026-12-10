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

package app

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/catalog"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/userenv"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/safe"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/envvars"
)

// A userEnvSource reads the user's environment from their login shell:
// *userenv.Reader, or a test's fake.
type userEnvSource interface {
	Resolve(ctx context.Context, keys []string) (userenv.Result, *userenv.Fault)
	Environ(ctx context.Context) (map[string]string, *userenv.Fault)
}

// A shellLookup finds the account's login shell.
type shellLookup = userenv.ShellLookup

// accountShell is the lookup of the account's shell, which runs outside the
// sandbox only when trusted passes it.
func accountShell(trusted func(shell string) bool) shellLookup {
	return userenv.AccountShell(trusted)
}

// trustedShell is which shells may run outside the sandbox.
var trustedShell = sandbox.TrustedShell

// untrustedShell is the account's shell when trusted refuses it and the app
// runs another in its place.
func untrustedShell(trusted func(shell string) bool) func(context.Context) string {
	return func(ctx context.Context) string { return userenv.UntrustedShell(ctx, trusted) }
}

// newUserEnvSource is the one source the app builds: it runs the shell
// findShell answers, outside the sandbox.
func newUserEnvSource(findShell shellLookup) userEnvSource {
	return userenv.New(findShell)
}

// readStartupValues reads the user's environment once as the app starts, from
// source. The shell's environment is set where the platform needs it, its PATH
// is what the sandbox's is resolved from, and the provider keys are read from
// it, since a GUI launch inherits none a startup file exports. It logs how
// long the shell took, so the timeout can be judged against real startup
// files. A failure is not a startup error: it logs the reason, never a value,
// and answers nothing.
func readStartupValues(ctx context.Context, source userEnvSource) startupValues {
	started := time.Now()

	res, f := source.Resolve(ctx, slices.Sorted(maps.Values(catalog.KeyVars())))
	if f != nil {
		slog.Warn("login shell not read",
			"reason", f.Reason,
			"exit_code", f.ExitCode,
			"elapsed", time.Since(started),
		)
		return startupValues{fault: f.Reason}
	}
	// Before the next log line, so none can carry a key.
	for _, key := range res.Keys {
		safe.AddSecret(key)
	}
	slog.Info("login shell read", "elapsed", time.Since(started))
	setShellEnv(res.Env)
	return startupValues{path: res.Path, keys: res.Keys}
}

// newPathResolver is Refresh PATH's resolver: the user's PATH read again, from
// source.
func newPathResolver(source userEnvSource) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		res, f := source.Resolve(ctx, nil)
		if f != nil {
			return nil, f
		}
		return res.Path, nil
	}
}

// newEnvReader is the import's reader of what the user's shell exports, from
// source. Its error names no value (shellEnvErr).
func newEnvReader(source userEnvSource) func(context.Context) (map[string]string, error) {
	return func(ctx context.Context) (map[string]string, error) {
		env, f := source.Environ(ctx)
		if f != nil {
			return nil, shellEnvErr(f)
		}
		return env, nil
	}
}

// shellEnvErr is f, or envvars.ErrUnsupportedShell for a shell Environ cannot
// ask, which no answer would change.
func shellEnvErr(f *userenv.Fault) error {
	if f.Reason == userenv.ReasonUnsupportedShell {
		return envvars.ErrUnsupportedShell
	}
	return f
}
