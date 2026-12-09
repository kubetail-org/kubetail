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
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellexec"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellstartup"
)

// A Reader reads the user's environment from the account's login shell, in
// the machine's sandbox. Each read's answer leaves the sandbox, so the
// denied-always list stays shut to its shell.
type Reader struct {
	shells    *shellexec.Runner
	findShell ShellLookup
	timeout   time.Duration // bounds Resolve and Environ; defaultTimeout but in a test
}

// New is the Reader whose shells run in sb with Kubetail's directories shut to
// them, reading the folders startupFolders reads at each run and each shell's
// startup files where relocation moves them, each run's TMPDIR made under
// tmpDir, and whose shell is the one findShell answers, AccountShell but in a
// test. A nil sb is a machine with no sandbox.
func New(sb shellexec.Sandboxer, kubetailDirs []string, startupFolders shellexec.StartupFolders, relocation shellstartup.Relocation, tmpDir string, findShell ShellLookup) *Reader {
	return &Reader{shells: shellexec.New(sb, kubetailDirs, startupFolders, relocation, tmpDir), findShell: findShell, timeout: defaultTimeout}
}

// Confined reports whether r's shells run in a sandbox.
func (r *Reader) Confined() bool { return r.shells.Confined() }

// Resolve runs the account's login shell once and reads its PATH, the
// allowlist and the keys named, variables holding secrets the caller wants.
// With no sandbox the shell runs unconfined. defaultTimeout bounds the whole
// run. Resolve never touches the process's environment, so a failure leaves
// the inherited one exactly as it was.
func (r *Reader) Resolve(ctx context.Context, keys []string) (Result, *Fault) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return resolveThrough(ctx, r.shells, r.findShell, keys)
}

// Environ runs the account's login shell once and answers every variable it
// exports, but those it was handed (scrubbedEnv) and those a shell sets for
// itself. Every value is the user's and may be a secret: the caller keeps it
// only for the request and never logs it. It runs in the sandbox only, so no
// sandbox is a Fault. defaultTimeout bounds the whole run.
func (r *Reader) Environ(ctx context.Context) (map[string]string, *Fault) {
	if !r.Confined() {
		return nil, fault(reasonNoSandbox)
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return environThrough(ctx, r.shells, r.findShell)
}
