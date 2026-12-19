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

package kubestore

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amorey/gobus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate/sqlitemigratetest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitepool"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

func TestOpenCreatesFreshStoreWithNoCookie(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()

	require.FileExists(t, filepath.Join(dir, "1.g0.db"))

	_, ok, err := store.Cookie(context.Background(), "v1", "pods")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestTwoOpensShareOneStore(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	ha, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer ha.Release()

	hb, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer hb.Release()

	ctx := context.Background()
	require.NoError(t, ha.SetCookie(ctx, "v1", "pods", "42"))

	v, ok, err := hb.Cookie(ctx, "v1", "pods")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "42", v)
}

func TestCookiePersistsAcrossReleaseAndReacquire(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	ctx := context.Background()

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, store.SetCookie(ctx, "v1", "pods", "7"))
	store.Release()

	h2, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer h2.Release()

	v, ok, err := h2.Cookie(ctx, "v1", "pods")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "7", v)
}

func TestClearWithNoHandlesDeletesTheOldFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, store.SetCookie(context.Background(), "v1", "pods", "1"))
	store.Release()

	require.NoError(t, m.Clear(1))

	assert.NoFileExists(t, m.path(1, 0))
	assert.NoFileExists(t, m.path(1, 0)+"-wal")
}

func TestClearOnNeverExistingCacheIsNotAnError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	require.NoError(t, m.Clear(999))
}

// A clear ends the claims on the old generation, and a claim taken after it reads the new,
// empty file: the writer's reopen is what the sync session does.
func TestAClearEndsItsClaimsAndANewClaimReadsTheEmptyFile(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	ctx := context.Background()
	store := openClaim(t, m, 1)
	require.NoError(t, store.SetCookie(ctx, "v1", "pods", "1"))

	require.NoError(t, m.Clear(1))

	_, _, err := store.Cookie(ctx, "v1", "pods")
	require.ErrorIs(t, err, ErrCleared)
	fresh := openClaim(t, m, 1)
	_, ok, err := fresh.Cookie(ctx, "v1", "pods")
	require.NoError(t, err)
	assert.False(t, ok, "the cookie survived the clear")
	require.NoError(t, fresh.SetCookie(ctx, "v1", "pods", "99"))
}

func TestOpenExistingClaimsACacheThatHasAFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	ctx := context.Background()
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, store.SetCookie(ctx, "v1", "pods", "1"))
	store.Release()

	reopened, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, reopened.ClearKind(ctx, podKind))
	reopened.Release()

	h2, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer h2.Release()

	_, ok, err = h2.Cookie(ctx, "v1", "pods")
	require.NoError(t, err)
	require.False(t, ok)
}

// The three files are measured apart so a reader can tell a cache that holds a lot from one whose
// WAL is not being checkpointed. Bytes remains the sum, since that is what the cache costs on disk.
func TestStatsReportsEachFileSeparately(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, store.SetCookie(context.Background(), "v1", "pods", "1"))

	stats, err := m.Stats(context.Background(), 1)
	require.NoError(t, err)
	main, statErr := os.Stat(filepath.Join(dir, "1.g0.db"))
	require.NoError(t, statErr)
	store.Release()

	require.True(t, stats.Exists)
	assert.Equal(t, main.Size(), stats.DBBytes)
	// Measured while the store is open, so the shared-memory index is there — which is what a
	// bare stat of the main file misses.
	assert.Positive(t, stats.SHMBytes)
	assert.Equal(t, stats.DBBytes+stats.WALBytes+stats.SHMBytes, stats.Bytes())
}

func TestManagerCloseClosesEveryOpenStoreWithoutPanicking(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})

	h1, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	h2, err := m.OpenOrCreate(2)
	require.NoError(t, err)
	_ = h1
	_ = h2

	require.NoError(t, m.Close())
}

// Remove deletes the files and, unlike Clear, leaves nothing open behind it: no
// empty store is reopened for a cache that is going away.
func TestRemoveDeletesTheFilesAndDropsTheOpenStore(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, store.SetCookie(context.Background(), "v1", "pods", "1"))

	require.NoError(t, m.Remove(1))

	stats, err := m.Stats(context.Background(), 1)
	require.NoError(t, err)
	assert.False(t, stats.Exists, "the cache's files survived Remove")
	assert.ErrorIs(t, store.SetCookie(context.Background(), "v1", "pods", "2"), ErrRemoved,
		"a claim still out reached a file that is gone")

	// Releasing a claim whose file is gone is not an error.
	store.Release()
}

func TestRemoveOnNeverExistingCacheIsNotAnError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	require.NoError(t, m.Remove(999))
}

// A deleted cache stays deleted: a straggler holding a view of it from before the
// teardown must not open a fresh file nothing will ever name again.
func TestOpenAfterRemoveIsRefused(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	store.Release()

	require.NoError(t, m.Remove(1))

	_, err = m.OpenOrCreate(1)
	assert.ErrorIs(t, err, ErrRemoved)
	// The file went with the cache, so there is nothing to claim — and finding that out
	// must not put one back.
	_, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	assert.False(t, ok)

	stats, err := m.Stats(context.Background(), 1)
	require.NoError(t, err)
	assert.False(t, stats.Exists, "the refused open recreated the file")

	// Another cache is unaffected.
	h2, err := m.OpenOrCreate(2)
	require.NoError(t, err)
	h2.Release()
}

// A cache file a newer build migrated is refused with the runner's typed error, which
// kubesync reports as the cache's StoreFailed message.
func TestOpenRefusesANewerFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first := NewManager(dir, Retention{})
	store, err := first.OpenOrCreate(1)
	require.NoError(t, err)
	store.Release()
	require.NoError(t, first.Close())
	sqlitemigratetest.StampNewer(t, filepath.Join(dir, "1.g0.db"))

	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	_, err = m.OpenOrCreate(1)

	assert.ErrorAs(t, err, new(*sqlitemigrate.NewerSchemaError))
}

// A Delete whose cleanup failed still retires the id: the caller retries, and an
// Acquire in the meantime would recreate the file the retry is there to remove.
func TestRemoveRetiresTheCacheEvenWhenCleanupFails(t *testing.T) {
	t.Parallel()

	var failing atomic.Bool
	m := newManagerWithOptions(t.TempDir(), withDeleteFile(func(path string) error {
		if failing.Load() {
			return errors.New("will not delete")
		}
		return removeIfExists(path)
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	store.Release()

	failing.Store(true)
	require.Error(t, m.Remove(1))
	require.FileExists(t, m.path(1, 0))

	_, err = m.OpenOrCreate(1)
	assert.ErrorIs(t, err, ErrRemoved)

	// The retry, once the obstruction is gone, still finishes the job.
	failing.Store(false)
	require.NoError(t, m.Remove(1))
	assert.NoFileExists(t, m.path(1, 0))
	stats, err := m.Stats(context.Background(), 1)
	require.NoError(t, err)
	assert.False(t, stats.Exists)
}

// A clear whose delete fails has still cleared the cache, and says so: its retry lists the
// disk and deletes what the first one left.
func TestAClearOfAnIdleCacheWhoseDeleteFailedIsFinishedByTheNextOne(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	failDelete := errors.New("boom")
	var blocked atomic.Bool
	blocked.Store(true)
	m := newManagerWithOptions(dir, withDeleteFile(func(path string) error {
		if blocked.Load() {
			return failDelete
		}
		return removeIfExists(path)
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, store.SetCookie(context.Background(), "v1", "pods", "1"))
	store.Release()

	require.ErrorIs(t, m.Clear(1), failDelete)
	cleared, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, ok)
	_, ok, err = cleared.Cookie(context.Background(), "v1", "pods")
	cleared.Release()
	require.NoError(t, err)
	assert.False(t, ok, "the cleared cache still answered with its old file")

	blocked.Store(false)
	require.NoError(t, m.Clear(1))
	assert.Equal(t, []string{"1.g2.db"}, mainFiles(t, dir), "the retry left the old file")
}

// The cleared generation's file is on disk before the clear deletes the old one, so a
// restart after a delete that failed serves the empty file, never the rows the user cleared.
func TestAClearThatCouldNotDeleteTheOldFileIsStillClearAfterARestart(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	failDelete := errors.New("boom")
	m := newManagerWithOptions(dir, withDeleteFile(func(string) error { return failDelete }))
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, store.SetCookie(context.Background(), "v1", "pods", "1"))
	store.Release()
	require.ErrorIs(t, m.Clear(1), failDelete)
	require.NoError(t, m.Close())

	restarted := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, restarted.Close()) })
	s, ok, err := restarted.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, ok)
	defer s.Release()
	_, ok, err = s.Cookie(context.Background(), "v1", "pods")
	require.NoError(t, err)
	assert.False(t, ok, "the restart served the rows the user cleared")
}

// The new generation's file is made under a temporary name and renamed into place, so a create
// that fails is a clear that never happened, even when what it left will not delete: the claims
// keep their file, and a restart serves it, with every write made after the failure. The
// generation the failed create used is never used again.
func TestAClearWhoseCreateFailsClearsNothing(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	diskFull := errors.New("disk full")
	var failing atomic.Bool
	failing.Store(true)
	m := newManagerWithOptions(dir,
		withRename(func(oldpath, newpath string) error {
			if failing.Load() {
				return diskFull
			}
			return os.Rename(oldpath, newpath)
		}),
		withDeleteFile(func(path string) error {
			if failing.Load() {
				return errors.New("will not delete")
			}
			return removeIfExists(path)
		}))
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, s.SetCookie(context.Background(), "v1", "pods", "1"))

	require.ErrorIs(t, m.Clear(1), diskFull)

	require.NoError(t, s.SetCookie(context.Background(), "v1", "pods", "2"),
		"the claim was retired by a clear that did not happen")
	assert.Zero(t, m.Clears(1))
	s.Release()
	require.NoError(t, m.Close())

	failing.Store(false)
	restarted := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, restarted.Close()) })
	again := openClaim(t, restarted, 1)
	v, ok, err := again.Cookie(context.Background(), "v1", "pods")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "2", v, "the restart lost the writes made after the failed clear")
	assert.FileExists(t, restarted.path(1, 0))
	assert.NoFileExists(t, restarted.path(1, 1)+tmpSuffix, "the load left the failed create's file")

	require.NoError(t, restarted.Clear(1))
	assert.Equal(t, []string{"1.g2.db"}, mainFiles(t, dir), "a clear reused the failed create's generation")
}

// A reader on a clear's new file keeps a close from checkpointing it, so the create checkpoints
// itself: the file it renames holds the schema without its WAL. The reader is closed before the
// rename, which Windows refuses on an open file.
func TestAClearPublishesAFileThatHoldsItsSchemaWhileAReaderHasItOpen(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	var reader *sql.DB
	m := newManagerWithOptions(dir,
		withMigrated(func(path string) {
			var err error
			reader, err = sql.Open("sqlite", "file:"+path+"?mode=ro")
			require.NoError(t, err)
			t.Cleanup(func() { _ = reader.Close() })
			// One connection, kept open: it holds the file across the close.
			reader.SetMaxOpenConns(1)
			require.NoError(t, reader.Ping())
		}),
		withRename(func(oldpath, newpath string) error {
			// The main file alone, as the rename moves it.
			copied := filepath.Join(t.TempDir(), "copy.db")
			body, err := os.ReadFile(oldpath)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(copied, body, 0o600))
			c, err := sql.Open("sqlite", "file:"+copied+"?mode=ro")
			require.NoError(t, err)
			defer c.Close()
			var n int
			require.NoError(t, c.QueryRow("SELECT count(*) FROM sqlite_master WHERE name = 'kind_counts'").Scan(&n))
			assert.Equal(t, 1, n, "the file left its schema in the WAL")

			require.NoError(t, reader.Close())
			return os.Rename(oldpath, newpath)
		}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	openClaim(t, m, 1)

	require.NoError(t, m.Clear(1))

	stats, err := m.Stats(t.Context(), 1)
	require.NoError(t, err)
	assert.True(t, stats.Exists)
}

// A reader holding a snapshot older than the schema leaves frames the checkpoint cannot copy:
// the create fails, and the clear with it.
func TestAClearWhoseCheckpointLeavesFramesBehindClearsNothing(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := newManagerWithOptions(dir, withMigrated(func(path string) {
		r, err := sql.Open("sqlite", "file:"+path)
		require.NoError(t, err)
		t.Cleanup(func() { _ = r.Close() })
		r.SetMaxOpenConns(1)
		tx, err := r.Begin()
		require.NoError(t, err)
		t.Cleanup(func() { _ = tx.Rollback() })
		var n int
		require.NoError(t, tx.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&n))
		// A commit after the reader's snapshot, which the checkpoint must not pass.
		w, err := sql.Open("sqlite", "file:"+path)
		require.NoError(t, err)
		defer w.Close()
		_, err = w.Exec("CREATE TABLE after_the_reader (x)")
		require.NoError(t, err)
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)

	require.ErrorContains(t, m.Clear(1), "checkpoint")

	assert.NoError(t, s.Err(), "the failed clear retired the claim")
	assert.Equal(t, []string{"1.g0.db"}, mainFiles(t, dir))
}

// The directory is synced after the rename and before the old file is deleted, so a power
// loss cannot keep the delete and lose the rename.
func TestAClearSyncsTheRenameBeforeItDeletesTheOldFile(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var steps []string
	step := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, s)
	}
	m := newManagerWithOptions(t.TempDir(),
		withRename(func(oldpath, newpath string) error {
			step("rename " + filepath.Base(newpath))
			return os.Rename(oldpath, newpath)
		}),
		withSyncDir(func(string) error {
			step("sync")
			return nil
		}),
		withDeleteFile(func(path string) error {
			if strings.HasSuffix(path, ".db") {
				step("delete " + filepath.Base(path))
			}
			return removeIfExists(path)
		}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	s.Release()

	require.NoError(t, m.Clear(1))

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"rename 1.g1.db", "sync", "delete 1.g0.db"}, steps)
}

// A sync that fails leaves the clear done, since the file is in place, but says the clear may
// not survive a power loss.
func TestAClearWhoseSyncFailsStillClearsAndSaysSo(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	noSync := errors.New("no sync")
	m := newManagerWithOptions(dir, withSyncDir(func(string) error { return noSync }))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)

	require.ErrorIs(t, m.Clear(1), noSync)

	assert.ErrorIs(t, s.Err(), ErrCleared)
	assert.Equal(t, []string{"1.g1.db"}, mainFiles(t, dir))
}

// A name under a cache's that is not a file still takes its generation, so a clear never
// creates a file whose sidecar or temporary name something else already holds.
func TestAClearSkipsAGenerationANonFileHolds(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"1.g1.db-wal", "1.g1.db" + tmpSuffix} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			seed := NewManager(dir, Retention{})
			openClaim(t, seed, 1).Release()
			require.NoError(t, seed.Close())
			require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o700))

			m := NewManager(dir, Retention{})
			t.Cleanup(func() { require.NoError(t, m.Close()) })
			require.NoError(t, m.Clear(1))

			assert.Equal(t, []string{"1.g2.db"}, mainFiles(t, dir))
			assert.DirExists(t, filepath.Join(dir, name))
			openClaim(t, m, 1)
		})
	}
}

// A crash while SQLite made a clear's new file can leave its rollback journal beside it; a
// remove deletes that too.
func TestARemoveDeletesAJournalACrashedCreateLeft(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for _, name := range []string{"1.g0.db", "1.g1.db" + tmpSuffix, "1.g1.db" + tmpSuffix + "-journal"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	require.NoError(t, m.Remove(1))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// A first-touch remove of a cache at the last generation needs no next one.
func TestAFirstRemoveAtTheLastGenerationSucceeds(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	name := "1.g" + strconv.FormatUint(maxGeneration, 10) + ".db-wal"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	require.NoError(t, m.Remove(1))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// The caller may give up while the first touch deletes what a crash left: no claim is handed
// back.
func TestOpenExistingGivesBackAClaimItsCallerGaveUpOnDuringTheLeftoversDelete(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for _, name := range []string{"1.g0.db", "1.g1.db"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	ctx, cancel := context.WithCancel(t.Context())
	m := newManagerWithOptions(dir, withDeleteFile(func(path string) error {
		cancel()
		return removeIfExists(path)
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, ok, err := m.OpenExisting(ctx, 1)

	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, ok)
	assert.Nil(t, store)
	assert.Nil(t, m.entry(1).cur.Load(), "the claim given back left its file open")
}

// A clear whose directory will not list switches nothing.
func TestAClearWhoseListingFailsClearsNothing(t *testing.T) {
	t.Parallel()

	unreadable := errors.New("unreadable")
	var failing atomic.Bool
	failing.Store(true)
	m := newManagerWithOptions(t.TempDir(), failingListing(&failing, unreadable))
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	require.ErrorIs(t, m.Clear(1), unreadable)

	assert.Zero(t, m.Clears(1))
}

// An open that got its entry before Close waits behind the cache's lock, and is refused once
// it has it.
func TestAnOpenWaitingOnTheCachesLockWhenCloseRunsIsRefused(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	e, err := m.openEntry(1)
	require.NoError(t, err)
	e.mu.Lock()
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()

	_, _, err = m.openOrCreateLocked(e, 1)
	e.mu.Unlock()

	assert.ErrorIs(t, err, ErrClosed)
}

// Stats gives up on a cache's lock when its context ends.
func TestStatsGivesUpOnAHeldLockWhenItsContextEnds(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	e := m.entry(1)
	e.mu.Lock()
	defer e.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := m.Stats(ctx, 1)

	assert.ErrorIs(t, err, context.Canceled)
}

// Close leaves a retired file whose pools will not close where it is, for the next start.
func TestCloseKeepsARetiredFileThatWillNotClose(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := newManagerWithOptions(dir, withCloseFile(func(f *file) error {
		if f.gen == 0 {
			return sqlitepool.ErrStillOpen
		}
		return f.close()
	}))
	openClaim(t, m, 1)
	require.ErrorIs(t, m.Clear(1), sqlitepool.ErrStillOpen)

	require.ErrorIs(t, m.Close(), sqlitepool.ErrStillOpen)

	assert.FileExists(t, m.path(1, 0))
	// The seam never closed it, and a test closes what it opens.
	require.NoError(t, m.entry(1).retired[0].close())
}

// A removed cache whose directory will not list is still removed to every door: the tombstone
// is read before the listing.
func TestARemovedCacheAnswersAsRemovedWhileItsDirectoryWillNotList(t *testing.T) {
	t.Parallel()

	unreadable := errors.New("unreadable")
	var failing atomic.Bool
	failing.Store(true)
	m := newManagerWithOptions(t.TempDir(), failingListing(&failing, unreadable))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	require.ErrorIs(t, m.Remove(1), unreadable)

	_, err := m.OpenOrCreate(1)
	assert.ErrorIs(t, err, ErrRemoved)
	_, ok, err := m.OpenExisting(t.Context(), 1)
	assert.NoError(t, err)
	assert.False(t, ok)
	stats, err := m.Stats(t.Context(), 1)
	assert.NoError(t, err)
	assert.Equal(t, Stats{}, stats)
}

// A directory under a cache's name is not one of its files: taking it as the current
// generation would delete the real one.
func TestADirectoryUnderACachesNameIsLeftAlone(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, s.SetCookie(context.Background(), "v1", "pods", "1"))
	s.Release()
	require.NoError(t, m.Close())
	require.NoError(t, os.Mkdir(filepath.Join(dir, "1.g1.db"), 0o700))

	restarted := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, restarted.Close()) })
	again := openClaim(t, restarted, 1)

	_, ok, err := again.Cookie(context.Background(), "v1", "pods")
	require.NoError(t, err)
	assert.True(t, ok, "the real file was deleted")
	assert.DirExists(t, filepath.Join(dir, "1.g1.db"))
}

// The leftovers a first touch finds are deleted once the cache's lock is let go, so a delete
// that stalls holds up nobody else on the cache.
func TestALeftoverThatStallsDelaysNoOtherCallOnItsCache(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g0.db"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g1.db"), nil, 0o600))
	deleting, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	m := newManagerWithOptions(dir, withDeleteFile(func(path string) error {
		once.Do(func() {
			close(deleting)
			<-release
		})
		return removeIfExists(path)
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	first := make(chan *Store, 1)
	go func() {
		s, err := m.OpenOrCreate(1)
		assert.NoError(t, err)
		first <- s
	}()
	testutil.Wait(t, deleting, "the first touch to delete its leftovers")

	var stats Stats
	var err error
	testutil.WaitReturn(t, func() { stats, err = m.Stats(t.Context(), 1) }, "Stats while a leftover's delete stalls")
	require.NoError(t, err)
	assert.True(t, stats.Exists)

	finish()
	(<-first).Release()
	assert.NoFileExists(t, filepath.Join(dir, "1.g0.db"))
}

// A clear at the last generation refuses rather than wrapping to 0, which would leave the old
// file the highest on disk.
func TestAClearAtTheLastGenerationIsRefused(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	last := "1.g" + strconv.FormatUint(maxGeneration, 10) + ".db"
	require.NoError(t, os.WriteFile(filepath.Join(dir, last), nil, 0o600))
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)

	require.ErrorIs(t, m.Clear(1), errGenerationsExhausted)

	assert.NoError(t, s.Err(), "the refused clear retired the claim")
	assert.Equal(t, []string{last}, mainFiles(t, dir))
}

// A generation past the last one is not a cache's file, so a sidecar under it never makes the
// first touch's next number wrap.
func TestAGenerationPastTheLastIsNotACachesFile(t *testing.T) {
	t.Parallel()

	_, _, ok := parseCacheFile("1.g"+strconv.FormatUint(math.MaxUint64, 10)+".db-wal", "1.g")
	assert.False(t, ok)
}

func TestRemoveIfExists(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	assert.NoError(t, removeIfExists(filepath.Join(dir, "absent")), "an absent path is not an error")
	// os.Remove refuses a directory that is not empty.
	full := filepath.Join(dir, "full")
	require.NoError(t, os.MkdirAll(filepath.Join(full, "inside"), 0o700))
	assert.Error(t, removeIfExists(full))
}

func TestParseCacheFile(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		gen      uint64
		main, ok bool
	}{
		{name: "1.g7.db", gen: 7, main: true, ok: true},
		{name: "1.g7.db-wal", gen: 7, ok: true},
		{name: "1.g7.db.tmp-journal", gen: 7, ok: true},
		{name: "1.g7", ok: false},
		{name: "1.g07.db", ok: false},
		{name: "1.g7.db.bak", ok: false},
		{name: "10.g7.db", ok: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gen, main, ok := parseCacheFile(tc.name, "1.g")
			assert.Equal(t, tc.ok, ok)
			if tc.ok {
				assert.Equal(t, tc.gen, gen)
				assert.Equal(t, tc.main, main)
			}
		})
	}
}

// A removed cache gets no new file: nothing would ever delete it.
func TestAClearOfARemovedCacheLeavesNoFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	s.Release()
	require.NoError(t, m.Remove(1))

	require.NoError(t, m.Clear(1))

	assert.Empty(t, mainFiles(t, dir))
}

// A retired cache's kind clear is an error, not a panic. Acquire refuses the id here;
// the nil-store guard behind it covers the interleaving Acquire cannot see, a Delete
// landing between the claim and the resolve.
func TestManagerClearKindOnARetiredCacheIsAnError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Delete leaves the file, so ClearKind gets past the existence check and reaches
	// the store the delete retired.
	m := newManagerWithOptions(dir, withDeleteFile(func(string) error { return nil }))
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	ctx := context.Background()
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()

	require.NoError(t, m.Remove(1))

	assert.ErrorIs(t, store.ClearKind(ctx, podKind), ErrRemoved, "a claim on a retired entry")
	// The file is still on disk (this remove's unlink is stubbed out), so the answer has to
	// come from the tombstone rather than from the file being absent.
	_, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	assert.False(t, ok, "a removed cache has no file")
}

// The claims left on a cleared generation are that generation's alone: releasing them must not
// count down — or close — the file a fresh claim opened after the clear.
func TestAReleaseOnARetiredGenerationClosesNothing(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	ctx := context.Background()
	first, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	second, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, m.Clear(1))
	fresh := openClaim(t, m, 1)

	first.Release()
	second.Release()

	require.NoError(t, fresh.SetCookie(ctx, "v1", "pods", "1"), "a stale release closed the fresh file")
	other := openClaim(t, m, 1)
	assert.Same(t, fresh.f, other.f, "a second file was opened beside the live one")
}

// A cache that was never opened has no file to claim, and asking must not create one —
// schema, sidecars and all.
func TestOpenExistingCreatesNothingForACacheWithNoFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	require.False(t, ok)
	require.Nil(t, store)

	stats, err := m.Stats(context.Background(), 1)
	require.NoError(t, err)
	assert.False(t, stats.Exists, "the open created the cache it found nothing of")

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "the clear left files behind")
}

// The state watch borrows the feed of whatever is open, and borrowing must never create a file:
// that is what would resurrect a cache whose teardown deleted it.
func TestManagerSubscribeAnswersNothingForAnUnopenedCache(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	_, ok := m.ListenForChanges(1)
	assert.False(t, ok)
	assert.NoFileExists(t, filepath.Join(dir, "1.g0.db"))
}

// The feed comes with no claim, so a borrower cannot keep the cache alive: the writer's
// release still closes the file.
func TestManagerSubscribeTakesNoClaim(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)

	sub, ok := m.ListenForChanges(1)
	require.True(t, ok)
	defer sub.Close()

	store.Release()

	assert.False(t, cacheIsOpen(m, 1), "the borrowed feed held the file open")
}

// cacheIsOpen asks whether anything holds cacheID's file open, which is what
// ListenForChanges' ok reports. The receiver is closed straight away: this is a question, not a watch.
// unstattableDir returns a manager directory the OS refuses to stat under, for a reason
// that is not "missing". An embedded NUL fails in the syscall's own string conversion on
// every platform; a path under a regular file would not, being ENOTDIR on Unix and
// ERROR_PATH_NOT_FOUND — which reads as absent — on Windows.
func unstattableDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "a\x00dir")
}

// closesAndFails is a close that reports err having closed the file anyway: Windows will
// not unlink a file something still holds open, so a fake that only reports leaves
// t.TempDir()'s own cleanup to fail.
func closesAndFails(err error) func(*file) error {
	return func(f *file) error {
		_ = f.close()
		return err
	}
}

func cacheIsOpen(m *Manager, cacheID int64) bool {
	sub, ok := m.ListenForChanges(cacheID)
	if ok {
		sub.Close()
	}
	return ok
}

// The counts answer for a cache nobody is syncing too: the workers are stopped while a
// cluster is paused, and a state watch reporting no objects beside a megabyte-sized file
// would read as data loss. Reading it opens the file read-only, so a cache that does
// not exist stays not existing.
func TestCountsReadsAClosedCacheWithoutOpeningItForWrites(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, store.ApplyChange(ctx, Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"},
		watch.Added, obj(map[string]any{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"uid": "uid-1", "name": "api-0", "resourceVersion": "1"},
		})))
	store.Release()
	require.False(t, cacheIsOpen(m, 1), "the store stayed open")

	got, err := m.Stats(ctx, 1)

	require.NoError(t, err)
	assert.Equal(t, Counts{ObjectCount: 1, KindCount: 1}, got.Counts)
}

func TestCountsOfANeverExistingCacheIsEmpty(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	got, err := m.Stats(context.Background(), 1)

	require.NoError(t, err)
	assert.Equal(t, Stats{}, got)
	assert.NoFileExists(t, filepath.Join(dir, "1.g0.db"))
}

// A count on a cache whose file is stale reads the disk at once: a read-only open
// creates nothing, so the state watch over it keeps answering while the file waits.
func TestACountOnAStaleCacheReadsTheDisk(t *testing.T) {
	t.Parallel()

	m := newManagerWithOptions(t.TempDir(), withCloseBudget(0))
	t.Cleanup(func() { _ = m.Close() })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	conn, err := openFileOf(t, store).db.Conn(context.Background())
	require.NoError(t, err)
	store.Release()

	stats, err := m.Stats(context.Background(), 1)

	require.NoError(t, err)
	assert.True(t, stats.Exists)
	require.ErrorIs(t, m.Clear(1), sqlitepool.ErrStillOpen, "the stale file was forgotten")
	require.NoError(t, conn.Close())
	require.NoError(t, m.Clear(1))
	assert.NoFileExists(t, m.path(1, 0))
}

// A close that fails leaves the file unusable whatever it reports, so the entry has to
// be retired: a claim on it must answer ErrClosed rather than reach a dead database, and
// the next open starts the cache fresh. A failure that left no connection open does not
// skip the delete, or the clear would have cleared nothing.
func TestClearRetiresTheEntryWhenTheFileWillNotClose(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	boom := errors.New("close failed")
	m := newManagerWithOptions(t.TempDir(), withCloseFile(closesAndFails(boom)))
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()

	require.ErrorIs(t, m.Clear(1), boom)

	assert.ErrorIs(t, store.SetCookie(ctx, "v1", "pods", "1"), ErrCleared,
		"a claim reached the file the clear could not close")
	sub := subscribe(t, store)
	defer sub.Close()
	_, err = sub.TryRecv()
	assert.ErrorIs(t, err, gobus.ErrClosed, "a live subscription was handed back on a dead bus")
	assert.False(t, cacheIsOpen(m, 1), "the retired entry is still bound")
	assert.NoFileExists(t, m.path(1, 0), "the failed close skipped the delete")
}

// A claim taken before a clear must not follow it to the new generation, whichever door it
// came through: a re-read of the new file would answer "no rows" for a cache that was full,
// and the watch would emit a Deleted for every row it held.
func TestAClaimTakenBeforeAClearDoesNotFollowTheSwap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	writer, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer writer.Release()
	require.NoError(t, writer.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))

	bound, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, ok)
	defer bound.Release()
	kinds, err := bound.KindCatalog(ctx)
	require.NoError(t, err)
	require.Len(t, kinds, 1)

	require.NoError(t, m.Clear(1))

	_, err = bound.KindCatalog(ctx)
	assert.ErrorIs(t, err, ErrCleared, "a reader's claim read the new file")
	_, err = writer.KindCatalog(ctx)
	assert.ErrorIs(t, err, ErrCleared, "a writer's claim read the new file")
}

// A fresh claim after the clear is how a reconnecting watch reaches the new file.
func TestAFreshClaimAfterAClearReadsTheNewFile(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	writer, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer writer.Release()
	require.NoError(t, writer.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
	require.NoError(t, m.Clear(1))

	bound, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, ok)
	defer bound.Release()
	kinds, err := bound.KindCatalog(ctx)
	require.NoError(t, err)
	assert.Empty(t, kinds, "the clear emptied the file")
}

// An idle cache — paused, or freshly restarted — has no claim on it and so no open file,
// but its rows are still on disk. A read that only bound to an already-open file would
// report it empty.
func TestOpenExistingReadsACacheNobodyHoldsOpen(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	writer, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, writer.SyncKindCatalog(ctx, []KindCatalogRow{podRow}, true, 7))
	writer.Release()
	require.False(t, cacheIsOpen(m, 1), "the last release left the file open")

	store, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, ok)
	defer store.Release()

	kinds, err := store.KindCatalog(ctx)
	require.NoError(t, err)
	assert.Len(t, kinds, 1)
}

// A watch can open before anything has created the cache's file, and must go live the moment
// one does rather than waiting out a poll.
func TestListenForCacheOpenChangesFiresWhenTheStoreOpens(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	opened := m.ListenForCacheOpenChanges(1)
	defer opened.Close()

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()

	testutil.Recv(t, opened.Chan(), "the open signal")
}

// A reader waiting for a first file is told when the cache is removed, since no file will come.
func TestRemoveWakesAReaderWaitingForTheFirstFile(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	opened := m.ListenForCacheOpenChanges(1)
	defer opened.Close()
	assert.False(t, m.Removed(1))

	require.NoError(t, m.Remove(1))

	testutil.Recv(t, opened.Chan(), "the removal's signal")
	assert.True(t, m.Removed(1))
	assert.False(t, m.Removed(2), "another cache")
}

// A reader waiting for a first file is told of a clear, which leaves no file, and can tell it
// from an open by the count.
func TestClearWakesAReaderWaitingForTheFirstFileAndIsCounted(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	before := m.Clears(1)
	opened := m.ListenForCacheOpenChanges(1)
	defer opened.Close()

	require.NoError(t, m.Clear(1))

	testutil.Recv(t, opened.Chan(), "the clear's signal")
	assert.Equal(t, before+1, m.Clears(1))
	assert.Zero(t, m.Clears(2), "another cache")
	_, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	assert.False(t, ok, "a clear makes no file")
}

// The signal is for a store that was not there yet; one already open needs no wait, and
// OpenExisting is what the caller tries first.
func TestListenForCacheOpenChangesDoesNotFireForAnAlreadyOpenStore(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()

	opened := m.ListenForCacheOpenChanges(1)
	defer opened.Close()

	// A negative assertion needs a bounded window; the signal would already be pending.
	if _, err := opened.TryRecv(); err == nil {
		t.Fatal("the open signal fired for a store that was already open")
	}
}

// The reader pool exists so a watch's re-read never queues behind the one write connection.
// Opened with the writer's DSN it carries a write lock instead, which shows up as contention
// rather than as an error — so the pool is opened by the opener that refuses writes.
func TestTheReaderPoolRefusesWrites(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	f, err := store.file()
	require.NoError(t, err)

	_, err = f.readDB.ExecContext(context.Background(),
		`UPDATE cluster_seq SET seq = seq + 1`)

	require.Error(t, err)
}

// A file that will not open is reported rather than papered over: a cache whose file is
// unreadable is a fault to show, and answering with a fresh empty one would silently
// discard whatever is on disk.
func TestOpenReportsAFileThatIsNotADatabase(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g0.db"), []byte("not a database"), 0o600))
	m := NewManager(dir, Retention{})

	_, err := m.OpenOrCreate(1)

	assert.ErrorContains(t, err, "not a database")
}

// The caches directory is created on demand, so a path that cannot become one is where
// the open fails — at the listing, before any of the file's own machinery is reached.
func TestOpenReportsADirectoryItCannotCreate(t *testing.T) {
	t.Parallel()

	blocked := filepath.Join(t.TempDir(), "a-file")
	require.NoError(t, os.WriteFile(blocked, []byte("x"), 0o600))
	m := NewManager(blocked, Retention{})

	_, err := m.OpenOrCreate(1)

	assert.ErrorContains(t, err, blocked)
}

// A migration that will not run leaves the file as it found it and says so — opening over
// a schema nobody can read would put every later statement's failure in its place.
func TestOpenReportsAMigrationItCannotRun(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	seedRawDB(t, filepath.Join(dir, "1.g0.db"), `CREATE TABLE schema_migrations(wrong TEXT)`)
	m := NewManager(dir, Retention{})

	_, err := m.OpenOrCreate(1)

	assert.ErrorContains(t, err, "migrate")
}

// The statements are prepared at open, so a file whose migrations claim to have run over
// tables that are not there fails HERE — once, naming the statement — rather than on
// whichever write happens to be first.
func TestOpenReportsAStatementItCannotPrepare(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	seedRawDB(t, filepath.Join(dir, "1.g0.db"),
		`CREATE TABLE schema_migrations(version INTEGER NOT NULL);
		 INSERT INTO schema_migrations(version) VALUES (`+currentSchemaVersion(t)+`)`)
	m := NewManager(dir, Retention{})

	_, err := m.OpenOrCreate(1)

	assert.ErrorContains(t, err, "prepare")
}

// A reader with a deadline is not held past it by a slow open of the same cache: its wait for
// the cache's lock ends with its context, and it leaves no claim behind. In a bubble, so the
// deadline passes only once the reader is blocked.
func TestOpenExistingEndsItsWaitWithItsContext(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		opening := make(chan struct{})
		release := make(chan struct{})
		m := newManagerWithOptions(t.TempDir(), withOpenFile(func(m *Manager, cacheID int64, gen uint64) (*file, error) {
			close(opening)
			<-release
			return m.openStoreFile(cacheID, gen)
		}))
		t.Cleanup(func() { require.NoError(t, m.Close()) })
		finishOpen := sync.OnceFunc(func() { close(release) })
		t.Cleanup(finishOpen)

		opened := make(chan *Store, 1)
		go func() {
			s, err := m.OpenOrCreate(1)
			assert.NoError(t, err)
			opened <- s
		}()
		<-opening

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, _, err := m.OpenExisting(ctx, 1)
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		finishOpen()
		writer := <-opened
		t.Cleanup(writer.Release)
		assert.Equal(t, int64(1), writer.f.refs.Load(), "only the writer's claim is left")
	})
}

// A ctx that ends while OpenExisting opens the file gets its error, and the claim the open
// made is given back: the file it opened is closed, as a last release closes it.
func TestOpenExistingGivesBackAClaimItsContextOutlived(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	seed := NewManager(dir, Retention{})
	_, err := seed.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, seed.Close())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var opened *file
	closed := make(chan *file, 1)
	m := newManagerWithOptions(dir,
		withOpenFile(func(m *Manager, cacheID int64, gen uint64) (*file, error) {
			f, err := m.openStoreFile(cacheID, gen)
			opened = f
			cancel()
			return f, err
		}),
		withCloseFile(func(f *file) error {
			closed <- f
			return f.close()
		}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	store, ok, err := m.OpenExisting(ctx, 1)

	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, store)
	assert.False(t, ok)
	require.NotNil(t, opened)
	assert.Same(t, opened, testutil.Recv(t, closed, "the opened file to close"))
	assert.Nil(t, m.entry(1).cur.Load(), "the file the given-back claim opened is still current")
}

// A failed open whose caller gave up meanwhile answers both: the caller acts on its own
// context's error.
func TestOpenExistingKeepsItsContextsErrorBesideAFailedOpen(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errOpen := errors.New("open failed")
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g0.db"), nil, 0o600))
	m := newManagerWithOptions(dir, withOpenFile(func(*Manager, int64, uint64) (*file, error) {
		cancel()
		return nil, errOpen
	}))

	_, _, err := m.OpenExisting(ctx, 1)

	assert.ErrorIs(t, err, errOpen)
	assert.ErrorIs(t, err, context.Canceled)
}

// A file that will not open names its cache, once: a reader passes the error on as it is.
func TestOpenExistingNamesTheCacheOfAFileThatWillNotOpen(t *testing.T) {
	t.Parallel()

	errOpen := errors.New("file is not a database")
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g0.db"), nil, 0o600))
	m := newManagerWithOptions(dir, withOpenFile(func(*Manager, int64, uint64) (*file, error) {
		return nil, errOpen
	}))

	_, _, err := m.OpenExisting(t.Context(), 1)

	assert.ErrorIs(t, err, errOpen)
	assert.Equal(t, "open cache 1: file is not a database", err.Error())
}

// A stat that fails for a reason other than absence is a fault, not an absent cache:
// answering "no such cache" would have the caller create one where it cannot.
func TestOpenExistingReportsAPathItCannotStat(t *testing.T) {
	t.Parallel()

	m := NewManager(unstattableDir(t), Retention{})

	_, _, err := m.OpenExisting(t.Context(), 1)

	assert.ErrorContains(t, err, "open cache 1")
}

// Stats answers a missing cache as absent, but anything else is a measurement that
// failed — and the state watch above it must say so rather than render a zero.
func TestStatsReportsAPathItCannotStat(t *testing.T) {
	t.Parallel()

	m := NewManager(unstattableDir(t), Retention{})

	_, err := m.Stats(context.Background(), 1)

	assert.ErrorContains(t, err, "stats")
}

// A file that exists and will not read is a fault of its own: the size is measurable and
// the counts are not, and half a measurement is not one.
func TestStatsReportsAFileItCannotRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g0.db"), []byte("not a database"), 0o600))
	m := NewManager(dir, Retention{})

	_, err := m.Stats(context.Background(), 1)

	assert.ErrorContains(t, err, "counts")
}

// A cache removed between the stat and the read is gone, not broken. SQLite reports a
// missing file as an ordinary error, so the file itself is what tells the two apart.
func TestContentsFromDiskAnswersAVanishedFileAsEmpty(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})

	counts, live, err := m.contentsFromDiskLocked(context.Background(), filepath.Join(t.TempDir(), "gone.db"), 1)

	require.NoError(t, err)
	assert.Zero(t, counts.ObjectCount)
	assert.Zero(t, live)
}

// A read through the open file answers for the entry, failure included: half a measurement
// is not one.
func TestStatsReportsAnOpenFileItCannotRead(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	_, err = openFileOf(t, store).db.Exec(`DROP TABLE kind_counts`)
	require.NoError(t, err)

	_, err = m.Stats(context.Background(), 1)

	assert.ErrorContains(t, err, "counts")
}

// A file that cannot be read has no live bytes to report, and zero would read as an empty
// cache under any limit.
func TestLiveBytesReportsAFileItCannotRead(t *testing.T) {
	t.Parallel()

	unreadable := openReadOnly(filepath.Join(t.TempDir(), "gone.db"))
	t.Cleanup(func() { require.NoError(t, unreadable.Close()) })

	_, err := liveBytes(context.Background(), unreadable.DB)

	assert.ErrorContains(t, err, "live bytes")
}

// Remove retires the entry and deletes the file whatever happens, but a close that fails
// is still reported, and until a pass succeeds nothing may reopen.
func TestRemoveReportsAFileThatWillNotClose(t *testing.T) {
	t.Parallel()

	boom := errors.New("close failed")
	m := newManagerWithOptions(t.TempDir(), withCloseFile(closesAndFails(boom)))
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()

	assert.ErrorIs(t, m.Remove(1), boom)
	assert.NoFileExists(t, m.path(1, 0), "the failed close skipped the delete")
}

// An idle file whose close ran out of budget may still have a connection open, and SQLite's
// close of a file's last connection deletes the WAL by path. An idle cache's next claim opens
// that same path, so it waits the file's pools out first.
func TestNothingOpensThePathOfAnIdleFileStillClosing(t *testing.T) {
	t.Parallel()

	m := newManagerWithOptions(t.TempDir(), withCloseBudget(0))
	t.Cleanup(func() { _ = m.Close() })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	// Held straight from the pool, as a cancelled transaction's rollback holds one on
	// database/sql's goroutine, so the close finds it in use.
	conn, err := openFileOf(t, store).db.Conn(context.Background())
	require.NoError(t, err)
	store.Release()

	_, err = m.OpenOrCreate(1)
	assert.ErrorIs(t, err, sqlitepool.ErrStillOpen, "opened over an open connection")
	assert.FileExists(t, m.path(1, 0))

	require.NoError(t, conn.Close())

	fresh := openClaim(t, m, 1)
	assert.Equal(t, m.path(1, 0), fresh.f.path, "the idle cache's data is the same file")
}

// Remove follows the same rule, and the retry deletes once the pools have closed.
func TestRemoveWaitsOutAFileStillClosing(t *testing.T) {
	t.Parallel()

	m := newManagerWithOptions(t.TempDir(), withCloseBudget(0))
	t.Cleanup(func() { _ = m.Close() })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()
	conn, err := openFileOf(t, store).db.Conn(context.Background())
	require.NoError(t, err)

	require.ErrorIs(t, m.Remove(1), sqlitepool.ErrStillOpen)
	assert.FileExists(t, m.path(1, 0), "deleted under an open connection")
	require.NoError(t, conn.Close())

	require.NoError(t, m.Remove(1))
	assert.NoFileExists(t, m.path(1, 0))
}

// The manager's Close keeps a file a connection still holds as stale too, since the
// cache pass may still remove the cache after the shutdown began.
func TestCloseKeepsAFileStillClosingForTheRemoveAfterIt(t *testing.T) {
	t.Parallel()

	m := newManagerWithOptions(t.TempDir(), withCloseBudget(0))
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()
	conn, err := openFileOf(t, store).db.Conn(context.Background())
	require.NoError(t, err)

	require.ErrorIs(t, m.Close(), sqlitepool.ErrStillOpen)
	require.ErrorIs(t, m.Remove(1), sqlitepool.ErrStillOpen)
	assert.FileExists(t, m.path(1, 0), "deleted under an open connection")
	require.NoError(t, conn.Close())

	require.NoError(t, m.Remove(1))
	assert.NoFileExists(t, m.path(1, 0))
}

// The manager has nothing to do at startup — the files open on demand — so it satisfies
// the lifecycle contract without holding one open.
func TestStartHasNothingToDo(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	stop, err := m.Start(ctx)

	require.NoError(t, err)
	assert.NoError(t, stop(ctx))
}

// seedRawDB writes a cache file directly, standing in for one an older build left behind
// or a corruption the manager has to meet on open.
func seedRawDB(t *testing.T, path, schema string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck // seeded and done with
	_, err = db.ExecContext(context.Background(), schema)
	require.NoError(t, err)
}

// currentSchemaVersion is the version the shipped migrations end at. A seeded file claims
// it, so Apply skips the file and the open reaches what comes after.
func currentSchemaVersion(t *testing.T) string {
	t.Helper()
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	require.NoError(t, err)
	return strconv.Itoa(len(entries))
}

// The reader pool prepares its own half of the statements, so a schema that satisfies the
// writers and not the readers fails at open rather than on the first watch — where an
// empty table would be all the user saw.
func TestOpenReportsAReadStatementItCannotPrepare(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Migrated to the current version so Apply skips, over tables the writers can use and
	// the readers cannot: kind_counts without the column the nav's counts come from.
	seedRawDB(t, filepath.Join(dir, "1.g0.db"), `
		CREATE TABLE schema_migrations(version INTEGER NOT NULL);
		INSERT INTO schema_migrations(version) VALUES (`+currentSchemaVersion(t)+`);
		CREATE TABLE cluster_seq(id INTEGER PRIMARY KEY, seq INT);
		CREATE TABLE kind_cookies(api_version TEXT, resource TEXT, resource_version TEXT,
			PRIMARY KEY(api_version, resource));
		CREATE TABLE objects(uid TEXT PRIMARY KEY, api_version TEXT, kind TEXT, namespace TEXT,
			name TEXT, resource_version TEXT, generation INT, created_at INT, updated_at INT,
			phase TEXT, ready_count INT, total_count INT, restart_count INT, node_name TEXT,
			write_seq INT, changed_at INT, writer_version INT, body_hash BLOB, owner_uid TEXT,
			spec_hash BLOB, status_label TEXT, status_verdict TEXT, status_first_seen_at INT, status_cluster_at INT,
			status_expires_at INT, deletion_first_seen_at INT,
			raw_json BLOB);
		CREATE TABLE owner_refs(child_uid TEXT, owner_uid TEXT, is_controller INT, owner_api_group TEXT, owner_kind TEXT,
			PRIMARY KEY(child_uid, owner_uid));
		CREATE TABLE labels(object_uid TEXT, key TEXT, value TEXT, PRIMARY KEY(object_uid, key));
		CREATE TABLE containers(pod_uid TEXT, is_init INT, position INT, name TEXT, is_sidecar INT,
			image TEXT, running_image TEXT, image_id TEXT, container_id TEXT, is_ready INT, restart_count INT, state TEXT,
			reason TEXT, exit_code INT, last_reason TEXT, last_exit_code INT,
			last_container_id TEXT, last_started_at INT, last_finished_at INT, cpu_request REAL,
			cpu_limit REAL, memory_request REAL, memory_limit REAL, status_label TEXT, status_verdict TEXT,
			status_expires_at INT, retry_first_seen_at INT);
		CREATE TABLE refs(object_uid TEXT, path TEXT, to_api_group TEXT, to_kind TEXT, to_namespace TEXT,
			to_name TEXT, key TEXT, is_optional INT, PRIMARY KEY(object_uid, path));
		CREATE TABLE selectors(object_uid TEXT PRIMARY KEY, namespace TEXT);
		CREATE TABLE selector_terms(object_uid TEXT, position INT, key TEXT, operator TEXT, values_json TEXT,
			PRIMARY KEY(object_uid, position));
		CREATE TABLE conditions(object_uid TEXT, type TEXT, status TEXT, reason TEXT, transitioned_at INT,
			PRIMARY KEY(object_uid, type));
		CREATE TABLE condition_history(object_uid TEXT, type TEXT, seq INT, at INT, status TEXT,
			reason TEXT, is_removed INT, resource_version TEXT);
		CREATE TABLE container_status_history(pod_uid TEXT, name TEXT, seq INT, at INT,
			state TEXT, reason TEXT, exit_code INT, is_ready INT, restart_count INT, last_reason TEXT,
			last_exit_code INT, last_started_at INT, last_finished_at INT, running_image TEXT, image_id TEXT,
			container_id TEXT, resource_version TEXT);
		CREATE TABLE phase_history(object_uid TEXT, seq INT, at INT, phase TEXT, resource_version TEXT);
		CREATE TABLE spec_changes(object_uid TEXT, seq INT, at INT, is_relisted INT,
			changes_json TEXT, is_truncated INT, resource_version TEXT);
		CREATE TABLE deletes(seq INT, api_version TEXT, kind TEXT, deleted_uid TEXT, deleted_at INT);
		CREATE TABLE deletes_trimmed(api_version TEXT, kind TEXT, trimmed_through_seq INT,
			PRIMARY KEY(api_version, kind));
		CREATE TABLE deleted_objects(uid TEXT PRIMARY KEY, api_version TEXT, kind TEXT,
			namespace TEXT, name TEXT, owner_uid TEXT, node_name TEXT, created_at INT, seq INT,
			deleted_at INT, is_relisted INT, confirmed_at INT, resource_version TEXT, raw_json BLOB);
		CREATE TABLE deleted_events(uid TEXT PRIMARY KEY, name TEXT, involved_uid TEXT, involved_api_group TEXT,
			involved_kind TEXT, involved_namespace TEXT, involved_name TEXT, type TEXT, reason TEXT,
			message TEXT, first_seen_at INT, last_seen_at INT, count INT, reporting_controller TEXT,
			reporting_instance TEXT, seq INT, deleted_at INT);
		CREATE TABLE events(uid TEXT PRIMARY KEY, involved_uid TEXT, involved_api_group TEXT, involved_kind TEXT,
			involved_namespace TEXT, involved_name TEXT, type TEXT, reason TEXT, message TEXT,
			first_seen_at INT, last_seen_at INT, count INT, raw_json BLOB, updated_at INT,
			resource_version TEXT, write_seq INT, name TEXT, reporting_controller TEXT,
			reporting_instance TEXT);
		CREATE TABLE kind_catalog(api_version TEXT, kind TEXT, resource TEXT, scope TEXT,
			is_crd INT, schema_json TEXT, printer_columns_json TEXT, PRIMARY KEY(api_version, kind));
		CREATE TABLE kind_catalog_sync(id INTEGER PRIMARY KEY, kinds_hash INT);
		CREATE TABLE kind_counts(api_version TEXT, kind TEXT, PRIMARY KEY(api_version, kind));`)
	m := NewManager(dir, Retention{})

	_, err := m.OpenOrCreate(1)

	assert.ErrorContains(t, err, "kind_counts")
}

// statDiskUsage is the one measurement both callers share: the state watch through Stats, and
// the janitor's size check. Its error return is what keeps "not cached" and "cannot read
// this file" apart — collapsing them would report a full cache as absent.
func TestStatDiskUsageMeasuresTheThreeFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	require.NoError(t, store.SetCookie(context.Background(), "v1", "pods", "1"))

	usage, err := statDiskUsage(filepath.Join(dir, "1.g0.db"))

	require.NoError(t, err)
	main, statErr := os.Stat(filepath.Join(dir, "1.g0.db"))
	require.NoError(t, statErr)
	assert.Equal(t, main.Size(), usage.db)
	assert.Positive(t, usage.shm, "the sidecars are there while the file is open")
	assert.GreaterOrEqual(t, usage.wal, int64(0))
	assert.Equal(t, usage.db+usage.wal+usage.shm, usage.total())
}

// A missing main file is the caller's to interpret, so it comes back as a plain
// os.IsNotExist rather than as zeroes: Stats reads it as "not cached", the janitor as a
// file that went while it swept.
func TestStatDiskUsageReportsAMissingFile(t *testing.T) {
	t.Parallel()

	_, err := statDiskUsage(filepath.Join(t.TempDir(), "nope.db"))

	assert.True(t, os.IsNotExist(err), "got %v", err)
}

// The state watch reports the janitor's verdict rather than recomputing one: the pause hangs
// off this one.
func TestStatsReportsTheJanitorsVerdict(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{SizeLimit: gib})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)

	sweep(ctx, openFileOf(t, store), Retention{SizeLimit: 1})

	got, err := m.Stats(ctx, 1)
	require.NoError(t, err)
	assert.True(t, got.OverSizeLimit)
	assert.Equal(t, int64(gib), got.SizeLimitBytes, "the ceiling a client renders against")
}

// A stopped cache is held while its live bytes are over the limit, measured on a file its
// stop closed. The measure is the janitor's, and the close does not move it: free pages and
// a log are not in it.
func TestStatsReportsTheSameLiveBytesOnceTheFileIsClosed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	fillDeletes(t, store, 3000)
	_, err = db(t, store).ExecContext(ctx, `DELETE FROM deletes WHERE seq < 2000`)
	require.NoError(t, err)
	require.NotZero(t, freelist(t, store))
	judged, err := liveBytes(ctx, openFileOf(t, store).db.DB)
	require.NoError(t, err)

	open, err := m.Stats(ctx, 1)
	require.NoError(t, err)
	store.Release()
	require.False(t, cacheIsOpen(m, 1))
	closed, err := m.Stats(ctx, 1)
	require.NoError(t, err)

	assert.Equal(t, judged, open.LiveBytes)
	assert.Equal(t, judged, closed.LiveBytes)
	assert.Greater(t, closed.Bytes(), closed.LiveBytes, "the file still holds its free pages")
}

// A cache nobody has open has no janitor and so no verdict. It is the right answer — a
// closed cache cannot grow — but it sits beside a Bytes of whatever the file holds, so it
// has to be stated rather than discovered.
func TestStatsReportsNoVerdictForAClosedCache(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{SizeLimit: 1})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	store.Release()
	require.False(t, cacheIsOpen(m, 1))

	got, err := m.Stats(ctx, 1)

	require.NoError(t, err)
	assert.True(t, got.Exists)
	assert.False(t, got.OverSizeLimit, "no open file, no verdict")
}

// A manager with no interval runs no janitor, so nothing ever forms a verdict. Every test
// that opens a manager for some other reason is in this state.
func TestStatsReportsNoVerdictWithoutAJanitor(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{SizeLimit: 1})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)

	got, err := m.Stats(ctx, 1)

	require.NoError(t, err)
	assert.False(t, got.OverSizeLimit)
}

// The last release keeps a file a connection still holds as stale too: it is the
// commonest close, and a Clear after it would otherwise delete under the connection.
func TestTheLastReleaseKeepsAFileStillClosing(t *testing.T) {
	t.Parallel()

	m := newManagerWithOptions(t.TempDir(), withCloseBudget(0))
	t.Cleanup(func() { _ = m.Close() })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	conn, err := openFileOf(t, store).db.Conn(context.Background())
	require.NoError(t, err)

	store.Release()

	require.ErrorIs(t, m.Clear(1), sqlitepool.ErrStillOpen)
	assert.FileExists(t, m.path(1, 0), "deleted under an open connection")
	require.NoError(t, conn.Close())

	require.NoError(t, m.Clear(1))
	assert.NoFileExists(t, m.path(1, 0))
}

// Each body is fingerprinted under the fingerprinter the source answers at its write, a delta
// and a relist page alike, and a source that answers none stores the bare mark.
func TestAStoreFingerprintsUnderTheFingerprinterItsManagerAnswers(t *testing.T) {
	t.Parallel()

	s, current := newFingerprintedTestStore(t, nil)
	password := map[string]any{"password": "aHVudGVyMg=="}

	applyAll(t, s, secretKind, secret("uid-1", "1", password))
	assert.Equal(t, map[string]any{"password": redactedValue}, storedBody(t, s, "uid-1")["data"])

	current.Store(NewFingerprinter(testKey()))
	applyAll(t, s, secretKind, secret("uid-2", "1", password))
	assert.Equal(t, map[string]any{"password": fingerprintOf("hunter2")}, storedBody(t, s, "uid-2")["data"])

	relist(t, s, secretKind, secret("uid-3", "1", password))
	assert.Equal(t, map[string]any{"password": fingerprintOf("hunter2")}, storedBody(t, s, "uid-3")["data"])
}

// A nil source is no source: the manager stores the bare mark rather than call it.
func TestANilFingerprinterSourceStoresTheBareMark(t *testing.T) {
	t.Parallel()

	s := newTestStore(t, WithFingerprinter(nil))
	applyAll(t, s, secretKind, secret("uid-1", "1", map[string]any{"password": "aHVudGVyMg=="}))

	assert.Equal(t, map[string]any{"password": redactedValue}, storedBody(t, s, "uid-1")["data"])
}

// holdClear starts a clear of cacheID and returns once it has switched generations. The
// clear's close of the old file then waits until finish, behind a reading on held.
func holdClear(t *testing.T, m *Manager, held *Store, cacheID int64) (finish func()) {
	t.Helper()
	reading, release := make(chan struct{}), make(chan struct{})
	read := make(chan error, 1)
	go func() {
		read <- held.ReadOwn(context.Background(), func(Reading) error {
			close(reading)
			select {
			case <-release:
			case <-time.After(testutil.Timeout):
				// A call that waited for this reading would otherwise return once it gave up.
				t.Error("the held reading was never let go")
			}
			return nil
		})
	}()
	testutil.Wait(t, reading, "the reading on the old file to start")

	switched := m.ListenForCacheOpenChanges(cacheID)
	defer switched.Close()
	cleared := make(chan error, 1)
	go func() { cleared <- m.Clear(cacheID) }()
	testutil.Recv(t, switched.Chan(), "the clear to switch generations")

	finish = sync.OnceFunc(func() {
		close(release)
		<-read
		assert.NoError(t, testutil.Recv(t, cleared, "the clear to finish"))
	})
	t.Cleanup(finish)
	return finish
}

// openClaim claims cacheID's store for the test's life.
func openClaim(t *testing.T, m *Manager, cacheID int64) *Store {
	t.Helper()
	s, err := m.OpenOrCreate(cacheID)
	require.NoError(t, err)
	t.Cleanup(s.Release)
	return s
}

// mainFiles is the names of the cache files in dir, sidecars left out.
func mainFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".db" {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestAClearNeverReusesAPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	seen := map[string]bool{}
	for range 3 {
		writer, err := m.OpenOrCreate(1)
		require.NoError(t, err)
		require.NoError(t, m.Clear(1))
		writer.Release()

		files := mainFiles(t, dir)
		require.Len(t, files, 1, "only the current generation's file is left")
		assert.False(t, seen[files[0]], "a clear reused %s", files[0])
		seen[files[0]] = true
	}
}

func TestTheHighestGenerationOnDiskIsCurrent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g1.db"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g3.db"), nil, 0o600))
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	s := openClaim(t, m, 1)

	assert.Equal(t, filepath.Join(dir, "1.g3.db"), s.f.path)
	assert.NoFileExists(t, filepath.Join(dir, "1.g1.db"), "a leftover of an interrupted clear")
}

func TestAnotherCachesFilesAreLeftAlone(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	others := []string{"10.g1.db", "10.g1.db-wal", "1.g1.db.bak", "1.db", "x1.g0.db"}
	for _, name := range others {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g2.db"), nil, 0o600))
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	openClaim(t, m, 1)
	require.NoError(t, m.Clear(1))

	for _, name := range others {
		assert.FileExists(t, filepath.Join(dir, name))
	}
}

func TestAStoreAnswersErrClearedAfterAClear(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)

	require.NoError(t, m.Clear(1))

	assert.ErrorIs(t, s.SetCookie(context.Background(), "v1", "pods", "1"), ErrCleared)
	assert.ErrorIs(t, s.Err(), ErrCleared)
}

func TestAStoreAnswersErrRemovedAfterARemove(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)

	require.NoError(t, m.Remove(1))

	assert.ErrorIs(t, s.SetCookie(context.Background(), "v1", "pods", "1"), ErrRemoved)
	assert.ErrorIs(t, s.Err(), ErrRemoved)
}

func TestASubscriptionEndsWhenItsGenerationIsCleared(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)
	sub := subscribe(t, s)
	defer sub.Close()

	require.NoError(t, m.Clear(1))

	_, err := sub.RecvContext(t.Context())
	assert.ErrorIs(t, err, gobus.ErrClosed)
}

// A holder that subscribes after the clear gets a subscription that has already ended, so a
// watch binding late learns the clear the same way as one bound before it.
func TestASubscriptionMadeAfterAClearHasEnded(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)

	require.NoError(t, m.Clear(1))

	sub := subscribe(t, s)
	defer sub.Close()
	_, err := sub.RecvContext(t.Context())
	assert.ErrorIs(t, err, gobus.ErrClosed)
}

func TestAClearOfOneCacheDelaysNoReadOnAnother(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	one := openClaim(t, m, 1)
	other := openClaim(t, m, 2)
	ctx := context.Background()

	holdClear(t, m, one, 1)

	testutil.WaitReturn(t, func() {
		assert.NoError(t, other.SetCookie(ctx, "v1", "pods", "1"))
	}, "a write on another cache")
	testutil.WaitReturn(t, func() {
		_, _, err := other.Cookie(ctx, "v1", "pods")
		assert.NoError(t, err)
	}, "a read on another cache")
}

// With the old file's close held, a new claim on the same cache opens the new generation.
func TestAClearDelaysNoNewClaimOnItsOwnCache(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	// Released by the test itself, as part of what it checks.
	old, err := m.OpenOrCreate(1)
	require.NoError(t, err)

	holdClear(t, m, old, 1)

	var existing *Store
	var ok bool
	testutil.WaitReturn(t, func() { existing, ok, err = m.OpenExisting(t.Context(), 1) },
		"OpenExisting on the cleared cache")
	require.NoError(t, err)
	require.True(t, ok, "the clear left the new generation's file")
	t.Cleanup(existing.Release)
	assert.Equal(t, uint64(1), existing.f.gen)
	var created *Store
	testutil.WaitReturn(t, func() { created, err = m.OpenOrCreate(1) }, "OpenOrCreate on the cleared cache")
	require.NoError(t, err)
	t.Cleanup(created.Release)
	assert.Equal(t, uint64(1), created.f.gen)
	testutil.WaitReturn(t, old.Release, "a release of the old claim")
	testutil.WaitReturn(t, func() { assert.Equal(t, uint64(1), m.Clears(1)) }, "Clears")
}

// The view holding the Clear button measures the cache while the old file drains: it sees the
// new, empty file at once.
func TestStatsAnswersWhileAClearClosesTheOldFile(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)
	require.NoError(t, s.SetCookie(context.Background(), "v1", "pods", "1"))

	holdClear(t, m, s, 1)

	var stats Stats
	var err error
	testutil.WaitReturn(t, func() { stats, err = m.Stats(t.Context(), 1) },
		"Stats while the clear closes the old file")
	require.NoError(t, err)
	assert.True(t, stats.Exists, "the clear left no file for the view to measure")
	assert.Zero(t, stats.ObjectCount)
}

func TestClearsAnswersWhileItsCachesLockIsHeld(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	e := m.entry(1)
	e.mu.Lock()
	defer e.mu.Unlock()

	testutil.WaitReturn(t, func() { m.Clears(1) }, "Clears")
	testutil.WaitReturn(t, func() { m.Removed(1) }, "Removed")
}

func TestReleaseNeverWaitsForItsCachesLock(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	e := m.entry(1)
	e.mu.Lock()
	defer e.mu.Unlock()

	testutil.WaitReturn(t, s.Release, "a release while the cache's lock is held")
}

// A last release that finds its cache's lock held leaves the close to a goroutine, which
// Close waits for: a Windows t.TempDir cleanup removes no open file.
func TestCloseWaitsForAReleasesClose(t *testing.T) {
	t.Parallel()

	var closes atomic.Int64
	m := newManagerWithOptions(t.TempDir(), withCloseFile(func(f *file) error {
		closes.Add(1)
		return f.close()
	}))
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	e := m.entry(1)
	e.mu.Lock()
	s.Release()
	e.mu.Unlock()

	require.NoError(t, m.Close())

	assert.Nil(t, e.cur.Load(), "the release's close never ran")
	assert.Equal(t, int64(1), closes.Load())
}

func TestAClearOfAnIdleCacheLeavesAnEmptyFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	require.NoError(t, s.SetCookie(context.Background(), "v1", "pods", "1"))
	s.Release()

	require.NoError(t, m.Clear(1))

	assert.Equal(t, []string{"1.g1.db"}, mainFiles(t, dir))
	stats, err := m.Stats(t.Context(), 1)
	require.NoError(t, err)
	assert.True(t, stats.Exists)
	assert.Zero(t, stats.ObjectCount)
}

func TestAClearOfACacheWithNoFileLeavesNoFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	require.NoError(t, m.Clear(1))

	assert.Empty(t, mainFiles(t, dir))
	_, ok, err := m.OpenExisting(t.Context(), 1)
	require.NoError(t, err)
	assert.False(t, ok)
}

// stillOpenOnce answers ErrStillOpen, closing nothing, for the first close of generation gen's
// file, and closes every other file for real.
func stillOpenOnce(gen uint64) Option {
	var failed atomic.Bool
	return withCloseFile(func(f *file) error {
		if f.gen == gen && failed.CompareAndSwap(false, true) {
			return sqlitepool.ErrStillOpen
		}
		return f.close()
	})
}

func TestAFailedClearIsFinishedByTheNextOne(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := newManagerWithOptions(dir, stillOpenOnce(0))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	openClaim(t, m, 1)

	require.ErrorIs(t, m.Clear(1), sqlitepool.ErrStillOpen)
	assert.FileExists(t, m.path(1, 0), "deleted under an open connection")

	require.NoError(t, m.Clear(1))
	assert.NoFileExists(t, m.path(1, 0))
	assert.NoFileExists(t, m.path(1, 1))
}

func TestALoneWALNeverSharesItsPathWithANewFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	wal := filepath.Join(dir, "1.g0.db-wal")
	require.NoError(t, os.WriteFile(wal, nil, 0o600))
	m := newManagerWithOptions(dir, withDeleteFile(func(path string) error {
		if path == wal {
			return errors.New("will not delete")
		}
		return removeIfExists(path)
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	s := openClaim(t, m, 1)

	assert.Equal(t, m.path(1, 1), s.f.path)
}

func TestAClearNumbersAboveASidecarOnlyGeneration(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g3.db"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g5.db-wal"), nil, 0o600))
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	openClaim(t, m, 1)

	require.NoError(t, m.Clear(1))

	assert.Equal(t, []string{"1.g6.db"}, mainFiles(t, dir))
}

// failingListing answers err from every listing while failing is set.
func failingListing(failing *atomic.Bool, err error) Option {
	return withListFiles(func(m *Manager, cacheID int64) ([]cachePath, error) {
		if failing.Load() {
			return nil, err
		}
		return m.listCacheFiles(cacheID)
	})
}

func TestARemoveThatCannotListStillRetiresTheCache(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	unreadable := errors.New("unreadable")
	var failing atomic.Bool
	m := newManagerWithOptions(dir, failingListing(&failing, unreadable))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	openClaim(t, m, 1)
	waiter := m.ListenForCacheOpenChanges(1)
	defer waiter.Close()
	failing.Store(true)

	require.ErrorIs(t, m.Remove(1), unreadable)

	_, err := m.OpenOrCreate(1)
	assert.ErrorIs(t, err, ErrRemoved)
	testutil.Recv(t, waiter.Chan(), "the waiter to hear of the remove")
	failing.Store(false)
	require.NoError(t, m.Remove(1))
	assert.Empty(t, mainFiles(t, dir))
}

func TestAnOpenReportsAListingThatFailsAndTheNextOneRetries(t *testing.T) {
	t.Parallel()

	unreadable := errors.New("unreadable")
	var failing atomic.Bool
	failing.Store(true)
	m := newManagerWithOptions(t.TempDir(), failingListing(&failing, unreadable))
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	_, err := m.OpenOrCreate(1)
	require.ErrorIs(t, err, unreadable)

	failing.Store(false)
	openClaim(t, m, 1)
}

// heldClose holds the first close of generation gen's file until the test lets it go, and
// says when it has started.
type heldClose struct {
	started, release chan struct{}
	once             atomic.Bool
}

func holdCloseOf(t *testing.T, gen uint64) (*heldClose, Option) {
	h := &heldClose{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(h.finish)
	return h, withCloseFile(func(f *file) error {
		if f.gen == gen && h.once.CompareAndSwap(false, true) {
			close(h.started)
			<-h.release
		}
		return f.close()
	})
}

func (h *heldClose) finish() {
	select {
	case <-h.release:
	default:
		close(h.release)
	}
}

// countOpens counts the files the manager opens.
func countOpens(opens *atomic.Int64) Option {
	return withOpenFile(func(m *Manager, cacheID int64, gen uint64) (*file, error) {
		opens.Add(1)
		return m.openStoreFile(cacheID, gen)
	})
}

func TestStatsOfACacheBeingRemovedIsAbsent(t *testing.T) {
	t.Parallel()

	held, holdOpt := holdCloseOf(t, 0)
	var opens atomic.Int64
	m := newManagerWithOptions(t.TempDir(), holdOpt, countOpens(&opens))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := openClaim(t, m, 1)
	require.NoError(t, s.SetCookie(context.Background(), "v1", "pods", "1"))
	removed := make(chan error, 1)
	go func() { removed <- m.Remove(1) }()
	testutil.Wait(t, held.started, "the remove to start closing the file")

	stats, err := m.Stats(t.Context(), 1)

	require.NoError(t, err)
	assert.Equal(t, Stats{}, stats)
	assert.Equal(t, int64(1), opens.Load(), "Stats opened a file")
	held.finish()
	require.NoError(t, testutil.Recv(t, removed, "the remove"))
}

func TestAnOpenDuringCloseIsRefusedWithoutOpeningAFile(t *testing.T) {
	t.Parallel()

	held, holdOpt := holdCloseOf(t, 0)
	var opens atomic.Int64
	m := newManagerWithOptions(t.TempDir(), holdOpt, countOpens(&opens))
	openClaim(t, m, 1)
	closed := make(chan error, 1)
	go func() { closed <- m.Close() }()
	testutil.Wait(t, held.started, "Close to start closing the file")

	testutil.WaitReturn(t, func() {
		_, err := m.OpenOrCreate(1)
		assert.ErrorIs(t, err, ErrClosed)
	}, "an open during Close")

	assert.Equal(t, int64(1), opens.Load())
	held.finish()
	require.NoError(t, testutil.Recv(t, closed, "Close"))
}

// In a bubble, so the reader is known to be waiting on the cache's lock when Close starts.
func TestAnOpenThatBeatCloseToItsEntryIsRefusedAfterTheClose(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var opens atomic.Int64
		m := newManagerWithOptions(t.TempDir(), withOpenFile(func(m *Manager, cacheID int64, gen uint64) (*file, error) {
			opens.Add(1)
			<-release
			return m.openStoreFile(cacheID, gen)
		}))
		writer := make(chan *Store, 1)
		go func() {
			s, err := m.OpenOrCreate(1)
			assert.NoError(t, err)
			writer <- s
		}()
		synctest.Wait()
		reader := make(chan error, 1)
		go func() {
			_, _, err := m.OpenExisting(t.Context(), 1)
			reader <- err
		}()
		synctest.Wait()
		closed := make(chan error, 1)
		go func() { closed <- m.Close() }()
		synctest.Wait()

		close(release)

		assert.ErrorIs(t, <-reader, ErrClosed)
		assert.NoError(t, <-closed)
		(<-writer).Release()
		assert.Equal(t, int64(1), opens.Load(), "the reader opened a file")
	})
}

func TestAnOpenAfterCloseIsRefused(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	require.NoError(t, m.Close())

	_, err := m.OpenOrCreate(1)
	assert.ErrorIs(t, err, ErrClosed)
	_, _, err = m.OpenExisting(t.Context(), 1)
	assert.ErrorIs(t, err, ErrClosed)
}

// For the race detector: a release that loses the cache's lock to Close starts no close
// after Close has returned.
func TestAReleaseDuringCloseLeavesNothingRunning(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	var stores []*Store
	for id := range int64(8) {
		s, err := m.OpenOrCreate(id)
		require.NoError(t, err)
		stores = append(stores, s)
	}
	var wg sync.WaitGroup
	for _, s := range stores {
		wg.Go(s.Release)
	}

	require.NoError(t, m.Close())
	wg.Wait()

	for id := range int64(8) {
		assert.Nil(t, m.entry(id).cur.Load(), "cache %d is still open", id)
	}
}

func TestAClearReportsACloseErrorAndStillDeletes(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	m := newManagerWithOptions(t.TempDir(), withCloseFile(func(f *file) error {
		err := f.close()
		if f.gen == 0 {
			return boom
		}
		return err
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	openClaim(t, m, 1)

	require.ErrorIs(t, m.Clear(1), boom)

	assert.NoFileExists(t, m.path(1, 0))
}

func TestAStraySidecarOfAnOlderGenerationIsDeleted(t *testing.T) {
	t.Parallel()

	t.Run("by the load", func(t *testing.T) {
		dir := t.TempDir()
		stray := filepath.Join(dir, "1.g1.db-wal")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g3.db"), nil, 0o600))
		require.NoError(t, os.WriteFile(stray, nil, 0o600))
		m := NewManager(dir, Retention{})
		t.Cleanup(func() { require.NoError(t, m.Close()) })

		openClaim(t, m, 1)

		assert.NoFileExists(t, stray)
	})
	t.Run("by the clear after one whose delete failed", func(t *testing.T) {
		dir := t.TempDir()
		stray := filepath.Join(dir, "1.g1.db-wal")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g3.db"), nil, 0o600))
		require.NoError(t, os.WriteFile(stray, nil, 0o600))
		var fails atomic.Int64
		fails.Store(2)
		m := newManagerWithOptions(dir, withDeleteFile(func(path string) error {
			if path == stray && fails.Add(-1) >= 0 {
				return errors.New("will not delete")
			}
			return removeIfExists(path)
		}))
		t.Cleanup(func() { require.NoError(t, m.Close()) })
		openClaim(t, m, 1)
		require.FileExists(t, stray, "the load's delete failed")

		require.Error(t, m.Clear(1))
		require.NoError(t, m.Clear(1))

		assert.NoFileExists(t, stray)
	})
}

func TestARemoveDuringAClearDeletesNoFileStillClosing(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	m := newManagerWithOptions(dir, withCloseFile(func(f *file) error {
		if f.gen != 0 {
			return f.close()
		}
		switch calls.Add(1) {
		case 1:
			close(started)
			<-release
		case 2:
			// The remove's close, while the clear's still holds the file.
			return sqlitepool.ErrStillOpen
		}
		return f.close()
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	openClaim(t, m, 1)
	cleared := make(chan error, 1)
	go func() { cleared <- m.Clear(1) }()
	testutil.Wait(t, started, "the clear to start closing the old file")

	require.ErrorIs(t, m.Remove(1), sqlitepool.ErrStillOpen)
	assert.FileExists(t, m.path(1, 0), "the remove deleted a file the clear was still closing")

	close(release)
	require.NoError(t, testutil.Recv(t, cleared, "the clear"))
	require.NoError(t, m.Remove(1))
	assert.Empty(t, mainFiles(t, dir))
}

func TestCloseKeepsAnIdleFileThatWouldNotClose(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := newManagerWithOptions(dir, stillOpenOnce(0))
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	s.Release()
	require.NotNil(t, m.entry(1).closing, "the idle close answered ErrStillOpen")

	require.NoError(t, m.Close())

	assert.FileExists(t, m.path(1, 0))
}

func TestCloseDeletesAClearedFileThatWouldNotClose(t *testing.T) {
	t.Parallel()

	m := newManagerWithOptions(t.TempDir(), stillOpenOnce(0))
	openClaim(t, m, 1)
	require.ErrorIs(t, m.Clear(1), sqlitepool.ErrStillOpen)
	require.FileExists(t, m.path(1, 0))

	require.NoError(t, m.Close())

	assert.NoFileExists(t, m.path(1, 0))
}

func TestAnOlderFileThatWillNotDeleteIsLeftBelowTheCurrentOne(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	older := filepath.Join(dir, "1.g1.db")
	require.NoError(t, os.WriteFile(older, nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.g3.db"), nil, 0o600))
	m := newManagerWithOptions(dir, withDeleteFile(func(path string) error {
		if path == older {
			return errors.New("will not delete")
		}
		return removeIfExists(path)
	}))
	t.Cleanup(func() { require.NoError(t, m.Close()) })

	s := openClaim(t, m, 1)

	assert.Equal(t, m.path(1, 3), s.f.path)
	assert.FileExists(t, older)
}
