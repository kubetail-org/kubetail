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
// readers must share one file per cache — the change bus is in-memory state on it — and
// a clear must never delete a file under a connection that could still write it.
//
// **Each clear starts a new file**, "<cacheID>.g<generation>.db", and no generation is ever
// given another's path: a slow connection of a cleared file can only ever reach its own
// path, and SQLite deletes a WAL by path. A Store is bound to one generation for life, so a
// clear ends it with ErrCleared and its holder ends or claims the new one. The old file's
// close and delete run under no lock, so nothing else waits for them.
// → docs/adr/2026-12-18-give-each-cache-clear-a-new-file.md,
// docs/adr/2026-08-26-store-change-ping-bus.md.
package kubestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	// dir is the caches directory; each cache's files are "<cacheID>.g<generation>.db" inside it.
	dir string
	// retention is what each open file's janitor sweeps to.
	retention Retention
	// closeBudget is how long a file's close waits for a connection still in use:
	// sqlitepool.CloseBudget, or less in a test.
	closeBudget time.Duration
	// now and after replace each file's clock and timer in a test; nil in production.
	now   func() int64
	after func(time.Duration) <-chan time.Time

	// mu guards entries and closed, and is held for a few instructions only: never across
	// a file open, close, delete, stat or query.
	mu sync.Mutex
	// entries holds one entry per cache the manager has touched. An entry is never
	// deleted: it carries the cache's generation and its removal for the process's life.
	entries map[int64]*entry
	// closed is set by Close, after which no open succeeds.
	closed bool
	// closers counts the closes a last release left to a goroutine; Close waits for them.
	closers sync.WaitGroup

	// cacheOpenHub says a cache's file has come into existence, keyed by cache. A read never
	// creates one, so a watch opened before the first worker or sweep has nothing to bind
	// to and would otherwise wait out a poll.
	cacheOpenHub *conflate.Hub[int64, struct{}]
	// sizeLimitHub says a cache's size verdict has changed, keyed by cache. The manager's
	// rather than a file's: the reader watches every cache, and the file a verdict is about
	// is the one a Clear replaces.
	sizeLimitHub *conflate.Hub[int64, struct{}]
	// deleteFile removes one path of a cache, closeFile closes a file, openFile opens one,
	// listFiles lists a cache's paths on disk, and rename and syncDir publish a clear's new
	// file: seams, so a white-box test can drive a clear whose files will not go, close or be
	// published, an open its caller gives up on, and a directory that will not read. migrated,
	// when set, runs on a clear's new file once its schema is in, before its checkpoint.
	deleteFile func(path string) error
	closeFile  func(f *file) error
	openFile   func(cacheID int64, gen uint64) (*file, error)
	listFiles  func(cacheID int64) ([]cachePath, error)
	rename     func(oldpath, newpath string) error
	syncDir    func(dir string) error
	migrated   func(path string)

	// queryDriver opens every file's query connections, and bodyCalls counts the calls of
	// body() on them.
	queryDriver *sqlite.Driver
	bodyCalls   atomic.Int64

	// fingerprinter answers what each body's redacted values are fingerprinted under, nil for none.
	fingerprinter func() *Fingerprinter
}

// entry is one cache: which generation is current, and the lock its lifecycle steps take.
// Opens, clears, removes and Stats take mu; a read or write through a Store takes none.
type entry struct {
	mu lock
	// loaded says the disk has been listed. gen is the current generation's number, and top
	// the highest generation the listing found on any path, so a new generation is numbered
	// above every path a failed delete left. All three under mu.
	loaded bool
	gen    uint64
	top    uint64
	// cur is the current generation's file while it is open. Written under mu; read without
	// it by a subscribe, which takes no lock.
	cur atomic.Pointer[file]
	// retired is the files a clear or a remove abandoned whose close has not yet succeeded.
	// No listing deletes their paths. Under mu.
	retired []*file
	// closing is the current generation's file whose idle close ran out of budget. It is the
	// cache's data: the next open waits its pools out, and nothing deletes it. Under mu.
	closing *file
	// removed is set under mu by Remove, and never unset: a beehive ObjectID is never
	// reused, and refusing one forever is what stops a straggler pass, holding a view of the
	// cache from before its teardown, from opening a fresh file nothing will ever name again.
	removed atomic.Bool
	// clears counts this process's Clears, raised under mu, so a reader with no file can tell
	// a clear from an open, even once both have happened.
	clears atomic.Uint64
}

// cachePath is one path of a cache on disk: a generation's main file or one of its sidecars.
type cachePath struct {
	path string
	gen  uint64
	main bool
	// regular is false for a directory, link or other entry under a cache's name. Its
	// generation is never used again, but it is not the cache's, so nothing opens or deletes it.
	regular bool
}

// CacheOpenChangeNotifications reports that a cache's file has come into existence, or that the
// cache was cleared or removed. The value carries nothing — the key is the whole news, and the
// reader answers it by binding, after asking Clears and Removed which it was.
type CacheOpenChangeNotifications = *conflate.Receiver[int64, struct{}]

// SizeLimitChangeNotifications carries the caches whose size verdict has changed. The key is the whole
// news; the reader answers it by calling Stats.
type SizeLimitChangeNotifications = *conflate.Receiver[int64, struct{}]

const (
	// maxGeneration is the highest generation a cache may reach. One below the integer's top,
	// so a clear's next number never wraps to 0, below the files it must replace.
	maxGeneration = math.MaxUint64 - 1
	// tmpSuffix marks the name a clear's new file is made under, which no listing takes as a
	// cache's file until the rename publishes it.
	tmpSuffix = ".tmp"
)

// errGenerationsExhausted is what a clear answers once a cache has used every generation.
var errGenerationsExhausted = errors.New("no generation left to clear into")

var (
	// ErrCleared is what a Store answers once a Clear has retired its generation.
	ErrCleared = errors.New("cache store cleared")
	// ErrRemoved is what a Store answers once Remove has retired its cache, and what
	// OpenOrCreate answers for a removed cache.
	ErrRemoved = errors.New("cache store removed")
	// ErrClosed is what a Store answers once its file is closed for good — an idle close or the
	// manager's Close — and what an open answers after Close. The claim is still the caller's
	// to Release.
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

// withDeleteFile substitutes the removal of one path.
func withDeleteFile(fn func(path string) error) Option {
	return func(m *Manager) { m.deleteFile = fn }
}

// withListFiles substitutes the listing of a cache's paths. fn is handed the manager, whose
// listCacheFiles it may call.
func withListFiles(fn func(m *Manager, cacheID int64) ([]cachePath, error)) Option {
	return func(m *Manager) { m.listFiles = func(cacheID int64) ([]cachePath, error) { return fn(m, cacheID) } }
}

// withRename substitutes the rename that publishes a clear's new file.
func withRename(fn func(oldpath, newpath string) error) Option {
	return func(m *Manager) { m.rename = fn }
}

// withSyncDir substitutes the sync that makes that rename survive a power loss.
func withSyncDir(fn func(dir string) error) Option {
	return func(m *Manager) { m.syncDir = fn }
}

// withMigrated runs fn on a clear's new file once its schema is in, before its checkpoint.
func withMigrated(fn func(path string)) Option {
	return func(m *Manager) { m.migrated = fn }
}

// withOpenFile substitutes every open of a file. fn is handed the manager, whose
// openStoreFile it may call.
func withOpenFile(fn func(m *Manager, cacheID int64, gen uint64) (*file, error)) Option {
	return func(m *Manager) {
		m.openFile = func(cacheID int64, gen uint64) (*file, error) { return fn(m, cacheID, gen) }
	}
}

// withCloseFile substitutes every close of a file.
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
		closeBudget:   sqlitepool.CloseBudget,
		entries:       map[int64]*entry{},
		cacheOpenHub:  conflate.New[int64, struct{}](),
		sizeLimitHub:  conflate.New[int64, struct{}](),
		deleteFile:    removeIfExists,
		closeFile:     (*file).close,
		fingerprinter: func() *Fingerprinter { return nil },
	}
	m.queryDriver = newQueryDriver(&m.bodyCalls)
	m.openFile = m.openStoreFile
	m.rename = os.Rename
	m.syncDir = syncDir
	m.listFiles = m.listCacheFiles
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

// entry is cacheID's entry, made on first touch.
func (m *Manager) entry(cacheID int64) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entryLocked(cacheID)
}

// entryLocked is entry, under m.mu.
func (m *Manager) entryLocked(cacheID int64) *entry {
	e, ok := m.entries[cacheID]
	if !ok {
		e = &entry{mu: newLock()}
		m.entries[cacheID] = e
	}
	return e
}

// OpenOrCreate claims cacheID's store — creating the directory, the file, and the
// schema on first touch — or joins the open one. Release the claim.
//
// The name says the dangerous half out loud: this is the writers' door. A read goes
// through OpenExisting, which never creates.
func (m *Manager) OpenOrCreate(cacheID int64) (*Store, error) {
	e, err := m.openEntry(cacheID)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	store, leftovers, err := m.openOrCreateLocked(e, cacheID)
	e.mu.Unlock()
	m.deleteLeftovers(cacheID, leftovers)
	return store, err
}

// openOrCreateLocked is OpenOrCreate under e.mu, with the leftovers the load found for the
// caller to delete once it has let the lock go.
func (m *Manager) openOrCreateLocked(e *entry, cacheID int64) (*Store, []string, error) {
	// A second look: an open that got its entry before Close waited here behind that
	// cache's close.
	if err := m.closedErr(cacheID); err != nil {
		return nil, nil, err
	}
	// Before the load, so a removed cache whose directory will not list is still refused as
	// removed.
	if e.removed.Load() {
		return nil, nil, fmt.Errorf("open cache %d: %w", cacheID, ErrRemoved)
	}
	leftovers, err := m.loadLocked(e, cacheID)
	if err != nil {
		return nil, nil, fmt.Errorf("open cache %d: %w", cacheID, err)
	}
	store, err := m.claimLocked(e, cacheID)
	return store, leftovers, err
}

// openEntry is cacheID's entry for an open, or ErrClosed once Close has run: Close is final
// for opens.
func (m *Manager) openEntry(cacheID int64) (*entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, fmt.Errorf("open cache %d: %w", cacheID, ErrClosed)
	}
	return m.entryLocked(cacheID), nil
}

// closedErr answers ErrClosed once Close has run.
func (m *Manager) closedErr(cacheID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return fmt.Errorf("open cache %d: %w", cacheID, ErrClosed)
	}
	return nil
}

// claimLocked claims e's current generation, opening its file when nothing has it open.
// Under e.mu.
func (m *Manager) claimLocked(e *entry, cacheID int64) (*Store, error) {
	f := e.cur.Load()
	if f == nil {
		// An idle close that ran out of budget may still hold a connection to this path,
		// whose close would delete the WAL of the file opened here.
		if e.closing != nil {
			if err := e.closing.closePools(); err != nil {
				return nil, fmt.Errorf("open cache %d: %w", cacheID, err)
			}
			e.closing = nil
		}
		var err error
		if f, err = m.openFile(cacheID, e.gen); err != nil {
			return nil, fmt.Errorf("open cache %d: %w", cacheID, err)
		}
		e.cur.Store(f)
		// Under the lock, so a waiter that registered before the file landed cannot miss
		// it. Send never blocks and reaches no caller's code.
		_ = m.cacheOpenHub.Sender().Send(cacheID, struct{}{})
	}
	f.refs.Add(1)
	return &Store{m: m, e: e, f: f}, nil
}

// closeIdleLocked closes f once nothing claims it, if it is still the current generation.
// Under e.mu.
func (e *entry) closeIdleLocked(m *Manager, f *file) {
	if e.cur.Load() != f || f.refs.Load() != 0 {
		return
	}
	e.cur.Store(nil)
	_ = e.closeCurrentLocked(m, f)
}

// goCloseIdle runs closeIdleLocked under e's lock on a goroutine the manager's Close waits
// for. It is registered under the manager's lock, so no registration races Close's wait; once
// Close has run, its own pass closes the file.
func (m *Manager) goCloseIdle(e *entry, f *file) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closers.Go(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.closeIdleLocked(m, f)
	})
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
	return m.entry(cacheID).removed.Load()
}

// Clears reports how many times Clear has run on cacheID. A reader that found no file reads it
// before it binds, and a later count that differs says a clear came between.
func (m *Manager) Clears(cacheID int64) uint64 {
	return m.entry(cacheID).clears.Load()
}

// ListenForSizeLimitChanges reports every cache that crossed its size limit or came back under
// it. **Close it when done.** Edge-triggered: a reader hears that the verdict changed, and
// reads what it is now from Stats.
func (m *Manager) ListenForSizeLimitChanges() SizeLimitChangeNotifications {
	return m.sizeLimitHub.Receiver()
}

// ListenForChanges returns the change notifications for a cache someone already holds open,
// narrowed to keys — or ok false, since the feed lives on the open file and there is none. **It takes
// no claim**, so a caller cannot keep a cache alive by watching it. A file retired a moment
// later hands back a subscription that has ended.
//
// The condition costs nothing where it belongs: an idle cache has no writer, so it cannot
// change, so there is nothing for a feed to carry. A caller that must read an idle cache's
// contents claims it through OpenExisting instead.
func (m *Manager) ListenForChanges(cacheID int64, keys ...string) (ChangeNotifications, bool) {
	f := m.entry(cacheID).cur.Load()
	if f == nil {
		return nil, false
	}
	return f.subscribe(keys...), true
}

// OpenExisting claims a cache that already has a file, or reports that none does. **It
// never creates one**: the callers are reading a cache, clearing a kind, or measuring what
// is there, and a fresh empty database — schema and sidecars and all — is exactly what none
// of them wants left behind. A removed cache has no file.
//
// **ctx bounds the wait for the cache's lock**, which an open or a clear's switch holds. A
// ctx that ends before it claims gets ctx's error and no claim. A file it opens is opened and
// migrated without ctx: a connection a cancel interrupts can outlive the close budget.
func (m *Manager) OpenExisting(ctx context.Context, cacheID int64) (*Store, bool, error) {
	e, err := m.openEntry(cacheID)
	if err != nil {
		return nil, false, err
	}
	if err := e.mu.LockContext(ctx); err != nil {
		return nil, false, fmt.Errorf("open cache %d: %w", cacheID, err)
	}
	store, ok, leftovers, err := m.openExistingLocked(ctx, e, cacheID)
	e.mu.Unlock()
	m.deleteLeftovers(cacheID, leftovers)
	// The caller may have given up during the delete: the claim is given back.
	if ok && ctx.Err() != nil {
		store.Release()
		return nil, false, fmt.Errorf("open cache %d: %w", cacheID, ctx.Err())
	}
	return store, ok, err
}

// openExistingLocked is OpenExisting under e.mu, with the leftovers the load found for the
// caller to delete once it has let the lock go.
func (m *Manager) openExistingLocked(ctx context.Context, e *entry, cacheID int64) (*Store, bool, []string, error) {
	if err := m.closedErr(cacheID); err != nil {
		return nil, false, nil, err
	}
	if e.removed.Load() {
		return nil, false, nil, nil
	}
	leftovers, err := m.loadLocked(e, cacheID)
	if err != nil {
		return nil, false, nil, fmt.Errorf("open cache %d: %w", cacheID, err)
	}
	if e.cur.Load() == nil {
		if _, err := os.Stat(m.path(cacheID, e.gen)); err != nil {
			if os.IsNotExist(err) {
				return nil, false, leftovers, nil
			}
			return nil, false, leftovers, fmt.Errorf("open cache %d: %w", cacheID, err)
		}
	}
	store, err := m.claimLocked(e, cacheID)
	if err != nil {
		// The caller's ending is what it acts on, so it is kept beside the open's failure.
		return nil, false, leftovers, errors.Join(err, ctx.Err())
	}
	// The open can outlast ctx: the caller has given up, so the claim is given back.
	if err := ctx.Err(); err != nil {
		store.releaseLocked()
		return nil, false, leftovers, fmt.Errorf("open cache %d: %w", cacheID, err)
	}
	return store, true, leftovers, nil
}

// Clear wipes cacheID's store by moving it to a new generation. Every claim on the old one
// answers ErrCleared, and its subscriptions end. Callers stop the cache's workers first — the
// manager sequences claims, not writers.
//
// A cache that had a file gets the new generation's, empty and migrated, before anything is
// retired: a restart serves the highest file on disk, so once that file is there the cache is
// cleared whatever happens next, and a create that fails is a clear that never happened. Only
// the create and the switch run under the cache's lock. The old file's close and delete run
// after it, under no lock, so the cache's next claim opens the new generation at once. A clear
// that returns an error after the switch has still cleared the cache for every reader; its
// retry finishes the close and delete.
func (m *Manager) Clear(cacheID int64) error {
	e := m.entry(cacheID)
	e.mu.Lock()
	pending, leftovers, unsynced, err := m.switchGenerationLocked(e, cacheID)
	e.mu.Unlock()
	m.deleteLeftovers(cacheID, leftovers)
	if err != nil {
		return fmt.Errorf("clear: %w", err)
	}

	var errs []error
	if unsynced != nil {
		errs = append(errs, fmt.Errorf("clear: sync: %w", unsynced))
	}
	// The old file is still deleted: a power loss that undoes the rename then loses both files,
	// which leaves the cache cleared.
	errs = append(errs, m.closeRetired(e, pending, "clear")...)
	if err := m.deleteOldFiles(e, cacheID, false); err != nil {
		errs = append(errs, fmt.Errorf("clear: delete files: %w", err))
	}
	return errors.Join(errs...)
}

// switchGenerationLocked is Clear's switch, under e.mu: it makes the new generation's file
// when the cache had one, then retires the current generation and moves to the new one. It
// answers the retired files, for the caller to close, and the leftovers the load found, for the
// caller to delete. unsynced is a directory sync that failed after the new file was published:
// the switch still happened, since the file is in place, but a power loss may undo it. err means
// nothing was switched.
func (m *Manager) switchGenerationLocked(e *entry, cacheID int64) (pending []*file, leftovers []string, unsynced, err error) {
	if leftovers, err = m.loadLocked(e, cacheID); err != nil {
		return nil, nil, nil, err
	}
	base := max(e.gen, e.top)
	if base >= maxGeneration {
		return nil, leftovers, nil, errGenerationsExhausted
	}
	gen := base + 1

	hadFile := e.cur.Load() != nil || e.closing != nil
	if !hadFile {
		switch _, err := os.Stat(m.path(cacheID, e.gen)); {
		case err == nil:
			hadFile = true
		case !errors.Is(err, fs.ErrNotExist):
			return nil, leftovers, nil, err
		}
	}
	// A removed cache gets none: nothing would ever delete it.
	if hadFile && !e.removed.Load() {
		if err := m.createStoreFile(cacheID, gen); err != nil {
			// What the failed create left is under a name no listing takes as a cache's file,
			// and the generation is never used again.
			e.top = gen
			return nil, leftovers, nil, fmt.Errorf("create: %w", err)
		}
		unsynced = m.syncDir(filepath.Dir(m.path(cacheID, gen)))
	}

	e.clears.Add(1)
	pending = e.retireLocked(ErrCleared)
	e.gen = gen
	// A reader with no file holds no subscription for the clear to close, so it is told on the
	// open signal.
	_ = m.cacheOpenHub.Sender().Send(cacheID, struct{}{})
	return pending, leftovers, unsynced, nil
}

// retireLocked ends the current generation with cause and moves it, and a file whose idle
// close ran out of budget, to retired. It answers every retired file, for the caller to close
// outside the lock. Under e.mu.
func (e *entry) retireLocked(cause error) []*file {
	if f := e.cur.Load(); f != nil {
		f.retire(cause)
		e.retired = append(e.retired, f)
		e.cur.Store(nil)
	}
	if e.closing != nil {
		e.retired = append(e.retired, e.closing)
		e.closing = nil
	}
	return slices.Clone(e.retired)
}

// closeCurrentLocked closes f, a file of the current generation that nothing claims. One a
// connection outlives is kept in closing: it is the cache's data, and the next open waits its
// pools out. Under e.mu.
func (e *entry) closeCurrentLocked(m *Manager, f *file) error {
	f.retire(ErrClosed)
	err := m.closeFile(f)
	if errors.Is(err, sqlitepool.ErrStillOpen) {
		e.closing = f
	}
	return err
}

// closeRetired closes each of the files a clear or a remove abandoned, outside e's lock. A file
// leaves retired only once its close has succeeded: one a connection still holds stays, so no
// listing deletes its path, and the caller's retry closes it again. Any other failure closed
// the pools all the same, so the file leaves and is deleted.
func (m *Manager) closeRetired(e *entry, pending []*file, verb string) []error {
	var errs []error
	for _, f := range pending {
		err := m.closeFile(f)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: close store: %w", verb, err))
		}
		if errors.Is(err, sqlitepool.ErrStillOpen) {
			continue
		}
		e.mu.Lock()
		e.dropRetiredLocked(f)
		e.mu.Unlock()
	}
	return errs
}

// dropRetiredLocked takes f out of retired once its close has succeeded. Under e.mu.
func (e *entry) dropRetiredLocked(f *file) {
	e.retired = slices.DeleteFunc(e.retired, func(r *file) bool { return r == f })
}

// deleteOldFiles deletes cacheID's paths below its current generation, or every one of them
// when all is set, except the paths of a file still in retired. It lists the disk rather than
// remembering paths, so a retry finds whatever an earlier try left.
func (m *Manager) deleteOldFiles(e *entry, cacheID int64, all bool) error {
	e.mu.Lock()
	gen := e.gen
	keep := map[string]bool{}
	for _, f := range e.retired {
		for _, p := range sidecarsOf(f.path) {
			keep[p] = true
		}
	}
	e.mu.Unlock()

	paths, err := m.listFiles(cacheID)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range paths {
		if (all || p.gen < gen) && p.regular && !keep[p.path] {
			errs = append(errs, m.deleteFile(p.path))
		}
	}
	return errors.Join(errs...)
}

// Remove retires cacheID's store for good: the claims on it answer ErrRemoved, a later
// OpenOrCreate is refused with ErrRemoved, and every file of the cache is deleted. For a cache
// that is going away with the record it belongs to; Clear is the one that leaves a usable
// empty store behind. A cache that was never opened is not an error, and one whose cleanup
// failed stays removed — the caller retries, and an open in between would recreate exactly
// what is going. Callers stop the cache's workers first, the way they do for Clear.
func (m *Manager) Remove(cacheID int64) error {
	e := m.entry(cacheID)
	e.mu.Lock()
	// Retiring is the decision, not the outcome, so it comes before anything that can fail.
	e.removed.Store(true)
	// A reader waiting for the cache's first file would otherwise wait for good.
	_ = m.cacheOpenHub.Sender().Send(cacheID, struct{}{})
	var errs []error
	leftovers, err := m.loadLocked(e, cacheID)
	// A remove needs no next generation: the delete below lists every path itself.
	if err != nil && !errors.Is(err, errGenerationsExhausted) {
		errs = append(errs, fmt.Errorf("remove: %w", err))
	}
	pending := e.retireLocked(ErrRemoved)
	e.mu.Unlock()
	m.deleteLeftovers(cacheID, leftovers)

	errs = append(errs, m.closeRetired(e, pending, "remove")...)
	if err := m.deleteOldFiles(e, cacheID, true); err != nil {
		errs = append(errs, fmt.Errorf("remove: delete files: %w", err))
	}
	return errors.Join(errs...)
}

// loadLocked lists cacheID's paths the first time e is touched: the highest generation with a
// main file is current, and every other path is a leftover of a clear a crash interrupted,
// which it answers for the caller to delete once it has let e.mu go. With no main file, the
// current generation is numbered above every path, so a leftover never shares its path with a
// new file. A listing that fails changes nothing, so the next call lists again. Under e.mu.
func (m *Manager) loadLocked(e *entry, cacheID int64) (leftovers []string, err error) {
	if e.loaded {
		return nil, nil
	}
	paths, err := m.listFiles(cacheID)
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	var gen, top uint64
	hasMain := false
	for _, p := range paths {
		top = max(top, p.gen)
		if p.main && p.regular && (!hasMain || p.gen > gen) {
			gen, hasMain = p.gen, true
		}
	}
	if !hasMain && len(paths) > 0 {
		if top >= maxGeneration {
			return nil, errGenerationsExhausted
		}
		gen = top + 1
	}
	for _, p := range paths {
		if p.gen != gen && p.regular {
			leftovers = append(leftovers, p.path)
		}
	}
	e.gen, e.top, e.loaded = gen, top, true
	return leftovers, nil
}

// deleteLeftovers deletes the paths a load found below the current generation. A path that
// will not delete is logged and left: it is never current, and the next clear or remove tries
// it again.
func (m *Manager) deleteLeftovers(cacheID int64, leftovers []string) {
	for _, path := range leftovers {
		if err := m.deleteFile(path); err != nil {
			slog.Warn("kubestore: delete a cache file a clear left", "cacheID", cacheID, "path", path, "err", err)
		}
	}
}

// listCacheFiles lists cacheID's paths in the directory: each generation's main file, its
// sidecars, and what a clear's create left under its temporary name. A directory or a link
// under a cache's name is listed as not regular. A directory that does not exist holds none.
func (m *Manager) listCacheFiles(cacheID int64) ([]cachePath, error) {
	dirEntries, err := os.ReadDir(m.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	prefix := strconv.FormatInt(cacheID, 10) + ".g"
	var paths []cachePath
	for _, de := range dirEntries {
		if gen, main, ok := parseCacheFile(de.Name(), prefix); ok {
			paths = append(paths, cachePath{
				path: filepath.Join(m.dir, de.Name()), gen: gen, main: main, regular: de.Type().IsRegular(),
			})
		}
	}
	return paths, nil
}

// parseCacheFile reads name as a path of the cache whose names start with prefix
// ("<cacheID>.g"): a generation's main file, its -wal or -shm, or the same three under a
// clear's temporary name. Strict, so "420.g7.db", "42.g07.db" and "42.g7.db.bak" are not cache
// 42's, and neither is a generation above maxGeneration.
func parseCacheFile(name, prefix string) (gen uint64, main, ok bool) {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return 0, false, false
	}
	num, suffix, ok := strings.Cut(rest, ".db")
	if !ok {
		return 0, false, false
	}
	switch suffix {
	case "":
		main = true
	case "-wal", "-shm", "-journal", tmpSuffix, tmpSuffix + "-wal", tmpSuffix + "-shm", tmpSuffix + "-journal":
	default:
		return 0, false, false
	}
	gen, err := strconv.ParseUint(num, 10, 64)
	if err != nil || strconv.FormatUint(gen, 10) != num || gen > maxGeneration {
		return 0, false, false
	}
	return gen, main, true
}

// Stats measures one cache: its files, and the tally of what is in it. The -wal/-shm sidecars are
// measured beside the main file rather than folded into it — a bare stat of the main file swings
// with checkpoint timing.
//
// It takes no claim. The counts come through whatever is already open, and otherwise by
// opening the file read-only: a cache whose workers are all stopped — a paused cluster —
// still holds its rows, and a state watch answering zero beside a megabyte-sized file would
// read as data loss. Read-only is what keeps this a read: the file is never created.
//
// **ctx bounds the wait for the cache's lock**, which an open or a clear's switch holds.
func (m *Manager) Stats(ctx context.Context, cacheID int64) (Stats, error) {
	e := m.entry(cacheID)
	if err := e.mu.LockContext(ctx); err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	stats, leftovers, err := m.statsLocked(ctx, e, cacheID)
	e.mu.Unlock()
	m.deleteLeftovers(cacheID, leftovers)
	return stats, err
}

// statsLocked is Stats under e.mu, with the leftovers the load found for the caller to delete
// once it has let the lock go.
func (m *Manager) statsLocked(ctx context.Context, e *entry, cacheID int64) (Stats, []string, error) {
	// The remove may still be closing and deleting the file: a read-only open would report
	// rows that are gone and hold the file open under the delete, which Windows refuses.
	if e.removed.Load() {
		return Stats{}, nil, nil
	}
	leftovers, err := m.loadLocked(e, cacheID)
	if err != nil {
		return Stats{}, nil, fmt.Errorf("stats: %w", err)
	}
	stats, err := m.measureLocked(ctx, e, cacheID)
	return stats, leftovers, err
}

// measureLocked measures e's current generation. Under e.mu.
func (m *Manager) measureLocked(ctx context.Context, e *entry, cacheID int64) (Stats, error) {
	path := m.path(cacheID, e.gen)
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
	f := e.cur.Load()
	if f != nil {
		out.OverSizeLimit = f.sizeVerdict.Load() == sizeOver
	}

	out.Counts, out.LiveBytes, err = m.contentsLocked(ctx, path, f, cacheID)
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
// through the open file f when there is one, and otherwise through a read-only open.
//
// A read through the open file answers for it, failure included: the cache's lock keeps a
// clear or a close from retiring the file under it. With none open, the file on disk is read,
// one whose idle close is still waiting included, since a read-only open creates nothing.
func (m *Manager) contentsLocked(ctx context.Context, path string, f *file, cacheID int64) (Counts, int64, error) {
	if f != nil {
		counts, err := countKinds(ctx, f.db.DB)
		if err != nil {
			return Counts{}, 0, err
		}
		live, err := f.liveBytes(ctx)
		if err != nil { // coverage:ignore the counts read before it reached the same file
			return Counts{}, 0, err
		}
		return counts, live, nil
	}
	return m.contentsFromDiskLocked(ctx, path, cacheID)
}

// contentsFromDiskLocked opens the file read-only and reads it, under the cache's lock: a
// clear's switch creates and migrates the new generation's file under it, and a read of
// that file before its schema is in would fail on a missing table and, through the state
// watch above it, end a subscription the user is watching while clearing.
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
	// to wait out: the pool is mode=ro, and a read-only connection's close never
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

// path is the main file of cacheID's generation gen within the manager's directory.
func (m *Manager) path(cacheID int64, gen uint64) string {
	return filepath.Join(m.dir, strconv.FormatInt(cacheID, 10)+".g"+strconv.FormatUint(gen, 10)+".db")
}

// sidecarsOf is a main file's path and its -wal, -shm and -journal sidecars'.
func sidecarsOf(path string) []string {
	return []string{path, path + "-wal", path + "-shm", path + "-journal"}
}

// removeIfExists removes path; one that does not exist is not an error.
func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// openStoreFile opens the writer pool of cacheID's generation gen, applies the schema, and
// starts the file's janitor.
//
// The janitor starts HERE rather than at the call site, so every file that opens has one: a
// cleared cache is the one most likely to need it, since a clear is what frees the pages.
func (m *Manager) openStoreFile(cacheID int64, gen uint64) (*file, error) {
	path := m.path(cacheID, gen)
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

	f := newFile(path, cacheID, gen, db, readDB,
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

// createStoreFile makes cacheID's generation gen's file, empty and migrated, under a temporary
// name, and publishes it with a rename. A create that fails before the rename leaves only the
// temporary name, which no listing takes as the cache's file, so a restart never serves a file
// whose migration did not finish; it is deleted when it can be. The caller syncs the directory
// after it, before it deletes anything, so a power loss cannot undo the rename and keep the
// delete.
func (m *Manager) createStoreFile(cacheID int64, gen uint64) error {
	path := m.path(cacheID, gen)
	tmp := path + tmpSuffix
	err := m.migrateNewFile(tmp)
	if err == nil {
		err = m.rename(tmp, path)
	}
	if err != nil {
		for _, p := range sidecarsOf(tmp) {
			_ = m.deleteFile(p)
		}
	}
	return err
}

// migrateNewFile creates the file at path, applies the schema and checkpoints it, so the file
// alone holds the schema whatever is left in its WAL: the rename moves only the file.
func (m *Manager) migrateNewFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { // coverage:ignore a clear creates only beside the file it replaces, so the directory is there
		return fmt.Errorf("mkdir: %w", err)
	}
	db, err := sqlitepool.OpenWriter(path)
	if err != nil { // coverage:ignore the name is fresh in a directory the old file opened in, so only a failing disk refuses it
		return fmt.Errorf("open pool: %w", err)
	}
	err = migrateAndCheckpoint(db.DB, path, m.migrated)
	return errors.Join(err, sqlitepool.CloseAll(m.closeBudget, db))
}

// migrateAndCheckpoint applies the schema to db and copies its whole WAL into the file. A
// close does not do that while another connection has the file open, so it is asked for, and
// one that leaves a frame behind fails the create.
func migrateAndCheckpoint(db *sql.DB, path string, migrated func(string)) error {
	ctx := context.Background()
	if _, err := sqlitemigrate.Apply(ctx, db, migrationsFS, "migrations"); err != nil { // coverage:ignore the embedded migrations apply to an empty file, so only a failing disk refuses them
		return fmt.Errorf("migrate: %w", err)
	}
	if migrated != nil {
		migrated(path)
	}
	var busy, frames, copied int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &copied); err != nil { // coverage:ignore a WAL database answers the pragma with one row, so only a failing disk errs
		return fmt.Errorf("checkpoint: %w", err)
	}
	if busy != 0 || frames != copied {
		return fmt.Errorf("checkpoint: copied %d of %d frames", copied, frames)
	}
	return nil
}

// Start is the lifecycle shape; the manager has no background work.
func (m *Manager) Start(ctx context.Context) (func(context.Context) error, error) {
	return func(context.Context) error { return nil }, nil
}

// Close closes every open file. Claims still out answer ErrClosed after it, and so does every
// later open; Remove, Clear, Stats and Release still work, so a teardown after it can finish.
// Close runs only after everything that writes has stopped.
func (m *Manager) Close() error {
	// Ends every waiter, including one on a cache nothing ever opened — the only thing
	// that would otherwise hold it is its own context.
	m.cacheOpenHub.Close()
	m.sizeLimitHub.Close()

	m.mu.Lock()
	m.closed = true
	entries := slices.Collect(maps.Values(m.entries))
	m.mu.Unlock()

	// The caches side by side, so a shutdown spends one close budget per file of a cache,
	// however many caches are open.
	errs := make([]error, len(entries))
	var wg sync.WaitGroup
	for i, e := range entries {
		wg.Go(func() { errs[i] = m.closeEntry(e) })
	}
	wg.Wait()
	m.closers.Wait()
	return errors.Join(errs...)
}

// closeEntry closes e's files for a shutdown, under e's lock, held until they are closed. A
// file a clear or a remove abandoned is deleted once it closes. The current generation's file
// is the cache's data: it is closed and never deleted, and one a connection still holds is
// kept in closing for the next open or a Remove after the shutdown.
func (m *Manager) closeEntry(e *entry) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	var errs []error
	if f := e.closing; f != nil {
		err := m.closeFile(f)
		errs = append(errs, err)
		if !errors.Is(err, sqlitepool.ErrStillOpen) {
			e.closing = nil
		}
	}
	if f := e.cur.Load(); f != nil {
		e.cur.Store(nil)
		errs = append(errs, e.closeCurrentLocked(m, f))
	}
	for _, f := range slices.Clone(e.retired) {
		err := m.closeFile(f)
		errs = append(errs, err)
		if errors.Is(err, sqlitepool.ErrStillOpen) {
			continue
		}
		e.dropRetiredLocked(f)
		for _, p := range sidecarsOf(f.path) {
			errs = append(errs, m.deleteFile(p))
		}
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
