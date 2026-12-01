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
	"errors"
	"os"
	"path/filepath"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/loginshell"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
)

// shellStart is the Start of a login shell whose answer leaves the sandbox:
// the shell run in sb with the denied-always list, read at each call, and
// Kubetail's directories shut to it, its TMPDIR under tmpDir. A home it cannot
// resolve, or a denied-always list it cannot build before ctx ends, answers no
// Start: either would leave the home's own denials out.
func shellStart(ctx context.Context, sb sandboxer, kubetailDirs []string, tmpDir string) (loginshell.Start, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, errNoHome
	}
	deny, err := sandbox.Bounded(ctx, func() ([]string, error) { return sb.Never(home), nil })
	if err != nil {
		return nil, errShellTimeout
	}
	return loginshell.In(sb, deny, kubetailDirs, bash.TempDir(tmpDir)), nil
}

// shellStart's refusals, worded as loginshell's fixed reasons are.
var (
	errNoHome       = errors.New("no home folder")
	errShellTimeout = errors.New("timeout")
)
