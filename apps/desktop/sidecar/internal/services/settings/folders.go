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

package settings

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// snapshot is what the folder checks read: the boundaries as the boundaries function
// listed them, and the home canonical. Every check resolves the boundaries again,
// so a link on a list that is retargeted after the snapshot is caught at its
// target now; the snapshot saves the boundaries function's own reads of the disk
// alone.
type snapshot struct {
	boundaries foldercheck.Boundaries
	home       string   // canonical, or as given when the kernel cannot name it; "" for none
	wideDirs   []string // wideDirs, canonical
}

// takeSnapshot reads the disk.
func takeSnapshot(b foldercheck.Boundaries) *snapshot {
	wide, _ := realpath.Canonical(wideDirs)
	snap := &snapshot{boundaries: b, wideDirs: wide}
	if b.Home != "" {
		home, _ := realpath.Canonical([]string{b.Home})
		snap.home = home[0]
	}
	return snap
}

// readWithin runs read, which reads the disk, and answers it, or false when
// ctx or bound ends first: a stat on a dead network mount blocks in a syscall
// no context reaches, so read runs on a goroutine left to return whenever the
// filesystem does, and what it answers then is dropped.
func readWithin[T any](ctx context.Context, bound time.Duration, read func() T) (T, bool) {
	done := make(chan T, 1)
	go func() { done <- read() }()
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	select {
	case v := <-done:
		return v, true
	case <-ctx.Done():
		var none T
		return none, false
	}
}

// boundariesScan is one read of the boundaries, shared by every caller that asks while
// it runs. snap is set before done closes. abandoned is set by a caller that
// gave up on it, and adopted once its snapshot is kept (adoptAbandoned).
type boundariesScan struct {
	started   time.Time
	done      chan struct{}
	snap      *snapshot
	abandoned atomic.Bool
	adopted   atomic.Bool
}

// scanBoundaries reads the boundaries and takes a snapshot of them, joining the read in
// flight when there is one, or false when ctx or diskTimeout ends first. A
// stat on a dead network mount blocks in a syscall no context reaches, so
// every caller that times out and asks again joins the one stuck read rather
// than strand another goroutine beside it, and one that finds it past the
// bound already fails at once. A read that starts after one ends reads the
// disk afresh.
func (s *Service) scanBoundaries(ctx context.Context) (*snapshot, bool) {
	s.scanMu.Lock()
	scan := s.scan
	if scan != nil && time.Since(scan.started) > s.diskTimeout {
		// Under scanMu, which the scan takes as it ends, so it sees this.
		scan.abandoned.Store(true)
		s.scanMu.Unlock()
		return nil, false
	}
	if scan == nil {
		scan = &boundariesScan{started: time.Now(), done: make(chan struct{})}
		s.scan = scan
		go func() {
			scan.snap = takeSnapshot(s.boundaries())
			s.scanMu.Lock()
			s.scan = nil
			s.scanMu.Unlock()
			close(scan.done)
			s.adoptAbandoned(scan)
		}()
	}
	s.scanMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, s.diskTimeout)
	defer cancel()
	select {
	case <-scan.done:
		return scan.snap, true
	case <-ctx.Done():
		scan.abandoned.Store(true)
		// The scan may have ended between the two: it then saw no one give up.
		// The caller may hold snapMu (currentSnapshot), which adopting takes.
		select {
		case <-scan.done:
			go s.adoptAbandoned(scan) // coverage:ignore only a scan that ends in the instant its caller gives up
		default:
		}
		return nil, false
	}
}

// adoptAbandoned keeps the snapshot of an ended scan a caller gave up on,
// unless one is held, and pings the PATH's watchers, once: what they drew
// unknown can be read now, and nothing else would ask again. Kept, the next
// read needs no scan, so a disk slower than the bound still answers.
func (s *Service) adoptAbandoned(scan *boundariesScan) {
	if !scan.abandoned.Load() || !scan.adopted.CompareAndSwap(false, true) {
		return
	}
	s.snapMu.Lock()
	if s.snap == nil {
		s.snap = scan.snap
	}
	s.snapMu.Unlock()
	s.db.Notify(appdb.KeySandboxPath)
}

// currentSnapshot is the snapshot, taken on its first use when no read of the
// shell has taken one: boundaries reads the disk, so it is bounded. Nil when ctx
// or the bound ends first, or on a machine with no sandbox.
func (s *Service) currentSnapshot(ctx context.Context) *snapshot {
	if s.boundaries == nil {
		return nil
	}
	s.snapMu.Lock()
	defer s.snapMu.Unlock()
	if s.snap == nil {
		s.snap, _ = s.scanBoundaries(ctx)
	}
	return s.snap
}

// errBoundariesTimeout is a read of the boundaries for Settings that ran past the bound.
var errBoundariesTimeout = errors.New("settings: the sandbox's folders were not read in time")

// drawnSnapshot is the snapshot Settings draws: nil on a machine with no
// sandbox, and errBoundariesTimeout when taking it runs past the bound, so no one
// draws an unread list as an empty one.
func (s *Service) drawnSnapshot(ctx context.Context) (*snapshot, error) {
	snap := s.currentSnapshot(ctx)
	if snap == nil && s.boundaries != nil {
		return nil, errBoundariesTimeout
	}
	return snap, nil
}

var (
	noSandboxRefusal = foldercheck.Refusal{Rule: foldercheck.RuleNoSandbox, Reason: "This machine has no sandbox."}
	timeoutRefusal   = foldercheck.Refusal{Rule: foldercheck.RuleTimeout, Reason: "Kubetail could not check this folder in time."}
)

// checkFunc is a check of a folder grant, foldercheck.Check or
// foldercheck.CheckStored.
type checkFunc func(path string, access foldercheck.Access, b foldercheck.Boundaries, pathNoWrite []string) error

// CheckFolder is foldercheck.Check against the snapshot's boundaries, resolved
// now, and the PATH's NoWrite folders (PathNoWrite). Its disk reads are
// bounded by diskTimeout. On a machine with no sandbox every folder is
// refused. A refusal is a foldercheck.Refusal; any other error is a read that
// failed.
func (s *Service) CheckFolder(ctx context.Context, path string, access foldercheck.Access) error {
	return s.checkWithin(ctx, s.check, path, access)
}

// CheckStoredFolder is foldercheck.CheckStored, bounded as CheckFolder is.
func (s *Service) CheckStoredFolder(ctx context.Context, path string, access foldercheck.Access) error {
	return s.checkWithin(ctx, s.checkStored, path, access)
}

func (s *Service) checkWithin(ctx context.Context, check checkFunc, path string, access foldercheck.Access) error {
	if s.boundaries == nil {
		return noSandboxRefusal
	}
	snap := s.currentSnapshot(ctx)
	if snap == nil {
		return timeoutRefusal
	}
	// Only a write grant is compared with the PATH, expanded over this
	// snapshot's home: a SetShellPath during the check swaps the snapshot. A
	// read that fails is an error, not a refusal: whoever asked decides what
	// it costs.
	var noWrite []string
	if access == foldercheck.Write {
		p, err := s.unexpandedPath(ctx)
		if err != nil {
			return err
		}
		noWrite = p.expandedOver(snap).noWrite()
	}
	err, ok := readWithin(ctx, s.diskTimeout, func() error {
		return check(path, access, snap.boundaries, noWrite)
	})
	if !ok {
		return timeoutRefusal
	}
	return err
}

// Hidden is what the sandbox keeps shut under any grant, as the boundaries list it:
// never, the denied-always list with Kubetail's directories, and closed, the
// closed folders. It reads the snapshot and never takes one: with none, no
// folder passed a check either. It touches no disk; the file tools resolve the
// paths when they compare them.
func (s *Service) Hidden() (never, closed []string) {
	s.snapMu.Lock()
	defer s.snapMu.Unlock()
	if s.snap == nil {
		return nil, nil
	}
	return s.snap.boundaries.Never, s.snap.boundaries.Open.Deny
}

// NeverReadable is the denied-always list with Kubetail's directories, as
// Settings draws it; nil on a machine with no sandbox.
func (s *Service) NeverReadable(ctx context.Context) ([]string, error) {
	snap, err := s.drawnSnapshot(ctx)
	if snap == nil {
		return nil, err
	}
	return snap.boundaries.Never, nil
}

// ClosedFolders is the closed folders, as Settings draws them: none can be
// granted, a folder inside one can. Nil on a machine with no sandbox.
func (s *Service) ClosedFolders(ctx context.Context) ([]string, error) {
	snap, err := s.drawnSnapshot(ctx)
	if snap == nil {
		return nil, err
	}
	return snap.boundaries.Open.Deny, nil
}

// SandboxReads is what every run reads, in the groups Settings draws. Each run
// reads its boundaries afresh, so this does too rather than read the snapshot: a
// toolchain installed since shows as read. The zero Reads on a machine with
// no sandbox; errBoundariesTimeout when the boundaries run past the bound.
func (s *Service) SandboxReads(ctx context.Context) (sandbox.Reads, error) {
	if s.boundaries == nil {
		return sandbox.Reads{}, nil
	}
	snap, ok := s.scanBoundaries(ctx)
	if !ok {
		return sandbox.Reads{}, errBoundariesTimeout
	}
	return snap.boundaries.Reads, nil
}

// WideFolders is the folders a read grant of which reads more than a project:
// the home and each folder over it, canonical, and the platform's own
// (wideDirs), as the snapshot named them canonical, which a home kept
// elsewhere is not under. Nil on a machine with no sandbox or no home.
func (s *Service) WideFolders(ctx context.Context) ([]string, error) {
	snap, err := s.drawnSnapshot(ctx)
	if snap == nil || snap.home == "" {
		return nil, err
	}
	var wide []string
	for dir := snap.home; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		wide = append(wide, dir)
	}
	for _, dir := range snap.wideDirs {
		if !slices.Contains(wide, dir) {
			wide = append(wide, dir)
		}
	}
	return wide, nil
}
