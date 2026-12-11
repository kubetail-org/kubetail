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

package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// grantFixture is a home in miniature: a never-readable .ssh, a toolchain
// folder and a startup file, beside a system folder every run reads, with
// a closed var inside it.
type grantFixture struct {
	base, home, system string
	boundaries         foldercheck.Boundaries
}

func newGrantFixture(t *testing.T) *grantFixture {
	t.Helper()
	base := testutil.GrantableDir(t)
	f := &grantFixture{base: base, home: filepath.Join(base, "home"), system: filepath.Join(base, "usr")}
	for _, d := range []string{"home/.ssh", "home/.local/bin", "usr/var/project", "home/code/svc", "home/Library/Keychains", "usr/local/bin"} {
		require.NoError(t, os.MkdirAll(filepath.Join(base, d), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(f.home, ".zshrc"), nil, 0o644))
	f.boundaries = foldercheck.Boundaries{
		Never:   []string{f.in(".ssh"), f.in("Library/Keychains")},
		Open:    sandbox.FilePolicy{Read: []string{f.system, f.in(".local/bin")}, Deny: []string{filepath.Join(f.system, "var")}},
		Home:    f.home,
		NoWrite: []string{f.in(".zshrc"), f.in(".config/fish")},
	}
	return f
}

// in is rel under the fixture's home.
func (f *grantFixture) in(rel string) string { return filepath.Join(f.home, rel) }

// ruleOf is the check that refused a grant, "" when none did.
func ruleOf(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	var r foldercheck.Refusal
	require.ErrorAs(t, err, &r)
	assert.NotEmpty(t, r.Reason)
	return string(r.Rule)
}

func TestNoSnapshotRefusesEveryFolder(t *testing.T) {
	f := newGrantFixture(t)
	store := newStore(t)
	s := NewService(store, nil, nil, nil, "")
	for _, access := range []foldercheck.Access{foldercheck.Read, foldercheck.Write} {
		assert.Equal(t, "no-sandbox", ruleOf(t, s.CheckFolder(t.Context(), f.in("code/svc"), access)))
		assert.Equal(t, "no-sandbox", ruleOf(t, s.CheckStoredFolder(t.Context(), f.in("code/svc"), access)))
	}
	never, closed := s.Hidden()
	assert.Empty(t, never)
	assert.Empty(t, closed)
	for _, read := range []func(context.Context) ([]string, error){s.NeverReadable, s.ClosedFolders, s.WideFolders} {
		list, err := read(t.Context())
		require.NoError(t, err)
		assert.Empty(t, list)
	}
	reads, err := s.SandboxReads(t.Context())
	require.NoError(t, err)
	assert.Zero(t, reads)
}

func TestTheBoundariesAreASnapshot(t *testing.T) {
	f := newGrantFixture(t)
	filtered := f.in("proj/node_modules/.bin")
	require.NoError(t, os.MkdirAll(filtered, 0o755))
	store := newStore(t)
	var calls atomic.Int32
	s := NewService(store, func() foldercheck.Boundaries {
		calls.Add(1)
		return f.boundaries
	}, func(context.Context) ([]string, error) { return []string{filtered}, nil }, nil, "")

	_, err := s.SetShellPath(t.Context(), []string{filtered})
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load())
	for range 3 {
		assert.NoError(t, s.CheckFolder(t.Context(), f.in("code/svc"), foldercheck.Write))
	}
	assert.Equal(t, "tool", ruleOf(t, s.CheckFolder(t.Context(), filtered, foldercheck.Write)),
		"a login PATH entry no run searches is still one something outside the sandbox searches")
	assert.Equal(t, int32(1), calls.Load(), "the checks read the snapshot, never the boundaries")
	never, closed := s.Hidden()
	assert.Equal(t, []string{f.in(".ssh"), f.in("Library/Keychains")}, never)
	assert.Equal(t, []string{filepath.Join(f.system, "var")}, closed)

	require.NoError(t, s.RefreshPath(t.Context()))
	assert.Equal(t, int32(2), calls.Load(), "a refresh takes the snapshot again")

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s.checkStored = func(string, foldercheck.Access, foldercheck.Boundaries, []string) error {
		<-release
		return nil
	}
	s.diskTimeout = time.Millisecond
	err = s.CheckStoredFolder(t.Context(), f.in("code/svc"), foldercheck.Read)
	assert.Equal(t, "timeout", ruleOf(t, err))
	assert.EqualError(t, err, "Kubetail could not check this folder in time.")
}

func TestAFolderIsRefusedWhenTheSnapshotRunsPastTheBound(t *testing.T) {
	store := newStore(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s := NewService(store, func() foldercheck.Boundaries {
		<-release
		return foldercheck.Boundaries{}
	}, nil, nil, "")
	s.diskTimeout = time.Millisecond

	err := s.CheckFolder(t.Context(), "/srv/code", foldercheck.Read)
	assert.Equal(t, "timeout", ruleOf(t, err))
}

// onFirstDone is a context that runs hook the first time a read asks for its
// Done channel, so a test can land a write between two reads of one call.
type onFirstDone struct {
	context.Context
	once sync.Once
	hook func()
}

func (c *onFirstDone) Done() <-chan struct{} {
	c.once.Do(c.hook)
	return c.Context.Done()
}

// A write grant is judged against one snapshot of the boundaries: the PATH is
// expanded over the home of the snapshot the check reads, even when a
// SetShellPath takes a new one during the check.
func TestAFolderCheckReadsOneSnapshot(t *testing.T) {
	f := newGrantFixture(t)
	other := filepath.Join(f.base, "other")
	for _, d := range []string{f.in("tools/bin"), filepath.Join(other, "tools/bin")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	store := newStore(t)
	var calls atomic.Int32
	s := NewService(store, func() foldercheck.Boundaries {
		b := f.boundaries
		if calls.Add(1) > 1 {
			b.Home = other
		}
		return b
	}, nil, nil, "")
	_, err := s.SetShellPath(t.Context(), []string{f.system})
	require.NoError(t, err)
	require.NoError(t, s.SetPath(t.Context(), "~/tools/bin:$PATH"))
	require.Equal(t, "tool", ruleOf(t, s.CheckFolder(t.Context(), f.in("tools"), foldercheck.Write)))

	ctx := &onFirstDone{Context: t.Context(), hook: func() {
		_, err := s.SetShellPath(t.Context(), []string{f.system})
		assert.NoError(t, err)
	}}
	assert.Equal(t, "tool", ruleOf(t, s.CheckFolder(ctx, f.in("tools"), foldercheck.Write)),
		"the typed folder expands over the home of the boundaries the check reads")
	assert.Equal(t, int32(2), calls.Load(), "the SetShellPath ran during the check")
}

func TestTheSnapshotIsTakenOnFirstUse(t *testing.T) {
	f := newGrantFixture(t)
	store := newStore(t)
	var calls atomic.Int32
	s := NewService(store, func() foldercheck.Boundaries {
		calls.Add(1)
		return f.boundaries
	}, nil, nil, "")
	never, _ := s.Hidden()
	assert.Empty(t, never, "Hidden reads the snapshot and never takes one")

	assert.Equal(t, "home", ruleOf(t, s.CheckFolder(t.Context(), f.home, foldercheck.Write)))
	assert.NoError(t, s.CheckFolder(t.Context(), f.home, foldercheck.Read))
	assert.Equal(t, int32(1), calls.Load())
	never, err := s.NeverReadable(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{f.in(".ssh"), f.in("Library/Keychains")}, never)
}

// Settings draws what every run reads in the boundaries' groups, read afresh as a
// run reads them, never from the snapshot; a read past the bound fails, so no
// one reads it as a sandbox that reads nothing.
func TestSandboxReadsAreReadAfresh(t *testing.T) {
	store := newStore(t)
	asdf := sandbox.ToolchainReads{Name: "asdf", Folders: []string{"/home/me/.asdf"}, Read: []string{}}
	installed := sandbox.ToolchainReads{Name: "asdf", Folders: asdf.Folders, Read: asdf.Folders}
	var calls atomic.Int32
	s := NewService(store, func() foldercheck.Boundaries {
		tool := asdf
		if calls.Add(1) > 1 {
			tool = installed
		}
		return foldercheck.Boundaries{Reads: sandbox.Reads{System: []string{"/usr"}, Toolchains: []sandbox.ToolchainReads{tool}}}
	}, nil, nil, "")

	first, err := s.SandboxReads(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []sandbox.ToolchainReads{asdf}, first.Toolchains)
	second, err := s.SandboxReads(t.Context())
	require.NoError(t, err)
	assert.Equal(t, sandbox.Reads{System: []string{"/usr"}, Toolchains: []sandbox.ToolchainReads{installed}}, second)

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	stalled := NewService(store, func() foldercheck.Boundaries {
		<-release
		return foldercheck.Boundaries{}
	}, nil, nil, "")
	stalled.diskTimeout = time.Millisecond
	_, err = stalled.SandboxReads(t.Context())
	assert.ErrorIs(t, err, errBoundariesTimeout)
}

// A list Settings draws from the boundaries fails when they run past the bound, so
// no one reads an unread list as an empty one.
func TestADrawnListPastTheBoundFails(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s := NewService(newStore(t), func() foldercheck.Boundaries {
		<-release
		return foldercheck.Boundaries{}
	}, nil, nil, "")
	s.diskTimeout = time.Millisecond
	for _, read := range []func(context.Context) ([]string, error){s.NeverReadable, s.ClosedFolders, s.WideFolders} {
		_, err := read(t.Context())
		assert.ErrorIs(t, err, errBoundariesTimeout)
	}
}

// A read of the boundaries that a caller gave up on is kept when it ends, and
// pings the PATH's watchers: a list drawn unknown is read again, from that
// snapshot, so a disk slower than the bound still answers.
func TestAnAbandonedReadOfTheBoundariesIsKeptAndWakesTheWatchers(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	s := NewService(newStore(t), func() foldercheck.Boundaries {
		calls.Add(1)
		<-release
		return foldercheck.Boundaries{Home: "/home/ana"}
	}, nil, nil, "")
	s.diskTimeout = time.Millisecond
	changes := s.ListenForSandboxPathChanges()
	t.Cleanup(changes.Close)
	_, err := s.WideFolders(t.Context())
	require.ErrorIs(t, err, errBoundariesTimeout)

	close(release)

	testutil.Recv(t, changes.Chan(), "the ping once the read ends")
	wide, err := s.WideFolders(t.Context())
	require.NoError(t, err)
	home, err := realpath.Canonical([]string{"/home/ana"})
	require.NoError(t, err)
	assert.Contains(t, wide, home[0], "the home as the snapshot names it")
	assert.Equal(t, int32(1), calls.Load(), "the kept snapshot answers, with no scan")
}

// A caller that finds a read of the boundaries already past the bound gives up
// on it too: the read is kept when it ends and the watchers pinged, though the
// caller that started it has not given up yet.
func TestACallerPastTheBoundAbandonsTheReadItFinds(t *testing.T) {
	s := NewService(newStore(t), func() foldercheck.Boundaries { return foldercheck.Boundaries{} }, nil, nil, "")
	s.diskTimeout = time.Millisecond
	scan := &boundariesScan{started: time.Now().Add(-time.Hour), done: make(chan struct{}), snap: &snapshot{}}
	s.scan = scan
	changes := s.ListenForSandboxPathChanges()
	t.Cleanup(changes.Close)

	_, ok := s.scanBoundaries(t.Context())
	require.False(t, ok)

	close(scan.done)
	s.adoptAbandoned(scan)
	testutil.Recv(t, changes.Chan(), "the ping once the read ends")
	assert.Same(t, scan.snap, s.currentSnapshot(t.Context()))
}

// Every caller that asks while a read of the boundaries is stuck joins it, so a dead
// mount strands one goroutine however often its callers time out and ask
// again; once it returns, the next read reads the disk afresh.
func TestAStuckReadOfTheBoundariesIsShared(t *testing.T) {
	release := make(chan struct{})
	stuck := make(chan struct{})
	var calls atomic.Int32
	s := NewService(newStore(t), func() foldercheck.Boundaries {
		if calls.Add(1) == 1 {
			close(stuck)
			<-release
		}
		return foldercheck.Boundaries{Reads: sandbox.Reads{System: []string{"/usr"}}}
	}, nil, nil, "")
	s.diskTimeout = time.Millisecond
	for range 3 {
		_, err := s.SandboxReads(t.Context())
		require.ErrorIs(t, err, errBoundariesTimeout)
		_, err = s.ClosedFolders(t.Context())
		require.ErrorIs(t, err, errBoundariesTimeout)
	}
	// The loop can end before the stuck read's goroutine first runs.
	select {
	case <-stuck:
	case <-time.After(DiskTimeout):
		t.Fatal("the boundaries were never read")
	}
	assert.Equal(t, int32(1), calls.Load())

	close(release)
	s.diskTimeout = DiskTimeout
	require.Eventually(t, func() bool {
		reads, err := s.SandboxReads(t.Context())
		return err == nil && slices.Equal(reads.System, []string{"/usr"})
	}, DiskTimeout, time.Millisecond)
	_, err := s.SandboxReads(t.Context())
	require.NoError(t, err)
	assert.GreaterOrEqual(t, calls.Load(), int32(2))
}

func TestAClosedFolderOpensOnlyAFolderInsideIt(t *testing.T) {
	f := newGrantFixture(t)
	store := newStore(t)
	s := NewService(store, func() foldercheck.Boundaries { return f.boundaries }, nil, nil, "")
	closed, err := s.ClosedFolders(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(f.system, "var")}, closed)
	assert.Equal(t, "closed", ruleOf(t, s.CheckFolder(t.Context(), filepath.Join(f.system, "var"), foldercheck.Read)))
	assert.NoError(t, s.CheckFolder(t.Context(), filepath.Join(f.system, "var", "project"), foldercheck.Read))
}

// A home kept outside the homes' folder leaves that folder wide: a grant of it
// still opens other users' files.
func TestWideHoldsTheHomesFolderForAHomeKeptElsewhere(t *testing.T) {
	s := NewService(newStore(t), func() foldercheck.Boundaries {
		return foldercheck.Boundaries{Home: "/nonexistent/ana"}
	}, nil, nil, "")

	wide, err := s.WideFolders(t.Context())

	require.NoError(t, err)
	homes, err := realpath.Canonical(wideDirs)
	require.NoError(t, err)
	assert.Subset(t, wide, homes)
	assert.Equal(t, "/nonexistent/ana", wide[0])
}

func TestWideIsTheHomeAndEachFolderOverIt(t *testing.T) {
	f := newGrantFixture(t)
	store := newStore(t)
	s := NewService(store, func() foldercheck.Boundaries { return f.boundaries }, nil, nil, "")
	wide, err := s.WideFolders(t.Context())
	require.NoError(t, err)
	assert.Equal(t, f.home, wide[0])
	assert.Contains(t, wide, filepath.Dir(f.home))
	assert.NotContains(t, wide, "/", "the root is refused, never warned of")
	assert.NotContains(t, wide, f.in("code"))
	homes, err := realpath.Canonical(wideDirs)
	require.NoError(t, err)
	for _, w := range wide[1:] {
		if !slices.Contains(homes, w) {
			assert.True(t, realpath.Under(f.home, w), w)
		}
	}
	// The homes' folder is wide wherever the home is, listed once, canonical.
	for _, dir := range homes {
		assert.Equal(t, 1, len(slices.DeleteFunc(slices.Clone(wide), func(w string) bool { return w != dir })), dir)
	}
}

// A never path that is a link is caught at the target it has now, whatever
// the snapshot saw: the check resolves the boundaries again each time.
func TestACheckResolvesTheBoundariesNow(t *testing.T) {
	f := newGrantFixture(t)
	for _, dir := range []string{"dotfiles/ssh-a", "dotfiles/ssh-b"} {
		require.NoError(t, os.MkdirAll(f.in(dir), 0o700))
	}
	require.NoError(t, os.RemoveAll(f.in(".ssh")))
	require.NoError(t, os.Symlink(f.in("dotfiles/ssh-a"), f.in(".ssh")))
	store := newStore(t)
	s := NewService(store, func() foldercheck.Boundaries { return f.boundaries }, nil, nil, "")
	assert.Equal(t, "never", ruleOf(t, s.CheckFolder(t.Context(), f.in("dotfiles/ssh-a"), foldercheck.Read)))
	assert.NoError(t, s.CheckFolder(t.Context(), f.in("dotfiles/ssh-b"), foldercheck.Read))

	require.NoError(t, os.Remove(f.in(".ssh")))
	require.NoError(t, os.Symlink(f.in("dotfiles/ssh-b"), f.in(".ssh")))
	assert.Equal(t, "never", ruleOf(t, s.CheckFolder(t.Context(), f.in("dotfiles/ssh-b"), foldercheck.Read)), "the new target")
	assert.NoError(t, s.CheckFolder(t.Context(), f.in("dotfiles/ssh-a"), foldercheck.Read), "the old one is a folder like any other")
	never, _ := s.Hidden()
	assert.Equal(t, f.boundaries.Never, never, "Hidden is the list as the boundaries name it")
}

// No read-write grant reaches a folder of the PATH: every folder of the
// shell's, whatever the setting says, and each typed one.
func TestAWriteGrantOnAShellFolderIsRefusedWithoutPath(t *testing.T) {
	f := newGrantFixture(t)
	shell := f.in("tools/shell")
	require.NoError(t, os.MkdirAll(shell, 0o755))
	store := newStore(t)
	s := NewService(store, func() foldercheck.Boundaries { return f.boundaries }, nil, nil, "")
	_, err := s.SetShellPath(t.Context(), []string{shell})
	require.NoError(t, err)
	require.NoError(t, s.SetPath(t.Context(), "~/code"))

	assert.Equal(t, "tool", ruleOf(t, s.CheckFolder(t.Context(), shell, foldercheck.Write)), "the user's terminal still runs it")
	assert.NoError(t, s.CheckFolder(t.Context(), shell, foldercheck.Read))
}

// A setting the grammar refuses expands to no folder, and the shell's PATH
// still refuses a write grant.
func TestAWriteGrantOnAShellFolderIsRefusedUnderARefusedSetting(t *testing.T) {
	f := newGrantFixture(t)
	shell := f.in("tools/shell")
	require.NoError(t, os.MkdirAll(shell, 0o755))
	db := appdbtest.Open(t)
	s := NewService(openStore(t, db), func() foldercheck.Boundaries { return f.boundaries }, nil, nil, "")
	_, err := s.SetShellPath(t.Context(), []string{shell})
	require.NoError(t, err)
	exec(t, db, `INSERT INTO settings (key, value, created_at, updated_at) VALUES ('sandbox.path', 'bin:$PATH', 0, 0)`)

	assert.Equal(t, "tool", ruleOf(t, s.CheckFolder(t.Context(), shell, foldercheck.Write)))
	assert.NoError(t, s.CheckFolder(t.Context(), f.in("code"), foldercheck.Write))
}

func TestAWriteGrantOnATypedPathFolderIsRefused(t *testing.T) {
	f := newGrantFixture(t)
	store := newStore(t)
	s := NewService(store, func() foldercheck.Boundaries { return f.boundaries }, nil, nil, "")
	require.NoError(t, s.SetPath(t.Context(), "$PATH:~/code"))

	assert.Equal(t, "tool", ruleOf(t, s.CheckFolder(t.Context(), f.in("code/svc"), foldercheck.Write)))
	assert.Equal(t, "tool", ruleOf(t, s.CheckStoredFolder(t.Context(), f.in("code"), foldercheck.Write)))
}

// A read of the PATH that fails is an error, never a refusal on the folder:
// whoever asked decides what it costs.
func TestAFolderCheckReadThatFailsIsAnError(t *testing.T) {
	f := newGrantFixture(t)
	db := appdbtest.Open(t)
	store := openStore(t, db)
	s := NewService(store, func() foldercheck.Boundaries { return f.boundaries }, nil, nil, "")
	exec(t, db, `DROP TABLE shell_path`)

	err := s.CheckStoredFolder(t.Context(), f.in("code/svc"), foldercheck.Write)
	require.Error(t, err)
	assert.False(t, errors.As(err, new(foldercheck.Refusal)), "not a refusal")
}
