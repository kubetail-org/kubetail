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

package shellexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// commander builds a sandboxed command: *sandbox.Sandbox, or a test's fake.
type commander interface {
	Command(ctx context.Context, r sandbox.Run) (*exec.Cmd, error)
}

// Sandboxer is the sandbox a Runner runs its shells in: *sandbox.Sandbox, or
// a test's fake. Never lists the denied-always paths for a home.
type Sandboxer interface {
	commander
	Never(home string) []string
}

// errNoScratch is a TMPDIR that could not be made.
var errNoScratch = errors.New("no scratch folder")

// confinedStart is the start of a login shell whose answer leaves the
// sandbox: the shell run in sb with the denied-always list, read at each call,
// and Kubetail's directories shut to it, its TMPDIR made under tmpDir. A home
// it cannot resolve, or a denied-always list it cannot build before ctx ends,
// is a Fault: either would leave the home's own denials out.
func confinedStart(ctx context.Context, sb Sandboxer, kubetailDirs []string, tmpDir string) (startFunc, *Fault) {
	home, f := userHome()
	if f != nil {
		return nil, f
	}
	deny, err := sandbox.Bounded(ctx, func() ([]string, error) { return sb.Never(home), nil })
	if err != nil {
		return nil, fault(ReasonTimeout)
	}
	return startIn(sb, deny, kubetailDirs, tmpDir), nil
}

// userHome is the user's home, or a Fault when it resolves to no absolute
// path.
func userHome() (string, *Fault) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", fault(ReasonNoHome)
	}
	return home, nil
}

// startIn is the start that runs the login shell through sb: it reads
// everything but deny and Kubetail's directories, writes nothing but the run's
// TMPDIR, made under tmpDir, and reaches no network. deny is the run's
// denied-always list.
func startIn(sb commander, deny, kubetailDirs []string, tmpDir string) startFunc {
	return func(ctx context.Context, name string, args, env []string) (*exec.Cmd, func(), error) {
		scratch, cleanup, err := newTempDir(ctx, tmpDir)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", errNoScratch, err)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			home = "/"
		}
		cmd, err := sb.Command(ctx, sandbox.Run{
			Shell: name, Args: args, Dir: home, Env: sandboxedEnv(env, scratch),
			Policy: sandbox.Policy{
				Files:  sandbox.FilePolicy{Read: readable()},
				Always: sandbox.AlwaysPolicy{Deny: deny, Kubetail: kubetailDirs, Write: []string{scratch}},
			},
		})
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		return cmd, cleanup, nil
	}
}

// readable is what the login shell reads: everything, and this executable at
// its resolved path, since the sandbox runs it as the run's forwarder and a run's
// private /tmp would hide one there.
func readable() []string {
	read := []string{"/"}
	if self, err := os.Executable(); err == nil {
		read = append(read, realpath.Resolved(self))
	}
	return read
}

// sandboxedEnv is env less every variable the sandbox refuses to pass, with
// TMPDIR the scratch folder.
func sandboxedEnv(env []string, scratch string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if name != "TMPDIR" && !sandbox.Unpassable(name) {
			out = append(out, kv)
		}
	}
	return append(out, "TMPDIR="+scratch)
}

// plainStart runs the shell as a plain command, on a machine with no sandbox,
// with nothing but launch's kill to end it.
func plainStart(_ context.Context, name string, args, env []string) (*exec.Cmd, func(), error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, _ = os.UserHomeDir()
	// Never nil, which exec reads as the process's environment.
	cmd.Env = append([]string{}, env...)
	return cmd, func() {}, nil
}
