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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellstartup"
)

// A Runner runs a shell once, in the machine's sandbox, for what it prints.
type Runner struct {
	sb             Sandboxer
	kubetailDirs   []string
	startupFolders StartupFolders
	relocation     shellstartup.Relocation
	tmpDir         string
}

// New is the Runner whose shells run in sb with Kubetail's directories shut to
// them, each run's TMPDIR made under tmpDir. A run whose output leaves the
// sandbox reads the folders startupFolders reads at its start, and each
// shell's startup files where relocation moves them. A nil sb is a machine
// with no sandbox.
func New(sb Sandboxer, kubetailDirs []string, startupFolders StartupFolders, relocation shellstartup.Relocation, tmpDir string) *Runner {
	return &Runner{sb: sb, kubetailDirs: kubetailDirs, startupFolders: startupFolders, relocation: relocation, tmpDir: tmpDir}
}

// Relocation is where r's sandbox opens each shell's startup files: a shell
// it runs is handed the same values, so it looks there.
func (r *Runner) Relocation() shellstartup.Relocation { return r.relocation }

// Confined reports whether r's shells run in a sandbox.
func (r *Runner) Confined() bool { return r.sb != nil }

// CheckHome is the Fault a Run that keeps the denied-always list shut answers
// for a home that does not resolve, so a caller can refuse before it does work
// that Run would waste. nil with no sandbox, where no run needs the home.
func (r *Runner) CheckHome() *Fault {
	if !r.Confined() {
		return nil
	}
	_, f := userHome()
	return f
}

// A Command is one run of a shell.
type Command struct {
	Shell string
	Args  []string
	Env   []string
	// ReadsNever opens the denied-always list and the whole home to the
	// shell, but a home that holds other users' homes. What a shell reads
	// follows where its output goes: a run whose output leaves the sandbox
	// keeps the list shut, and only one whose output reaches nothing but
	// commands that read the home themselves opens it.
	ReadsNever bool
	// Limit caps each of the shell's two streams.
	Limit int
	// Done reports whether the stdout read so far is complete. It is handed
	// the whole read and where the latest read began.
	Done func(buf []byte, from int) bool
}

// Run runs c and returns its stdout as read up to the moment c.Done says it is
// complete; the shell's session is then killed, whether or not it has exited.
// With no sandbox the shell runs unconfined. The deadline is ctx's.
func (r *Runner) Run(ctx context.Context, c Command) ([]byte, *Fault) {
	start := plainStart
	switch {
	case !r.Confined():
	case c.ReadsNever:
		var f *Fault
		if start, f = snapshotStart(ctx, r.sb, r.kubetailDirs, r.startupFolders, r.relocation, r.tmpDir); f != nil {
			return nil, f
		}
	default:
		var f *Fault
		if start, f = confinedStart(ctx, r.sb, r.kubetailDirs, r.startupFolders, r.relocation, r.tmpDir); f != nil {
			return nil, f
		}
	}
	return launch(ctx, start, c.Shell, c.Args, c.Env, c.Limit, c.Done)
}
