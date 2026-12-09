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
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellstartup"
)

// commander builds a sandboxed command: *sandbox.Sandbox, or a test's fake.
type commander interface {
	Command(ctx context.Context, r sandbox.Run) (*exec.Cmd, error)
}

// Sandboxer is the sandbox a Runner runs its shells in: *sandbox.Sandbox, or
// a test's fake. For a home, Never lists the denied-always paths, System what
// every run reads and HomeReads which startup paths a policy may read;
// HoldsOtherHomes says whether reading it whole would read other users' homes.
type Sandboxer interface {
	commander
	shellstartup.Sandbox
	Never(home string) []string
	HoldsOtherHomes(home string) bool
}

// StartupFolders reads the folders the user granted the login shell to read
// as it starts. nil is none.
type StartupFolders func(ctx context.Context) ([]string, error)

// reads is what one run of shell reads and is denied, built as it starts.
type reads func(ctx context.Context, shell string) (sandbox.FilePolicy, error)

var (
	// errNoScratch is a TMPDIR that could not be made.
	errNoScratch = errors.New("no scratch folder")
	// errReadsTimeout is a shell's reads not built before its deadline.
	errReadsTimeout = errors.New("reads not built in time")
)

// confinedStart is the start of a login shell whose answer leaves the
// sandbox: the shell run in sb reading what every run reads, its own startup
// files and the folders startupFolders reads that pass the stored grant's
// check, with the denied-always list and Kubetail's directories shut to it,
// its TMPDIR made under tmpDir. A home it cannot resolve, a denied-always list
// it cannot build before ctx ends, or grants it cannot read is a Fault: the
// first two would leave the home's own denials out, and the last would start
// a shell the user's grants do not describe.
func confinedStart(ctx context.Context, sb Sandboxer, kubetailDirs []string, startupFolders StartupFolders, relocation shellstartup.Relocation, tmpDir string) (startFunc, *Fault) {
	home, f := userHome()
	if f != nil {
		return nil, f
	}
	deny, err := sandbox.Bounded(ctx, func() ([]string, error) { return sb.Never(home), nil })
	if err != nil {
		return nil, fault(ReasonTimeout)
	}
	granted, f := readGrants(ctx, startupFolders)
	if f != nil {
		return nil, f
	}
	return startIn(sb, startupReads(sb, home, relocation, granted, deny, kubetailDirs), deny, kubetailDirs, tmpDir), nil
}

// snapshotStart is the start of the snapshot's login shell, whose answer
// reaches only commands outside the sandbox, which read the home themselves.
// It reads what confinedStart's shell reads and the whole home, the
// denied-always list included. A home that holds other users' homes is not
// read whole: there it reads what confinedStart's shell reads alone, as it
// does with no home it can resolve. Grants it cannot read are a Fault.
func snapshotStart(ctx context.Context, sb Sandboxer, kubetailDirs []string, startupFolders StartupFolders, relocation shellstartup.Relocation, tmpDir string) (startFunc, *Fault) {
	granted, f := readGrants(ctx, startupFolders)
	if f != nil {
		return nil, f
	}
	home, f := userHome()
	switch {
	case f != nil:
		return startIn(sb, startupReads(sb, "", relocation, granted, nil, kubetailDirs), nil, kubetailDirs, tmpDir), nil
	case sb.HoldsOtherHomes(home):
		return startIn(sb, startupReads(sb, home, relocation, granted, nil, kubetailDirs), nil, kubetailDirs, tmpDir), nil
	}
	return startIn(sb, startupReads(sb, home, relocation, granted, nil, kubetailDirs, home), nil, kubetailDirs, tmpDir), nil
}

// readGrants is what startupFolders reads, a Fault when it cannot.
func readGrants(ctx context.Context, startupFolders StartupFolders) ([]string, *Fault) {
	if startupFolders == nil {
		return nil, nil
	}
	granted, err := startupFolders(ctx)
	if err != nil {
		return nil, fault(ReasonGrantsUnread)
	}
	return granted, nil
}

// startupReads is the reads of a login shell in home: what every run reads,
// the shell's startup files where relocation moves them, each of granted the stored grant's check passes
// under never and Kubetail's directories, then extra. Building them past
// ctx's end is a timeout.
func startupReads(sb Sandboxer, home string, relocation shellstartup.Relocation, granted, never, kubetailDirs []string, extra ...string) reads {
	return func(ctx context.Context, shell string) (sandbox.FilePolicy, error) {
		files, err := sandbox.Bounded(ctx, func() (sandbox.FilePolicy, error) {
			system := sb.System(home, shell).Files
			z := foldercheck.NewBoundaries(never, kubetailDirs, system, home, relocation, nil)
			read := slices.Concat(system.Read, shellstartup.Reads(sb, home, shell, relocation), stored(granted, z), extra)
			return sandbox.FilePolicy{Read: read, Deny: system.Deny}, nil
		})
		if err != nil {
			return sandbox.FilePolicy{}, errReadsTimeout
		}
		return files, nil
	}
}

// stored is granted less each folder the stored grant's check refuses under
// z, one that has moved or become a link among them, as a run leaves it out.
func stored(granted []string, z foldercheck.Boundaries) []string {
	return slices.DeleteFunc(slices.Clone(granted), func(path string) bool {
		err := foldercheck.CheckStored(path, foldercheck.Read, z, nil)
		if err != nil {
			slog.Info("folder grant left out of the login shell", "folder", path, "reason", err.Error())
		}
		return err != nil
	})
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

// startIn is the start that runs the login shell through sb: it reads what
// reads answers for the shell and this executable, but never deny or
// Kubetail's directories, writes nothing but the run's TMPDIR, made under
// tmpDir, and reaches no network. deny is the run's denied-always list.
func startIn(sb commander, reads reads, deny, kubetailDirs []string, tmpDir string) startFunc {
	return func(ctx context.Context, name string, args, env []string) (*exec.Cmd, func(), error) {
		files, err := reads(ctx, name)
		if err != nil {
			return nil, nil, err
		}
		scratch, cleanup, err := newTempDir(ctx, tmpDir)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", errNoScratch, err)
		}
		// The shell starts in its TMPDIR: its sandbox holds its home only
		// when a startup file is there.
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

// plainStart runs the shell as a plain command, on a machine with no sandbox,
// with nothing but launch's kill to end it.
func plainStart(_ context.Context, name string, args, env []string) (*exec.Cmd, func(), error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, _ = os.UserHomeDir()
	// Never nil, which exec reads as the process's environment.
	cmd.Env = append([]string{}, env...)
	return cmd, func() {}, nil
}
