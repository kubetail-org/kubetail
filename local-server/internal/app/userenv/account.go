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
	"syscall"

	"github.com/kubetail-org/kubetail/local-server/internal/run/outside"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/run/shellread"
)

// AccountShell is the lookup of the login shell the user's account record
// names, never $SHELL, which the process may have inherited from anywhere:
// the record's shell when it names an executable file by absolute path that
// trusted passes, since it runs outside the sandbox, else the system's shell
// of the same name, which reads the same startup files, else the first of
// the platform's own shells, each only if trusted passes it. A nil trusted
// passes every shell.
func AccountShell(trusted func(shell string) bool) ShellLookup {
	return accountShell(systemAccount(), trusted)
}

// accountShell is AccountShell reading a's record and falling back to a's
// shells.
func accountShell(a account, trusted func(shell string) bool) ShellLookup {
	return func(ctx context.Context) (string, *Fault) {
		record := a.recordShell(ctx)
		for _, shell := range append([]string{record, filepath.Join(systemBin, filepath.Base(record))}, a.shells...) {
			if filepath.IsAbs(shell) && executable(shell) && (trusted == nil || trusted(shell)) {
				return shell, nil
			}
		}
		return "", fault(shellread.ReasonNoShell)
	}
}

// UntrustedShell is the account record's shell when AccountShell passes it
// over because trusted refuses it, else "": when it is trusted, and when ctx
// or defaultTimeout ends first, since the lookup can block as AccountShell's
// does (findShellOrTimeout).
func UntrustedShell(ctx context.Context, trusted func(shell string) bool) string {
	return untrustedShell(ctx, systemAccount(), trusted)
}

// untrustedShell is UntrustedShell reading a's record.
func untrustedShell(ctx context.Context, a account, trusted func(shell string) bool) string {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	shell, _ := sandbox.Bounded(ctx, func() (string, error) {
		if shell := a.recordShell(ctx); filepath.IsAbs(shell) && executable(shell) && !trusted(shell) {
			return shell, nil
		}
		return "", nil
	})
	return shell
}

// systemBin is where the system keeps its own shells.
const systemBin = "/bin"

// executable reports whether file is a regular file this user may execute.
func executable(file string) bool {
	info, err := os.Stat(file)
	return err == nil && info.Mode().IsRegular() && syscall.Access(file, 1) == nil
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
