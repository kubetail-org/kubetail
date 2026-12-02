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
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlitepool"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// freelist is how many pages the file holds free — the number the vacuum hands back, and
// the only honest gate on whether there is anything to do.
func freelist(t *testing.T, s *Store) int64 {
	t.Helper()
	var pages int64
	require.NoError(t, db(t, s).QueryRowContext(context.Background(), `PRAGMA freelist_count`).Scan(&pages))
	return pages
}

// fillDeletes writes enough expired delete entries to span many pages, so freeing them
// leaves a freelist worth measuring.
func fillDeletes(t *testing.T, s *Store, rows int) {
	t.Helper()
	fillDeletesAt(t, s, 0, rows, time.Now().Add(-48*time.Hour))
}

// fillDeletesAt writes rows delete entries logged at at, numbered from first.
func fillDeletesAt(t *testing.T, s *Store, first, rows int, at time.Time) {
	t.Helper()
	tx, err := db(t, s).BeginTx(context.Background(), nil)
	require.NoError(t, err)
	for i := first; i < first+rows; i++ {
		_, err := tx.ExecContext(context.Background(),
			`INSERT INTO deletes(seq, api_version, kind, deleted_uid, at) VALUES (?, 'v1', 'Pod', ?, ?)`,
			i, strings.Repeat("x", 200)+strconv.Itoa(i), at.UnixMilli())
		require.NoError(t, err)
	}
	require.NoError(t, tx.Commit())
}

// sweepWhileWoken sweeps f until a sweep leaves no wake owed: what the janitor does when
// nothing writes to the cache, short of its tick.
func sweepWhileWoken(t *testing.T, f *file, ret Retention) {
	t.Helper()
	sweep(context.Background(), f, ret)
	for range 1000 {
		select {
		case <-f.janitorWakeups:
			sweep(context.Background(), f, ret)
		default:
			return
		}
	}
	t.Fatal("the sweeps never stopped waking the janitor")
}

// freedDeletes fills the deletes log with rows and trims it, leaving their pages free.
func freedDeletes(t *testing.T, rows int) (*Store, *file) {
	t.Helper()
	store := newTestStore(t)
	fillDeletes(t, store, rows)
	require.Zero(t, freelist(t, store), "a file that has freed nothing yet")
	f := openFileOf(t, store)
	trimDeletesLog(context.Background(), f, Retention{DeletesTTL: time.Hour})
	return store, f
}

// pageCount is how many pages the file holds, free ones included.
func pageCount(t *testing.T, s *Store) int64 {
	t.Helper()
	var pages int64
	require.NoError(t, db(t, s).QueryRowContext(context.Background(), `PRAGMA page_count`).Scan(&pages))
	return pages
}

// A churning cache frees pages its next inserts reuse, and handing them back costs the writer
// for nothing. A freelist under the floor is left alone.
func TestSweepLeavesAFreelistUnderTheFloor(t *testing.T) {
	t.Parallel()

	store, f := freedDeletes(t, 1000)
	before := freelist(t, store)
	require.NotZero(t, before)
	require.LessOrEqual(t, before, int64(freePagesFloor), "a freelist under the floor")

	sweep(context.Background(), f, Retention{})

	assert.Equal(t, before, freelist(t, store), "the sweep vacuumed nothing")
	assert.Empty(t, f.janitorWakeups, "and owes no other sweep")
}

// The floor grows with the file: a large file keeps up to 1/8 of its pages free, past the
// absolute floor.
func TestSweepLeavesAFreelistUnderAnEighthOfTheFile(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	fillDeletes(t, store, 6000)
	fillDeletesAt(t, store, 6000, 60000, time.Now())
	f := openFileOf(t, store)
	trimDeletesLog(context.Background(), f, Retention{DeletesTTL: time.Hour})
	before := freelist(t, store)
	require.Greater(t, before, int64(freePagesFloor), "a freelist over the absolute floor")
	require.LessOrEqual(t, before, pageCount(t, store)/freePagesFloorDivisor, "and under an eighth of the file")

	sweep(context.Background(), f, Retention{})

	assert.Equal(t, before, freelist(t, store), "the sweep vacuumed nothing")
	assert.Empty(t, f.janitorWakeups, "and owes no other sweep")
}

// auto_vacuum=INCREMENTAL on its own reclaims nothing: freed pages join the freelist and the
// file sits at its high-water mark until something runs the vacuum. A freelist above the floor
// drains to under it with nothing written to the cache, since an idle cache writes nothing
// to wake the janitor, and the tick alone would take hours.
func TestSweepHandsFreePagesBack(t *testing.T) {
	t.Parallel()

	store, f := freedDeletes(t, 20000)
	require.Greater(t, freelist(t, store), int64(2*vacuumPagesPerSweep), "a backlog of several bites")
	before, err := statDiskUsage(f.path)
	require.NoError(t, err)

	sweepWhileWoken(t, f, Retention{})

	floor := max(freePagesFloor, pageCount(t, store)/freePagesFloorDivisor)
	assert.LessOrEqual(t, freelist(t, store), floor, "the pages the delete freed went back to the OS")
	// With no limit nothing else checkpoints, and the database shrinks only at a checkpoint.
	after, err := statDiskUsage(f.path)
	require.NoError(t, err)
	assert.Less(t, after.db, before.db, "the database file shrank while open")
	assert.Equal(t, pageCount(t, store)*pageSize(t, store), after.db, "to the pages it holds")
}

// pageSize is the file's page size in bytes.
func pageSize(t *testing.T, s *Store) int64 {
	t.Helper()
	var size int64
	require.NoError(t, db(t, s).QueryRowContext(context.Background(), `PRAGMA page_size`).Scan(&size))
	return size
}

// A cache has one writer, so an unbounded vacuum blocks every kind's sync — and the freelist
// is biggest exactly when that hurts most, right after a relist. A backlog drains a bite at a
// time, and a full bite wakes the janitor for the next.
func TestSweepBoundsWhatOneVacuumHandsBack(t *testing.T) {
	t.Parallel()

	store, f := freedDeletes(t, 20000)
	f.vacuumPages = 8 // so no assertion here encodes the production page count
	before := freelist(t, store)

	sweep(context.Background(), f, Retention{})

	assert.Equal(t, before-8, freelist(t, store), "one bite")
	testutil.Recv(t, f.janitorWakeups, "the wake for the next bite")
}

// Free pages hold nothing the cache keeps, so they do not count toward its limit: a file
// larger than the limit is under it while its pages in use fit, and keeps the free pages
// under its floor.
func TestTheSizeLimitDoesNotCountFreePages(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store, f := freedDeletes(t, 3000)
	free := freelist(t, store)
	require.NotZero(t, free)
	require.LessOrEqual(t, free, int64(freePagesFloor), "a freelist the floor keeps")
	live, err := liveBytes(ctx, f.db.DB)
	require.NoError(t, err)
	require.Equal(t, (pageCount(t, store)-free)*pageSize(t, store), live)

	sweep(ctx, f, Retention{SizeLimit: live})

	assert.Equal(t, sizeUnder, f.sizeVerdict.Load())
	assert.Equal(t, free, freelist(t, store), "the size check hands back no page")

	sweep(ctx, f, Retention{SizeLimit: live - 1})

	assert.Equal(t, sizeOver, f.sizeVerdict.Load(), "the pages in use are over")
}

// A page in the log is counted once, whether it is new or rewrites one the database holds,
// so a log no checkpoint has moved neither hides data nor counts it twice.
func TestTheSizeLimitCountsAPageInTheLogOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := newTestStore(t)
	f := openFileOf(t, store)
	// Nothing moves the log on its own, so the writes below stay in it.
	_, err := f.db.ExecContext(ctx, `PRAGMA wal_autocheckpoint = 0`)
	require.NoError(t, err)
	fillDeletes(t, store, 3000)
	_, err = f.db.ExecContext(ctx, `UPDATE deletes SET at = at + 1`)
	require.NoError(t, err)
	usage, err := statDiskUsage(f.path)
	require.NoError(t, err)
	require.Greater(t, usage.wal, usage.db, "the writes are in the log, not the database")
	live, err := liveBytes(ctx, f.db.DB)
	require.NoError(t, err)
	require.Greater(t, live, usage.db, "the log's new pages are in use")
	require.Less(t, live, usage.wal, "its rewritten pages are counted once")

	checkSizeLimit(ctx, f, live)
	assert.Equal(t, sizeUnder, f.sizeVerdict.Load())

	require.True(t, checkpoint(ctx, f))
	checkSizeLimit(ctx, f, live)
	assert.Equal(t, sizeUnder, f.sizeVerdict.Load(), "a checkpoint moves no verdict")

	checkSizeLimit(ctx, f, live-1)
	assert.Equal(t, sizeOver, f.sizeVerdict.Load())
}

// A reader on the log holds back the checkpoint and the vacuum, and neither the verdict:
// a cache over its limit is stopped while the reader holds, and one that fits is not
// judged on the pages the vacuum could not hand back.
func TestAReaderOnTheLogDoesNotHoldTheVerdict(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store, f := freedDeletes(t, 20000)
	require.Greater(t, freelist(t, store), int64(freePagesFloor), "a freelist the sweep bites")
	live, err := liveBytes(ctx, f.db.DB)
	require.NoError(t, err)
	pinLog(t, f)

	sweep(ctx, f, Retention{SizeLimit: live})

	require.True(t, f.checkpointOwed, "the reader held the bite's checkpoint")
	assert.Equal(t, sizeUnder, f.sizeVerdict.Load())

	sweep(ctx, f, Retention{SizeLimit: 1})

	assert.Equal(t, sizeOver, f.sizeVerdict.Load(), "over while the reader holds")
}

// pinLog opens a read transaction on f's reader that holds its snapshot of the log until
// the returned func ends it.
func pinLog(t *testing.T, f *file) func() {
	t.Helper()
	tx, err := f.readDB.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	var n int
	require.NoError(t, tx.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM deletes`).Scan(&n))
	done := false
	end := func() {
		if !done {
			done = true
			require.NoError(t, tx.Rollback())
		}
	}
	t.Cleanup(end)
	return end
}

// A reader holding a snapshot keeps the checkpoint from moving the log past it, so each bite
// would only grow the log. No sweep bites while it holds, on a wake or a tick, and none
// waits on it: the writer is the cache's only one.
func TestADrainWaitsOutAReaderThatPinsTheLog(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store, f := freedDeletes(t, 20000)
	f.vacuumPages = 8
	require.True(t, checkpoint(ctx, f))
	unpin := pinLog(t, f)
	before := freelist(t, store)

	start := time.Now()
	sweep(ctx, f, Retention{SizeLimit: gib})
	sweep(ctx, f, Retention{SizeLimit: gib}) // a commit's wake

	assert.Less(t, time.Since(start), 5*time.Second, "no checkpoint waited out the busy timeout")
	assert.Equal(t, before-8, freelist(t, store), "one bite, and none on the wake")
	assert.Empty(t, f.janitorWakeups, "no wake while the log is pinned")
	var timeout int
	require.NoError(t, f.db.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&timeout))
	assert.Equal(t, 5000, timeout, "the writer keeps its busy timeout")

	unpin()
	sweep(ctx, f, Retention{SizeLimit: gib})

	assert.Equal(t, before-16, freelist(t, store), "the drain goes on once the reader is gone")
}

// SQLite's own checkpoints reuse a log and never shrink it, so a log that grew under a
// reader would keep its size until the close. A sweep truncates one that outweighs its
// database, with no vacuum due, once the reader is gone.
func TestASweepTruncatesALogThatOutweighsItsDatabase(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := newTestStore(t)
	f := openFileOf(t, store)
	fillDeletes(t, store, 3000)
	require.True(t, checkpoint(ctx, f))
	unpin := pinLog(t, f)
	for range 3 {
		_, err := f.db.ExecContext(ctx, `UPDATE deletes SET at = at + 1`)
		require.NoError(t, err)
	}
	usage, err := statDiskUsage(f.path)
	require.NoError(t, err)
	require.Greater(t, usage.wal, usage.db, "a log the reader let outgrow its database")
	require.Zero(t, freelist(t, store), "no vacuum due")

	sweep(ctx, f, Retention{})
	require.True(t, f.checkpointOwed, "the reader holds the log")

	unpin()
	sweep(ctx, f, Retention{})

	usage, err = statDiskUsage(f.path)
	require.NoError(t, err)
	assert.Zero(t, usage.wal)
	assert.False(t, f.checkpointOwed)
}

// The bite that ends a drain can be the one a reader held in the log. The sweeps after it
// owe no vacuum, and still owe its checkpoint: without it the database keeps its old size.
func TestASweepRetriesTheCheckpointAReaderHeldBack(t *testing.T) {
	t.Parallel()

	store, f := freedDeletes(t, 6000)
	// The database holds every page, so a truncation left in the log is one it still has.
	require.True(t, checkpoint(context.Background(), f))
	free := freelist(t, store)
	require.Greater(t, free, int64(freePagesFloor), "a freelist over the floor")
	require.LessOrEqual(t, free, int64(vacuumPagesPerSweep), "that one bite drains")
	unpin := pinLog(t, f)
	sweep(context.Background(), f, Retention{})
	require.True(t, f.checkpointOwed, "the reader held the bite's checkpoint")

	unpin()
	sweep(context.Background(), f, Retention{})

	usage, err := statDiskUsage(f.path)
	require.NoError(t, err)
	assert.Equal(t, pageCount(t, store)*pageSize(t, store), usage.db, "the database shrank to its pages")
}

// cancelAtFirstStatement is a context the close cancels as the first statement asks it
// whether to wait: database/sql consults Done before it takes a connection.
type cancelAtFirstStatement struct {
	context.Context
	cancel context.CancelFunc
}

func (c cancelAtFirstStatement) Done() <-chan struct{} {
	c.cancel()
	return c.Context.Done()
}

// The close cancels the sweep, often mid-statement, and a closing file is not judged.
func TestASizeCheckTheCloseInterruptsPublishesNothing(t *testing.T) {
	t.Parallel()

	_, f := freedDeletes(t, 3000)
	f.log = slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	checkSizeLimit(cancelAtFirstStatement{ctx, cancel}, f, 1)

	assert.Equal(t, sizeUnknown, f.sizeVerdict.Load())
}

// Nothing else runs a sweep, so a file that opens with a retention gets its own janitor —
// and it sweeps first thing inside its goroutine rather than inline, since a cache should
// not wait a full interval for its first pass and a vacuum must never run under m.mu.
func TestAJanitorSweepsTheFileItWasOpenedFor(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{DeletesTTL: time.Hour, Interval: time.Millisecond})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)

	fillDeletes(t, store, 100)

	require.Eventually(t, func() bool { return sweptClean(store) },
		testutil.Timeout, time.Millisecond, "the janitor swept without anybody asking it")
}

// openFile has two call sites and the second is the one that gets missed: Clear reopens a
// fresh file mid-clear, for the claims still held. Starting the janitor at the open rather
// than in openFile silently leaves a cleared cache without one — the cache most likely to
// need it, since a clear is what frees the pages.
func TestAClearedCacheKeepsItsJanitor(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{DeletesTTL: time.Hour, Interval: time.Millisecond})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)

	require.NoError(t, m.Clear(1))
	fillDeletes(t, store, 100)

	require.Eventually(t, func() bool { return sweptClean(store) },
		testutil.Timeout, time.Millisecond, "the file a clear swapped in sweeps like any other")
}

// sweptClean reports that a sweep has run over this file: the expired rows are the evidence,
// since the freelist of a file that has freed nothing is legitimately zero.
func sweptClean(s *Store) bool {
	return noRows(s, `SELECT COUNT(*) FROM deletes`)
}

// noRows is countRows for an Eventually check. Its goroutine can outlive the test, so a
// failed query answers false rather than failing t, which would panic the binary.
func noRows(s *Store, q string) bool {
	f, err := s.file()
	if err != nil {
		return false
	}
	var n int
	return f.db.QueryRowContext(context.Background(), q).Scan(&n) == nil && n == 0
}

// The janitor keeps sweeping: the first pass runs at open, and the interval is what makes
// the second one happen. Waiting for the first to finish before dirtying the file is what
// separates them — a fill racing the opening sweep proves only that one ran.
func TestAJanitorKeepsSweepingOnItsInterval(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{DeletesTTL: time.Hour, Interval: time.Millisecond})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	fillDeletes(t, store, 100)
	require.Eventually(t, func() bool { return sweptClean(store) },
		testutil.Timeout, time.Millisecond, "the opening sweep")

	fillDeletes(t, store, 100)

	require.Eventually(t, func() bool { return sweptClean(store) },
		testutil.Timeout, time.Millisecond, "a second sweep, which only the ticker starts")
}

// A vacuum that will not run is logged and the sweep returns — the janitor's next
// interval tries again. Failing louder would take down the only thing that hands pages
// back, over a condition that is usually momentary.
func TestASweepSurvivesAVacuumItCannotRun(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	// Rows written and deleted, so the freelist the vacuum walks is not empty.
	// Enough to put the freelist above the floor.
	fillDeletes(t, store, 20000)
	_, err = db(t, store).ExecContext(ctx, `DELETE FROM deletes`)
	require.NoError(t, err)

	// A read-only pool over the same file: the freelist still reads, and the vacuum that
	// would hand its pages back cannot write.
	f := openFileOf(t, store)
	// No log left for the sweep to checkpoint first, so it reaches the vacuum.
	require.True(t, checkpoint(ctx, f))
	logs := captureWarnings(f)
	readOnly := openReadOnly(filepath.Join(dir, "1.db"))
	t.Cleanup(func() { require.NoError(t, readOnly.Close()) })
	// The handle being displaced is the only reference left to it, and Windows will not
	// unlink a file something still holds open.
	displaced := f.db
	t.Cleanup(func() { require.NoError(t, displaced.Close()) })
	f.db = readOnly

	assert.NotPanics(t, func() { sweep(ctx, f, Retention{}) })
	assert.Contains(t, logs.String(), "incremental_vacuum failed")
	assert.Empty(t, f.janitorWakeups, "a failed vacuum waits for the tick")
}

// addDeleteEntry logs one delete at a given age, standing in for the entry a delete left.
func addDeleteEntry(t *testing.T, s *Store, kind, uid string, seq int64, age time.Duration) {
	t.Helper()
	_, err := db(t, s).ExecContext(context.Background(),
		`INSERT INTO deletes(seq, api_version, kind, deleted_uid, at) VALUES (?, 'v1', ?, ?, ?)`,
		seq, kind, uid, time.Now().Add(-age).UnixMilli())
	require.NoError(t, err)
}

// trimmedThroughOf is how far a kind's log has been trimmed, as a reader reads it.
func trimmedThroughOf(t *testing.T, s *Store, kind string) int64 {
	t.Helper()
	through, err := trimmedThrough(context.Background(), openFileOf(t, s).set.Stmts(), "v1", kind)
	require.NoError(t, err)
	return through
}

// A reader's cursor goes stale by time, not by count, so the log is bounded by age. What
// it trims it must also announce: a cursor at or below its trimmedThrough can no longer be trusted
// to have seen every delete above it.
func TestTheTrimTakesTheDeletesLogPastItsTTL(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	addDeleteEntry(t, store, "Pod", "uid-old", 7, 48*time.Hour)
	addDeleteEntry(t, store, "Pod", "uid-older", 4, 49*time.Hour)
	addDeleteEntry(t, store, "Pod", "uid-fresh", 9, time.Minute)

	trimDeletesLog(context.Background(), openFileOf(t, store), Retention{DeletesTTL: time.Hour})

	assert.Equal(t, 1, countRows(t, store, `SELECT COUNT(*) FROM deletes`), "only the fresh entry stays")
	assert.Equal(t, int64(7), trimmedThroughOf(t, store, "Pod"), "the highest position removed")
}

// Cursors are per kind, so trimmedThrough is too: a global one would have a busy kind's
// deletes push every quiet kind's cursor into the diff within minutes.
func TestTheTrimRecordsEachKindSeparately(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	addDeleteEntry(t, store, "Pod", "uid-1", 3, 48*time.Hour)
	addDeleteEntry(t, store, "ConfigMap", "uid-2", 8, 48*time.Hour)
	addDeleteEntry(t, store, "Secret", "uid-3", 9, time.Minute)

	trimDeletesLog(context.Background(), openFileOf(t, store), Retention{DeletesTTL: time.Hour})

	assert.Equal(t, int64(3), trimmedThroughOf(t, store, "Pod"))
	assert.Equal(t, int64(8), trimmedThroughOf(t, store, "ConfigMap"))
	assert.Zero(t, trimmedThroughOf(t, store, "Secret"), "a kind with nothing removed reads 0")
}

// Retention's fields are independent, so a manager given one TTL and not the other must
// leave the unset table alone. A cutoff of now trims the whole log and raises every kind's
// trimmedThrough to the head of it, invalidating every reader's cursor in one trim.
func TestAZeroTTLTrimsNothing(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	addDeleteEntry(t, store, "Pod", "uid-1", 5, 48*time.Hour)

	trimDeletesLog(context.Background(), openFileOf(t, store), Retention{})

	assert.Equal(t, 1, countRows(t, store, `SELECT COUNT(*) FROM deletes`))
	assert.Zero(t, trimmedThroughOf(t, store, "Pod"), "nothing went, so nothing is recorded")
}

// trimmedThrough only ever goes up: a later trim that takes nothing from a kind must not
// lower what an earlier one recorded, or a cursor below it would read as valid again.
func TestATrimThatRemovesNothingLeavesTrimmedThroughAlone(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	addDeleteEntry(t, store, "Pod", "uid-1", 5, 48*time.Hour)
	trimDeletesLog(context.Background(), openFileOf(t, store), Retention{DeletesTTL: time.Hour})

	trimDeletesLog(context.Background(), openFileOf(t, store), Retention{DeletesTTL: time.Hour})

	assert.Equal(t, int64(5), trimmedThroughOf(t, store, "Pod"))
}

// `at` and `seq` rise together only within one file lifetime: the clock stamp is forced
// upward in memory and starts again from the wall clock on reopen, while the counter is on
// disk and does not. So a burst that ran the stamps ahead of the clock leaves entries whose
// age and position disagree, and a later trim can take a LOWER position than an earlier
// one. trimmedThrough must not follow it down — a cursor between the two positions would
// read as valid over deletes that are already gone.
func TestATrimNeverLowersAKindsTrimmedThrough(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	addDeleteEntry(t, store, "Pod", "uid-high", 200, 90*time.Minute)
	addDeleteEntry(t, store, "Pod", "uid-low", 100, 30*time.Minute)

	trimDeletesLog(context.Background(), openFileOf(t, store), Retention{DeletesTTL: time.Hour})
	require.Equal(t, int64(200), trimmedThroughOf(t, store, "Pod"))
	trimDeletesLog(context.Background(), openFileOf(t, store), Retention{DeletesTTL: 10 * time.Minute})

	assert.Equal(t, int64(200), trimmedThroughOf(t, store, "Pod"), "the older entry's lower position")
	assert.Zero(t, countRows(t, store, `SELECT COUNT(*) FROM deletes`), "both entries went")
}

// A failed trim is logged and the janitor carries on to the sweep: the next tick retries,
// and a cache whose log will not trim must still hand its free pages back.
func TestTheDeletesTrimSurvivesATrimItCannotMake(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	swapTable(t, store, "deletes",
		`SELECT 1 AS seq, 'v1' AS api_version, 'Pod' AS kind, 'uid-1' AS deleted_uid, 0 AS at`)

	f := openFileOf(t, store)
	logs := captureWarnings(f)
	assert.NotPanics(t, func() { trimDeletesLog(context.Background(), f, Retention{DeletesTTL: time.Hour}) })
	assert.Contains(t, logs.String(), "kubestore: deletes sweep failed")
}

// captureWarnings points f's janitor log at a capture. Safe only on a file with no janitor
// running, which a zero Interval guarantees.
func captureWarnings(f *file) *testutil.LogCapture {
	logs := &testutil.LogCapture{}
	f.log = slog.New(slog.NewTextHandler(logs, nil))
	return logs
}

// Closing a cache cancels its janitor's context, often mid-sweep. That is no failure, so
// the janitor warns of nothing, trims nothing and forms no verdict.
func TestASweepOnAClosingFileLogsNothing(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	fillDeletes(t, store, 10)
	f := openFileOf(t, store)
	logs := captureWarnings(f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	trimDeletesLog(ctx, f, Retention{DeletesTTL: time.Hour})
	sweep(ctx, f, Retention{SizeLimit: 1})

	assert.Empty(t, logs.String())
	assert.Equal(t, 10, countRows(t, store, `SELECT COUNT(*) FROM deletes`), "a trim on a closing file trims nothing")
	assert.Equal(t, sizeUnknown, f.sizeVerdict.Load(), "a sweep on a closing file forms no verdict")
}

// A floor it cannot measure is no floor crossed: the sweep vacuums nothing and owes no wake.
func TestAFloorItCannotMeasureIsNotCrossed(t *testing.T) {
	t.Parallel()

	f := openFileOf(t, newTestStore(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	above, err := aboveFloor(ctx, f, freePagesFloor+1)

	require.Error(t, err)
	assert.False(t, above)
}

// A checkpoint that cannot run is no checkpoint done, so the truncation it owed stays owed.
func TestACheckpointThatCannotRunIsNotDone(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := NewManager(dir, Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	fillDeletes(t, store, 100)
	f := openFileOf(t, store)
	readOnly := openReadOnly(filepath.Join(dir, "1.db"))
	t.Cleanup(func() { require.NoError(t, readOnly.Close()) })
	displaced := f.db
	t.Cleanup(func() { require.NoError(t, displaced.Close()) })
	f.db = readOnly

	assert.False(t, checkpoint(context.Background(), f))
}

// The vacuum and the checkpoint are as quiet on a closing file.
func TestAStepTheCloseInterruptsLogsNothing(t *testing.T) {
	t.Parallel()

	f := openFileOf(t, newTestStore(t))
	logs := captureWarnings(f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_ = vacuum(ctx, f, 1)
	checkpoint(ctx, f)

	assert.Empty(t, logs.String())
}

// A sweep's verdict is the cache's pages in use against SizeLimit.
func TestSweepMarksAFileOverItsLimit(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	f := openFileOf(t, store)

	sweep(context.Background(), f, Retention{SizeLimit: 1})

	assert.Equal(t, sizeOver, f.sizeVerdict.Load())
}

func TestSweepMarksAFileUnderItsLimit(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	f := openFileOf(t, store)

	sweep(context.Background(), f, Retention{SizeLimit: gib})

	assert.Equal(t, sizeUnder, f.sizeVerdict.Load())
}

// Zero is unbounded, and it forms no verdict at all rather than answering "under". That is
// what keeps the first sweep of a file always publishing while an unbounded manager never
// does — and what leaves a limit that later becomes non-zero its own first edge.
func TestSweepFormsNoVerdictWithoutALimit(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	f := openFileOf(t, store)

	sweep(context.Background(), f, Retention{})

	assert.Equal(t, sizeUnknown, f.sizeVerdict.Load())
}

// The writer cuts its log back only on its next write, so a cache that goes quiet after a
// large transaction would keep the log at that size on disk for as long as the file stays
// open.
func TestSweepCutsTheLogBackAfterALargeTransaction(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := newTestStore(t)
	f := openFileOf(t, store)
	// Two transactions past the limit, so the log the second leaves is smaller than the
	// file. Each commit's auto-checkpoint moves the whole log into the database, and nothing
	// writes after the second.
	for seq := range 2 {
		_, err := f.db.ExecContext(ctx, `
			WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?2)
			INSERT INTO deletes(seq, api_version, kind, deleted_uid, at)
			SELECT ?1, 'v1', 'Pod', hex(zeroblob(1000)) || i, 0 FROM n`,
			seq, 2*sqlitepool.JournalSizeLimit/2000)
		require.NoError(t, err)
	}
	usage, err := statDiskUsage(f.path)
	require.NoError(t, err)
	require.Greater(t, usage.wal, int64(sqlitepool.JournalSizeLimit), "the transaction grew the log")
	require.LessOrEqual(t, usage.wal, usage.db, "a log no larger than its database")

	sweep(ctx, f, Retention{SizeLimit: gib})

	usage, err = statDiskUsage(f.path)
	require.NoError(t, err)
	assert.LessOrEqual(t, usage.wal, int64(sqlitepool.JournalSizeLimit))
}

// The verdict is published as an edge: a reader is woken when the answer changes and left
// alone while it stands. A ping per sweep would wake a controller pass every interval per
// cache to say what it already knew.
func TestSweepPublishesOnlyWhenTheVerdictChanges(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	f := openFileOf(t, store)
	news := m.ListenForSizeLimitChanges()
	t.Cleanup(news.Close)

	sweep(ctx, f, Retention{SizeLimit: 1})
	assert.Equal(t, int64(1), testutil.Recv(t, news.Chan(), "the first verdict").Key)

	sweep(ctx, f, Retention{SizeLimit: 1})
	testutil.NoRecv(t, news.Chan(), 50*time.Millisecond, "a verdict that did not change")

	sweep(ctx, f, Retention{SizeLimit: gib})
	assert.Equal(t, int64(1), testutil.Recv(t, news.Chan(), "the release").Key)
}

// Unbounded publishes nothing at all. The memo stays unknown, so a limit that later becomes
// non-zero still gets an edge off its own first sweep.
func TestSweepPublishesNothingWithoutALimit(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	news := m.ListenForSizeLimitChanges()
	t.Cleanup(news.Close)

	sweep(context.Background(), openFileOf(t, store), Retention{})

	testutil.NoRecv(t, news.Chan(), 50*time.Millisecond, "an unbounded manager")
}

// A clear swaps in a fresh file, and its verdict memo starts unknown rather than under —
// so the first sweep of the new file reports the release. A two-state memo would read the
// swap as "under, unchanged" and the cache would stay paused with nothing left to pause it.
func TestAClearedFilePublishesItsFirstVerdict(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	sweep(ctx, openFileOf(t, store), Retention{SizeLimit: 1})
	news := m.ListenForSizeLimitChanges()
	t.Cleanup(news.Close)

	require.NoError(t, m.Clear(1))
	sweep(ctx, openFileOf(t, store), Retention{SizeLimit: gib})

	assert.Equal(t, int64(1), testutil.Recv(t, news.Chan(), "the fresh file's first verdict").Key)
}

// The sweep interval is five minutes in production, which is a lot of cluster on a cache
// filling fast — and a long wait for the release after a clear shrinks one. So every write
// path that commits wakes the janitor, whether it grew the file or shrank it. The manager
// runs no janitor, so the wake waits on the channel for the test to find, and no sweep's
// speed enters the test.
func TestEveryCommitWakesTheJanitor(t *testing.T) {
	t.Parallel()

	pods := Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}
	writes := map[string]func(t *testing.T, ctx context.Context, store *Store){
		"apply change": func(t *testing.T, ctx context.Context, store *Store) {
			require.NoError(t, store.ApplyChange(ctx, pods, watch.Added, pod("uid-1", "api-0", "1")))
		},
		"relist page": func(t *testing.T, ctx context.Context, store *Store) {
			session, err := store.BeginReplace(pods)
			require.NoError(t, err)
			require.NoError(t, session.WritePage(ctx, []*unstructured.Unstructured{pod("uid-1", "api-0", "1")}))
		},
		"relist commit": func(t *testing.T, ctx context.Context, store *Store) {
			session, err := store.BeginReplace(pods)
			require.NoError(t, err)
			_, err = session.Commit(ctx, "1")
			require.NoError(t, err)
		},
		"sync kinds": func(t *testing.T, ctx context.Context, store *Store) {
			require.NoError(t, store.SyncKinds(ctx, []KindRow{{APIVersion: "v1", Kind: "Pod", Resource: "pods"}}, true, 1))
		},
		"clear kind": func(t *testing.T, ctx context.Context, store *Store) {
			require.NoError(t, store.ClearKind(ctx, pods))
		},
		"set cookie": func(t *testing.T, ctx context.Context, store *Store) {
			require.NoError(t, store.SetCookie(ctx, "v1", "pods", "1"))
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			m := NewManager(t.TempDir(), Retention{})
			t.Cleanup(func() { require.NoError(t, m.Close()) })
			store, err := m.OpenOrCreate(1)
			require.NoError(t, err)
			t.Cleanup(store.Release)
			f := openFileOf(t, store)
			require.Empty(t, f.janitorWakeups, "a wake owed before the write")

			write(t, context.Background(), store)

			testutil.Recv(t, f.janitorWakeups, "the write's wake")
		})
	}
}

// A wake is what makes the janitor sweep between ticks. The interval is an hour, so nothing
// but the wake can explain the second sweep, and the verdict it publishes is what says it ran.
func TestAWakeStartsASweep(t *testing.T) {
	t.Parallel()

	m := NewManager(t.TempDir(), Retention{Interval: time.Hour, SizeLimit: gib})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	news := m.ListenForSizeLimitChanges()
	t.Cleanup(news.Close)
	store, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(store.Release)
	testutil.Recv(t, news.Chan(), "the opening sweep")
	// A verdict is published only when it changes, so the woken sweep's needs one to differ from.
	f := openFileOf(t, store)
	f.sizeVerdict.Store(sizeUnknown)

	f.wakeJanitor()

	testutil.Recv(t, news.Chan(), "the wake started a sweep before the ticker could")
}

// wakeAndAwaitSweep wakes s's janitor and returns once the sweep the wake started is over.
// It forgets the file's size verdict first, so the verdict the sweep forms is what says it
// ran. Safe only after the opening sweep, on a janitor whose ticker will not fire.
func wakeAndAwaitSweep(t *testing.T, s *Store) {
	t.Helper()
	f := openFileOf(t, s)
	f.sizeVerdict.Store(sizeUnknown)

	f.wakeJanitor()

	require.Eventually(t, func() bool { return f.sizeVerdict.Load() != sizeUnknown },
		testutil.Timeout, time.Millisecond, "the woken sweep")
}

// A busy cluster wakes the janitor after nearly every commit, and the deletes trim reads
// the whole log, so a woken sweep leaves it for the tick.
func TestAWokenSweepLeavesTheDeletesLog(t *testing.T) {
	t.Parallel()

	s := openOverPhaseHistory(t, Retention{DeletesTTL: time.Hour, Interval: time.Hour})
	addDeleteEntry(t, s, "Pod", "uid-gone", 5, 48*time.Hour)

	wakeAndAwaitSweep(t, s)

	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM deletes`))
	assert.Zero(t, trimmedThroughOf(t, s, "Pod"), "nothing went, so nothing is recorded")
}

// The tick trims the log with no write behind it, so DeletesTTL holds on a quiet cache.
func TestATickTrimsTheDeletesLog(t *testing.T) {
	t.Parallel()

	s := openOverPhaseHistory(t, Retention{DeletesTTL: time.Hour, Interval: time.Millisecond})
	addDeleteEntry(t, s, "Pod", "uid-gone", 5, 48*time.Hour)

	require.Eventually(t, func() bool { return noRows(s, `SELECT COUNT(*) FROM deletes`) },
		testutil.Timeout, time.Millisecond, "a ticked trim")
	assert.Equal(t, int64(5), trimmedThroughOf(t, s, "Pod"))
}

// addPhaseRow appends one row to uid's phase history at position seq, written at time at.
func addPhaseRow(t *testing.T, s *Store, uid string, seq, at int64, phase string) {
	t.Helper()
	_, err := db(t, s).ExecContext(context.Background(),
		`INSERT INTO phase_history (object_uid, seq, at, phase) VALUES (?, ?, ?, ?)`,
		uid, seq, at, phase)
	require.NoError(t, err)
}

// A recovered pod with no probe writes nothing more, so the janitor's timer is what ends its
// hold: nothing else wakes it here, and its tick is an hour off.
func TestTheJanitorsTimerReleasesAPodThatWritesNothingMore(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	f := openFileOf(t, s)
	var now atomic.Int64
	now.Store(time.Now().UnixMilli())
	f.now = now.Load
	// Buffered, so a janitor that no longer reads it fails the receive below, not this send.
	armed, fire := make(chan time.Duration, 1), make(chan time.Time, 1)
	f.after = func(d time.Duration) <-chan time.Time {
		armed <- d
		return fire
	}
	// A retry a minute short of its span, its last run a minute before it.
	kubeTime := func(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano) }
	started := now.Load() - (backOffResetAfter - time.Minute).Milliseconds()
	retry := running(true, 2)
	retry["state"] = map[string]any{"running": map[string]any{"startedAt": kubeTime(started)}}
	retry["lastState"] = map[string]any{"terminated": map[string]any{
		"reason": "Error", "exitCode": int64(1), "startedAt": kubeTime(started - 60_000), "finishedAt": kubeTime(started - 30_000),
	}}
	applyAll(t, s, podKind, readyPod(podWithStatuses("p", "1", ctr{name: "app", status: retry})))
	// The write's wake is taken here, so only the timer can wake the janitor below.
	select {
	case <-f.janitorWakeups:
	default:
	}

	sub, err := s.ListenForChanges(podsKey)
	require.NoError(t, err)
	defer sub.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runJanitor(ctx, f, Retention{Interval: time.Hour})
	}()
	defer func() { cancel(); <-done }()

	select {
	case d := <-armed:
		assert.Equal(t, time.Minute, d)
	case <-time.After(testutil.Timeout):
		require.FailNow(t, "the janitor armed no timer")
	}
	require.Equal(t, [][]any{{verdictFailing}}, rowsOf(t, s, `SELECT status_verdict FROM objects`))

	now.Add(time.Minute.Milliseconds())
	fire <- time.Time{}

	assert.Equal(t, podsKey, recvKey(t, sub))
	assert.Equal(t, [][]any{{verdictOK}}, rowsOf(t, s, `SELECT status_verdict FROM objects`))
}

// The timer counts from when it is armed, so a deadline that passes while the janitor reads
// the holds fires at once.
func TestTheJanitorsTimerCountsFromWhenItIsArmed(t *testing.T) {
	t.Parallel()

	c := heldLoop(t)
	f := openFileOf(t, c.s)
	// The first read of the clock is before the deadline, every later one past it.
	reads := 0
	f.now = func() int64 {
		reads++
		if reads == 1 {
			return at(10.5)
		}
		return at(12)
	}
	var armed []time.Duration
	f.after = func(d time.Duration) <-chan time.Time {
		armed = append(armed, d)
		return nil
	}

	holdTimer(context.Background(), f)

	require.Len(t, armed, 1)
	assert.LessOrEqual(t, armed[0], time.Duration(0))
}

// A cache reopened with a hold ended releases it before the trims, which can take long on a
// history long unswept.
func TestTheJanitorReleasesEndedHoldsBeforeItTrims(t *testing.T) {
	t.Parallel()

	c := heldLoop(t)
	f := openFileOf(t, c.s)
	for seq, name := range []string{"app", "app", "app", "app"} {
		addContainerRow(t, c.s, "uid-1", name, int64(seq+1))
	}
	c.now = at(12)
	historyAtRelease := make(chan int64, 1)
	f.afterBatch = func(time.Duration) {
		var n int64
		_ = db(t, c.s).QueryRow(`SELECT COUNT(*) FROM container_status_history WHERE pod_uid = 'uid-1'`).Scan(&n)
		select {
		case historyAtRelease <- n:
		default: // the first batch's count is the one the test reads
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runJanitor(ctx, f, Retention{HistoryMaxRows: 2, Interval: time.Hour})
	}()
	defer func() { cancel(); <-done }()

	select {
	case n := <-historyAtRelease:
		assert.Equal(t, int64(4), n, "the trims waited for the release")
	case <-time.After(testutil.Timeout):
		require.FailNow(t, "the janitor released nothing")
	}
}

// addConditionRow appends one row to the history of uid's condition conditionType at seq.
func addConditionRow(t *testing.T, s *Store, uid, conditionType string, seq int64) {
	t.Helper()
	_, err := db(t, s).ExecContext(context.Background(),
		`INSERT INTO condition_history (object_uid, type, seq, at, removed) VALUES (?, ?, ?, 0, 0)`,
		uid, conditionType, seq)
	require.NoError(t, err)
}

// addContainerRow appends one row to the history of pod uid's container name at seq.
func addContainerRow(t *testing.T, s *Store, uid, name string, seq int64) {
	t.Helper()
	_, err := db(t, s).ExecContext(context.Background(),
		`INSERT INTO container_status_history (pod_uid, name, seq, at) VALUES (?, ?, ?, 0)`,
		uid, name, seq)
	require.NoError(t, err)
}

// historySeqs is the positions that remain in table, a history table, by object uid and oldest
// first.
func historySeqs(t *testing.T, s *Store, table string) map[string][]int64 {
	t.Helper()
	out := map[string][]int64{}
	column := historyColumns[table]
	for _, row := range rowsOf(t, s, `SELECT `+column+`, seq FROM `+table+` ORDER BY `+column+`, seq`) {
		out[row[0].(string)] = append(out[row[0].(string)], row[1].(int64))
	}
	return out
}

// The age limit removes the old rows of each history but its newest, however old: so long
// as the object exists, its current state stays in its history.
func TestTheAgeLimitKeepsTheNewestRowOfEachHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	old, fresh := time.Now().Add(-48*time.Hour).UnixMilli(), time.Now().UnixMilli()
	addPhaseRow(t, s, "changed", 1, old, "Pending")
	addPhaseRow(t, s, "changed", 2, old, "Running")
	addPhaseRow(t, s, "quiet", 3, old, "Running")
	addPhaseRow(t, s, "recent", 4, old, "Pending")
	addPhaseRow(t, s, "recent", 5, fresh, "Running")

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryTTL: time.Hour}, historyBatches)

	assert.Equal(t, map[string][]int64{"changed": {2}, "quiet": {3}, "recent": {5}}, historySeqs(t, s, "phase_history"))
}

// A batch of the age limit takes the oldest rows after its resume point, by at then rowid, at
// most its size, and returns each row it took.
func TestAnAgeLimitBatchResumesAfterItsLastRow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for seq := range int64(5) {
		addPhaseRow(t, s, "uid-1", seq+1, 10, "Running")
	}
	addPhaseRow(t, s, "uid-1", 6, time.Now().UnixMilli(), "Running")
	resume := rowsOf(t, s, `SELECT at, rowid FROM phase_history WHERE seq = 1`)[0]

	returned := rowsOf(t, s, statements[stmtTrimPhaseHistoryByAge].Text, time.Now().Add(-time.Hour).UnixMilli(),
		resume[0], resume[1], 2)

	assert.ElementsMatch(t, [][]any{{int64(10), int64(2)}, {int64(10), int64(3)}}, returned)
	assert.Equal(t, map[string][]int64{"uid-1": {1, 4, 5, 6}}, historySeqs(t, s, "phase_history"))
}

// One run of the age limit takes a backlog of many batches whole, past old histories whose
// newest row it keeps, and each history keeps its newest row.
func TestTheAgeLimitTrimsABacklogBatchByBatch(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for seq := range int64(3) {
		addPhaseRow(t, s, fmt.Sprintf("quiet-%d", seq), seq+1, 10, "Running")
	}
	for seq := range int64(7) {
		addPhaseRow(t, s, "busy", seq+4, 20, "Running")
	}

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryTTL: time.Hour}, historyBatch{rows: 2, histories: 1})

	assert.Equal(t, map[string][]int64{"busy": {10}, "quiet-0": {1}, "quiet-1": {2}, "quiet-2": {3}},
		historySeqs(t, s, "phase_history"))
}

// Each run of the age limit starts from the oldest row: a newest row the last run passed
// goes once a newer row arrives.
func TestEachAgeLimitRunStartsFromTheOldestRow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	f := openFileOf(t, s)
	ret, batch := Retention{HistoryTTL: time.Hour}, historyBatch{rows: 1, histories: 1}
	addPhaseRow(t, s, "quiet", 1, 10, "Running")
	addPhaseRow(t, s, "busy", 2, 20, "Running")
	addPhaseRow(t, s, "busy", 3, 20, "Running")
	trimHistory(context.Background(), f, ret, batch)

	addPhaseRow(t, s, "quiet", 4, time.Now().UnixMilli(), "Running")
	trimHistory(context.Background(), f, ret, batch)

	assert.Equal(t, map[string][]int64{"busy": {3}, "quiet": {4}}, historySeqs(t, s, "phase_history"))
}

// The row limit keeps each history's newest rows and leaves a history under it alone.
func TestTheRowLimitKeepsTheNewestRowsOfEachHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for seq := range int64(5) {
		addPhaseRow(t, s, "long", seq+1, 0, "Running")
	}
	addPhaseRow(t, s, "short", 6, 0, "Running")
	addPhaseRow(t, s, "short", 7, 0, "Running")

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryMaxRows: 3}, historyBatches)

	assert.Equal(t, map[string][]int64{"long": {3, 4, 5}, "short": {6, 7}}, historySeqs(t, s, "phase_history"))
}

// A batch of the row limit trims at most its size in the histories past the limit after its
// resume point, in key order, and returns the key of each row it took.
func TestARowLimitBatchResumesAfterItsLastHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for i, uid := range []string{"a", "a", "b", "b", "c", "c", "d", "d"} {
		addPhaseRow(t, s, uid, int64(i+1), 0, "Running")
	}

	returned := rowsOf(t, s, statements[stmtTrimPhaseHistoryByRows].Text, 1, 2, `["a"]`)

	assert.ElementsMatch(t, [][]any{{"b"}, {"c"}}, returned)
	assert.Equal(t, map[string][]int64{"a": {1, 2}, "b": {4}, "c": {6}, "d": {7, 8}}, historySeqs(t, s, "phase_history"))
}

// One run of the row limit trims every history past it, a batch of histories at a time.
func TestTheRowLimitTrimsABacklogBatchByBatch(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for i, uid := range []string{"a", "a", "a", "b", "b", "c", "c", "c", "d"} {
		addPhaseRow(t, s, uid, int64(i+1), 0, "Running")
	}

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryMaxRows: 1}, historyBatch{rows: 1, histories: 1})

	assert.Equal(t, map[string][]int64{"a": {3}, "b": {5}, "c": {8}, "d": {9}}, historySeqs(t, s, "phase_history"))
}

// A run of the row limit ends while the writer keeps adding rows: each history it trims is
// past the limit again before the next batch, as a busy cluster's would be.
func TestARowLimitRunEndsWhileHistoriesKeepGrowing(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for i, uid := range []string{"a", "a", "b", "b", "c", "c"} {
		addPhaseRow(t, s, uid, int64(i+1), 0, "Running")
	}
	_, err := db(t, s).ExecContext(context.Background(), `
		CREATE TRIGGER refill AFTER DELETE ON phase_history BEGIN
		  INSERT INTO phase_history (object_uid, seq, at, phase)
		  SELECT OLD.object_uid, max(seq) + 1, 0, 'Running' FROM phase_history;
		END`)
	require.NoError(t, err)

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryMaxRows: 1}, historyBatch{rows: 1, histories: 1})

	assert.Len(t, rowsOf(t, s, `SELECT seq FROM phase_history`), 6, "each history trimmed once, then refilled")
}

// A cancelled ctx, the file's close, stops a limit between its batches.
func TestACancelledRunStopsBetweenBatches(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	batches := 0
	err := inBatches(ctx, func() (bool, error) {
		batches++
		cancel()
		return false, nil
	})

	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, batches)
}

// After a reopen with the clock set back, the newer row has the older time. Both limits
// take the newest by position, so both keep it.
func TestTheLimitsKeepTheNewestRowByPositionNotTime(t *testing.T) {
	t.Parallel()

	for name, ret := range map[string]Retention{
		"rows": {HistoryMaxRows: 1},
		"age":  {HistoryTTL: time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			addPhaseRow(t, s, "uid-1", 1, 100, "Pending")
			addPhaseRow(t, s, "uid-1", 2, 90, "Running")

			trimHistory(context.Background(), openFileOf(t, s), ret, historyBatches)

			assert.Equal(t, [][]any{{"Running"}}, rowsOf(t, s, `SELECT phase FROM phase_history`))
		})
	}
}

func TestZeroLimitsTrimNothing(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	addPhaseRow(t, s, "uid-1", 1, 0, "Pending")
	addPhaseRow(t, s, "uid-1", 2, 0, "Running")

	trimHistory(context.Background(), openFileOf(t, s), Retention{}, historyBatches)

	assert.Equal(t, map[string][]int64{"uid-1": {1, 2}}, historySeqs(t, s, "phase_history"))
}

// A limit that fails is logged, by its table.
func TestTheHistoryLimitsWarnOfATrimTheyCannotMake(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	swapTable(t, s, "phase_history", `SELECT 'uid' AS object_uid, 1 AS seq, 0 AS at`)
	f := openFileOf(t, s)
	logs := captureWarnings(f)

	trimHistory(context.Background(), f, Retention{HistoryTTL: time.Hour, HistoryMaxRows: 1}, historyBatches)

	assert.Contains(t, logs.String(), "kubestore: phase_history age limit failed")
	assert.Contains(t, logs.String(), "kubestore: phase_history row limit failed")
	assert.Contains(t, logs.String(), "kubestore: phase_history end limit failed")
}

// A table whose limits fail leaves the other tables' to run.
func TestAFailedHistoryLimitLeavesTheOthersToRun(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind, backup("uid-1", "1", ready("False", "")), backup("uid-1", "2", ready("True", "")))
	swapTable(t, s, "phase_history", `SELECT 'uid' AS object_uid, 1 AS seq, 0 AS at`)

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryMaxRows: 1}, historyBatches)

	assert.Equal(t, [][]any{{"True"}}, rowsOf(t, s, `SELECT status FROM condition_history`))
}

// openOverPhaseHistory opens cache 1 under ret over a file that already holds two rows of
// one phase history, and returns once the opening sweep is over.
func openOverPhaseHistory(t *testing.T, ret Retention) *Store {
	t.Helper()
	dir := t.TempDir()
	seed := NewManager(dir, Retention{})
	s, err := seed.OpenOrCreate(1)
	require.NoError(t, err)
	addPhaseRow(t, s, "uid-1", 1, 0, "Pending")
	addPhaseRow(t, s, "uid-1", 2, 0, "Running")
	s.Release()
	require.NoError(t, seed.Close())

	ret.SizeLimit = gib
	m := NewManager(dir, ret)
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	news := m.ListenForSizeLimitChanges()
	t.Cleanup(news.Close)
	s, err = m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(s.Release)
	testutil.Recv(t, news.Chan(), "the opening sweep")
	return s
}

// The opening sweep applies the history limits.
func TestTheOpeningSweepAppliesTheHistoryLimits(t *testing.T) {
	t.Parallel()

	s := openOverPhaseHistory(t, Retention{HistoryMaxRows: 1, HistorySweepInterval: time.Hour, Interval: time.Hour})

	assert.Equal(t, map[string][]int64{"uid-1": {2}}, historySeqs(t, s, "phase_history"))
}

// A sweep a write started leaves the history alone, even with the limits due: a busy
// cluster wakes the janitor after nearly every commit. The limits run before the rest of a
// pass, so by the end of the sweep they would have.
func TestAWokenSweepLeavesTheHistoryLimits(t *testing.T) {
	t.Parallel()

	s := openOverPhaseHistory(t, Retention{HistoryMaxRows: 1, HistorySweepInterval: time.Nanosecond,
		Interval: time.Hour})
	addPhaseRow(t, s, "uid-2", 3, 0, "Pending")
	addPhaseRow(t, s, "uid-2", 4, 0, "Running")

	wakeAndAwaitSweep(t, s)

	assert.Equal(t, map[string][]int64{"uid-1": {2}, "uid-2": {3, 4}}, historySeqs(t, s, "phase_history"))
}

// A tick within HistorySweepInterval of the last run leaves the history alone. Nothing wakes
// the janitor here, so the ticker alone starts the sweep that takes the delete entry.
func TestATickWithinTheIntervalLeavesTheHistoryLimits(t *testing.T) {
	t.Parallel()

	s := openOverPhaseHistory(t, Retention{HistoryMaxRows: 1, HistorySweepInterval: time.Hour,
		DeletesTTL: time.Hour, Interval: time.Millisecond})
	addPhaseRow(t, s, "uid-2", 3, 0, "Pending")
	addPhaseRow(t, s, "uid-2", 4, 0, "Running")
	addDeleteEntry(t, s, "Pod", "uid-gone", 5, 48*time.Hour)

	require.Eventually(t, func() bool { return noRows(s, `SELECT COUNT(*) FROM deletes`) },
		testutil.Timeout, time.Millisecond, "a ticked sweep")
	assert.Equal(t, map[string][]int64{"uid-1": {2}, "uid-2": {3, 4}}, historySeqs(t, s, "phase_history"))
}

// Once HistorySweepInterval has passed, the next tick applies the limits again.
func TestATickAfterTheIntervalAppliesTheHistoryLimits(t *testing.T) {
	t.Parallel()

	s := openOverPhaseHistory(t, Retention{HistoryMaxRows: 1, HistorySweepInterval: time.Millisecond, Interval: time.Millisecond})
	addPhaseRow(t, s, "uid-2", 3, 0, "Pending")
	addPhaseRow(t, s, "uid-2", 4, 0, "Running")

	require.Eventually(t, func() bool {
		return noRows(s, `SELECT COUNT(*) FROM phase_history WHERE seq = 3`)
	}, testutil.Timeout, time.Millisecond, "a tick past the interval")
}

// Each condition of an object is a history of its own.
func TestTheLimitsTakeEachConditionAsAHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for seq, conditionType := range []string{"Ready", "Ready", "Synced", "Ready"} {
		addConditionRow(t, s, "uid-1", conditionType, int64(seq+1))
	}

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryMaxRows: 2}, historyBatches)

	assert.Equal(t, [][]any{{"Ready", int64(2)}, {"Synced", int64(3)}, {"Ready", int64(4)}},
		rowsOf(t, s, `SELECT type, seq FROM condition_history ORDER BY seq`))
}

// Each container of a Pod is a history of its own.
func TestTheLimitsTakeEachContainerAsAHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for seq, name := range []string{"app", "app", "proxy", "app"} {
		addContainerRow(t, s, "uid-1", name, int64(seq+1))
	}

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryTTL: time.Hour, HistoryMaxRows: 2}, historyBatches)

	assert.Equal(t, [][]any{{"proxy", int64(3)}, {"app", int64(4)}},
		rowsOf(t, s, `SELECT name, seq FROM container_status_history ORDER BY seq`))
}

// The age limit runs over a cache's whole history, so each finds its old rows through the
// table's at index and the newer row of each through the history's own. A batch of the age
// limit seeks past its resume point and reads the at index in order, so it sorts nothing.
func TestTheAgeLimitsSearchTheirIndexes(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	searchesItsIndexes := func(id stmtID, indexes []string, args ...any) string {
		plan := queryPlan(t, s, statements[id].Text, args...)
		for _, index := range indexes {
			assert.Regexp(t, `SEARCH \S+ (EXISTS )?USING (COVERING )?INDEX `+index+` `, plan, id)
		}
		return plan
	}
	for id, indexes := range map[stmtID][]string{
		stmtTrimPhaseHistoryByAge:           {"phase_history_at", "phase_history_object_seq"},
		stmtTrimConditionHistoryByAge:       {"condition_history_at", "condition_history_object_type_seq"},
		stmtTrimContainerStatusHistoryByAge: {"container_status_history_at", "container_status_history_pod_name_seq"},
	} {
		plan := searchesItsIndexes(id, indexes, int64(0), int64(0), int64(0), int64(1))
		assert.Regexp(t, `SEARCH h USING INDEX `+indexes[0]+` \(at>\? AND at<\?\)`, plan, id)
		assert.NotContains(t, plan, "TEMP B-TREE", id)
	}
	for id, indexes := range map[stmtID][]string{
		stmtTrimEndedPhaseHistory:     {"phase_history_at", "phase_history_object_seq"},
		stmtTrimEndedConditionHistory: {"condition_history_at", "condition_history_object_type_seq"},
	} {
		searchesItsIndexes(id, indexes, int64(0))
	}
}

// The row limit counts each history off its covering index from its resume point, then numbers
// only the rows of a batch of the histories past the limit, which it seeks by their key, so a
// cache whose histories are all within the limit numbers no row.
func TestTheRowLimitsCountTheirHistoriesOffTheirIndexes(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for id, index := range map[stmtID]string{
		stmtTrimPhaseHistoryByRows:           "phase_history_object_seq",
		stmtTrimConditionHistoryByRows:       "condition_history_object_type_seq",
		stmtTrimContainerStatusHistoryByRows: "container_status_history_pod_name_seq",
		stmtTrimSpecChangesByRows:            "spec_changes_object_seq",
	} {
		plan := queryPlan(t, s, statements[id].Text, int64(0), int64(1), nil)
		assert.Regexp(t, `SEARCH \S+ USING COVERING INDEX `+index+` \(\w+=\?`, plan, id)
		assert.Regexp(t, `SEARCH \S+ USING COVERING INDEX `+index+` \(\(?[\w,]+\)?>\(?[?,]+\)?\)`, plan, id)
	}
}

// One run of the history limits over an aged cache: every history's only row is older than
// the TTL, so neither limit can delete anything and each run reads what a quiet cache's
// would. Then a backlog in container_status_history behind those rows, which each limit takes
// a batch at a time, reporting its longest statement. The setup also reports a row's size on
// disk, its indexes included.
func BenchmarkTrimHistory(b *testing.B) {
	const histories = 100_000
	m := NewManager(b.TempDir(), Retention{})
	defer m.Close()
	s, err := m.OpenOrCreate(1)
	require.NoError(b, err)
	defer s.Release()
	f, err := s.file()
	require.NoError(b, err)
	ctx := context.Background()

	old := time.Now().Add(-60 * 24 * time.Hour).UnixMilli()
	for _, table := range []struct{ name, insert string }{
		{"phase_history", `INSERT INTO phase_history (object_uid, seq, at, phase)
			SELECT printf('%036d', i), i, ?2, 'Running' FROM n`},
		{"condition_history", `INSERT INTO condition_history (object_uid, type, seq, at, status, reason, removed)
			SELECT printf('%036d', i), 'ContainersReady', i, ?2, 'True', NULL, 0 FROM n`},
		{"container_status_history", `INSERT INTO container_status_history (pod_uid, name, seq, at, state,
			reason, exit_code, ready, restarts, last_reason, last_exit_code, running_image, image_id, container_id)
			SELECT printf('%036d', i), 'api', i, ?2, 'running', NULL, NULL, 1, 3, 'OOMKilled', 137,
			       'registry.example.com/team/api:v1.42.7',
			       'registry.example.com/team/api@sha256:' || printf('%064d', i),
			       'containerd://' || printf('%064d', i) FROM n`},
	} {
		before := pageBytes(b, f)
		_, err := f.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?1) `+
			table.insert, histories, old)
		require.NoError(b, err)
		b.Logf("%s: %.0f bytes a row", table.name, float64(pageBytes(b, f)-before)/histories)
	}

	for name, ret := range map[string]Retention{
		"age":  {HistoryTTL: 30 * 24 * time.Hour},
		"rows": {HistoryMaxRows: 100},
	} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				trimHistory(ctx, f, ret, historyBatches)
			}
		})
	}

	cutoff := time.Now().Add(-30 * 24 * time.Hour).UnixMilli()
	ageLimit := func() batchFunc {
		return resumedAgeBatches(ctx, f, stmtTrimContainerStatusHistoryByAge, cutoff, historyBatches.rows)
	}
	rowLimit := func() batchFunc {
		return resumedRowBatches(ctx, f, stmtTrimContainerStatusHistoryByRows, 100, historyBatches.histories)
	}
	for _, c := range []struct {
		name              string
		backlog, rowsEach int
		batches           func() batchFunc
	}{
		{"age backlog of 5000 histories of 100 rows", 5_000, 100, ageLimit},
		{"age backlog of 50000 histories of 10 rows", 50_000, 10, ageLimit},
		{"row backlog of 2500 histories of 200 rows", 2_500, 200, rowLimit},
	} {
		b.Run(c.name, func(b *testing.B) {
			var longest time.Duration
			for b.Loop() {
				b.StopTimer()
				addContainerBacklog(b, f, c.backlog, c.rowsEach, old+1)
				batch := c.batches()
				b.StartTimer()

				require.NoError(b, inBatches(ctx, func() (bool, error) {
					start := time.Now()
					last, err := batch()
					longest = max(longest, time.Since(start))
					return last, err
				}))
			}
			b.ReportMetric(float64(longest)/float64(time.Millisecond), "ms/longest-statement")
		})
	}
}

// addContainerBacklog replaces the backlog in container_status_history with histories of
// rowsEach rows, all at at, past the uids and positions the benchmark's other rows take.
func addContainerBacklog(b *testing.B, f *file, histories, rowsEach int, at int64) {
	b.Helper()
	ctx := context.Background()
	_, err := f.db.ExecContext(ctx, `DELETE FROM container_status_history WHERE pod_uid >= 'b'`)
	require.NoError(b, err)
	_, err = f.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < ?1 * ?2 - 1)
		INSERT INTO container_status_history (pod_uid, name, seq, at, state, ready, restarts)
		SELECT 'b' || printf('%035d', i % ?1), 'api', 1000000 + i, ?3, 'running', 1, 0 FROM n`,
		histories, rowsEach, at)
	require.NoError(b, err)
}

// keptPageBytes is pageBytes once the deletes log is emptied: the janitor trims it within the
// hour, so it is no part of what a deleted object keeps.
func keptPageBytes(b *testing.B, f *file) int64 {
	b.Helper()
	_, err := f.db.ExecContext(context.Background(), `DELETE FROM deletes`)
	require.NoError(b, err)
	return pageBytes(b, f)
}

// pageBytes is the size of f's pages in use.
func pageBytes(b *testing.B, f *file) int64 {
	b.Helper()
	var pages, free, size int64
	require.NoError(b, f.db.QueryRow(`PRAGMA page_count`).Scan(&pages))
	require.NoError(b, f.db.QueryRow(`PRAGMA freelist_count`).Scan(&free))
	require.NoError(b, f.db.QueryRow(`PRAGMA page_size`).Scan(&size))
	return (pages - free) * size
}

// A history that ends in a removal past the age limit goes whole: a resource that names a new
// condition type per operation would otherwise keep a row per operation for its life. One
// whose thing is still there, or went away recently, keeps its newest row. The newest row
// decides alone: after a clock set back, the removal can have the smaller at, and a row
// before it left behind would read as the current state.
func TestTheAgeLimitTakesAHistoryThatEndedInARemoval(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	old, fresh := time.Now().Add(-48*time.Hour).UnixMilli(), time.Now().UnixMilli()
	for _, r := range []struct {
		conditionType string
		seq, at       int64
		removed       int
	}{
		{"Op1", 1, old, 0}, {"Op1", 2, old, 1},
		{"Op2", 3, old, 0}, {"Op2", 4, old, 1},
		{"Op3", 5, old, 0},
		{"Op4", 6, old, 0}, {"Op4", 7, fresh, 1},
		{"Op5", 8, fresh, 0}, {"Op5", 9, old, 1},
	} {
		_, err := db(t, s).ExecContext(context.Background(),
			`INSERT INTO condition_history (object_uid, type, seq, at, removed) VALUES ('uid-1', ?, ?, ?, ?)`,
			r.conditionType, r.seq, r.at, r.removed)
		require.NoError(t, err)
	}
	addPhaseRow(t, s, "uid-gone", 8, old, "Running")
	addPhaseRow(t, s, "uid-back", 10, fresh, "Running")
	_, err := db(t, s).ExecContext(context.Background(),
		`INSERT INTO phase_history (object_uid, seq, at, phase) VALUES ('uid-gone', 9, ?, NULL), ('uid-back', 11, ?, NULL)`, old, old)
	require.NoError(t, err)

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryTTL: time.Hour}, historyBatches)

	assert.Equal(t, [][]any{{"Op3", int64(5)}, {"Op4", int64(7)}},
		rowsOf(t, s, `SELECT type, seq FROM condition_history ORDER BY seq`))
	assert.Empty(t, rowsOf(t, s, `SELECT seq FROM phase_history`))
}

// addDeletedObject records Pod uid as deleted at position seq and time at, with a body of
// bodyBytes bytes when it is not zero, and one phase history row before it.
func addDeletedObject(t *testing.T, s *Store, uid string, seq, at int64, bodyBytes int) {
	t.Helper()
	var body any
	if bodyBytes > 0 {
		body = make([]byte, bodyBytes)
	}
	_, err := db(t, s).ExecContext(context.Background(), `
		INSERT INTO deleted_objects (uid, api_version, kind, namespace, name, created_at, seq, at, relisted, raw_json)
		VALUES (?1, 'v1', 'Pod', 'prod', ?1, 0, ?2, ?3, 0, ?4)`, uid, seq, at, body)
	require.NoError(t, err)
	addPhaseRow(t, s, uid, seq-1, at, "Running")
	addLinks(t, s, uid)
}

// addLinks writes one row of each link table for uid, as a deleted object keeps them, and a
// live child's edge into it.
func addLinks(t *testing.T, s *Store, uid string) {
	t.Helper()
	_, err := db(t, s).ExecContext(context.Background(), `
		INSERT INTO labels (object_uid, key, value) VALUES (?1, 'app', 'api');
		INSERT INTO refs (object_uid, path, to_group, to_kind, to_namespace, to_name, optional)
		VALUES (?1, '$.spec.volumes[0].configMap.name', '', 'ConfigMap', 'prod', 'cfg', 0);
		INSERT INTO selectors (object_uid, namespace) VALUES (?1, 'prod');
		INSERT INTO selector_terms (object_uid, term, key, op, vals) VALUES (?1, 0, 'app', 'In', '["api"]');
		INSERT INTO owner_refs (child_uid, owner_uid, is_controller, owner_kind) VALUES (?1, 'rs-' || ?1, 1, 'ReplicaSet');
		INSERT INTO owner_refs (child_uid, owner_uid, is_controller, owner_kind) VALUES ('child-of-' || ?1, ?1, 0, 'Pod')`, uid)
	require.NoError(t, err)
}

// deletedUIDs is every uid deleted_objects holds, by seq, and whether its body is kept.
func deletedUIDs(t *testing.T, s *Store) [][]any {
	t.Helper()
	return rowsOf(t, s, `SELECT uid, raw_json IS NOT NULL FROM deleted_objects ORDER BY seq, uid`)
}

// A deleted object older than HistoryTTL goes with its whole history, over as many batches
// as it takes; a newer one keeps both.
func TestTheAgeLimitTakesADeletedObjectWithItsHistory(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	old, fresh := time.Now().Add(-48*time.Hour).UnixMilli(), time.Now().UnixMilli()
	for i, uid := range []string{"old-1", "old-2", "old-3"} {
		addDeletedObject(t, s, uid, int64(10*(i+1)), old, 0)
	}
	addDeletedObject(t, s, "fresh", 40, fresh, 0)

	trimDeletedObjects(context.Background(), openFileOf(t, s), Retention{HistoryTTL: time.Hour}, 2)

	assert.Equal(t, [][]any{{"fresh", int64(0)}}, deletedUIDs(t, s))
	assert.Equal(t, map[string][]int64{"fresh": {39}}, historySeqs(t, s, "phase_history"))
	for _, uid := range []string{"old-1", "old-2", "old-3", "fresh"} {
		for table, n := range rowsByTable(t, s, linkColumns, uid) {
			if uid == "fresh" {
				assert.Equal(t, 1, n, "%s of %s", table, uid)
			} else {
				assert.Zero(t, n, "%s of %s", table, uid)
			}
		}
	}
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM owner_refs WHERE owner_uid = 'old-1'`),
		"an edge into a trimmed owner is its live child's")
}

// Past DeletedObjectsMax the oldest rows by seq go, with their history.
func TestTheCountLimitKeepsTheNewestDeletedObjects(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	now := time.Now().UnixMilli()
	for seq := range int64(5) {
		addDeletedObject(t, s, fmt.Sprintf("uid-%d", seq+1), 10*(seq+1), now, 0)
	}

	trimDeletedObjects(context.Background(), openFileOf(t, s), Retention{DeletedObjectsMax: 2}, 2)

	assert.Equal(t, [][]any{{"uid-4", int64(0)}, {"uid-5", int64(0)}}, deletedUIDs(t, s))
	assert.Equal(t, map[string][]int64{"uid-4": {39}, "uid-5": {49}}, historySeqs(t, s, "phase_history"))
}

// A relist prune writes its deleted objects at one seq. The count limit breaks the tie by uid,
// so it keeps exactly its limit's worth.
func TestTheCountLimitBreaksASharedSeqByUID(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	now := time.Now().UnixMilli()
	for _, uid := range []string{"uid-1", "uid-2", "uid-3"} {
		addDeletedObject(t, s, uid, 10, now, 0)
	}

	trimDeletedObjects(context.Background(), openFileOf(t, s), Retention{DeletedObjectsMax: 2}, 2)

	assert.Equal(t, [][]any{{"uid-2", int64(0)}, {"uid-3", int64(0)}}, deletedUIDs(t, s))
}

// Each batch of the count limit counts the newest rows in its own transaction, so rows a clear
// removes between two batches make room for the older ones the limit would have taken.
func TestEachCountLimitBatchCountsTheNewestAgain(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	now := time.Now().UnixMilli()
	for seq := range int64(4) {
		addDeletedObject(t, s, fmt.Sprintf("uid-%d", seq+1), 10*(seq+1), now, 0)
	}
	batch := func() {
		t.Helper()
		_, err := db(t, s).ExecContext(context.Background(), statements[stmtTrimDeletedObjectsByCount].Text, 2, 1)
		require.NoError(t, err)
	}

	batch()
	_, err := db(t, s).ExecContext(context.Background(), `DELETE FROM deleted_objects WHERE uid = 'uid-4'`)
	require.NoError(t, err)
	batch()

	assert.Equal(t, [][]any{{"uid-2", int64(0)}, {"uid-3", int64(0)}}, deletedUIDs(t, s))
}

// Past DeletedBodiesMaxBytes the oldest bodies go; their rows and history stay.
func TestTheBodyBudgetDropsTheOldestBodies(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	now := time.Now().UnixMilli()
	addDeletedObject(t, s, "oldest", 10, now, 100)
	addDeletedObject(t, s, "bodiless", 20, now, 0)
	addDeletedObject(t, s, "older", 30, now, 100)
	addDeletedObject(t, s, "newest", 40, now, 100)

	trimDeletedObjects(context.Background(), openFileOf(t, s), Retention{DeletedBodiesMaxBytes: 250}, 2)

	assert.Equal(t, [][]any{{"oldest", int64(0)}, {"bodiless", int64(0)}, {"older", int64(1)}, {"newest", int64(1)}},
		deletedUIDs(t, s))
	assert.Len(t, historySeqs(t, s, "phase_history"), 4)
}

// The budget drops bodies a batch to a statement, oldest first, as many batches as it takes.
func TestTheBodyBudgetDropsABatchAtATime(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	now := time.Now().UnixMilli()
	for seq := range int64(5) {
		addDeletedObject(t, s, fmt.Sprintf("uid-%d", seq+1), 10*(seq+1), now, 100)
	}

	res, err := db(t, s).ExecContext(context.Background(), statements[stmtTrimDeletedBodies].Text, 150, 2)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(2), n, "one statement drops one batch")
	assert.Equal(t, [][]any{{"uid-1", int64(0)}, {"uid-2", int64(0)}, {"uid-3", int64(1)}, {"uid-4", int64(1)}, {"uid-5", int64(1)}},
		deletedUIDs(t, s))

	trimDeletedObjects(context.Background(), openFileOf(t, s), Retention{DeletedBodiesMaxBytes: 150}, 2)

	assert.Equal(t, [][]any{{"uid-1", int64(0)}, {"uid-2", int64(0)}, {"uid-3", int64(0)}, {"uid-4", int64(0)}, {"uid-5", int64(1)}},
		deletedUIDs(t, s))
}

// A relist prune records every object at one seq: the budget still keeps the bodies of that
// group that fit, breaking the tie by uid as the count limit does.
func TestTheBodyBudgetSplitsASharedSeqByUID(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	now := time.Now().UnixMilli()
	addDeletedObject(t, s, "uid-a", 10, now, 100)
	addDeletedObject(t, s, "uid-b", 10, now, 100)
	addDeletedObject(t, s, "uid-c", 10, now, 100)

	trimDeletedObjects(context.Background(), openFileOf(t, s), Retention{DeletedBodiesMaxBytes: 250}, 2)

	assert.Equal(t, [][]any{{"uid-a", int64(0)}, {"uid-b", int64(1)}, {"uid-c", int64(1)}}, deletedUIDs(t, s))
}

// A zero limit is one the manager was not given: it keeps every row and every body.
func TestZeroLimitsKeepEveryDeletedObject(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	addDeletedObject(t, s, "uid-1", 10, 0, 100)
	addDeletedObject(t, s, "uid-2", 20, 0, 100)

	trimHistory(context.Background(), openFileOf(t, s), Retention{}, historyBatches)

	assert.Equal(t, [][]any{{"uid-1", int64(1)}, {"uid-2", int64(1)}}, deletedUIDs(t, s))
}

// Each limit that fails is logged by name and leaves the others to run; a batch whose history
// cannot go keeps its rows, so no history is left under a uid nothing names.
func TestTheDeletedObjectLimitsWarnOfATrimTheyCannotMake(t *testing.T) {
	t.Parallel()

	ret := Retention{HistoryTTL: time.Hour, DeletedObjectsMax: 1, DeletedBodiesMaxBytes: 1}
	t.Run("deleted_objects", func(t *testing.T) {
		s := newTestStore(t)
		swapTable(t, s, "deleted_objects", `SELECT 'uid-1' AS uid, 1 AS seq, 0 AS at, x'00' AS raw_json
			UNION ALL SELECT 'uid-2', 2, 0, x'00'`)
		f := openFileOf(t, s)
		logs := captureWarnings(f)

		trimDeletedObjects(context.Background(), f, ret, 2)

		assert.Contains(t, logs.String(), "kubestore: deleted_objects age limit failed")
		assert.Contains(t, logs.String(), "kubestore: deleted_objects count limit failed")
		assert.Contains(t, logs.String(), "kubestore: deleted_objects body limit failed")
	})
	t.Run("history", func(t *testing.T) {
		s := newTestStore(t)
		addDeletedObject(t, s, "old", 10, 0, 0)
		addDeletedObject(t, s, "new", 20, time.Now().UnixMilli(), 0)
		failWrites(t, s, "phase_history", "DELETE")
		f := openFileOf(t, s)
		logs := captureWarnings(f)

		trimDeletedObjects(context.Background(), f, ret, 2)

		assert.Contains(t, logs.String(), "kubestore: deleted_objects age limit failed")
		assert.Contains(t, logs.String(), "kubestore: deleted_objects count limit failed")
		assert.Equal(t, [][]any{{"old", int64(0)}, {"new", int64(0)}}, deletedUIDs(t, s))
	})
}

// The limits on deleted objects run with the history limits: a sweep a write started leaves
// an expired row alone.
func TestAWokenSweepLeavesTheDeletedObjects(t *testing.T) {
	t.Parallel()

	s := openOverPhaseHistory(t, Retention{HistoryTTL: time.Hour, HistorySweepInterval: time.Nanosecond,
		Interval: time.Hour})
	addDeletedObject(t, s, "expired", 10, 0, 0)

	wakeAndAwaitSweep(t, s)

	assert.Equal(t, [][]any{{"expired", int64(0)}}, deletedUIDs(t, s))
}

// A deleted object's histories keep their newest row past HistoryTTL for as long as its row
// stays, as a live object's do; one that ended in a removal past it goes whole.
func TestADeletedObjectsHistoryKeepsItsNewestRow(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	old := time.Now().Add(-48 * time.Hour).UnixMilli()
	addDeletedObject(t, s, "uid-1", 20, time.Now().UnixMilli(), 0)
	_, err := db(t, s).ExecContext(context.Background(), `DELETE FROM phase_history`)
	require.NoError(t, err)
	addPhaseRow(t, s, "uid-1", 1, old, "Pending")
	addPhaseRow(t, s, "uid-1", 2, old, "Running")
	for seq, removed := range []int{0, 1} {
		_, err := db(t, s).ExecContext(context.Background(),
			`INSERT INTO condition_history (object_uid, type, seq, at, removed) VALUES ('uid-1', 'Ready', ?, ?, ?)`,
			int64(seq+3), old, removed)
		require.NoError(t, err)
	}

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryTTL: time.Hour, DeletedObjectsMax: 10}, historyBatches)

	assert.Equal(t, map[string][]int64{"uid-1": {2}}, historySeqs(t, s, "phase_history"))
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM condition_history`))
	assert.Equal(t, [][]any{{"uid-1", int64(0)}}, deletedUIDs(t, s))
}

// The limits on deleted objects find their rows through the table's indexes: a batch of the
// age limit seeks to the rows it removes, and one of the count limit steps over the index's
// newest entries to its cutoff, then seeks, rather than reading a row.
func TestTheDeletedObjectLimitsSearchTheirIndexes(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for id, c := range map[stmtID]struct {
		plan string
		args []any
	}{
		stmtTrimDeletedObjectsByAge:   {`SEARCH deleted_objects USING INDEX deleted_objects_at \(at<\?\)`, []any{int64(0), int64(1)}},
		stmtTrimDeletedObjectsByCount: {`(?s)SEARCH deleted_objects USING COVERING INDEX deleted_objects_seq \(seq<\?\).*SCAN deleted_objects USING COVERING INDEX deleted_objects_seq`, []any{int64(0), int64(1)}},
		stmtTrimDeletedBodies:         {`SCAN deleted_objects USING INDEX deleted_objects_seq`, []any{int64(0), int64(1)}},
	} {
		assert.Regexp(t, c.plan, queryPlan(t, s, statements[id].Text, c.args...), id)
	}
}

// addDeletedPods records Pods from to to as deleted now, each with a Pod's ten history rows,
// at positions past any a store's own write takes in a benchmark.
func addDeletedPods(b *testing.B, f *file, from, to int) {
	b.Helper()
	ctx := context.Background()
	_, err := f.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT ?1 UNION ALL SELECT i + 1 FROM n WHERE i < ?2)
		INSERT INTO deleted_objects (uid, api_version, kind, namespace, name, created_at, seq, at, relisted)
		SELECT printf('%036d', i), 'v1', 'Pod', 'prod', printf('api-%d', i), 0, 1000000 + i, ?3, 0 FROM n`,
		from, to, time.Now().UnixMilli())
	require.NoError(b, err)
	_, err = f.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT ?1 UNION ALL SELECT i + 1 FROM n WHERE i < ?2)
		INSERT INTO condition_history (object_uid, type, seq, at, status, removed)
		SELECT printf('%036d', i), 'Type' || t.value, 1000000 + i, 0, 'True', 0 FROM n, json_each('[1,2,3,4,5,6,7,8,9,10]') t`,
		from, to)
	require.NoError(b, err)
}

// podLife is templatePod uid at step of its life: 0 not yet scheduled, 1 scheduled with its
// containers creating, 2 running and ready, its network plugin's annotations set, 3 terminating
// with its containers ended. Steps 1 and 2 are each a spec change.
func podLife(uid string, step int) *unstructured.Unstructured {
	u := templatePod("v1", uid)
	u.SetResourceVersion(strconv.Itoa(step + 1))
	if step == 0 {
		unstructured.RemoveNestedField(u.Object, "spec", "nodeName")
	}
	if step >= 2 {
		annotations := u.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations["cni.projectcalico.org/containerID"] = "4f1c0e9a7b3d2c6e8f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e"
		annotations["cni.projectcalico.org/podIP"] = "10.244.1.17/32"
		annotations["cni.projectcalico.org/podIPs"] = "10.244.1.17/32"
		u.SetAnnotations(annotations)
	}
	status := u.Object["status"].(map[string]any)
	if step == 2 {
		return u
	}
	conditions := status["conditions"].([]any)
	for _, c := range conditions {
		c.(map[string]any)["status"] = "False"
	}
	for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
		for _, c := range status[field].([]any) {
			c := c.(map[string]any)
			c["ready"] = false
			if step <= 1 {
				c["state"] = map[string]any{"waiting": map[string]any{"reason": "PodInitializing"}}
				delete(c, "containerID")
			} else {
				c["state"] = map[string]any{"terminated": map[string]any{"reason": "Completed", "exitCode": int64(0)}}
			}
		}
	}
	if step <= 1 {
		status["phase"] = "Pending"
		conditions[len(conditions)-1].(map[string]any)["status"] = "True"
	}
	return u
}

// One run of the limits on deleted objects over a cache holding DefaultRetention's limit, each
// a Pod with ten history rows: one with nothing to trim, one that trims a full batch past
// the count limit, with its history, and one that drops twice the body budget's worth of the
// largest bodies kept. The setup first reports what a deleted object takes on
// disk, its history and indexes included, written through the store's own paths: a Pod
// through its life (podLife), one whose status flipped seven times, and a top-level Deployment
// with its body.
func BenchmarkTrimDeletedObjects(b *testing.B) {
	s := newTestStore(b)
	f, err := s.file()
	require.NoError(b, err)
	ctx := context.Background()

	const sample = 200
	flipping := func(uid string, step int) *unstructured.Unstructured {
		u := templatePod("v1", uid)
		flipStatus(u, step%2 == 0)
		u.SetResourceVersion(strconv.Itoa(step + 1))
		return u
	}
	deployment := func(uid string, _ int) *unstructured.Unstructured {
		u := templatePod("apps/v1", uid)
		spec := u.Object["spec"]
		u.Object = map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": u.Object["metadata"],
			"spec": map[string]any{"replicas": int64(3), "template": map[string]any{"spec": spec}}}
		u.SetOwnerReferences(nil)
		return u
	}
	for n, c := range []struct {
		name  string
		k     Kind
		body  func(uid string, step int) *unstructured.Unstructured
		steps int
	}{
		{"a Pod through its life", podKind, podLife, 4},
		{"a Pod whose status flipped seven times", Kind{APIVersion: "v1", Kind: "FlippingPod", Resource: "flippingpods"}, flipping, 7},
		{"a top-level Deployment", deploymentKind, deployment, 1},
	} {
		before := keptPageBytes(b, f)
		page := make([]*unstructured.Unstructured, sample)
		for step := range c.steps {
			for i := range page {
				// The cluster's uids, its own and its owners', are 36-character UUIDs, which a
				// deleted object's rows and indexes each hold.
				u := c.body(fmt.Sprintf("%s-%03d", c.k.Kind, i), step)
				u.SetUID(types.UID(fmt.Sprintf("%08x-%04x-4000-8000-%012x", n, i, i)))
				refs := u.GetOwnerReferences()
				for j := range refs {
					refs[j].UID = types.UID(fmt.Sprintf("%08x-%04x-4000-9000-%012x", n, i, j))
				}
				u.SetOwnerReferences(refs)
				page[i] = u
			}
			session, err := s.BeginReplace(c.k)
			require.NoError(b, err)
			require.NoError(b, session.WritePage(ctx, page))
			_, err = session.Commit(ctx, "1")
			require.NoError(b, err)
		}
		session, err := s.BeginReplace(c.k)
		require.NoError(b, err)
		_, err = session.Commit(ctx, "2")
		require.NoError(b, err)
		b.Logf("%s: %.0f bytes a deleted object", c.name, float64(keptPageBytes(b, f)-before)/sample)
	}

	// The rest are synthetic. The sample's are the first rows by seq, so the cache holds exactly
	// the limit.
	next := DefaultRetention.DeletedObjectsMax - 3*sample
	addDeletedPods(b, f, 1, next)
	ret := DefaultRetention

	b.Run("nothing to trim", func(b *testing.B) {
		for b.Loop() {
			trimDeletedObjects(ctx, f, ret, deletedObjectsBatch)
		}
	})
	b.Run("a full batch", func(b *testing.B) {
		for b.Loop() {
			b.StopTimer()
			// Past every row added so far, however often the benchmark runs.
			addDeletedPods(b, f, next+1, next+deletedObjectsBatch)
			next += deletedObjectsBatch
			b.StartTimer()

			trimDeletedObjects(ctx, f, ret, deletedObjectsBatch)
		}
	})
	// Twice the budget in bodies of the largest size kept, so a run drops a full batch of them.
	b.Run("bodies past the budget", func(b *testing.B) {
		for b.Loop() {
			b.StopTimer()
			_, err := f.db.ExecContext(ctx, `UPDATE deleted_objects SET raw_json = zeroblob(?1) WHERE uid IN (
				SELECT uid FROM deleted_objects ORDER BY seq DESC LIMIT ?2)`,
				deletedBodyMaxBytes, 2*ret.DeletedBodiesMaxBytes/deletedBodyMaxBytes)
			require.NoError(b, err)
			b.StartTimer()

			trimDeletedObjects(ctx, f, ret, deletedObjectsBatch)
		}
	})
}

// addSpecChange writes one spec_changes row as the writer would.
func addSpecChange(t *testing.T, s *Store, uid string, seq, at int64) {
	t.Helper()
	_, err := db(t, s).ExecContext(context.Background(), `
		INSERT INTO spec_changes (object_uid, seq, at, relisted, changes, truncated) VALUES (?, ?, ?, 0, '[]', 0)`, uid, seq, at)
	require.NoError(t, err)
}

// Unlike a status history, an object's newest change goes with the rest past the age limit:
// the current spec is the object's own body.
func TestTheAgeLimitTakesEveryOldSpecChange(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	old := time.Now().Add(-2 * time.Hour).UnixMilli()
	addSpecChange(t, s, "only", 1, old)
	addSpecChange(t, s, "mixed", 2, old)
	addSpecChange(t, s, "mixed", 3, time.Now().UnixMilli())

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryTTL: time.Hour}, historyBatches)

	assert.Equal(t, map[string][]int64{"mixed": {3}}, historySeqs(t, s, "spec_changes"))
}

// A batch of the spec changes' age limit takes at most its size.
func TestASpecChangeAgeLimitBatchTakesAtMostItsSize(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	for seq := range int64(3) {
		addSpecChange(t, s, "busy", seq+1, 10)
	}

	_, err := db(t, s).ExecContext(context.Background(), statements[stmtTrimSpecChangesByAge].Text,
		time.Now().UnixMilli(), 2)

	require.NoError(t, err)
	assert.Len(t, historySeqs(t, s, "spec_changes")["busy"], 1)
}

// A backlog of old spec changes many batches long goes in one run.
func TestTheAgeLimitTakesASpecChangeBacklogBatchByBatch(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	for seq := range int64(5) {
		addSpecChange(t, s, "busy", seq+1, 10)
	}
	addSpecChange(t, s, "busy", 6, time.Now().UnixMilli())

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryTTL: time.Hour}, historyBatch{rows: 2, histories: 1})

	assert.Equal(t, map[string][]int64{"busy": {6}}, historySeqs(t, s, "spec_changes"))
}

func TestTheRowLimitKeepsEachObjectsNewestSpecChanges(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	for seq := range int64(5) {
		addSpecChange(t, s, "busy", seq+1, 0)
	}
	addSpecChange(t, s, "quiet", 6, 0)

	trimHistory(context.Background(), openFileOf(t, s), Retention{HistoryMaxRows: 2}, historyBatches)

	assert.Equal(t, map[string][]int64{"busy": {4, 5}, "quiet": {6}}, historySeqs(t, s, "spec_changes"))
}

func TestTrimmingADeletedObjectTakesItsSpecChanges(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	changedDeployment(t, s, "d-1")
	deleteDeployment(t, s, "d-1")
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE deleted_objects SET at = 0`)
	require.NoError(t, err)

	trimDeletedObjects(context.Background(), openFileOf(t, s), Retention{HistoryTTL: 24 * time.Hour}, deletedObjectsBatch)

	assert.Empty(t, specChanges(t, s, "d-1"))
	requireHistoryReachable(t, s)
}

// A deleted event older than HistoryTTL goes; a newer one stays.
func TestTheAgeLimitTakesAnOldDeletedEvent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	applyAll(t, s, eventsKind, saying("ev-old", "evicted"), saying("ev-new", "pulled"))
	for _, uid := range []string{"ev-old", "ev-new"} {
		require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, saying(uid, "")))
	}
	_, err := db(t, s).ExecContext(ctx, `UPDATE deleted_events SET at = ? WHERE uid = 'ev-old'`,
		time.Now().Add(-48*time.Hour).UnixMilli())
	require.NoError(t, err)

	trimDeletedEvents(ctx, openFileOf(t, s), Retention{HistoryTTL: time.Hour}, 2)

	assert.Equal(t, [][]any{{"deleted_events", "ev-new"}}, eventUIDs(t, s))
}

// addDeletedEvents writes a deleted_events row of each type, as a kept delete leaves it: the
// first as ev-1 at seq 10, the next as ev-2 at seq 20. A nil type is an event with no type.
func addDeletedEvents(t *testing.T, s *Store, types ...any) {
	t.Helper()
	for i, typ := range types {
		_, err := db(t, s).ExecContext(context.Background(), `
			INSERT INTO deleted_events (uid, type, reason, message, seq, at)
			VALUES ('ev-' || ?1, ?2, 'BackOff', 'restarting', 10 * ?1, ?3)`,
			i+1, typ, time.Now().UnixMilli())
		require.NoError(t, err)
	}
}

// deletedEventUIDs is every uid deleted_events holds, in order.
func deletedEventUIDs(t *testing.T, s *Store) []string {
	t.Helper()
	uids := []string{}
	for _, row := range rowsOf(t, s, `SELECT uid FROM deleted_events ORDER BY uid`) {
		uids = append(uids, row[0].(string))
	}
	return uids
}

// Each cap keeps the newest of its own events by position, and an event with no type counts
// as other.
func TestEachCapKeepsItsNewestDeletedEvents(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	addDeletedEvents(t, s, "Warning", "Normal", "Warning", "Normal", "Warning", nil)

	trimDeletedEvents(context.Background(), openFileOf(t, s),
		Retention{DeletedWarningEventsMax: 2, DeletedOtherEventsMax: 2}, 2)

	assert.Equal(t, []string{"ev-3", "ev-4", "ev-5", "ev-6"}, deletedEventUIDs(t, s))
}

// A burst of Normal events cannot push out the Warning ones.
func TestAFullOtherCapTakesNoWarningEvent(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	addDeletedEvents(t, s, "Warning", "Normal", "Warning", "Normal", "Normal")

	trimDeletedEvents(context.Background(), openFileOf(t, s), Retention{DeletedOtherEventsMax: 1}, 2)

	assert.Equal(t, []string{"ev-1", "ev-3", "ev-5"}, deletedEventUIDs(t, s))
}

// A prune gives every event it removes one seq. A cap trimming it over several batches leaves
// exactly its number of rows, those with the highest uids.
func TestACapTrimsOnePruneToItsHighestUIDs(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	relist(t, s, eventsKind, firing("ev-1", "1", 1), firing("ev-2", "2", 1), firing("ev-3", "3", 1),
		firing("ev-4", "4", 1), firing("ev-5", "5", 1))
	relist(t, s, eventsKind)
	require.Len(t, rowsOf(t, s, `SELECT DISTINCT seq FROM deleted_events`), 1)

	trimDeletedEvents(context.Background(), openFileOf(t, s), Retention{DeletedOtherEventsMax: 2}, 1)

	assert.Equal(t, []string{"ev-4", "ev-5"}, deletedEventUIDs(t, s))
}

// The deleted events' limits run with the history limits.
func TestTrimHistoryBoundsTheDeletedEvents(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	addDeletedEvents(t, s, "Warning", "Warning", "Normal", "Normal")

	trimHistory(context.Background(), openFileOf(t, s), Retention{DeletedWarningEventsMax: 1, DeletedOtherEventsMax: 1}, historyBatches)

	assert.Equal(t, []string{"ev-2", "ev-4"}, deletedEventUIDs(t, s))
}

// A zero limit is one the manager was not given: it keeps every deleted event.
func TestZeroLimitsKeepEveryDeletedEvent(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	addDeletedEvents(t, s, "Warning", "Normal")
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE deleted_events SET at = 0`)
	require.NoError(t, err)

	trimHistory(context.Background(), openFileOf(t, s), Retention{}, historyBatches)

	assert.Equal(t, []string{"ev-1", "ev-2"}, deletedEventUIDs(t, s))
}

// Each deleted-event limit that fails is logged by name and leaves the others to run.
func TestTheDeletedEventLimitsWarnOfATrimTheyCannotMake(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	swapTable(t, s, "deleted_events", `SELECT 'ev-1' AS uid, 'Warning' AS type, 1 AS seq, 0 AS at
		UNION ALL SELECT 'ev-2', 'Normal', 2, 0`)
	f := openFileOf(t, s)
	logs := captureWarnings(f)

	trimDeletedEvents(context.Background(), f,
		Retention{HistoryTTL: time.Hour, DeletedWarningEventsMax: 1, DeletedOtherEventsMax: 1}, 2)

	assert.Contains(t, logs.String(), "kubestore: deleted_events age limit failed")
	assert.Contains(t, logs.String(), "kubestore: deleted_events Warning limit failed")
	assert.Contains(t, logs.String(), "kubestore: deleted_events other limit failed")
}

// The deleted events' limits find their rows through the table's indexes, reading no row: the
// age limit seeks to the rows it removes, and each cap steps over its own partial index's newest
// entries to its cutoff, then seeks.
func TestTheDeletedEventLimitsSearchTheirIndexes(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for id, plan := range map[stmtID]string{
		stmtTrimDeletedEventsByAge:          `SEARCH deleted_events USING COVERING INDEX deleted_events_at \(at<\?\)`,
		stmtTrimDeletedWarningEventsByCount: `(?s)SEARCH deleted_events USING COVERING INDEX deleted_events_warning_seq \(seq<\?\).*SCAN deleted_events USING COVERING INDEX deleted_events_warning_seq`,
		stmtTrimDeletedOtherEventsByCount:   `(?s)SEARCH deleted_events USING COVERING INDEX deleted_events_other_seq \(seq<\?\).*SCAN deleted_events USING COVERING INDEX deleted_events_other_seq`,
	} {
		assert.Regexp(t, plan, queryPlan(t, s, statements[id].Text, int64(0), int64(1)), id)
	}
}

// addDeletedEventRows records events from to to, each of type typ, as deleted now, at positions
// past any a store's own write takes in a benchmark. Their uids never meet pulled's.
func addDeletedEventRows(b *testing.B, f *file, typ string, from, to int) {
	b.Helper()
	ctx := context.Background()
	_, err := f.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT ?1 UNION ALL SELECT i + 1 FROM n WHERE i < ?2)
		INSERT INTO deleted_events (uid, name, involved_uid, involved_kind, involved_ns, involved_name, type,
		  reason, message, first_seen, last_seen, count, reporting_controller, reporting_instance, seq, at)
		SELECT printf('%08x-0000-4000-8000-%012x', i, i), printf('api-%d.1879c2a4f3e1b2d0', i),
		  printf('%08x-0000-4000-9000-%012x', i, i), 'Pod', 'prod', printf('api-%d', i), ?4,
		  CASE WHEN ?4 = 'Warning' THEN 'BackOff' ELSE 'Pulled' END,
		  CASE WHEN ?4 = 'Warning' THEN printf('Back-off restarting failed container api in pod api-%d_prod(%08x)', i, i)
		       ELSE printf('Container image "registry.example.com/api:%d" already present on machine', i) END,
		  ?3, ?3, 1, 'kubelet', printf('node-%d', i % 50), 1000000 + i, ?3 FROM n`,
		from, to, time.Now().UnixMilli(), typ)
	require.NoError(b, err)
}

// pulled is an event a kubelet writes for every container it starts.
func pulled(i int) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"uid": fmt.Sprintf("%08x-0000-4000-a000-%012x", i, i),
			"name": fmt.Sprintf("api-%d.1879c2a4f3e1b2d0", i), "namespace": "prod", "resourceVersion": "1"},
		"involvedObject": map[string]any{"uid": fmt.Sprintf("%08x-0000-4000-b000-%012x", i, i), "kind": "Pod",
			"namespace": "prod", "name": fmt.Sprintf("api-%d", i)},
		"type": "Normal", "reason": "Pulled",
		"message":        fmt.Sprintf(`Container image "registry.example.com/api:%d" already present on machine`, i),
		"firstTimestamp": "2026-08-01T00:00:00Z", "lastTimestamp": "2026-08-01T00:00:00Z",
		"source": map[string]any{"component": "kubelet", "host": fmt.Sprintf("node-%d", i%50)},
	})
}

// One run of the deleted events' limits over a cache holding DefaultRetention's caps: one with
// nothing to trim, and one that trims a full batch past the other cap.
// Then a relist's prune of 20,000 events, which copies each into deleted_events in the one
// write transaction the prune holds, over the same cache each time.
func BenchmarkTrimDeletedEvents(b *testing.B) {
	s := newTestStore(b)
	f, err := s.file()
	require.NoError(b, err)
	ctx := context.Background()
	ret := DefaultRetention
	// next is the first number no event has taken.
	next := 1 + ret.DeletedWarningEventsMax + ret.DeletedOtherEventsMax
	addDeletedEventRows(b, f, "Warning", 1, ret.DeletedWarningEventsMax)
	addDeletedEventRows(b, f, "Normal", 1+ret.DeletedWarningEventsMax, next-1)

	b.Run("nothing to trim", func(b *testing.B) {
		for b.Loop() {
			trimDeletedEvents(ctx, f, ret, deletedEventsBatch)
		}
	})
	b.Run("a full batch", func(b *testing.B) {
		for b.Loop() {
			b.StopTimer()
			addDeletedEventRows(b, f, "Normal", next, next+deletedEventsBatch-1)
			next += deletedEventsBatch
			b.StartTimer()

			trimDeletedEvents(ctx, f, ret, deletedEventsBatch)
		}
	})
	b.Run("a 20,000-event prune", func(b *testing.B) {
		page := make([]*unstructured.Unstructured, 20_000)
		for b.Loop() {
			b.StopTimer()
			for i := range page {
				page[i] = pulled(next + i)
			}
			next += len(page)
			session, err := s.BeginReplace(eventsKind)
			require.NoError(b, err)
			require.NoError(b, session.WritePage(ctx, page))
			_, err = session.Commit(ctx, "1")
			require.NoError(b, err)
			session, err = s.BeginReplace(eventsKind)
			require.NoError(b, err)
			b.StartTimer()

			_, err = session.Commit(ctx, "2")
			require.NoError(b, err)

			b.StopTimer()
			_, err = f.db.ExecContext(ctx, `DELETE FROM deleted_events WHERE uid GLOB '*-a000-*'`)
			require.NoError(b, err)
			_, err = f.db.ExecContext(ctx, `DELETE FROM deletes`)
			require.NoError(b, err)
			b.StartTimer()
		}
	})
}
