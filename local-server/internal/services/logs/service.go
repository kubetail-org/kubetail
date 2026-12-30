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

package logs

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// Service reads views' lines off the clusters the cluster service connects to, and
// keeps them in each cluster cache's log file.
type Service struct {
	clusters cluster.Service
	files    *logstore.Manager
	set      settings
	// covering wraps the syncer of each page reader of a row, nil outside tests.
	covering func(row int64, c coverer) coverer

	// mu guards caches and closed.
	mu     sync.Mutex
	caches map[int64]*cacheFile
	closed bool
}

// settings is every wait and size of the engine, each a field so a test sets its own.
type settings struct {
	// pageTries are a page's tries of a failing read, and timing the syncers' waits.
	pageTries logsync.Tries
	timing    logsync.Timing
	// walkBudget is the bytes one page's walks may read from the file, and as many
	// again the walks of a first page's counted padding behind.
	walkBudget int64
	// quota is the limits one page's reads from the cluster keep to.
	quota kubelet.Quota
	// lookBytes is what one look for a hole may read.
	lookBytes int64
	// settle is how long a tail's burst of mirror frames waits before one resolve, and
	// retry how long it waits to resolve again after the mirror could not answer.
	settle time.Duration
	retry  time.Duration
	// instanceWait is how long an earlier instance may hold up a later one with no
	// progress before a tail gives it up.
	instanceWait time.Duration
	// edgeWait is how long catching up waits, with no commit, for a follow to save up
	// to an instance's edge before it goes on from where the follow stands.
	edgeWait time.Duration
	// outageLimit is how long a tail tries a failing instance before it excludes it.
	outageLimit time.Duration
	// now is the clock a first page and a tail's start resolve at.
	now func() time.Time
}

// cacheFile is one cache's log file as the service holds it. mu is held while its
// registry is made or closed, so a clear of one cache holds up no other's reads.
type cacheFile struct {
	mu sync.Mutex
	// reg owns the file's syncers and the claim on the file, nil until first use and
	// after a clear.
	reg *logsync.Registry
}

// New is the service over the cluster service, keeping its log files under dir to
// ret, whose sweeps it tells which pods are gone. It owes a Close.
func New(clusters cluster.Service, dir string, ret logstore.Retention) *Service {
	files := logstore.NewManager(dir, ret)
	timing := logsync.DefaultTiming
	timing.Grace = ret.TailGrace
	timing.Flush = ret.WriteTick
	s := &Service{
		clusters: clusters,
		files:    files,
		caches:   map[int64]*cacheFile{},
		set: settings{
			pageTries:    logsync.PageTries,
			timing:       timing,
			walkBudget:   64 << 20,
			quota:        kubelet.DefaultQuota,
			lookBytes:    ret.LookBytes,
			settle:       250 * time.Millisecond,
			retry:        time.Second,
			instanceWait: 30 * time.Second,
			edgeWait:     30 * time.Second,
			outageLimit:  2 * time.Minute,
			now:          time.Now,
		},
	}
	files.SetPodsGone(s.podsGone)
	return s
}

// cache is the cache cacheID's entry, made on first use and kept for the service's
// life.
func (s *Service) cache(cacheID int64) *cacheFile {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.caches[cacheID]
	if c == nil {
		c = &cacheFile{}
		s.caches[cacheID] = c
	}
	return c
}

// registry is the registry of the cache cacheID's log file, made on first use: it
// opens the file, and its syncers find their instances and claim cluster id pinned to
// serverUID, the server the cache mirrors. Every page and tail of one file shares it,
// and so shares each instance's syncer. After Close it refuses with logstore.ErrClosed.
//
// It holds the cache's lock from the lookup to the registry's making, and reads closed
// under it, so Close finds every registry made before it. It never waits for a cache's
// lock while holding s.mu.
func (s *Service) registry(id cluster.ClusterID, cacheID cluster.ClusterCacheID, serverUID string) (*logsync.Registry, error) {
	c := s.cache(int64(cacheID))
	c.mu.Lock()
	defer c.mu.Unlock()
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, logstore.ErrClosed
	}
	if c.reg != nil {
		return c.reg, nil
	}
	file, err := s.files.OpenOrCreate(int64(cacheID))
	if err != nil {
		return nil, err
	}
	c.reg = logsync.NewRegistry(file, s.locate(id, serverUID), s.openBackend(id, serverUID), s.set.timing)
	return c.reg, nil
}

// openBackend is how a registry's follows claim cluster id, pinned to serverUID: a claim
// that watches the cluster's record and is revoked when Kubetail stops connecting.
func (s *Service) openBackend(id cluster.ClusterID, serverUID string) logsync.OpenBackend {
	return func(ctx context.Context) (kubelet.Backend, func(), error) {
		claim, err := kubelet.Open(ctx, s.clusters, id, serverUID, s.set.retry)
		if err != nil {
			return nil, nil, err
		}
		return kubelet.New(claim.Get), claim.Close, nil
	}
}

// errCacheCleared ends a tail whose cache was cleared or removed under it. The caller
// resumes the tail from its last cursor and Seen.
var errCacheCleared = refusal.New(refusal.CodeReplaced, "Kubetail's saved logs of this cluster were cleared, so this tail ended. Open it again to read on.")

// errServiceClosed ends a tail the service closed under, which clears nothing.
var errServiceClosed = fmt.Errorf("logs: the service closed: %w", logstore.ErrClosed)

// closeRegistryLocked closes c's registry, if it has one, ending every read into its
// file and, with cause, every tail of it.
func (c *cacheFile) closeRegistryLocked(cause error) error {
	if c.reg == nil {
		return nil
	}
	reg := c.reg
	c.reg = nil
	return reg.CloseWith(cause)
}

// retire closes the cache cacheID's registry, then does fn to the file, in one step
// under the cache's lock: a registry made between the two would hold the file fn
// retires.
func (s *Service) retire(cacheID int64, fn func(cacheID int64) error) error {
	c := s.cache(cacheID)
	c.mu.Lock()
	defer c.mu.Unlock()
	return errors.Join(c.closeRegistryLocked(errCacheCleared), fn(cacheID))
}

// recoverUnbuilt turns a panic of code not built yet into *err, so a request that
// reaches it is an error in the viewer and Local-Server stays up. Any other panic goes
// on. Fetch and TailFromCursor defer it until step 17 leaves no such panic.
func recoverUnbuilt(err *error) {
	r := recover()
	if r == nil {
		return
	}
	if isUnbuilt(r) {
		*err = fmt.Errorf("logs: %s", r)
		return
	}
	panic(r)
}

// isUnbuilt is whether p is the panic of code not built yet.
func isUnbuilt(p any) bool {
	msg, ok := p.(string)
	return ok && strings.HasPrefix(msg, "not implemented: step ")
}

// Close closes every registry, then the log files, and refuses any registry after. The
// cluster service's cache pass may still clear or remove a file after it.
func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	caches := slices.Collect(maps.Values(s.caches))
	s.mu.Unlock()
	var errs []error
	for _, c := range caches {
		c.mu.Lock()
		errs = append(errs, c.closeRegistryLocked(errServiceClosed))
		c.mu.Unlock()
	}
	return errors.Join(append(errs, s.files.Close())...)
}

// Clear empties the cache cacheID's log file, and Remove deletes it for good: the
// cluster service calls them with the cache's clear and removal. Each first closes the
// file's registry, so no syncer writes into the file as it goes.
func (s *Service) Clear(cacheID int64) error  { return s.retire(cacheID, s.files.Clear) }
func (s *Service) Remove(cacheID int64) error { return s.retire(cacheID, s.files.Remove) }

var _ cluster.CacheFileOwner = (*Service)(nil)

// podsGone answers which of uids the mirror of the cache cacheID no longer holds,
// for the log file's sweep. It answers none unless that
// cache is its cluster's active one, trusted and mirroring pods: a stream the sweep
// removes is gone for good, so a pod is gone only when the mirror is sure.
func (s *Service) podsGone(ctx context.Context, cacheID int64, uids []string) ([]string, error) {
	cache, err := s.clusters.Caches().Get(ctx, cluster.ClusterCacheID(cacheID))
	if err != nil || cache == nil {
		return nil, err
	}
	arg, _ := json.Marshal(uids) // a list of strings always marshals
	var gone []string
	err = s.clusters.CachedData().ReadActive(ctx, cache.Spec.ClusterID, "", len(uids)+1, maxBytes, func(q cluster.CacheReading, active cluster.ActiveCluster) error {
		// Set whole, never appended to: ReadActive may run this twice.
		gone = nil
		r := reading{q}
		if active.Cache.ID != cache.ID {
			return nil
		}
		mirrored, err := r.mirrors(mirrorKinds[SourcePod])
		if err != nil || !mirrored {
			return err
		}
		rows, err := r.rows(`SELECT uid FROM objects WHERE api_version = 'v1' AND kind = 'Pod' AND uid IN (SELECT value FROM json_each(?))`, string(arg))
		if err != nil {
			return err
		}
		held := map[string]bool{}
		for _, row := range rows {
			held[cluster.CellText(row[0])] = true
		}
		for _, uid := range uids {
			if !held[uid] {
				gone = append(gone, uid)
			}
		}
		return nil
	})
	if errors.Is(err, cluster.ErrNoCache) || errors.Is(err, cluster.ErrSyncing) {
		return nil, nil
	}
	return gone, err
}
