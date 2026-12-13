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

// The per-file janitor: what one cache's own tables hold, and how the file hands pages
// back to the OS.
package kubestore

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlitepool"
)

// vacuumPagesPerSweep bounds the free pages one vacuum hands back (2MiB at a 4KiB page). At
// the slowest rate measured, 68µs a page, that holds the writer about 35ms, under the 40ms a
// batch of trimDeletedObjects holds it for.
const vacuumPagesPerSweep = 512

// A sweep vacuums only a freelist above both freePagesFloor pages and 1/freePagesFloorDivisor
// of the file, so a churning cache keeps the pages its next inserts reuse.
const (
	freePagesFloor        = 256
	freePagesFloorDivisor = 8
)

// Retention is what the janitor's own tables hold, deleted events among them. Live events are
// absent on purpose: their retention is the server's, mirrored by the relist's prune.
type Retention struct {
	// HistoryTTL is how long a row of a history is kept. The newest row of a phase,
	// condition or container history is kept however old it is, unless it records that
	// the phase or condition went away: then the whole history goes. A spec change keeps
	// no newest row. A deleted object is kept as long, from its delete, and its history
	// goes with it. A deleted event is kept as long, from its delete. Zero keeps every row.
	HistoryTTL time.Duration
	// HistoryMaxRows is how many rows each history keeps, newest first, so a container that
	// crash-loops for weeks cannot fill the cache. Zero keeps every row.
	HistoryMaxRows int
	// DeletedObjectsMax is how many deleted objects are kept, newest by position, each with
	// its history. Zero keeps every one.
	DeletedObjectsMax int
	// DeletedWarningEventsMax is how many deleted Warning events are kept, newest by position.
	// Zero keeps every one.
	DeletedWarningEventsMax int
	// DeletedOtherEventsMax is how many other deleted events are kept, newest by position, apart
	// from the Warning ones so a burst of Normal events cannot push those out. Zero keeps every
	// one.
	DeletedOtherEventsMax int
	// DeletedBodiesMaxBytes caps the deleted objects' kept bodies summed, by their compressed
	// size: past it the oldest bodies go and their rows stay. Between runs the sum can pass
	// it. Zero keeps every body.
	DeletedBodiesMaxBytes int64
	// HistorySweepInterval is how often the history, deleted-object and deleted-event limits
	// run. They read far more than they delete, on the cache's one write connection. Zero runs
	// them on every tick.
	HistorySweepInterval time.Duration
	// DeletesTTL caps the deletes log. By age rather than by count, because what it
	// bounds is how stale a reader's cursor may be before it has to diff again. The trim
	// runs on the tick, so an entry can outlive it by an Interval. Zero keeps everything.
	DeletesTTL time.Duration
	// Interval is the sweep cadence. Zero runs no janitor at all, which is what a test
	// about anything else opens its manager with.
	Interval time.Duration
	// SizeLimit caps the bytes of the pages the cache has in use, the sum Stats.LiveBytes
	// reports. Free pages and the write-ahead log are not counted: both hold no data the
	// cache keeps. Zero is unbounded. The limit is soft: a sweep is what notices, so a cache
	// overshoots by whatever the cluster sends between one sweep and the next.
	SizeLimit int64
}

// gib is one gibibyte, the unit SizeLimit is set in.
const gib = 1 << 30

// DefaultRetention is the production setting.
var DefaultRetention = Retention{
	HistoryTTL:            30 * 24 * time.Hour,
	HistoryMaxRows:        100,
	DeletedObjectsMax:     13_000,
	DeletedBodiesMaxBytes: 64 << 20,
	// Provisional, from the size budget alone: about 100 MB at the measured 675 bytes a row.
	DeletedWarningEventsMax: 50_000,
	DeletedOtherEventsMax:   100_000,
	HistorySweepInterval:    time.Hour,
	DeletesTTL:              time.Hour,
	Interval:                5 * time.Minute,
	SizeLimit:               2 * gib,
}

// runJanitor sweeps until ctx is cancelled; a sweep that fails is retried by the next one.
// Three things wake it: a write, so a cache filling fast is measured within seconds; the
// ticker, for the checkpoints and vacuums that move a file's size with no write behind
// them, and for the trims; and the next status to expire, which it rereads (podrecovery.go).
// The first sweep runs here rather than in the open that spawned this goroutine: inline it
// would vacuum under m.mu, which Clear holds across close → unlink → reopen and Stats holds
// for its whole measurement.
func runJanitor(ctx context.Context, f *file, ret Retention) {
	// The statuses that expired while the file was closed come first, before the trims, which
	// can take long; the trims run before the sweep, so its vacuum hands back what they free.
	expiries := expiryTimer(ctx, f)
	trimHistory(ctx, f, ret, historyBatches)
	trimmedAt := time.Now()
	trimDeletesLog(ctx, f, ret)
	sweep(ctx, f, ret)

	t := time.NewTicker(ret.Interval)
	defer t.Stop()
	for {
		ticked := false
		select {
		case <-ctx.Done():
			return
		case <-expiries:
		case <-t.C:
			ticked = true
		case <-f.janitorWakeups:
		}
		// Every commit wakes the janitor, so a status a write set to expire arms the timer here.
		expiries = expiryTimer(ctx, f)
		// The trims never run on a wake: a busy cluster wakes the janitor after nearly every
		// commit, and each trim reads its whole table.
		if ticked {
			if time.Since(trimmedAt) >= ret.HistorySweepInterval {
				trimHistory(ctx, f, ret, historyBatches)
				trimmedAt = time.Now()
			}
			trimDeletesLog(ctx, f, ret)
		}
		sweep(ctx, f, ret)
	}
}

// trimDeletesLog removes the deletes log's entries past DeletesTTL.
func trimDeletesLog(ctx context.Context, f *file, ret Retention) {
	// A zero TTL is a table this manager was not given a retention for, and the fields are
	// independent — so a partial Retention must leave each unset one alone. Without the
	// guard the cutoff is now, which trims the whole table: for deletes that also raises
	// every kind's trimmedThrough to the head of the log, invalidating every reader's cursor
	// at once.
	if ret.DeletesTTL <= 0 {
		return
	}
	if err := trimDeletes(ctx, f, time.Now().Add(-ret.DeletesTTL).UnixMilli()); err != nil {
		warn(ctx, f, "kubestore: deletes sweep failed", err)
	}
}

// sweep is one janitor pass, on a tick or a wake: hand freed pages back to the OS, then
// check the cache against its size limit. Sweeps are ordinary writes, so they serialize
// with the syncs behind the writer pool's single connection.
//
// A sweep that leaves the freelist above the floor wakes the janitor again, so a backlog
// drains in consecutive bites with the writer free between them: an idle cache writes
// nothing, and the tick alone would take hours.
func sweep(ctx context.Context, f *file, ret Retention) {
	backlog := reclaim(ctx, f)
	checkSizeLimit(ctx, f, ret.SizeLimit)
	if backlog {
		f.wakeJanitor()
	}
}

// reclaim takes one bite of a freelist above the floor and reports whether the freelist is
// still above it. A step that fails ends it, and the tick or the next commit tries again.
//
// It first checkpoints a log that is owed one or is due one. While a reader holds that
// checkpoint back it takes no bite: each would only grow a log nothing can move. One
// checkpoint that fails is all it tries: the reader that held it holds the rest of the sweep
// too, and each try takes the writer.
func reclaim(ctx context.Context, f *file) bool {
	if f.checkpointOwed || logDueACheckpoint(f) {
		f.checkpointOwed = !checkpoint(ctx, f)
	}
	if f.checkpointOwed {
		return false
	}
	// Under auto_vacuum=INCREMENTAL this walks only the freelist. THE FREELIST decides,
	// never what this sweep itself deleted — the writers that actually free pages (a
	// relist's prune, ClearKind, a Remove) do not vacuum, so a rows-deleted gate would
	// strand the file at its high-water mark forever.
	freePages, err := freelistCount(ctx, f)
	if err != nil {
		return false
	}
	if above, err := aboveFloor(ctx, f, freePages); err != nil || !above {
		return false
	}
	if err := vacuum(ctx, f, freePages); err != nil {
		return false
	}
	// The vacuum shrinks the database only once its truncation leaves the log.
	f.checkpointOwed = !checkpoint(ctx, f)
	if f.checkpointOwed {
		return false
	}
	// Read again, not predicted: a vacuum can also drop a pointer-map page.
	if freePages, err = freelistCount(ctx, f); err != nil { // coverage:ignore the vacuum and the checkpoint before it reached the same database
		return false
	}
	above, err := aboveFloor(ctx, f, freePages)
	return err == nil && above
}

// logDueACheckpoint reports whether the log is larger than its database or than the writer's
// journal_size_limit. SQLite's own checkpoints reuse a log and never shrink it, so one that
// grew under a reader would keep its size until the close. The writer cuts a log past its
// limit back only on its next write, and a cache can go quiet after a large transaction.
func logDueACheckpoint(f *file) bool {
	usage, err := statDiskUsage(f.path)
	return err == nil && (usage.wal > usage.db || usage.wal > sqlitepool.JournalSizeLimit)
}

// freelistCount is how many pages the file holds free, read on the reader: the writer is
// taken only to vacuum and to checkpoint.
func freelistCount(ctx context.Context, f *file) (int64, error) {
	var pages int64
	if err := f.readDB.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&pages); err != nil {
		warn(ctx, f, "kubestore: freelist_count failed", err)
		return 0, err
	}
	return pages, nil
}

// aboveFloor reports whether the file holds more free pages than it keeps: the larger of
// freePagesFloor and 1/freePagesFloorDivisor of its pages. The page count is read only when
// it can decide.
func aboveFloor(ctx context.Context, f *file, freePages int64) (bool, error) {
	if freePages <= freePagesFloor {
		return false, nil
	}
	var pages int64
	if err := f.readDB.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		warn(ctx, f, "kubestore: page_count failed", err)
		return false, err
	}
	return freePages > pages/freePagesFloorDivisor, nil
}

// historyBatch is how much one statement of the history limits takes, so one run holds the
// cache's one writer a statement at a time: rows for the age limit, histories for the row
// limit.
type historyBatch struct{ rows, histories int }

// historyBatches is the production setting.
var historyBatches = historyBatch{rows: 2000, histories: 50}

// trimHistory applies the limits on deleted objects and deleted events, then the age, end and
// row limits to every history table, each on its own so one that fails leaves the others to run.
// The age and row limits run in batches; the end limit sees about one row per ended history,
// and is one statement.
func trimHistory(ctx context.Context, f *file, ret Retention, batch historyBatch) {
	trimDeletedObjects(ctx, f, ret, deletedObjectsBatch)
	trimDeletedEvents(ctx, f, ret, deletedEventsBatch)
	cutoff := time.Now().Add(-ret.HistoryTTL).UnixMilli()
	for _, h := range historyTables {
		if ret.HistoryTTL > 0 {
			var ageLimit batchFunc
			if h.keepsNewest {
				ageLimit = resumedAgeBatches(ctx, f, h.ageLimit, cutoff, batch.rows)
			} else {
				ageLimit = batchesUntilNone(ctx, f, h.ageLimit, cutoff, batch.rows)
			}
			if err := inBatches(ctx, ageLimit); err != nil {
				warn(ctx, f, "kubestore: "+h.table+" age limit failed", err)
			}
			if h.ends {
				if _, err := f.set.Stmts().Exec(ctx, h.endLimit, cutoff); err != nil {
					warn(ctx, f, "kubestore: "+h.table+" end limit failed", err)
				}
			}
		}
		if ret.HistoryMaxRows > 0 {
			rowLimit := resumedRowBatches(ctx, f, h.rowLimit, ret.HistoryMaxRows, batch.histories)
			if err := inBatches(ctx, rowLimit); err != nil {
				warn(ctx, f, "kubestore: "+h.table+" row limit failed", err)
			}
		}
	}
}

// batchFunc runs one batch of a limit and reports whether it was the last.
type batchFunc func() (last bool, err error)

// inBatches runs batch until it reports it was the last, it fails, or ctx ends.
func inBatches(ctx context.Context, batch batchFunc) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if last, err := batch(); last || err != nil {
			return err
		}
	}
}

// batchesUntilNone is a limit's statement on args, the last batch the one that deletes nothing.
func batchesUntilNone(ctx context.Context, f *file, id stmtID, args ...any) batchFunc {
	return func() (bool, error) {
		n, err := execAffected(ctx, f.set.Stmts(), id, args...)
		return n == 0, err
	}
}

// resumedAgeBatches is an age limit that keeps each history's newest row, size rows to a
// batch, the last batch a short one. Each batch resumes after the last row the one before it
// took, where that one stopped its scan. The position lives only as long as the batches: a
// newest row they passed becomes trimmable once a newer row arrives.
func resumedAgeBatches(ctx context.Context, f *file, id stmtID, cutoff int64, size int) batchFunc {
	resumeAt, resumeRowid := int64(math.MinInt64), int64(math.MinInt64)
	return func() (bool, error) {
		rows, err := f.set.Stmts().Query(ctx, id, cutoff, resumeAt, resumeRowid, size)
		if err != nil {
			return false, err
		}
		n := 0
		for rows.Next() {
			var at, rowid int64
			if err := rows.Scan(&at, &rowid); err != nil { // coverage:ignore at and rowid are a STRICT table's INTEGER columns, never NULL
				rows.Close()
				return false, err
			}
			n++
			// RETURNING promises no order.
			if at > resumeAt || at == resumeAt && rowid > resumeRowid {
				resumeAt, resumeRowid = at, rowid
			}
		}
		return n < size, errors.Join(rows.Err(), rows.Close())
	}
}

// resumedRowBatches is a row limit keeping maxRows rows of each history, size histories to a
// batch, the last batch a short one. Each batch resumes after the last history the one before
// it trimmed, so a run reads the index once and ends however fast the writer adds rows.
func resumedRowBatches(ctx context.Context, f *file, id stmtID, maxRows, size int) batchFunc {
	var resume any // NULL until the first batch: start from the first history.
	return func() (bool, error) {
		rows, err := f.set.Stmts().Query(ctx, id, maxRows, size, resume)
		if err != nil {
			return false, err
		}
		columns, err := rows.Columns()
		if err != nil { // coverage:ignore a statement that ran has its columns
			rows.Close()
			return false, err
		}
		var last []string
		histories := map[string]bool{}
		for rows.Next() {
			key := make([]string, len(columns))
			ptrs := make([]any, len(key))
			for i := range key {
				ptrs[i] = &key[i]
			}
			if err := rows.Scan(ptrs...); err != nil { // coverage:ignore a key is a STRICT table's NOT NULL TEXT columns
				rows.Close()
				return false, err
			}
			histories[strings.Join(key, "\x00")] = true
			// RETURNING promises no order.
			if slices.Compare(key, last) > 0 {
				last = key
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil { // coverage:ignore RETURNING makes every change at the first step, which Query takes
			return false, err
		}
		lastJSON, err := json.Marshal(last)
		if err != nil { // coverage:ignore a list of strings always marshals
			return false, err
		}
		resume = string(lastJSON)
		return len(histories) < size, nil
	}
}

// deletedObjectsBatch is how many deleted objects one transaction of their limits removes,
// with their history, so one run holds the cache's one writer a batch at a time.
const deletedObjectsBatch = 1000

// trimDeletedObjects applies the age and count limits to deleted_objects, batch rows to a
// transaction, then the body budget. Each limit is a step of its own, so one that fails leaves
// the others to run.
func trimDeletedObjects(ctx context.Context, f *file, ret Retention, batch int) {
	if ret.HistoryTTL > 0 {
		cutoff := time.Now().Add(-ret.HistoryTTL).UnixMilli()
		if err := trimDeletedObjectsBy(ctx, f, batch, stmtTrimDeletedObjectsByAge, cutoff); err != nil {
			warn(ctx, f, "kubestore: deleted_objects age limit failed", err)
		}
	}
	if ret.DeletedObjectsMax > 0 {
		if err := trimDeletedObjectsBy(ctx, f, batch, stmtTrimDeletedObjectsByCount, ret.DeletedObjectsMax); err != nil {
			warn(ctx, f, "kubestore: deleted_objects count limit failed", err)
		}
	}
	if ret.DeletedBodiesMaxBytes > 0 {
		// A batch at a time: a budget far exceeded would otherwise free a GiB under the one writer.
		if err := execInBatches(ctx, f, batch, stmtTrimDeletedBodies, ret.DeletedBodiesMaxBytes); err != nil {
			warn(ctx, f, "kubestore: deleted_objects body limit failed", err)
		}
	}
}

// trimDeletedObjectsBy runs one limit's statement on args and a batch size, which deletes at
// most batch rows and returns their uids, and deletes what those uids kept in the same
// transaction, until a batch comes back short.
func trimDeletedObjectsBy(ctx context.Context, f *file, batch int, id stmtID, args ...any) error {
	args = append(args, batch)
	for {
		var n int
		err := f.set.InTx(ctx, func(st stmts) error {
			uids, err := returnedUIDs(ctx, st, id, args...)
			if err != nil {
				return err
			}
			n = len(uids)
			return deleteKeptRows(ctx, st, uids)
		})
		if err != nil || n < batch {
			return err
		}
	}
}

// deletedEventsBatch is how many deleted events one statement of their limits removes.
// BenchmarkTrimDeletedEvents puts a batch at about a twentieth of the time a 20,000-event prune
// holds the writer.
const deletedEventsBatch = 1000

// trimDeletedEvents applies the age limit and the two count limits to deleted_events, batch rows
// to a statement. Each limit is a step of its own, so one that fails leaves the others to run.
func trimDeletedEvents(ctx context.Context, f *file, ret Retention, batch int) {
	if ret.HistoryTTL > 0 {
		cutoff := time.Now().Add(-ret.HistoryTTL).UnixMilli()
		if err := execInBatches(ctx, f, batch, stmtTrimDeletedEventsByAge, cutoff); err != nil {
			warn(ctx, f, "kubestore: deleted_events age limit failed", err)
		}
	}
	if ret.DeletedWarningEventsMax > 0 {
		if err := execInBatches(ctx, f, batch, stmtTrimDeletedWarningEventsByCount, ret.DeletedWarningEventsMax); err != nil {
			warn(ctx, f, "kubestore: deleted_events Warning limit failed", err)
		}
	}
	if ret.DeletedOtherEventsMax > 0 {
		if err := execInBatches(ctx, f, batch, stmtTrimDeletedOtherEventsByCount, ret.DeletedOtherEventsMax); err != nil {
			warn(ctx, f, "kubestore: deleted_events other limit failed", err)
		}
	}
}

// execInBatches runs a limit's statement on args and a batch size, which changes at most batch
// rows, until a batch comes back short.
func execInBatches(ctx context.Context, f *file, batch int, id stmtID, args ...any) error {
	args = append(args, batch)
	for {
		n, err := execAffected(ctx, f.set.Stmts(), id, args...)
		if err != nil || n < int64(batch) {
			return err
		}
	}
}

// warn logs a sweep's failed step. The file's close cancels ctx, often mid-sweep, and a
// step that fails after it is the close, not a failure.
func warn(ctx context.Context, f *file, msg string, err error) {
	if ctx.Err() != nil {
		return
	}
	f.log.Warn(msg, "cacheID", f.cacheID, "err", err)
}

// vacuum hands at most f.vacuumPages free pages back to the OS. Bounded because the
// argument-less form reclaims the whole freelist in one statement, holding the single
// writer for as long as that takes.
func vacuum(ctx context.Context, f *file, freePages int64) error {
	pages := min(freePages, f.vacuumPages)
	if _, err := f.db.ExecContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages)); err != nil {
		warn(ctx, f, "kubestore: incremental_vacuum failed", err)
		return err
	}
	return nil
}

// checkpoint moves the write-ahead log into the database and truncates it, waiting on no
// reader, and reports whether it moved all of it. A reader still on the log, or another
// connection's checkpoint, leaves part of it behind: the next checkpoint takes the rest.
// The busy timeout is lifted for the one statement, since the writer it would hold is the
// cache's only one.
func checkpoint(ctx context.Context, f *file) bool {
	moved, err := tryCheckpoint(ctx, f)
	if err != nil {
		warn(ctx, f, "kubestore: wal_checkpoint failed", err)
	}
	return moved
}

// tryCheckpoint is checkpoint's work, on one connection so the busy timeout it lifts is the
// one the statement runs under.
func tryCheckpoint(ctx context.Context, f *file) (bool, error) {
	conn, err := f.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	var timeout int64
	if err := conn.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&timeout); err != nil { // coverage:ignore a connection just checked out fails a pragma only once it has broken
		return false, err
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA busy_timeout = 0`); err != nil { // coverage:ignore the read before it reached the same connection
		return false, err
	}
	defer func() {
		// Uncancelled: a writer left with no busy timeout would fail every contended write.
		_, err := conn.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf(`PRAGMA busy_timeout = %d`, timeout))
		if err != nil { // coverage:ignore-start only a connection that broke mid-checkpoint fails a pragma
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		} // coverage:ignore-stop
	}()
	var busy, logPages, movedPages int64
	if err := conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).
		Scan(&busy, &logPages, &movedPages); err != nil {
		return false, err
	}
	// A checkpoint another connection holds the lock for reports busy and -1 frames.
	return busy == 0 && logPages >= 0 && movedPages >= logPages, nil
}

// A sweep's verdict on the file's size, kept in file.sizeVerdict. sizeUnknown is where a
// file starts and where an unbounded manager leaves it. It is not "under": the first
// checked sweep of any file is a change and gets published — including the fresh file a
// Clear swaps in, whose release nothing else would report.
const (
	sizeUnknown int32 = iota
	sizeUnder
	sizeOver
)

// checkSizeLimit measures the cache, records whether it is over its limit, and publishes
// the verdict when it changed.
//
// The measure is the pages in use, read in one statement on the reader, so a sweep with
// nothing to vacuum never takes the writer. It does not move with the
// freelist, the log or a checkpoint a reader holds, so the verdict needs no vacuum or
// checkpoint first, and a cache stopped on it reads the same once its file is closed.
//
// A failed measurement leaves the verdict alone: answering "under" for it would publish a
// release nothing released. A closing file is not judged at all.
func checkSizeLimit(ctx context.Context, f *file, limit int64) {
	if limit <= 0 || ctx.Err() != nil {
		return
	}
	live, err := f.liveBytes(ctx)
	if err != nil {
		warn(ctx, f, "kubestore: size check failed", err)
		return
	}
	verdict := sizeUnder
	if live > limit {
		verdict = sizeOver
	}
	if f.sizeVerdict.Swap(verdict) != verdict {
		// Fails only on a closed hub: the manager shutting down under a sweep in flight.
		_ = f.sizeLimitSender.Send(f.cacheID, struct{}{})
	}
}
