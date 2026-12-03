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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/loginshell"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/envvars"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
)

// shellEnvReader is the import's read of the login shell's environment,
// through loginshell.Confined. nil with no sandbox, where the shell would run
// unconfined. Its error names no value (shellEnvErr).
func shellEnvReader(sb sandboxer, kubetailDirs []string, grants loginshell.Grants, tmpDir string) func(context.Context) (map[string]string, error) {
	return shellEnvReaderUsing(sb, kubetailDirs, grants, tmpDir, loginshell.Environ)
}

// shellEnvReaderUsing is shellEnvReader reading through environ, which a test
// gives so as not to run the account's own shell.
func shellEnvReaderUsing(sb sandboxer, kubetailDirs []string, grants loginshell.Grants, tmpDir string, environ func(context.Context, loginshell.Start) (map[string]string, *loginshell.Fault)) func(context.Context) (map[string]string, error) {
	if sb == nil {
		return nil
	}
	return func(ctx context.Context) (map[string]string, error) {
		ctx, cancel := context.WithTimeout(ctx, loginshell.DefaultTimeout)
		defer cancel()
		start, err := loginshell.Confined(ctx, sb, kubetailDirs, grants, bash.TempDir(tmpDir))
		if err != nil {
			return nil, err
		}
		env, f := environ(ctx, start)
		if f != nil {
			return nil, shellEnvErr(f)
		}
		return env, nil
	}
}

// shellEnvErr is f, or envvars.ErrUnsupportedShell for a shell Environ cannot
// ask, which no answer would change.
func shellEnvErr(f *loginshell.Fault) error {
	if f.Reason == loginshell.ReasonUnsupportedShell {
		return envvars.ErrUnsupportedShell
	}
	return f
}
