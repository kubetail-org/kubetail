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

//go:build !windows

package bash

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"syscall"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/loginshell"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/rundir"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// TempDir makes a login shell's TMPDIR as a sandboxed run's is made: a <pid>-*
// folder under tmpDir, taken under the sidecar's lock so a sweep never removes
// it mid-run, seeded, and removed by the cleanup it answers. Both are owned as
// a run's folders are (rundir.MakeOwned, rundir.RemoveOwned).
func TempDir(tmpDir string) loginshell.TempDir {
	return func(ctx context.Context) (string, func(), error) {
		dir, err := rundir.MakeOwned(ctx, func() (string, error) { return makeTempDir(ctx, tmpDir) }, rundir.RemoveUnder, tempDirNotRemoved)
		if err != nil {
			return "", nil, err
		}
		return dir, func() { removeTempDir(dir) }, nil
	}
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

// checkPrivate refuses dir unless it is a directory, not a link, that this user
// owns and no one else can write. Without XDG_RUNTIME_DIR the runtime directory
// is /tmp/kubetail-<uid>, whose name another user can take once it is removed,
// and whoever owns it could swap the snapshot every command sources or a run's
// kubeconfig.
func checkPrivate(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || int(st.Uid) != os.Getuid() || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is not a directory of this user's alone", dir)
	}
	return nil
}
