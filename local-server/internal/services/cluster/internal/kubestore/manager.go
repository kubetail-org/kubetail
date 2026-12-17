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

// Package kubestore is the on-disk cache behind every ClusterCache: one SQLite file
// per cache under the manager's directory, holding the mirrored objects, events, and
// the sync bookkeeping the workers resume from. The schema is
// migrations/0001_init.sql.
//
// The Manager is the only way to a Store. The kubesync writers and the boundary's
// readers must share one file per cache — the change bus is in-memory state on it —
// and Clear has to close every claim's file before deleting it: deleting under an open
// handle does not fail on POSIX, it silently forks the world, the old handle writing to
// the unlinked inode while a fresh open starts empty. Sequencing that is only possible
// where the claims are held.
// → docs/adr/2026-08-26-cache-store-per-cache.md,
// docs/adr/2026-08-26-store-change-ping-bus.md.
package kubestore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amorey/gobus/conflate"
	"modernc.org/sqlite"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitepool"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
)

// Manager owns the caches directory and hands out refcounted Stores, keyed by the
// cache's beehive ObjectID — opaque here, and what names the file, so a beehive name's
// arbitrary text never reaches the filesystem.
type Manager struct {
	// dir is the caches directory; each cache's file is "<cacheID>.db" inside it.
	dir string
	// retention is what each open file's janitor sweeps to.
	retention Retention
	// closeBudget is how long a file's close waits for a connection still in use:
	// sqlitepool.CloseBudget, or less in a test.
	closeBudget time.Duration
	// now and after replace each file's clock and timer in a test; nil in production.
	now   func() int64
	after func(time.Duration) <-chan time.Time

	// mu guards entries, stale and removed, and is what serializes Clear against
	// OpenOrCreate/Release: a swap must never race a Store resolving its file. A clear
	// holds it across delete → create → migrate, so OpenExisting's wait for it ends with
	// its caller's context.
	mu      lock
	entries map[int64]*entry
	// stale is each cache's file whose close ran out of budget, so a connection of it may
	// still be open. SQLite's close of a file's last connection deletes the WAL by path,
	// so nothing deletes or creates the file at that path until a Clear, Remove or open
	// has waited that file's pools out. A cache has an entry or a stale file, never
	// both: an open waits the stale file out first, and every path that records one has
	// retired the entry.
	stale map[int64]*file
	// cacheOpenHub says a cache's file has come into existence, keyed by cache. A read never
	// creates one, so a watch opened before the first worker or sweep has nothing to bind
	// to and would otherwise wait out a poll.
	cacheOpenHub *conflate.Hub[int64, struct{}]
	// sizeLimitHub says a cache's size verdict has changed, keyed by cache. The manager's
	// rather than a file's: the reader watches every cache, and the file a verdict is about
	// is the one a Clear replaces.
	sizeLimitHub *conflate.Hub[int64, struct{}]
	// deleteFiles is the unlink step both clears go through, closeFile the close they and
	// the last release go through, and openFile every open of a file: seams, so a white-box
	// test can drive a clear whose files will not go or whose database will not close, and
	// an open its caller gives up on.
	deleteFiles func(path string) error
	closeFile   func(f *file) error
	openFile    func(cacheID int64) (*file, error)
	// removed is the caches Remove has retired. A beehive ObjectID is never reused, so
	// refusing one forever is the whole rule — and it is what stops a straggler pass,
	// holding a view of the cache from before its teardown, from opening a fresh file
	// nothing will ever name again.
	removed map[int64]bool
	// clears counts each cache's Clears, so a reader with no file can tell a clear from an
	// open, even once both have happened.
	clears map[int64]uint64

	// queryDriver opens every file's query connections, and bodyCalls counts the calls of
	// body() on them.
	queryDriver *sqlite.Driver
	bodyCalls   atomic.Int64

	// fingerprinter answers what each body's redacted values are fingerprinted under, nil for none.
	fingerprinter func() *Fingerprinter
}

// entry is one cache's open file and the claims on it. The file pointer is what Clear
// swaps, and a Store reads it out of the entry it claimed — which is what makes the swap
// reach live claims while a replacement entry stays theirs alone. A nil file is one
// closed for good, so a Store on a retired entry answers ErrClosed rather than reaching
// a closed *sql.DB or another claim's file.
type entry struct {
	file *file
	refs int
}

// CacheOpenChangeNotifications reports that a cache's file has come into existence, or that the
// cache was cleared or removed. The value carries nothing — the key is the whole news, and the
// reader answers it by binding, after asking Clears and Removed which it was.
type CacheOpenChangeNotifications = *conflate.Receiver[int64, struct{}]

// SizeLimitChangeNotifications carries the caches whose size verdict has changed. The key is the whole
// news; the reader answers it by calling Stats.
type SizeLimitChangeNotifications = *conflate.Receiver[int64, struct{}]

var (
	// ErrRemoved is what OpenOrCreate answers for a cache Remove retired.
	ErrRemoved = errors.New("cache store removed")
	// ErrClosed is what a Store answers once the file under it is gone — a Remove, or a
	// Clear that could not reopen. The claim is still the caller's to Release.
	ErrClosed = errors.New("cache store is closed")
)

// NewManager returns a Manager rooted at dir, whose files hold what ret says. Nothing is
// opened until OpenOrCreate. A zero Interval runs no janitor, which is what a test about
// anything but sweeping opens with.
func NewManager(dir string, ret Retention, opts ...Option) *Manager {
	return newManagerWithOptions(dir, append([]Option{withRetention(ret)}, opts...)...)
}

// Option tunes NewManager. The unexported ones are test seams.
type Option func(*Manager)

// WithFingerprinter is the source of the fingerprinter a body's redacted values are
// fingerprinted under, asked once per body. A source that answers nil, and a manager without
// one, store redactedValue.
func WithFingerprinter(fingerprinter func() *Fingerprinter) Option {
	return func(m *Manager) {
		if fingerprinter != nil {
			m.fingerprinter = fingerprinter
		}
	}
}

// withRetention is what NewManager passes.
func withRetention(ret Retention) Option {
	return func(m *Manager) { m.retention = ret }
}

// withDeleteFiles substitutes the unlink both clears go through.
func withDeleteFiles(f func(path string) error) Option {
	return func(m *Manager) { m.deleteFiles = f }
}

// withOpenFile substitutes every open of a file. fn is handed the manager, whose
// openStoreFile it may call.
func withOpenFile(fn func(m *Manager, cacheID int64) (*file, error)) Option {
	return func(m *Manager) { m.openFile = func(cacheID int64) (*file, error) { return fn(m, cacheID) } }
}

// withCloseFile substitutes the close both clears and the last release go through.
// Close calls it once per open file, at once.
func withCloseFile(fn func(f *file) error) Option {
	return func(m *Manager) { m.closeFile = fn }
}

// withCloseBudget shrinks how long a close waits for a connection still in use.
func withCloseBudget(d time.Duration) Option {
	return func(m *Manager) { m.closeBudget = d }
}

// withClock sets each file's wall clock and its janitor's timer, so a test drives a status's
// expiry.
func withClock(now func() int64, after func(time.Duration) <-chan time.Time) Option {
	return func(m *Manager) { m.now, m.after = now, after }
}

// newManagerWithOptions is NewManager plus the seams.
func newManagerWithOptions(dir string, opts ...Option) *Manager {
	m := &Manager{
		dir:           dir,
		mu:            newLock(),
		closeBudget:   sqlitepool.CloseBudget,
		entries:       map[int64]*entry{},
		stale:         map[int64]*file{},
		cacheOpenHub:  conflate.New[int64, struct{}](),
		sizeLimitHub:  conflate.New[int64, struct{}](),
		deleteFiles:   deleteStoreFiles,
		closeFile:     (*file).close,
		removed:       map[int64]bool{},
		clears:        map[int64]uint64{},
		fingerprinter: func() *Fingerprinter { return nil },
	}
	m.queryDriver = newQueryDriver(&m.bodyCalls)
	m.openFile = m.openStoreFile
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// BodyCalls is how many times the statements on m's files have called body(), each call
// a decompression: what a test bounds a statement's cost by.
func (m *Manager) BodyCalls() int64 {
	return m.bodyCalls.Load()
}

// OpenOrCreate claims cacheID's store — creating the directory, the file, and the
// schema on first touch — or joins the open one. Release the claim.
//
// The name says the dangerous half out loud: this is the writers' door. A read goes
// through OpenExisting, which never creates.
func (m *Manager) OpenOrCreate(cacheID int64) (*Store, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.openOrCreateLocked(cacheID)
}

// openOrCreateLocked is OpenOrCreate for a caller already holding the lock.
func (m *Manager) openOrCreateLocked(cacheID int64) (*Store, error) {
	if m.removed[cacheID] {
		return nil, fmt.Errorf("open cache %d: %w", cacheID, ErrRemoved)
	}
	e, ok := m.entries[cacheID]
	if !ok {
		if err := m.closeStaleLocked(cacheID); err != nil {
			return nil, fmt.Errorf("open cache %d: %w", cacheID, err)
		}
		f, err := m.openFile(cacheID)
		if err != nil {
			return nil, err
		}
		e = &entry{file: f}
		m.entries[cacheID] = e
		// Under the lock, so a waiter that registered before the entry landed cannot miss
		// it. Send never blocks and reaches no caller's code, so holding mu across it is
		// safe.
		_ = m.cacheOpenHub.Sender().Send(cacheID, struct{}{})
	}
	e.refs++
	return &Store{m: m, cacheID: cacheID, e: e}, nil
}

// ListenForCacheOpenChanges reports when cacheID's file next comes into existence, for a reader that found
// none, or when the cache is cleared or removed, which Clears and Removed then tell apart. **Close it
// when done.**
// A cache that already has a file never fires: the caller tries OpenExisting first, and this
// exists only for the gap before anything created one.
//
// Keyed at enqueue, so a cache opening never wakes a watch on another one — the same shape
// as Store.ListenForChanges, over the manager's own bus rather than a file's.
func (m *Manager) ListenForCacheOpenChanges(cacheID int64) CacheOpenChangeNotifications {
	return m.cacheOpenHub.Receiver(m.cacheOpenHub.WithKey(cacheID))
}

// Removed reports whether Remove has retired cacheID, so it will never have a file again.
func (m *Manager) Removed(cacheID int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removed[cacheID]
}

// Clears reports how many times Clear has run on cacheID. A reader that found no file reads it
// before it binds, and a later count that differs says a clear came between.
func (m *Manager) Clears(cacheID int64) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clears[cacheID]
}

// ListenForSizeLimitChanges reports every cache that crossed its size limit or came back under
// it. **Close it when done.** Edge-triggered: a reader hears that the verdict changed, and
// reads what it is now from Stats.
func (m *Manager) ListenForSizeLimitChanges() SizeLimitChangeNotifications {
	return m.sizeLimitHub.Receiver()
}

// ListenForChanges returns the change notifications for a cache someone already holds open,
// narrowed to keys — or ok false, since the feed lives on the open file and there is none. **It takes
// no claim**, so a caller cannot keep a cache alive by watching it.
//
// The condition costs nothing where it belongs: an idle cache has no writer, so it cannot
// change, so there is nothing for a feed to carry. A caller that must read an idle cache's
// contents claims it through OpenExisting instead.
func (m *Manager) ListenForChanges(cacheID int64, keys ...string) (ChangeNotifications, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	e, held := m.entries[cacheID]
	if !held || e.file == nil {
		return nil, false
	}
	return e.file.subscribe(keys...), true
}

// OpenExisting claims a cache that already has a file, or reports that none does. **It
// never creates one**: the callers are reading a cache, clearing a kind, or measuring what
// is there, and a fresh empty database — schema and sidecars and all — is exactly what none
// of them wants left behind.
//
// **The claim is bound to the file it opened**, so a Clear's swap answers ErrClosed rather
// than silently redirecting to the fresh empty one. Every caller here wants that: a reader
// would otherwise report every row it holds as gone, and a per-kind clear would delete from
// a file its transaction never targeted.
//
// A cache removed between the check and the claim answers ErrRemoved, which the caller
// retries; its file is going with the record either way.
//
// **ctx bounds the wait for the lock**, so a reader with a deadline is not held past it by a
// clear. A ctx that ends before it claims gets ctx's error and no claim. A file it
// opens is opened and migrated without ctx: a connection a cancel interrupts can outlive the
// close budget, and a pool the manager has not installed is never kept as stale.
func (m *Manager) OpenExisting(ctx context.Context, cacheID int64) (*Store, bool, error) {
	// One critical section: a clear holds the lock across delete → create → migrate, and
	// a look outside it would find no file mid-window and report a cache that is very
	// much there as gone — a clear of one kind reporting success for nothing done.
	if err := m.mu.LockContext(ctx); err != nil {
		return nil, false, fmt.Errorf("open cache %d: %w", cacheID, err)
	}
	defer m.mu.Unlock()

	if _, err := os.Stat(m.path(cacheID)); err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("open cache %d: %w", cacheID, err)
	}
	store, err := m.openOrCreateLocked(cacheID)
	if err != nil {
		// The caller's ending is what it acts on, so it is kept beside the open's failure.
		return nil, false, errors.Join(err, ctx.Err())
	}
	// The open can outlast ctx: the caller has given up, so the claim is given back.
	if err := ctx.Err(); err != nil {
		store.releaseLocked()
		return nil, false, fmt.Errorf("open cache %d: %w", cacheID, err)
	}
	store.bound = store.e.file
	return store, true, nil
}

// Clear wipes cacheID's store: close the open file if any, delete it (the -wal/-shm
// sidecars too), and reopen fresh for the claims still held. Callers stop the cache's
// workers first — the manager sequences claims, not writers.
func (m *Manager) Clear(cacheID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Counted as it begins, as Remove marks: a failed clear has still taken the file a reader
	// may have read. A reader with no file holds no subscription for the clear to close, so it
	// is told on the open signal.
	m.clears[cacheID]++
	_ = m.cacheOpenHub.Sender().Send(cacheID, struct{}{})

	path := m.path(cacheID)
	e, held := m.entries[cacheID]
	if held {
		if err := m.closeFile(e.file); err != nil {
			// The file is unusable whatever the close reported, so the entry is retired
			// rather than left installed: a claim on it must answer ErrClosed instead of
			// reaching a dead database, and the next open starts the cache fresh. A
			// file a connection still holds is not deleted: the caller's retry waits
			// its pools out first. Any other failure leaves the delete to run.
			f := e.file
			e.file = nil
			delete(m.entries, cacheID)
			if m.closedLocked(cacheID, f, err) {
				return fmt.Errorf("clear: close store: %w", err)
			}
			return errors.Join(fmt.Errorf("clear: close store: %w", err), m.deleteFiles(path))
		}
	}
	if err := m.closeStaleLocked(cacheID); err != nil {
		return fmt.Errorf("clear: close store: %w", err)
	}
	deleteErr := m.deleteFiles(path)

	// Live claims still hold this entry — swap in a fresh file rather than dropping it,
	// or every one of them would answer ErrClosed for a cache that is meant to stay
	// usable. On a failed delete too: the caller retries the clear, and the cache has to
	// keep working until it lands.
	if held {
		f, err := m.openFile(cacheID)
		if err != nil {
			// Nothing usable to swap in, so retire the entry: a later OpenOrCreate opens
			// the cache fresh, and the claims left on this one answer ErrClosed rather
			// than reaching a file closed for good.
			e.file = nil
			delete(m.entries, cacheID)
			return errors.Join(deleteErr, fmt.Errorf("clear: reopen: %w", err))
		}
		e.file = f
	}
	if deleteErr != nil {
		return fmt.Errorf("clear: delete files: %w", deleteErr)
	}
	return nil
}

// Remove retires cacheID's store for good: close it if open, delete the files, and drop
// the entry — nothing reopens, so a claim still out answers ErrClosed and a later
// OpenOrCreate is refused with ErrRemoved. For a cache that is going away with the
// record it belongs to; Clear is the one that leaves a usable empty store behind. A
// cache that was never opened is not an error, and one whose cleanup failed stays
// retired — the caller retries, and an open in between would recreate exactly what is
// going. Callers stop the cache's workers first, the way they do for Clear.
func (m *Manager) Remove(cacheID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Retiring is the decision, not the outcome: a failed close or unlink is retried by
	// the caller's next pass, and until it lands nothing may open the file again.
	m.removed[cacheID] = true
	// A reader waiting for the cache's first file would otherwise wait for good.
	_ = m.cacheOpenHub.Sender().Send(cacheID, struct{}{})

	var closeErr error
	if e, held := m.entries[cacheID]; held {
		f := e.file
		e.file = nil
		delete(m.entries, cacheID)
		// As in Clear, a file a connection still holds waits for the retry, and any
		// other failure leaves the delete to run.
		if err := m.closeFile(f); err != nil {
			if m.closedLocked(cacheID, f, err) {
				return fmt.Errorf("remove: close store: %w", err)
			}
			closeErr = fmt.Errorf("remove: close store: %w", err)
		}
	}
	if err := m.closeStaleLocked(cacheID); err != nil {
		return fmt.Errorf("remove: close store: %w", err)
	}
	var deleteErr error
	if err := m.deleteFiles(m.path(cacheID)); err != nil {
		deleteErr = fmt.Errorf("remove: delete files: %w", err)
	}
	return errors.Join(closeErr, deleteErr)
}

// closedLocked records what closing cacheID's file f answered, and reports whether the
// file is kept as stale: it is when err says a connection still holds it. Every path
// that closes a file reports through here, so none can forget the rule.
func (m *Manager) closedLocked(cacheID int64, f *file, err error) (stale bool) {
	if !errors.Is(err, sqlitepool.ErrStillOpen) {
		return false
	}
	m.stale[cacheID] = f
	return true
}

// closeStaleLocked waits out the pools of cacheID's stale file, if there is one, and
// forgets it once they have closed. Nothing is done to a cache with none. Under the
// lock, as every close here is: a Clear or Remove must not find the entry gone while
// its file is still closing.
func (m *Manager) closeStaleLocked(cacheID int64) error {
	f, ok := m.stale[cacheID]
	if !ok {
		return nil
	}
	if err := f.closePools(); err != nil {
		return err
	}
	delete(m.stale, cacheID)
	return nil
}

// Stats measures one cache: its files, and the tally of what is in it. The -wal/-shm sidecars are
// measured beside the main file rather than folded into it — a bare stat of the main file swings
// with checkpoint timing.
//
// It takes no claim. The counts come through whatever is already open, and otherwise by
// opening the file read-only: a cache whose workers are all stopped — a paused cluster —
// still holds its rows, and a state watch answering zero beside a megabyte-sized file would
// read as data loss. Read-only is what keeps this a read: the file is never created.
func (m *Manager) Stats(ctx context.Context, cacheID int64) (Stats, error) {
	// The whole measurement in one critical section, the file included: a clear holds
	// the lock across close → unlink → create → migrate, and a stat taken inside that
	// window answers that the cache does not exist — which is what the state watch in the very
	// view holding the Clear button would render as data loss.
	m.mu.Lock()
	defer m.mu.Unlock()

	path := m.path(cacheID)
	usage, err := statDiskUsage(path)
	if os.IsNotExist(err) {
		return Stats{}, nil
	}
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	out := Stats{
		Exists: true, DBBytes: usage.db, WALBytes: usage.wal, SHMBytes: usage.shm,
		SizeLimitBytes: m.retention.SizeLimit,
	}
	if e, ok := m.entries[cacheID]; ok && e.file != nil {
		out.OverSizeLimit = e.file.sizeVerdict.Load() == sizeOver
	}

	out.Counts, out.LiveBytes, err = m.contentsLocked(ctx, path, cacheID)
	if err != nil {
		return Stats{}, err
	}
	return out, nil
}

// diskUsage is the size of the three files a cache is: the database and its WAL and
// shared-memory files. It is what the cache costs on disk; the size limit is judged on liveBytes.
type diskUsage struct{ db, wal, shm int64 }

func (u diskUsage) total() int64 { return u.db + u.wal + u.shm }

// statDiskUsage measures the cache at path. The main file's error comes back as is, for
// the caller to interpret: Stats reads os.IsNotExist as "not cached", and zeroes for it
// would report a full cache as absent.
func statDiskUsage(path string) (diskUsage, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return diskUsage{}, err
	}
	u := diskUsage{db: fi.Size()}
	if u.wal, err = sidecarSize(path + "-wal"); err != nil {
		return diskUsage{}, err
	}
	if u.shm, err = sidecarSize(path + "-shm"); err != nil {
		return diskUsage{}, err
	}
	return u, nil
}

// sidecarSize is the size of a -wal or -shm file, zero when it is absent: the pair exists
// only while the file is open. Only absence is zero. Any other failure is returned, or a
// sidecar that will not stat would undercount the cache and publish a release nothing
// released.
func sidecarSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// contentsLocked reads the per-kind tallies and the live bytes without taking a claim:
// through the open file when one is, and otherwise through a read-only open.
//
// A read through the open file answers for the entry, failure included: the lock keeps
// a Clear from closing the file under it. With no entry, the file on disk is read, a
// stale file's included, since a read-only open creates nothing.
func (m *Manager) contentsLocked(ctx context.Context, path string, cacheID int64) (Counts, int64, error) {
	// The entry's file directly, not through a Store: a Store resolves its file under
	// this same lock, which this call already holds.
	if e, held := m.entries[cacheID]; held && e.file != nil {
		counts, err := countKinds(ctx, e.file.db.DB)
		if err != nil {
			return Counts{}, 0, err
		}
		live, err := e.file.liveBytes(ctx)
		if err != nil { // coverage:ignore the counts read before it reached the same file
			return Counts{}, 0, err
		}
		return counts, live, nil
	}
	return m.contentsFromDiskLocked(ctx, path, cacheID)
}

// contentsFromDiskLocked opens the file read-only and reads it, **under the manager's lock**.
// Clear holds that lock across close → unlink → create → migrate, and for the middle of
// it the file exists with no schema: a read slipping in there fails on a missing table
// and, through the state watch above it, ends a subscription the user is watching while
// clearing. The lock costs two point reads, and only for a cache nothing has open.
func (m *Manager) contentsFromDiskLocked(ctx context.Context, path string, cacheID int64) (Counts, int64, error) {
	db := openReadOnly(path)
	counts, err := countKinds(ctx, db.DB)
	var live int64
	if err == nil {
		live, err = liveBytes(ctx, db.DB)
	}
	if err != nil {
		counts = Counts{}
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			// Removed between the stat above and this read: gone, not broken. SQLite
			// reports a missing file as its own error, so the file is what says so.
			err = nil
		}
	}
	// The close waits for the read's connection, which a read a cancel interrupted
	// lets go of on database/sql's own goroutine. One held past the budget is not kept
	// as stale: the pool is mode=ro, and a read-only connection's close never
	// checkpoints, so it deletes no WAL by path. The counts read are still the counts.
	if closeErr := sqlitepool.CloseAll(m.closeBudget, db); closeErr != nil { // coverage:ignore only a connection a cancelled read lets go of late is held, and no test can hold it past the budget
		slog.Warn("kubestore: count read close failed", "cacheID", cacheID, "err", closeErr)
	}
	return counts, live, err
}

// openReadOnly opens an existing cache file for reading. mode=ro is what makes this
// safe to call from a read: SQLite refuses rather than creating, so no reader can
// bring a removed cache back. Through sqlitepool, so its Close waits for the
// connection a cancelled read lets go of late, and a delete never finds it open.
func openReadOnly(path string) *sqlitepool.Pool {
	return sqlitepool.OpenOwnQuery(&sqlite.Driver{}, path, 1)
}

// path is cacheID's db file path within the manager's directory.
func (m *Manager) path(cacheID int64) string {
	return filepath.Join(m.dir, strconv.FormatInt(cacheID, 10)+".db")
}

// deleteStoreFiles removes the main db file and its -wal/-shm sidecars; a file that
// never existed is not an error.
func deleteStoreFiles(path string) error {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// openStoreFile opens cacheID's writer pool, applies the schema, and starts the file's janitor.
//
// The janitor starts HERE rather than at either call site: Clear reopens a fresh file for the
// claims still held, and a start at the open alone would leave a cleared cache without a
// sweeper — the cache most likely to need one, since a clear is what frees the pages.
func (m *Manager) openStoreFile(cacheID int64) (*file, error) {
	path := m.path(cacheID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("mkdir: %w", err)
	}
	db, err := sqlitepool.OpenWriter(path)
	if err != nil {
		return nil, fmt.Errorf("open pool: %w", err)
	}

	// A failure closes the pools under the budget and reports what that answered.
	// Nothing else holds them and nothing cancels, so no connection is in use.
	ctx := context.Background()
	if _, err := sqlitemigrate.Apply(ctx, db.DB, migrationsFS, "migrations"); err != nil {
		return nil, errors.Join(fmt.Errorf("migrate: %w", err), sqlitepool.CloseAll(m.closeBudget, db))
	}

	// After the migrations, so a reader never races the schema onto a fresh file.
	readDB := sqlitepool.OpenReader(path, readerPoolSize)
	// After both pools are open, so a failure here closes both.
	set, err := sqlstmt.Prepare[stmtID](ctx, db.DB, readDB.DB, statements)
	if err != nil {
		return nil, errors.Join(err, sqlitepool.CloseAll(m.closeBudget, db, readDB))
	}

	f := newFile(path, cacheID, db, readDB,
		sqlitepool.OpenQuery(m.queryDriver, path, queryPoolSize),
		sqlitepool.OpenOwnQuery(m.queryDriver, path, queryPoolSize), set, m.sizeLimitHub.Sender(),
		m.closeBudget)
	f.fingerprinter = m.fingerprinter
	if m.now != nil {
		f.now, f.after = m.now, m.after
	}
	f.startJanitor(m.retention)
	return f, nil
}

// Start is the lifecycle shape; the manager has no background work.
func (m *Manager) Start(ctx context.Context) (func(context.Context) error, error) {
	return func(context.Context) error { return nil }, nil
}

// Close closes every open file. Claims still out answer ErrClosed after it; Close runs
// only after everything that writes has stopped.
func (m *Manager) Close() error {
	// Ends every waiter, including one on a cache nothing ever opened — the only thing
	// that would otherwise hold it is its own context.
	m.cacheOpenHub.Close()
	m.sizeLimitHub.Close()

	m.mu.Lock()
	defer m.mu.Unlock()
	// At once, so the files' waits for a connection still in use overlap: a shutdown
	// spends one close budget, however many caches are open.
	var ids []int64
	var files []*file
	for id, e := range m.entries {
		if e.file != nil {
			ids = append(ids, id)
			files = append(files, e.file)
			e.file = nil
		}
		delete(m.entries, id)
	}
	errs := make([]error, len(files))
	var wg sync.WaitGroup
	for i, f := range files {
		wg.Go(func() { errs[i] = m.closeFile(f) })
	}
	wg.Wait()
	for i, f := range files {
		m.closedLocked(ids[i], f, errs[i])
	}
	return errors.Join(errs...)
}

// Stats is one cache's measurement: its footprint on disk, and what it holds.
type Stats struct {
	Exists bool
	// The three files a cache is, measured apart. DBBytes alone is not what the cache costs:
	// it does not grow until a checkpoint lands, so it reads low — and stale — while a sync
	// fills the WAL. Apart because the split is the only way to see checkpointing fall behind.
	DBBytes  int64
	WALBytes int64
	SHMBytes int64
	// LiveBytes is the size of the pages the cache has in use, which SizeLimitBytes caps.
	// Free pages and the log are disk the cache holds and are not in it.
	LiveBytes int64
	// OverSizeLimit is the janitor's last verdict on this file, never a comparison made
	// here. False when the cache does not exist, when nobody has it open (a closed cache
	// cannot grow), and when the manager runs no janitor because its Interval is zero.
	OverSizeLimit bool
	// SizeLimitBytes is the limit itself, 0 when unbounded, so a client can render how
	// close a cache is without hardcoding this package's default.
	SizeLimitBytes int64
	Counts
}

// Bytes is what the cache costs on disk. Derived rather than stored, so it cannot drift from
// the parts.
func (s Stats) Bytes() int64 { return s.DBBytes + s.WALBytes + s.SHMBytes }
