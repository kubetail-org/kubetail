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

package bash

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/rundir"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/session"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools"
)

// scratchDir is a throwaway chat directory for one run that belongs to no
// chat, under the cache's tmp directory and named for the sidecar's pid, so a
// sweep takes what a crash left.
type scratchDir string

// newScratchDir makes a scratchDir and its workspace under tmpDir, named for
// kind, a plain word such as "probe": it becomes part of an os.MkdirTemp
// pattern. It is made under rundir.MakeOwned, as a run's folders are, so a
// stalled cache holds the caller no longer than ctx. onMade, when set, runs
// once the directory exists.
func newScratchDir(ctx context.Context, tmpDir, kind string, onMade func(path string)) (scratchDir, error) {
	return rundir.MakeOwned(ctx, func() (scratchDir, error) { return makeScratchDir(ctx, tmpDir, kind, onMade) }, scratchDir.remove, scratchDirNotRemoved)
}

func makeScratchDir(ctx context.Context, tmpDir, kind string, onMade func(path string)) (scratchDir, error) {
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return "", err
	}
	pid := os.Getpid()
	if err := rundir.HoldLock(ctx, tmpDir, pid); err != nil {
		return "", err
	}
	path, err := os.MkdirTemp(tmpDir, strconv.Itoa(pid)+"-"+kind+"-*")
	if err != nil {
		return "", err
	}
	if onMade != nil {
		onMade(path)
	}
	d := scratchDir(path)
	if err := makeWorkspace(d); err != nil { // coverage:ignore the directory was just made, empty and the process's own
		if rmErr := d.remove(); rmErr != nil {
			slog.Warn(scratchDirNotRemoved, "err", rmErr)
		}
		return "", err
	}
	return d, nil
}

const scratchDirNotRemoved = "could not remove a scratch directory; the next start sweeps it"

func (d scratchDir) remove() error { return rundir.RemoveUnder(string(d)) }

// removeLogged removes d under rundir.RemoveOwned; a failure is the next
// start's sweep's.
func (d scratchDir) removeLogged() {
	rundir.RemoveOwned(d.remove, scratchDirNotRemoved)
}

// scratchRun makes a scratch directory named for kind and builds rt's
// sandboxed run in it, starting in its workspace. Both touch the cache, which
// can stall, so they share one bound: past timeout the error is cause. The
// caller calls end when the run ends, which ends the run and removes the
// directory.
func (t *Tool) scratchRun(ctx context.Context, kind string, timeout time.Duration, cause error, rt tools.Runtime, network session.Network) (sandboxed *sandboxedRun, workspace string, end func(), err error) {
	setup, cancel := withTimer(ctx, timer(t.setupAfter, timeout), cause)
	// Deferred, so setupErr reads the cause before the cancel sets its own.
	defer cancel()
	dir, err := newScratchDir(setup, t.tmpDir, kind, t.onScratchDir)
	if err != nil {
		return nil, "", nil, setupErr(setup, cause, err)
	}
	rt.Dir = dir
	workspace = tools.WorkspacePath(dir)
	sandboxed, err = t.sandboxedRunFor(setup, t.sandboxer, rt, workspace, false, network)
	if err != nil {
		dir.removeLogged()
		return nil, "", nil, setupErr(setup, cause, err)
	}
	return sandboxed, workspace, func() {
		sandboxed.end()
		dir.removeLogged()
	}, nil
}

// setupErr is err, or cause when err is a context's end and setup's own bound
// has ended it. A dependency's deadline, with setup still live, keeps its
// error: setup's cause is nil until setup ends.
func setupErr(setup context.Context, cause, err error) error {
	ended := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
	if ended && errors.Is(context.Cause(setup), cause) {
		return cause
	}
	return err
}

func (d scratchDir) Path() string { return string(d) }

func (d scratchDir) Root(create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(string(d), 0o700); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(string(d))
}
