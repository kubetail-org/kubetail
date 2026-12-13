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

// The dashboard overview: one cache's counts and first few rows as a state watch, and the loop
// per cache and namespace that reads them for every subscriber.
package cluster

import (
	"context"
	"errors"
	"time"

	"github.com/amorey/gobus"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster/internal/kubestore"
)

// ClusterCachedDataOverview is one reading of a cache's overview, for one namespace or every
// one. A pair naming no live cache reads with Exists false, zero counts and empty lists.
type ClusterCachedDataOverview struct {
	Exists    bool
	CacheID   ClusterCacheID
	Namespace string
	// AsOf is the sidecar's clock when the value was read.
	AsOf           time.Time
	Nodes          ClusterCachedDataOverviewNodes
	Pods           ClusterCachedDataOverviewPods
	ProblemPods    []ClusterCachedDataOverviewPod
	NamespaceCount int
	WorkloadCount  int
	Namespaces     []ClusterCachedDataOverviewNamespace
	WarningCount   int
	Warnings       []ClusterCachedDataOverviewWarning
}

// ClusterCachedDataOverviewNodes counts every node, whatever the namespace.
type ClusterCachedDataOverviewNodes struct {
	Total int
	Ready int
}

// ClusterCachedDataOverviewPods counts the pods in scope with a status, finished ones left out.
type ClusterCachedDataOverviewPods struct {
	Total   int
	Running int
	Failing int
	Pending int
}

// ClusterCachedDataOverviewPod is one problem pod.
type ClusterCachedDataOverviewPod struct {
	UID       string
	Name      string
	Namespace string
	// OwnerKind and OwnerName are the workload that owns the pod, empty for none.
	OwnerKind string
	OwnerName string
	Status    ClusterCachedDataObjectStatus
	// StaticPodUID is the static Pod a mirror Pod stands for, nil for any other pod.
	StaticPodUID *string
}

// ClusterCachedDataOverviewNamespace is one namespace, with its workloads and every pod in it.
type ClusterCachedDataOverviewNamespace struct {
	Name      string
	Workloads int
	Pods      int
}

// ClusterCachedDataOverviewWarning is one Warning event.
type ClusterCachedDataOverviewWarning struct {
	UID               string
	Reason            string
	InvolvedKind      string
	InvolvedNamespace string
	InvolvedName      string
	// LastSeen is zero when the event carried none.
	LastSeen time.Time
}

// ClusterCachedDataObjectStatus is an object's status as its kind's table draws it.
type ClusterCachedDataObjectStatus struct {
	// Label is the dashboard's text for the status: display text, often kubectl's word.
	Label   string
	Verdict ClusterCachedDataObjectStatusVerdict
	// FirstSeenAt is the cache's clock at the first write that showed the verdict.
	FirstSeenAt time.Time
	// ClusterAt is the cluster's own time on the fact the reading came from, zero when that
	// fact carries none.
	ClusterAt time.Time
	// Containers are a pod's containers' statuses, read with its body; nil for every other
	// kind, and where the status is read without the body.
	Containers []ClusterCachedDataObjectContainerStatus
}

// ClusterCachedDataObjectContainerStatus is one container's status, as a pod's container list
// draws it.
type ClusterCachedDataObjectContainerStatus struct {
	Name    string
	Init    bool
	Label   string
	Verdict ClusterCachedDataObjectStatusVerdict
}

// ClusterCachedDataObjectStatusVerdict is what a status amounts to. The values are the
// store's.
type ClusterCachedDataObjectStatusVerdict string

const (
	ClusterCachedDataObjectStatusVerdictOk      ClusterCachedDataObjectStatusVerdict = kubestore.VerdictOK
	ClusterCachedDataObjectStatusVerdictPending ClusterCachedDataObjectStatusVerdict = kubestore.VerdictPending
	ClusterCachedDataObjectStatusVerdictFailing ClusterCachedDataObjectStatusVerdict = kubestore.VerdictFailing
	ClusterCachedDataObjectStatusVerdictPaused  ClusterCachedDataObjectStatusVerdict = kubestore.VerdictPaused
)

// Status labels the monitor's statements match. The values are the store's.
const (
	ClusterCachedDataObjectStatusLabelTerminating        = kubestore.LabelTerminating
	ClusterCachedDataObjectStatusLabelRecoveringStarting = kubestore.LabelRecoveringStarting
	ClusterCachedDataObjectStatusLabelRecoveringRunning  = kubestore.LabelRecoveringRunning
	// ClusterCachedDataObjectStatusLabelInitPrefix prefixes a pod's label that is an init
	// container's.
	ClusterCachedDataObjectStatusLabelInitPrefix = kubestore.LabelInitPrefix
)

// ClusterCachedDataRecoveringFor is how long a crash loop's proven retry reads
// ClusterCachedDataObjectStatusLabelRecoveringRunning.
const ClusterCachedDataRecoveringFor = kubestore.RecoveringFor

// The overview's pacing. The cadence moves the warnings' hour forward when nothing is written.
// A change is read no sooner than the minimum interval after the last read began, or five times
// that read's duration, whichever is longer, so a burst of writes costs one read and reading
// for changes takes at most a fifth of a core, whatever the cluster's size.
const (
	defaultOverviewCadence     = 30 * time.Second
	defaultOverviewMinInterval = 500 * time.Millisecond
)

// nextChangeRead is when a change may next be read, after a read that began at begun and took
// took.
func nextChangeRead(begun time.Time, took, minInterval time.Duration) time.Time {
	return begun.Add(max(minInterval, 5*took))
}

// overviewKey names one loop. It has no cluster in it: a subscriber's pair is checked before it
// joins. clears is the cache's count of clears at the join, so a subscriber that comes after a
// clear never joins the loop that clear is ending.
type overviewKey struct {
	cacheID   ClusterCacheID
	namespace string
	clears    uint64
}

// joinOverview subscribes to the loop of cacheID's overview in namespace, making it if no one
// holds it. Call leave when done.
func (s *service) joinOverview(cacheID ClusterCacheID, namespace string) (seat *stateWatchSeat[ClusterCachedDataOverview], leave func()) {
	s.overviewMu.Lock()
	defer s.overviewMu.Unlock()
	key := overviewKey{cacheID: cacheID, namespace: namespace, clears: s.kubestoreMgr.Clears(int64(cacheID))}
	if s.overviews == nil {
		s.overviews = map[overviewKey]*sharedStateWatch[ClusterCachedDataOverview]{}
	}
	loop := s.overviews[key]
	if loop == nil {
		loop = newSourcedStateWatch(func(cadence time.Duration) stateWatchSource[ClusterCachedDataOverview] {
			return &overviewSource{
				stores: s.kubestoreMgr, cacheID: key.cacheID, namespace: key.namespace, clears: key.clears, now: s.now,
				cadence: cadence, minInterval: s.overviewMinInterval,
			}
		})
		s.overviews[key] = loop
	}
	seat = loop.subscribe(s.overviewCadence)
	return seat, func() { s.leaveOverview(key, loop, seat) }
}

// leaveOverview gives up seat, and forgets key's loop once no one holds it. Under overviewMu,
// so a join never finds a loop a leave is about to forget.
func (s *service) leaveOverview(key overviewKey, loop *sharedStateWatch[ClusterCachedDataOverview], seat *stateWatchSeat[ClusterCachedDataOverview]) {
	s.overviewMu.Lock()
	defer s.overviewMu.Unlock()
	seat.Close()
	if loop.idle() && s.overviews[key] == loop {
		delete(s.overviews, key)
	}
}

// overviewSource reads one cache's overview in one namespace, for one run of its loop. It
// claims the cache's file and listens for its changes before it reads, as a cached-data watch
// does, so it never misses a write; with no file yet it reads an empty value and waits for one.
// A clear ends the run whether or not it has a file, so no subscriber reads across one.
type overviewSource struct {
	stores    cachedDataWatchStores
	cacheID   ClusterCacheID
	namespace string
	// clears is the cache's count of clears when the loop was made. A later count ends the run.
	clears               uint64
	now                  func() time.Time
	cadence, minInterval time.Duration

	store *kubestore.Store
	sub   kubestore.ChangeNotifications
	// opens is set while there is no file to bind.
	opens kubestore.CacheOpenChangeNotifications
	// begun and took are the last read's, which space the next read for a change.
	begun time.Time
	took  time.Duration
}

func (s *overviewSource) read(ctx context.Context) (ClusterCachedDataOverview, error) {
	s.begun = time.Now()
	defer func() { s.took = time.Since(s.begun) }()

	asOf := s.now()
	if s.store == nil {
		// Listening, then binding, so neither a clear nor a file made between them is missed.
		if s.opens == nil {
			s.opens = s.stores.ListenForCacheOpenChanges(int64(s.cacheID))
		}
		// A clear after the bind closes the bound file, as for any bound source.
		store, sub, cleared, err := bindUncleared(s.stores, int64(s.cacheID), s.clears, kubestore.OverviewKeys...)
		if cleared {
			return ClusterCachedDataOverview{}, errStateWatchSourceClosed
		}
		if err != nil {
			return ClusterCachedDataOverview{}, overviewSourceErr(err)
		}
		if store == nil {
			return toCachedDataOverview(s.cacheID, s.namespace, asOf, true, kubestore.Overview{}), nil
		}
		s.store, s.sub = store, sub
		s.opens.Close()
		s.opens = nil
	}
	// A change queued before the read is in it. One that lands during it stays queued.
	_, _ = s.sub.TryRecvAll()
	o, err := s.store.GetOverviewByNamespace(ctx, s.namespace, asOf)
	if err != nil { // coverage:ignore a reading holds its file, so only a corrupt one fails here, which kubestore's tests cover
		return ClusterCachedDataOverview{}, overviewSourceErr(err)
	}
	return toCachedDataOverview(s.cacheID, s.namespace, asOf, true, o), nil
}

// overviewSourceErr is a failed bind or read as the loop takes it: a cache a clear or a teardown took
// ends the run cleanly, and anything else fails it.
func overviewSourceErr(err error) error {
	if cacheGone(err) {
		return errStateWatchSourceClosed
	}
	return err
}

func (s *overviewSource) wait(ctx context.Context, wake <-chan struct{}) error {
	cadence := time.NewTimer(s.cadence)
	defer cadence.Stop()
	var (
		// Set by the first change, which is the last one received: the read it waits for has
		// every later write in it, and finds a file closed since.
		spacing <-chan time.Time
		changes <-chan error
		opens   <-chan gobus.Event[int64, struct{}]
	)
	if s.sub != nil {
		var stop func()
		changes, stop = s.listenForChanges(ctx)
		defer stop()
	}
	if s.opens != nil {
		opens = s.opens.Chan()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
			return nil
		case <-cadence.C:
			return nil
		case <-spacing:
			return nil
		case _, ok := <-opens:
			if !ok { // coverage:ignore the manager closes its open signal only as it shuts down
				return errStateWatchSourceClosed
			}
			return nil
		case err := <-changes:
			if errors.Is(err, gobus.ErrClosed) {
				// The file closed under the loop: a clear, a teardown, a shutdown.
				return errStateWatchSourceClosed
			}
			if err != nil { // coverage:ignore taken only when ctx ends as the receive does, which no test can order
				return err
			}
			delay := time.Until(nextChangeRead(s.begun, s.took, s.minInterval))
			if delay <= 0 {
				return nil
			}
			spacing = time.After(delay)
			changes = nil
		}
	}
}

// listenForChanges sends nil for each change and the receive's error once it fails, until stop
// returns. It receives from the subscription and never opens its channel, whose feeder would
// hold a change where read's clearing could not reach it.
func (s *overviewSource) listenForChanges(ctx context.Context) (<-chan error, func()) {
	ctx, cancel := context.WithCancel(ctx)
	changes := make(chan error)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, err := s.sub.RecvContext(ctx)
			select {
			case changes <- err:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return changes, func() {
		cancel()
		<-done
	}
}

func (s *overviewSource) close() {
	if s.store != nil {
		s.store.Release()
		s.sub.Close()
	}
	if s.opens != nil {
		s.opens.Close()
	}
}

// toCachedDataOverview projects the store's reading. Every list is non-nil, as the wire's
// non-null lists are.
func toCachedDataOverview(cacheID ClusterCacheID, namespace string, asOf time.Time, exists bool, o kubestore.Overview) ClusterCachedDataOverview {
	v := ClusterCachedDataOverview{
		Exists:         exists,
		CacheID:        cacheID,
		Namespace:      namespace,
		AsOf:           asOf,
		Nodes:          ClusterCachedDataOverviewNodes(o.Nodes),
		Pods:           ClusterCachedDataOverviewPods(o.Pods),
		ProblemPods:    make([]ClusterCachedDataOverviewPod, 0, len(o.ProblemPods)),
		NamespaceCount: o.NamespaceCount,
		WorkloadCount:  o.WorkloadCount,
		Namespaces:     make([]ClusterCachedDataOverviewNamespace, 0, len(o.Namespaces)),
		WarningCount:   o.WarningCount,
		Warnings:       make([]ClusterCachedDataOverviewWarning, 0, len(o.Warnings)),
	}
	for _, p := range o.ProblemPods {
		pod := ClusterCachedDataOverviewPod{
			UID: p.UID, Name: p.Name, Namespace: p.Namespace, OwnerKind: p.OwnerKind, OwnerName: p.OwnerName,
			Status: objectStatusOf(p.StatusLabel, p.StatusVerdict, p.StatusFirstSeenAt, p.StatusClusterAt),
		}
		if p.StaticPodUID != "" {
			pod.StaticPodUID = &p.StaticPodUID
		}
		v.ProblemPods = append(v.ProblemPods, pod)
	}
	for _, n := range o.Namespaces {
		v.Namespaces = append(v.Namespaces, ClusterCachedDataOverviewNamespace(n))
	}
	for _, w := range o.Warnings {
		v.Warnings = append(v.Warnings, ClusterCachedDataOverviewWarning{
			UID: w.UID, Reason: w.Reason, InvolvedKind: w.InvolvedKind, InvolvedNamespace: w.InvolvedNamespace,
			InvolvedName: w.InvolvedName, LastSeen: millisToTime(w.LastSeenAt),
		})
	}
	return v
}

// streamOverview sends seat's readings until the subscriber leaves or the run ends. A source
// that closed ends the stream cleanly.
func streamOverview(ctx context.Context, out chan<- ClusterCachedDataOverview, seat *stateWatchSeat[ClusterCachedDataOverview]) error {
	for {
		v, err := seat.Next(ctx)
		if errors.Is(err, errStateWatchSourceClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		if !sendFrame(ctx, out, v) { // coverage:ignore taken only when the subscriber leaves with a frame in flight, which no test can order
			return nil
		}
	}
}
