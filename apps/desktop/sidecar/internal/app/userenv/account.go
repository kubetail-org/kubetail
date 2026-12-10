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

package userenv

import (
	"context"
	"os"
	"path/filepath"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellread"
)

// AccountShell is the login shell the user's account record names, never
// $SHELL, which the process may have inherited from anywhere: the record's
// shell when it names an executable file by absolute path, else the first of
// the platform's own shells that is one.
func AccountShell(ctx context.Context) (string, *Fault) {
	if shell := recordShell(ctx); filepath.IsAbs(shell) && executable(shell) {
		return shell, nil
	}
	for _, shell := range defaultShells {
		if executable(shell) {
			return shell, nil
		}
	}
	return "", fault(shellread.ReasonNoShell)
}

func executable(file string) bool {
	info, err := os.Stat(file)
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

// lookUp runs the account lookup name with args outside the sandbox and
// answers its stdout.
func lookUp(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd, err := outside.Command(ctx, "", name, args...)
	if err != nil {
		return nil, err
	}
	return cmd.Output()
}
