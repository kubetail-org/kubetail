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

package loginshell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// Commander builds a sandboxed command: *sandbox.Sandbox, or a test's fake.
type Commander interface {
	Command(ctx context.Context, r sandbox.Run) (*exec.Cmd, error)
}

// Sandboxer is a Commander that also lists, for a home, the denied-always
// paths, what every run reads and what a shell reads as it starts:
// *sandbox.Sandbox, or a test's fake.
type Sandboxer interface {
	Commander
	Never(home string) []string
	System(home, shell string) sandbox.System
	Startup(home, shell string, r sandbox.Relocation) []string
}

// SnapshotSandboxer is a Sandboxer that also says whether a home holds other
// users' homes: *sandbox.Sandbox, or a test's fake.
type SnapshotSandboxer interface {
	Sandboxer
	HoldsOtherHomes(home string) bool
}

// Grants reads the folders the user granted the login shell to read as it
// starts. nil is none.
type Grants func(ctx context.Context) ([]string, error)

// Reads is what one run of shell reads and is denied, built as it starts.
type Reads func(ctx context.Context, shell string) (sandbox.FilePolicy, error)

// Everything is Reads of the whole machine.
func Everything(context.Context, string) (sandbox.FilePolicy, error) {
	return sandbox.FilePolicy{Read: []string{"/"}}, nil
}

// TempDir makes one run's TMPDIR, the one folder the login shell writes, and
// the cleanup that removes it once the shell has exited. It answers ctx's
// error once ctx ends, even while the folder is still being made.
type TempDir func(ctx context.Context) (dir string, cleanup func(), err error)

// errNoScratch is a TMPDIR that could not be made.
var errNoScratch = errors.New("no scratch folder")

// Confined's refusals, worded as the fixed reasons a Fault carries: each
// reaches sandboxPathFaultGet.
var (
	errNoHome       = errors.New("no home folder")
	errShellTimeout = errors.New(reasonTimeout)
	errGrantsUnread = errors.New("folder grants not read")
)

// Confined is the Start of a login shell whose answer leaves the sandbox: the
// shell run in sb reading what every run reads, its own startup files and
// the folders grants reads, with the denied-always list and Kubetail's
// directories shut to it, its TMPDIR made by tmp. A home it cannot resolve,
// a denied-always list it cannot build before ctx ends, or grants it cannot
// read answer no Start: the first two would leave the home's own denials
// out, and the last would start a shell the user's grants do not describe.
func Confined(ctx context.Context, sb Sandboxer, kubetailDirs []string, grants Grants, tmp TempDir) (Start, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, errNoHome
	}
	deny, err := sandbox.Bounded(ctx, func() ([]string, error) { return sb.Never(home), nil })
	if err != nil {
		return nil, errShellTimeout
	}
	granted, err := readGrants(ctx, grants)
	if err != nil {
		return nil, err
	}
	return In(sb, startupReads(sb, home, granted), deny, kubetailDirs, tmp), nil
}

// Snapshot is the Start of the snapshot's login shell, whose answer reaches
// only commands outside the sandbox, which read the home themselves: it reads
// what Confined's does and the home whole, the denied-always list included,
// but for a home that holds other users' homes, where it reads only the
// startup files. Grants it cannot read answer no Start.
func Snapshot(ctx context.Context, sb SnapshotSandboxer, kubetailDirs []string, grants Grants, tmp TempDir) (Start, error) {
	granted, err := readGrants(ctx, grants)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return In(sb, startupReads(sb, "", granted), nil, kubetailDirs, tmp), nil
	}
	read := granted
	if !sb.HoldsOtherHomes(home) {
		read = append(slices.Clone(granted), home)
	}
	return In(sb, startupReads(sb, home, read), nil, kubetailDirs, tmp), nil
}

// readGrants is what grants reads, errGrantsUnread when it cannot.
func readGrants(ctx context.Context, grants Grants) ([]string, error) {
	if grants == nil {
		return nil, nil
	}
	granted, err := grants(ctx)
	if err != nil {
		return nil, errGrantsUnread
	}
	return granted, nil
}

// startupReads is the Reads of a login shell in home: what every run reads,
// the shell's startup files, then extra. Building them past ctx's end is a
// timeout.
func startupReads(sb Sandboxer, home string, extra []string) Reads {
	moved := sandbox.RelocationOf(os.Getenv)
	return func(ctx context.Context, shell string) (sandbox.FilePolicy, error) {
		files, err := sandbox.Bounded(ctx, func() (sandbox.FilePolicy, error) {
			system := sb.System(home, shell).Files
			read := slices.Concat(system.Read, sb.Startup(home, shell, moved), extra)
			return sandbox.FilePolicy{Read: read, Deny: system.Deny}, nil
		})
		if err != nil {
			return sandbox.FilePolicy{}, errShellTimeout
		}
		return files, nil
	}
}

// In is the Start that runs the login shell through sb: it reads what reads
// answers for the shell and this executable, but never deny or Kubetail's
// directories, writes nothing but the TMPDIR tmp makes for the run, and
// reaches no network. A nil sb is no sandbox, and the shell runs as a plain
// command. deny is the run's denied-always list: a read whose answer leaves
// the sandbox passes the sandbox's Never list, through Confined; the
// snapshot's reaches only commands that read the home anyway, so it passes
// none.
func In(sb Commander, reads Reads, deny, kubetailDirs []string, tmp TempDir) Start {
	if sb == nil {
		return plainStart
	}
	return func(ctx context.Context, name string, args, env []string) (*exec.Cmd, func(), error) {
		files, err := reads(ctx, name)
		if err != nil {
			return nil, nil, err
		}
		scratch, cleanup, err := tmp(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", errNoScratch, err)
		}
		// The shell starts in its TMPDIR: its home is in its sandbox only
		// when a startup file there is.
		cmd, err := sb.Command(ctx, sandbox.Run{
			Shell: name, Args: args, Dir: scratch, Env: sandboxedEnv(env, scratch),
			Policy: sandbox.Policy{
				Files:  sandbox.FilePolicy{Read: append(files.Read, self()...), Deny: files.Deny},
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

// self is this executable at its resolved path, which the login shell reads
// since the sandbox runs it as the run's forwarder and a run's private /tmp
// would hide one there.
func self() []string {
	var read []string
	if path, err := os.Executable(); err == nil {
		read = append(read, realpath.Resolved(path))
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

// plainStart runs the shell with nothing but Launch's kill to end it.
func plainStart(_ context.Context, name string, args, env []string) (*exec.Cmd, func(), error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, _ = os.UserHomeDir()
	// Never nil, which exec reads as the process's environment.
	cmd.Env = append([]string{}, env...)
	return cmd, func() {}, nil
}
