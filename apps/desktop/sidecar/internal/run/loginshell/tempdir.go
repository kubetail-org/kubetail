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
	"os"
	"strconv"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/rundir"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// newTempDir makes one run's TMPDIR, the one folder the login shell writes, and
// the cleanup that removes it once the shell has exited. It is made as a
// sandboxed run's is: a <pid>-* folder under tmpDir, taken under the sidecar's
// lock so a sweep never removes it mid-run, and seeded. It answers ctx's error
// once ctx ends, even while the folder is still being made (rundir.MakeOwned).
func newTempDir(ctx context.Context, tmpDir string) (dir string, cleanup func(), err error) {
	dir, err = rundir.MakeOwned(ctx, func() (string, error) { return makeTempDir(ctx, tmpDir) }, rundir.RemoveUnder, tempDirNotRemoved)
	if err != nil {
		return "", nil, err
	}
	return dir, func() { removeTempDir(dir) }, nil
}

func makeTempDir(ctx context.Context, tmpDir string) (string, error) {
	pid := os.Getpid()
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return "", err
	}
	if err := rundir.HoldLock(ctx, tmpDir, pid); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(tmpDir, strconv.Itoa(pid)+"-*")
	if err != nil {
		return "", err
	}
	sandbox.SeedTmpDir(dir)
	return dir, nil
}

const tempDirNotRemoved = "could not remove the login shell's TMPDIR; the next start sweeps it"

func removeTempDir(dir string) {
	rundir.RemoveOwned(func() error { return rundir.RemoveUnder(dir) }, tempDirNotRemoved)
}
