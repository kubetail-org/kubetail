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

// The dashboard Overview's numbers and rows, counted in the cache's store, and the state
// watch that serves them.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster/internal/kubestore"
)

// ClusterCachedDataOverview is what the dashboard's Overview page shows of one cache under
// one namespace scope.
type ClusterCachedDataOverview struct {
	// Exists is false when the pair names no live cache; every other field is then empty.
	Exists bool
	// CacheID and Namespace are the pair the value was read for.
	CacheID   ClusterCacheID
	Namespace string
	// AsOf is the sidecar's clock when the value was read.
	AsOf  time.Time
	Nodes ClusterCachedDataOverviewNodes
	Pods  ClusterCachedDataOverviewPods
	// ProblemPods is the first few failing or pending pods.
	ProblemPods []ClusterCachedDataOverviewPod
	// Namespaces is every namespace in scope.
	Namespaces []ClusterCachedDataOverviewNamespace
	// WarningCount is how many Warning events were seen in the last hour; Warnings is the
	// newest few of them.
	WarningCount int
	Warnings     []ClusterCachedDataOverviewWarning
}

// ClusterCachedDataOverviewNodes counts every node, whatever the namespace.
type ClusterCachedDataOverviewNodes struct {
	Total, Ready int
}

// ClusterCachedDataOverviewPods counts the pods in scope, finished ones left out.
type ClusterCachedDataOverviewPods struct {
	Total, Running, Failing, Pending int
}

// ClusterCachedDataOverviewPod is one problem pod.
type ClusterCachedDataOverviewPod struct {
	UID, Name, Namespace string
	// OwnerKind and OwnerName are the workload that owns the pod, empty when it has none.
	OwnerKind, OwnerName string
	Status               ClusterCachedDataObjectStatus
	// Since is when the problem began, zero when the pod carries no time.
	Since time.Time
}

// ClusterCachedDataOverviewNamespace is one namespace's workloads and pods.
type ClusterCachedDataOverviewNamespace struct {
	Name            string
	Workloads, Pods int
}

// ClusterCachedDataOverviewWarning is one recent Warning event.
type ClusterCachedDataOverviewWarning struct {
	UID, Reason                                   string
	InvolvedKind, InvolvedNamespace, InvolvedName string
	LastSeen                                      time.Time
}

// ClusterCachedDataObjectStatus is an object's status as its kind's table draws it.
type ClusterCachedDataObjectStatus struct {
	Label string
	Tone  ClusterCachedDataObjectStatusTone
}

// ClusterCachedDataObjectStatusTone is the tone a status is drawn in.
type ClusterCachedDataObjectStatusTone string

const (
	ClusterCachedDataObjectStatusToneOk      ClusterCachedDataObjectStatusTone = "Ok"
	ClusterCachedDataObjectStatusTonePending ClusterCachedDataObjectStatusTone = "Pending"
	ClusterCachedDataObjectStatusToneFailing ClusterCachedDataObjectStatusTone = "Failing"
)

// objectStatusTones maps the store's tones onto the wire's.
var objectStatusTones = map[string]ClusterCachedDataObjectStatusTone{
	kubestore.ToneOK:      ClusterCachedDataObjectStatusToneOk,
	kubestore.TonePending: ClusterCachedDataObjectStatusTonePending,
	kubestore.ToneFailing: ClusterCachedDataObjectStatusToneFailing,
}

// objectStatus is a stored label and tone on the wire.
func objectStatus(label, tone string) ClusterCachedDataObjectStatus {
	return ClusterCachedDataObjectStatus{Label: label, Tone: objectStatusTones[tone]}
}

// overviewBusKeys are the store's change keys of what the overview reads: a write to any
// other kind moves none of its numbers.
var overviewBusKeys = []string{
	kubestore.ObjectsKey("v1", "nodes"),
	kubestore.ObjectsKey("v1", "pods"),
	kubestore.ObjectsKey("v1", "namespaces"),
	kubestore.ObjectsKey("apps/v1", "deployments"),
	kubestore.ObjectsKey("apps/v1", "statefulsets"),
	kubestore.ObjectsKey("apps/v1", "daemonsets"),
	kubestore.ObjectsKey("batch/v1", "jobs"),
	kubestore.ObjectsKey("batch/v1", "cronjobs"),
	kubestore.EventsKey,
}

// The overview's pacing. A change is recounted at once after a quiet spell, and a change
// that follows closely waits out the spacing nextChangeRead sets. The cadence is what moves
// the warnings' hour forward when nothing is written.
const (
	defaultOverviewMinInterval = 500 * time.Millisecond
	defaultOverviewCadence     = 30 * time.Second
)

func (a cachedDataAPI) WatchOverviewStateByNamespace(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, namespace string) (*Stream[ClusterCachedDataOverview], error) {
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil {
		return nil, err
	}
	if !live {
		return NewStream(ctx, func(ctx context.Context, out chan<- ClusterCachedDataOverview) error {
			sendAbsent(ctx, out, ClusterCachedDataOverview{CacheID: cacheID, Namespace: namespace})
			return nil
		}), nil
	}
	seat := a.s.overviews.subscribe(overviewKey{cacheID, namespace}, func() *sharedStateWatch[ClusterCachedDataOverview] {
		return newSharedStateWatchFrom(func(ctx context.Context) (stateWatchSource[ClusterCachedDataOverview], error) {
			return openOverviewSource(ctx, a.s.kubestoreMgr, a.s.now, cacheID, namespace)
		}, a.s.overviewMinInterval)
	}, a.s.overviewCadence)
	return NewStream(ctx, func(ctx context.Context, out chan<- ClusterCachedDataOverview) error {
		defer seat.Close()
		for {
			value, err := seat.Next(ctx)
			switch {
			case ctx.Err() != nil, errors.Is(err, errStateWatchEnded):
				// A cleared cache ends the stream cleanly, so the client reconnects into
				// the new file.
				return nil
			case err != nil:
				return err
			}
			if !sendFrame(ctx, out, value) { // coverage:ignore a consumer leaving between Next and the send races Next's own check of ctx
				return nil
			}
		}
	}), nil
}

// overviewWatches is the overview's one loop per cache and namespace in use. A loop's
// entry goes once it is idle.
type overviewWatches struct {
	mu      sync.Mutex
	watches map[overviewKey]*sharedStateWatch[ClusterCachedDataOverview]
}

type overviewKey struct {
	cacheID   ClusterCacheID
	namespace string
}

// subscribe seats a subscriber on key's loop, making it with newWatch if none runs.
func (w *overviewWatches) subscribe(key overviewKey, newWatch func() *sharedStateWatch[ClusterCachedDataOverview], cadence time.Duration) *stateWatchSeat[ClusterCachedDataOverview] {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watches == nil {
		w.watches = map[overviewKey]*sharedStateWatch[ClusterCachedDataOverview]{}
	}
	watch, ok := w.watches[key]
	if !ok {
		watch = newWatch()
		watch.onIdle = func() { w.forget(key, watch) }
		w.watches[key] = watch
	}
	return watch.subscribe(cadence)
}

// forget drops key's entry if it is still watch and no one has joined it since it went idle.
func (w *overviewWatches) forget(key overviewKey, watch *sharedStateWatch[ClusterCachedDataOverview]) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watches[key] == watch && watch.idle() {
		delete(w.watches, key)
	}
}

// len is how many keys have a loop.
func (w *overviewWatches) len() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.watches)
}

// overviewSource is one run's binding to the cache's store: it claims the file, listens for
// its changes and then reads, as a cached-data watch does, so a write between the listen
// and the read costs one extra read and is never missed. A cache with no file yet reads
// empty until its file opens.
type overviewSource struct {
	stores    cachedDataWatchStores
	now       func() time.Time
	cacheID   ClusterCacheID
	namespace string

	pings chan struct{}
	stop  context.CancelFunc
	done  chan struct{}

	// Under mu: the binding, nil until the file opens, and how the source ended, nil while
	// it has not.
	mu    sync.Mutex
	store *kubestore.Store
	sub   kubestore.ChangeNotifications
	ended error
}

func openOverviewSource(ctx context.Context, stores cachedDataWatchStores, now func() time.Time, cacheID ClusterCacheID, namespace string) (stateWatchSource[ClusterCachedDataOverview], error) {
	store, sub, err := bind(stores, int64(cacheID), overviewBusKeys...)
	if err != nil {
		return nil, overviewEnd(err)
	}
	ctx, stop := context.WithCancel(ctx)
	src := &overviewSource{
		stores: stores, now: now, cacheID: cacheID, namespace: namespace,
		pings: make(chan struct{}, 1), stop: stop, done: make(chan struct{}),
		store: store, sub: sub,
	}
	go src.forward(ctx, sub)
	return src, nil
}

// overviewEnd is how a source whose store went reports it: a cache that went away ends
// the run cleanly, and anything else is a fault.
func overviewEnd(err error) error {
	if err == nil || cacheGone(err) {
		return errStateWatchEnded
	}
	return err
}

// forward turns the store's change notifications into pings, waiting first for the file
// if it has yet to open. It closes pings once the store has gone.
func (o *overviewSource) forward(ctx context.Context, sub kubestore.ChangeNotifications) {
	defer close(o.done)
	defer close(o.pings)
	if sub == nil {
		if sub = o.awaitStore(ctx); sub == nil {
			return
		}
		o.ping()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-sub.Chan():
			if !ok {
				o.end(errStateWatchEnded)
				return
			}
			o.ping()
		}
	}
}

// awaitStore waits for the cache's file to open and binds the source to it. It answers nil,
// with the source ended, when the file will not open.
func (o *overviewSource) awaitStore(ctx context.Context) kubestore.ChangeNotifications {
	store, sub, err := awaitOpen(ctx, o.stores, int64(o.cacheID), overviewBusKeys...)
	if store == nil {
		o.end(overviewEnd(err))
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.store, o.sub = store, sub
	return sub
}

// end records how the source ended, which the next read reports.
func (o *overviewSource) end(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ended = err
}

func (o *overviewSource) ping() {
	select {
	case o.pings <- struct{}{}:
	default:
	}
}

func (o *overviewSource) changes() <-chan struct{} { return o.pings }

func (o *overviewSource) read(ctx context.Context) (ClusterCachedDataOverview, error) {
	o.mu.Lock()
	store, ended := o.store, o.ended
	o.mu.Unlock()
	if ended != nil {
		return ClusterCachedDataOverview{}, ended
	}
	now := o.now()
	if store == nil {
		return toOverview(o.cacheID, o.namespace, now, kubestore.Overview{}), nil
	}
	read, err := store.GetOverviewByNamespace(ctx, o.namespace, now)
	switch {
	case err == nil:
		return toOverview(o.cacheID, o.namespace, now, read), nil
	case cacheGone(err):
		return ClusterCachedDataOverview{}, errStateWatchEnded
	default:
		return ClusterCachedDataOverview{}, fmt.Errorf("read cache %d overview: %w", o.cacheID, err)
	}
}

func (o *overviewSource) close() {
	o.stop()
	<-o.done
	if o.store != nil {
		o.store.Release()
		o.sub.Close()
	}
}

// toOverview projects the store's overview; the zero one is an empty cache's.
func toOverview(cacheID ClusterCacheID, namespace string, asOf time.Time, r kubestore.Overview) ClusterCachedDataOverview {
	out := ClusterCachedDataOverview{
		Exists: true, CacheID: cacheID, Namespace: namespace, AsOf: asOf,
		Nodes:        ClusterCachedDataOverviewNodes{Total: r.Nodes.Total, Ready: r.Nodes.Ready},
		Pods:         ClusterCachedDataOverviewPods{Total: r.Pods.Total, Running: r.Pods.Running, Failing: r.Pods.Failing, Pending: r.Pods.Pending},
		ProblemPods:  make([]ClusterCachedDataOverviewPod, len(r.ProblemPods)),
		Namespaces:   make([]ClusterCachedDataOverviewNamespace, len(r.Namespaces)),
		WarningCount: r.WarningCount,
		Warnings:     make([]ClusterCachedDataOverviewWarning, len(r.Warnings)),
	}
	for i, p := range r.ProblemPods {
		out.ProblemPods[i] = ClusterCachedDataOverviewPod{
			UID: p.UID, Name: p.Name, Namespace: p.Namespace, OwnerKind: p.OwnerKind, OwnerName: p.OwnerName,
			Status: objectStatus(p.Label, p.Tone),
			Since:  millisToTime(p.Since),
		}
	}
	for i, n := range r.Namespaces {
		out.Namespaces[i] = ClusterCachedDataOverviewNamespace{Name: n.Name, Workloads: n.Workloads, Pods: n.Pods}
	}
	for i, w := range r.Warnings {
		out.Warnings[i] = ClusterCachedDataOverviewWarning{
			UID: w.UID, Reason: w.Reason, InvolvedKind: w.InvolvedKind,
			InvolvedNamespace: w.InvolvedNamespace, InvolvedName: w.InvolvedName,
			LastSeen: millisToTime(w.LastSeen),
		}
	}
	return out
}
