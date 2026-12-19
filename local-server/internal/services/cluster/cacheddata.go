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

// What a ClusterCache holds: the discovered kind catalog and the cached Kubernetes
// objects and Events read back out of it, each paired with its collection watch frame,
// plus the CachedData implementation. Mirrors the cluster-data section of
// graph/schema.graphqls.
package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/rawjson"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/internal/kubestore"
)

// ClusterCachedDataKind is one entry in a cluster's discovered kind catalog — a kind the API
// server advertises, built-in or CRD. It powers the dashboard's dynamic resource nav,
// which is why it carries the plural resource name (to dedupe against the curated
// catalog) and the api group via APIVersion (to bucket the kind into a nav group).
type ClusterCachedDataKind struct {
	// APIVersion is the group/version, e.g. "apps/v1" or "v1" for the core group.
	APIVersion string
	// Kind is the Kind name, e.g. "Deployment".
	Kind string
	// Resource is the plural lowercase URL form, e.g. "deployments".
	Resource string
	// Scope is "Namespaced" or "Cluster".
	Scope string
	// IsCRD is true when the kind is backed by a CustomResourceDefinition.
	IsCRD bool
	// PrinterColumns is what a CRD asks a client to render for this version, empty for a
	// built-in and for a CRD declaring none.
	PrinterColumns []PrinterColumn
	// Count is the number of objects of this kind currently in the cache (0 for a
	// kind the API server advertises but has no cached instances of).
	Count int
	// FailingCount is how many of them have a failing status, in the same scope as Count. 0 for a
	// kind with no status reader.
	FailingCount int
}

// PrinterColumn is one of a CRD's additionalPrinterColumns entries: a header and where to read
// its value from. **The value is never read here** — Local-Server ships the descriptor and the
// client evaluates JSONPath against the object's native body, which is what shipping that body
// bought.
type PrinterColumn struct {
	// Name is the column header, e.g. "Replicas".
	Name string `json:"name"`
	// Type is the OpenAPI type — integer, number, string, boolean, or date. It drives how a
	// client renders the value, never how this parses it, so an unrecognized one is passed on.
	Type string `json:"type"`
	// JSONPath is the path into the object body, e.g. ".spec.replicas".
	JSONPath string `json:"jsonPath"`
	// Priority is kubectl's: above 0 is hidden unless -o wide.
	Priority int `json:"priority"`
}

// ClusterCachedDataKindCollectionWatchFrame is one frame on a cache's kind-catalog watch. Consumers
// key on APIVersion + Resource; a kind whose Count changes arrives as Modified.
// CacheID and Namespace are provenance: a client watching the active cache uses them to
// reject a late frame from a superseded watch still draining after a switch.
type ClusterCachedDataKindCollectionWatchFrame struct {
	Type CollectionWatchFrameType
	// Kind is nil on a Bookmark.
	Kind    *ClusterCachedDataKind
	CacheID ClusterCacheID
	// Namespace is the one the counts were taken in, "" for the whole cache.
	Namespace string
}

// ID is the kind's kindKey, nil on a Bookmark. It keys every change, a Deleted
// included, whose item is not read.
func (f ClusterCachedDataKindCollectionWatchFrame) ID() *string {
	if f.Kind == nil {
		return nil
	}
	return new(kindKey(f.Kind.APIVersion, f.Kind.Resource))
}

// kindKey is a kind's identity in the kinds watch: the key it diffs by and the frame's id.
func kindKey(apiVersion, resource string) string {
	return apiVersion + "/" + resource
}

// ClusterCachedDataEvent is one cached Kubernetes Event from a cluster's synced data,
// powering the dashboard's events table. The involved-object identity is flattened
// onto the record and any field of it may be empty (a name-only reference carries no
// namespace); the raw event body is not exposed.
type ClusterCachedDataEvent struct {
	// UID is the Event's own object UID — the stable identity a watch keys on.
	UID string
	// Name is the Event's own object name (empty if unset).
	Name string
	// Type is the event severity — conventionally Normal or Warning, but an open string
	// (Kubernetes doesn't constrain Event.type), so it's passed through verbatim rather
	// than bound to the closed EventType enum. Empty when the source Event omitted it.
	Type string
	// Reason is the CamelCase machine reason, e.g. "BackOff" (empty if unset).
	Reason string
	// Message is the human-readable detail (empty if unset).
	Message string
	// Count is how many times the event has fired (coalesced series count; >= 1).
	Count int
	// FirstSeen/LastSeen are the first and latest occurrence times (zero when the
	// source Event carried no timestamp).
	FirstSeen time.Time
	LastSeen  time.Time
	// InvolvedUID is the UID of the object the event is about, empty when the event
	// names none (involvedObject.uid is optional).
	InvolvedUID string
	// InvolvedAPIGroup/InvolvedKind/InvolvedNamespace/InvolvedName identify the object
	// the event is about (any may be empty). InvolvedAPIGroup is empty for the core group
	// and nil when the reference names no apiVersion.
	InvolvedAPIGroup  *string
	InvolvedKind      string
	InvolvedNamespace string
	InvolvedName      string
	// ReportingController and ReportingInstance say what reported the event and which
	// instance of it: the node for a kubelet (either may be empty).
	ReportingController string
	ReportingInstance   string
}

// ClusterCachedDataEventCollectionWatchFrame is one frame on a cache's events watch. Consumers key on
// UID; a re-firing event arrives as Modified (its Count/LastSeen move), and one the server
// dropped arrives as Deleted carrying its last-known row. CacheID is provenance, as on
// ClusterCachedDataKindCollectionWatchFrame.
type ClusterCachedDataEventCollectionWatchFrame struct {
	Type CollectionWatchFrameType
	// Event is nil on a Bookmark.
	Event   *ClusterCachedDataEvent
	CacheID ClusterCacheID
}

// ID is the item's id, nil on a Bookmark. It keys every change, a Deleted
// included, whose item is not read.
func (f ClusterCachedDataEventCollectionWatchFrame) ID() *string {
	if f.Event == nil {
		return nil
	}
	return &f.Event.UID
}

// ClusterCachedDataQueryResult is one statement's answer over a cache's views. Cells are
// int64, float64, string, []byte or nil; More says rows were left out.
type ClusterCachedDataQueryResult struct {
	Columns []string
	Rows    [][]any
	More    bool
}

// QueryError is SQLite refusing a statement: its message, and nothing of the store's.
type QueryError struct {
	Message string
}

func (e *QueryError) Error() string { return e.Message }

// ClusterCachedDataObject is one cached Kubernetes object read from the active cache. The
// typed identity fields are enough to key the watch, sort, and render Name/Namespace/
// Age without parsing the body; RawJSON carries the full native body, from which the
// frontend derives kind-specific columns. It is filled per frame rather than per row — the
// diff runs on kubestore.ObjectRow, which has no body — so this record is what a frame
// carries, never what is compared.
type ClusterCachedDataObject struct {
	// UID is the object's UID — the stable identity a watch keys on.
	UID string
	// APIVersion is the group/version, e.g. "apps/v1".
	APIVersion string
	// Kind is the Kind name, e.g. "Deployment".
	Kind string
	// Namespace is the object's namespace (empty for a cluster-scoped kind).
	Namespace string
	// Name is the object's name.
	Name string
	// CreationTimestamp drives the universal Age column (zero when the source object
	// carried none; the field resolver maps zero → null).
	CreationTimestamp time.Time
	// RawJSON is the object's full native body (JSON), forwarded verbatim from the cache
	// (managedFields + the kubectl last-applied annotation stripped at write time). Empty on
	// a Deleted frame, and when the body would not load; the field resolver serves it as the
	// JSON scalar.
	RawJSON rawjson.RawJSON
	// Status is a pod's status as its table draws it, read off the row; empty for every other
	// kind and for a pod with no status yet, which the field resolver serves as null.
	Status ClusterCachedDataObjectStatus
}

// ClusterCachedDataObjectCollectionWatchFrame is one frame on a cache's per-kind objects watch.
// Consumers key on UID. Provenance is CacheID *plus* (APIVersion, Resource): this
// watch is keyed by kind as well as cache, so a client switching resources within one
// cache needs the kind to reject a straggler from the previous subscription.
type ClusterCachedDataObjectCollectionWatchFrame struct {
	Type CollectionWatchFrameType
	// Object is nil on a Bookmark.
	Object     *ClusterCachedDataObject
	CacheID    ClusterCacheID
	APIVersion string
	Resource   string
}

// ID is the item's id, nil on a Bookmark. It keys every change, a Deleted
// included, whose item is not read.
func (f ClusterCachedDataObjectCollectionWatchFrame) ID() *string {
	if f.Object == nil {
		return nil
	}
	return &f.Object.UID
}

// ClusterCachedDataObjectState is one cached object as its state watch sends it. Object is nil
// while the cache holds no object of that uid. CacheID, APIVersion, Resource and UID are
// provenance, as on the objects watch: a client switching objects rejects a straggler by them.
type ClusterCachedDataObjectState struct {
	Object     *ClusterCachedDataObject
	CacheID    ClusterCacheID
	APIVersion string
	Resource   string
	UID        string
}

// The trailing edges each watch collapses a burst of writes onto. Three, because they do
// not carry the same load: events are the highest-volume stream and the one that storms,
// so its window is the loosest. Each is what a re-read costs at worst, and the bus's own
// coalescing is not a substitute — it merges only what a reader has not yet taken.
const (
	dataKindsDebounce   = 250 * time.Millisecond
	dataObjectsDebounce = 250 * time.Millisecond
	dataEventsDebounce  = 500 * time.Millisecond
)

// dataRetryInterval paces a re-read that failed. Needed because the change bus is keyed by
// what was written: a kind nobody writes to may not ping for hours, so one transient error
// would leave the client's table empty until something else moved.
const dataRetryInterval = 2 * time.Second

// gate resolves the (cluster, cache) pair every method is scoped by. ok false is a pair
// that will never resolve — no such cache, or one belonging to another cluster — which the
// callers answer as definitively empty rather than as an error or a wait.
func (a cachedDataAPI) gate(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID) (bool, error) {
	return a.s.cacheBelongsTo(ctx, clusterID, cacheID)
}

// cacheGone reports the sentinels that mean a cache went away rather than broke: a clear, a
// remove or a shutdown took the file a claim was bound to. Each is expected, so a read
// answers empty and a watch ends clean. **Every other open failure is a storage fault** — a
// corrupt file, a permission, a migration that would not run — and reporting it as an empty
// cache would tell a user their cluster serves nothing, with nothing to act on.
func cacheGone(err error) bool {
	return errors.Is(err, kubestore.ErrCleared) || errors.Is(err, kubestore.ErrRemoved) ||
		errors.Is(err, kubestore.ErrClosed)
}

func (a cachedDataAPI) ListKinds(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, namespace string) ([]ClusterCachedDataKind, error) {
	return a.readKinds(ctx, clusterID, cacheID, func(s *kubestore.Store) ([]kubestore.KindCatalogRow, error) {
		return s.KindCatalogIn(ctx, namespace)
	})
}

func (a cachedDataAPI) ListKindCatalog(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID) ([]ClusterCachedDataKind, error) {
	return a.readKinds(ctx, clusterID, cacheID, func(s *kubestore.Store) ([]kubestore.KindCatalogRow, error) {
		return s.KindCatalog(ctx)
	})
}

// readKinds runs one catalog read on a cache, or reads none for a cache that is gone or was
// never synced.
func (a cachedDataAPI) readKinds(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, read func(*kubestore.Store) ([]kubestore.KindCatalogRow, error)) ([]ClusterCachedDataKind, error) {
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil || !live {
		return nil, err
	}
	// Claims rather than borrowing an open file: nothing holds a cache open while it is
	// idle, so a paused one would otherwise read empty over rows still on disk. Never an
	// OpenOrCreate, which would resurrect a cache mid-teardown.
	store, ok, err := a.s.kubestoreMgr.OpenExisting(ctx, int64(cacheID))
	switch {
	case err != nil && !cacheGone(err):
		return nil, err
	case err != nil, !ok:
		// Gone under us, or no file at all — never synced. Empty, not an error.
		return nil, nil
	}
	defer store.Release()

	rows, err := read(store)
	if err != nil {
		return nil, fmt.Errorf("read cache %d kinds: %w", cacheID, err)
	}
	kinds := make([]ClusterCachedDataKind, 0, len(rows))
	for _, r := range rows {
		kinds = append(kinds, toCachedDataKind(r))
	}
	return kinds, nil
}

func (a cachedDataAPI) WatchKindCollection(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, namespace string) (*Stream[ClusterCachedDataKindCollectionWatchFrame], error) {
	bookmark := ClusterCachedDataKindCollectionWatchFrame{Type: CollectionWatchFrameBookmark, CacheID: cacheID, Namespace: namespace}
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil {
		return nil, err
	}
	if !live {
		return emptyStream(ctx, bookmark), nil
	}
	return runCachedDataWatch(ctx, cachedDataWatchSpec[kubestore.KindCatalogRow, ClusterCachedDataKindCollectionWatchFrame]{
		stores:  a.s.kubestoreMgr,
		cacheID: int64(cacheID),
		// Every key: a kind's count moves on an object write, and the hardcoded
		// ('v1','Event') count on an event write, and the catalog itself on a sweep.
		debounce: dataKindsDebounce,
		retry:    dataRetryInterval,
		key:      func(r kubestore.KindCatalogRow) string { return kindKey(r.APIVersion, r.Resource) },
		read: func(ctx context.Context, s *kubestore.Store) ([]kubestore.KindCatalogRow, kubestore.Cursor, error) {
			rows, err := s.KindCatalogIn(ctx, namespace)
			return rows, kubestore.Cursor{}, err
		},
		frame: func(_ context.Context, _ *kubestore.Store, t CollectionWatchFrameType, r kubestore.KindCatalogRow) ClusterCachedDataKindCollectionWatchFrame {
			kind := toCachedDataKind(r)
			return ClusterCachedDataKindCollectionWatchFrame{Type: t, Kind: &kind, CacheID: cacheID, Namespace: namespace}
		},
		bookmark: bookmark,
	})
}

func (a cachedDataAPI) WatchOverviewStateByNamespace(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, namespace string) (*Stream[ClusterCachedDataOverview], error) {
	// Checked before the join: a loop's key has no cluster.
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil {
		return nil, err
	}
	return NewStream(ctx, func(ctx context.Context, out chan<- ClusterCachedDataOverview) error {
		if !live {
			sendAbsent(ctx, out, toCachedDataOverview(cacheID, namespace, a.s.now(), false, kubestore.Overview{}))
			return nil
		}
		seat, leave := a.s.joinOverview(cacheID, namespace)
		defer leave()
		return streamOverview(ctx, out, seat)
	}), nil
}

func (a cachedDataAPI) ListObjects(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, apiVersion, resource string) ([]ClusterCachedDataObject, bool, error) {
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil || !live {
		return nil, false, err
	}
	// Claims the file the way ListKinds does: a paused cache holds its rows with nothing
	// keeping it open.
	store, ok, err := a.s.kubestoreMgr.OpenExisting(ctx, int64(cacheID))
	switch {
	case err != nil && !cacheGone(err):
		return nil, false, err
	case err != nil, !ok:
		// Gone under us, or no file at all. Reported, not answered empty: a reader
		// that wants a count must not read zero off a cache that is not there.
		return nil, false, nil
	}
	defer store.Release()

	rows, _, err := store.ObjectsWithCursor(ctx, apiVersion, resource)
	if err != nil {
		return nil, false, fmt.Errorf("read cache %d objects: %w", cacheID, err)
	}
	objects := make([]ClusterCachedDataObject, 0, len(rows))
	for _, r := range rows {
		objects = append(objects, objectOf(r))
	}
	return objects, true, nil
}

func (a cachedDataAPI) WatchObjectCollection(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, apiVersion, resource string) (*Stream[ClusterCachedDataObjectCollectionWatchFrame], error) {
	bookmark := ClusterCachedDataObjectCollectionWatchFrame{
		Type: CollectionWatchFrameBookmark, CacheID: cacheID, APIVersion: apiVersion, Resource: resource,
	}
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil {
		return nil, err
	}
	if !live {
		return emptyStream(ctx, bookmark), nil
	}
	return runCachedDataWatch(ctx, cachedDataWatchSpec[kubestore.ObjectRow, ClusterCachedDataObjectCollectionWatchFrame]{
		stores:   a.s.kubestoreMgr,
		cacheID:  int64(cacheID),
		busKeys:  []string{kubestore.ObjectsKey(apiVersion, resource)},
		debounce: dataObjectsDebounce,
		retry:    dataRetryInterval,
		key:      func(r kubestore.ObjectRow) string { return r.UID },
		read: func(ctx context.Context, s *kubestore.Store) ([]kubestore.ObjectRow, kubestore.Cursor, error) {
			return s.ObjectsWithCursor(ctx, apiVersion, resource)
		},
		changes: func(ctx context.Context, s *kubestore.Store, since int64) (kubestore.Changes[kubestore.ObjectRow], error) {
			return s.ObjectChanges(ctx, apiVersion, resource, since)
		},
		frame: func(ctx context.Context, s *kubestore.Store, t CollectionWatchFrameType, r kubestore.ObjectRow) ClusterCachedDataObjectCollectionWatchFrame {
			obj := hydrateObject(ctx, s, t, r)
			return ClusterCachedDataObjectCollectionWatchFrame{
				Type: t, Object: &obj, CacheID: cacheID, APIVersion: apiVersion, Resource: resource,
			}
		},
		bookmark: bookmark,
	})
}

func (a cachedDataAPI) WatchObjectCollectionByNamespaces(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, apiVersion, resource string, namespaces []string) (*Stream[ClusterCachedDataObjectCollectionWatchFrame], error) {
	bookmark := ClusterCachedDataObjectCollectionWatchFrame{
		Type: CollectionWatchFrameBookmark, CacheID: cacheID, APIVersion: apiVersion, Resource: resource,
	}
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil {
		return nil, err
	}
	if !live {
		return emptyStream(ctx, bookmark), nil
	}
	// A row outside the namespaces is never held, so its delete sends nothing either.
	in := func(rows []kubestore.ObjectRow) []kubestore.ObjectRow {
		return slices.DeleteFunc(rows, func(r kubestore.ObjectRow) bool { return !slices.Contains(namespaces, r.Namespace) })
	}
	return runCachedDataWatch(ctx, cachedDataWatchSpec[kubestore.ObjectRow, ClusterCachedDataObjectCollectionWatchFrame]{
		stores:   a.s.kubestoreMgr,
		cacheID:  int64(cacheID),
		busKeys:  []string{kubestore.ObjectsKey(apiVersion, resource)},
		debounce: dataObjectsDebounce,
		retry:    dataRetryInterval,
		key:      func(r kubestore.ObjectRow) string { return r.UID },
		read: func(ctx context.Context, s *kubestore.Store) ([]kubestore.ObjectRow, kubestore.Cursor, error) {
			rows, at, err := s.ObjectsWithCursor(ctx, apiVersion, resource)
			return in(rows), at, err
		},
		changes: func(ctx context.Context, s *kubestore.Store, since int64) (kubestore.Changes[kubestore.ObjectRow], error) {
			c, err := s.ObjectChanges(ctx, apiVersion, resource, since)
			c.Written = in(c.Written)
			return c, err
		},
		frame: func(_ context.Context, _ *kubestore.Store, t CollectionWatchFrameType, r kubestore.ObjectRow) ClusterCachedDataObjectCollectionWatchFrame {
			obj := objectOf(r)
			return ClusterCachedDataObjectCollectionWatchFrame{
				Type: t, Object: &obj, CacheID: cacheID, APIVersion: apiVersion, Resource: resource,
			}
		},
		bookmark: bookmark,
	})
}

func (a cachedDataAPI) WatchObjectState(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, apiVersion, resource, uid string) (*Stream[ClusterCachedDataObjectState], error) {
	absent := ClusterCachedDataObjectState{CacheID: cacheID, APIVersion: apiVersion, Resource: resource, UID: uid}
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil {
		return nil, err
	}
	if !live {
		return NewStream(ctx, func(ctx context.Context, out chan<- ClusterCachedDataObjectState) error {
			sendAbsent(ctx, out, absent)
			return nil
		}), nil
	}
	w := objectStateWatch{
		stores:   a.s.kubestoreMgr,
		cacheID:  int64(cacheID),
		debounce: dataObjectsDebounce,
		absent:   absent,
		read: func(ctx context.Context, s *kubestore.Store, apiVersion, resource, uid string) (kubestore.ObjectRow, kubestore.ObjectBody, bool, error) {
			return s.GetObject(ctx, apiVersion, resource, uid)
		},
	}
	return w.watch(ctx)
}

// objectStateWatch follows one cached object as a state watch. Each value is one whole read of
// the object, sent when it differs from the last value sent; nothing is kept between reads but
// that value.
type objectStateWatch struct {
	stores   cachedDataWatchStores
	cacheID  int64
	debounce time.Duration
	// absent is the value with no object, which names the object the watch follows.
	absent ClusterCachedDataObjectState
	// read is one whole read of the object, kubestore.Store.GetObject.
	read func(ctx context.Context, s *kubestore.Store, apiVersion, resource, uid string) (kubestore.ObjectRow, kubestore.ObjectBody, bool, error)
}

// watch binds the store before it returns the stream, so a store that will not open is its
// error, as it is runCachedDataWatch's.
func (w objectStateWatch) watch(ctx context.Context) (*Stream[ClusterCachedDataObjectState], error) {
	// Counted before the bind, so a clear while there is no file ends the watch.
	clears := w.stores.Clears(w.cacheID)
	store, sub, gone, err := bindForWatch(ctx, w.stores, w.cacheID, clears, w.busKeys()...)
	if err != nil {
		return nil, err
	}
	if gone {
		return endedStream[ClusterCachedDataObjectState](ctx), nil
	}
	return NewStream(ctx, func(ctx context.Context, out chan<- ClusterCachedDataObjectState) error {
		return w.run(ctx, out, clears, store, sub)
	}), nil
}

// busKeys are the keys whose writes move the object: its kind's, and the catalog's, which
// move what its plural names.
func (w objectStateWatch) busKeys() []string {
	return []string{kubestore.ObjectsKey(w.absent.APIVersion, w.absent.Resource), kubestore.KindCatalogKey}
}

// run follows the object from what watch bound: a nil store is a cache with no file yet.
func (w objectStateWatch) run(ctx context.Context, out chan<- ClusterCachedDataObjectState, clears uint64, store *kubestore.Store, sub kubestore.ChangeNotifications) error {
	var err error
	defer func() {
		if store != nil {
			store.Release()
			sub.Close()
		}
	}()

	// last is the last value sent, encoded, since the value itself is the subscriber's to change.
	var last []byte
	// send reads the object and sends it if it moved; false ends the watch with err.
	send := func() (bool, error) {
		v := w.absent
		if store != nil {
			r, b, ok, err := w.read(ctx, store, w.absent.APIVersion, w.absent.Resource, w.absent.UID)
			if err != nil {
				// A read a clear or a removal cut short ends the watch as the clear itself does.
				if w.stores.Clears(w.cacheID) != clears || w.stores.Removed(w.cacheID) {
					return false, nil
				}
				return false, watchEnd(err)
			}
			if ok {
				v.Object = new(objectWithBody(r, b))
			}
		}
		encoded, err := json.Marshal(v)
		if err != nil { // coverage:ignore every field of the value encodes
			return false, err
		}
		if bytes.Equal(encoded, last) {
			return true, nil
		}
		last = encoded
		return sendFrame(ctx, out, v), nil
	}

	// A cache with no file yet holds no object: absent, then the object once the file opens.
	if ok, err := send(); !ok {
		return err
	}
	if store == nil {
		if store, sub, err = awaitOpen(ctx, w.stores, w.cacheID, clears, w.busKeys()...); err != nil || store == nil {
			return watchEnd(err)
		}
		if ok, err := send(); !ok {
			return err
		}
	}

	debounce := time.NewTimer(w.debounce)
	debounce.Stop()
	armed := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-sub.Chan():
			if !ok {
				// The file closed under the watch: a clear, a teardown, a shutdown.
				return nil
			}
			// Armed once per burst, so a write storm cannot starve the read.
			if !armed {
				debounce.Reset(w.debounce)
				armed = true
			}
		case <-debounce.C:
			armed = false
			if ok, err := send(); !ok {
				return err
			}
		}
	}
}

func (a cachedDataAPI) WatchEventCollection(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID) (*Stream[ClusterCachedDataEventCollectionWatchFrame], error) {
	bookmark := ClusterCachedDataEventCollectionWatchFrame{Type: CollectionWatchFrameBookmark, CacheID: cacheID}
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil {
		return nil, err
	}
	if !live {
		return emptyStream(ctx, bookmark), nil
	}
	return runCachedDataWatch(ctx, cachedDataWatchSpec[kubestore.EventRow, ClusterCachedDataEventCollectionWatchFrame]{
		stores:   a.s.kubestoreMgr,
		cacheID:  int64(cacheID),
		busKeys:  []string{kubestore.EventsKey},
		debounce: dataEventsDebounce,
		retry:    dataRetryInterval,
		key:      func(r kubestore.EventRow) string { return r.UID },
		read: func(ctx context.Context, s *kubestore.Store) ([]kubestore.EventRow, kubestore.Cursor, error) {
			return s.EventsWithCursor(ctx)
		},
		changes: func(ctx context.Context, s *kubestore.Store, since int64) (kubestore.Changes[kubestore.EventRow], error) {
			return s.EventChanges(ctx, since)
		},
		frame: func(_ context.Context, _ *kubestore.Store, t CollectionWatchFrameType, r kubestore.EventRow) ClusterCachedDataEventCollectionWatchFrame {
			ev := toCachedDataEvent(r)
			return ClusterCachedDataEventCollectionWatchFrame{Type: t, Event: &ev, CacheID: cacheID}
		},
		bookmark: bookmark,
	})
}

// emptyStream is the answer for a scope that can never be filled: the Bookmark, then the
// end. Never for one whose cache has merely not synced yet — that is a wait, and the watch
// serves it by binding when a file appears.
func emptyStream[F any](ctx context.Context, bookmark F) *Stream[F] {
	return NewStream(ctx, func(ctx context.Context, out chan<- F) error {
		sendFrame(ctx, out, bookmark)
		return nil
	})
}

// toCachedDataKind projects one catalog row. The printer columns are stored as JSON and decoded
// here — the row itself must stay comparable, since it is the kinds watch's diff value.
//
// **A blob that will not parse yields no columns.** This returns a value and has no error path:
// Local-Server is the only writer, so it cannot happen, and dropping the kind out of the nav over
// it would be a worse answer than a table with universal columns.
func toCachedDataKind(r kubestore.KindCatalogRow) ClusterCachedDataKind {
	var columns []PrinterColumn
	if r.PrinterColumns != "" {
		if err := json.Unmarshal([]byte(r.PrinterColumns), &columns); err != nil {
			columns = nil
		}
	}
	return ClusterCachedDataKind{
		APIVersion:     r.APIVersion,
		Kind:           r.Kind,
		Resource:       r.Resource,
		Scope:          r.Scope,
		IsCRD:          r.IsCRD,
		PrinterColumns: columns,
		Count:          r.Count,
		FailingCount:   r.FailingCount,
	}
}

// toCachedDataEvent projects one event row; a zero stamp becomes the zero time, which the
// field resolver maps to null.
func toCachedDataEvent(r kubestore.EventRow) ClusterCachedDataEvent {
	return ClusterCachedDataEvent{
		UID:                 r.UID,
		Name:                r.Name,
		Type:                r.Type,
		Reason:              r.Reason,
		Message:             r.Message,
		Count:               r.Count,
		FirstSeen:           millisToTime(r.FirstSeenAt),
		LastSeen:            millisToTime(r.LastSeenAt),
		InvolvedUID:         r.InvolvedUID,
		InvolvedAPIGroup:    r.InvolvedAPIGroup,
		InvolvedKind:        r.InvolvedKind,
		InvolvedNamespace:   r.InvolvedNamespace,
		InvolvedName:        r.InvolvedName,
		ReportingController: r.ReportingController,
		ReportingInstance:   r.ReportingInstance,
	}
}

// hydrateObject projects one object row into the frame that carries it, fetching the body
// the diff deliberately did not read. **One body read per frame, not per row** — Added and
// Modified only: a Deleted frame is the uid the client removes by, and the client never
// looks at the item it was handed.
//
// **The status is the body's, read with it**, a pod's containers' statuses included: the row is
// the diff's, and a write between the two reads would otherwise draw one pod's status and
// another's containers.
//
// **A body that will not load is a null field, never a failed watch.** It is missing when
// the row was deleted between the diff read and this fetch — where the next resync's Deleted
// frame is the real answer — or unreadable when one row is malformed, and neither is worth
// ending a collection's stream for.
func hydrateObject(ctx context.Context, s *kubestore.Store, t CollectionWatchFrameType, r kubestore.ObjectRow) ClusterCachedDataObject {
	obj := objectOf(r)
	if t == CollectionWatchFrameDeleted {
		return obj
	}
	if b, ok, err := s.ObjectBody(ctx, r.UID); ok && err == nil {
		return objectWithBody(r, b)
	}
	return obj
}

// objectWithBody projects one object row with its body and the status read with it.
func objectWithBody(r kubestore.ObjectRow, b kubestore.ObjectBody) ClusterCachedDataObject {
	obj := objectOf(r)
	obj.RawJSON = rawjson.RawJSON(b.RawJSON)
	obj.Status = objectStatusOf(b.StatusLabel, b.StatusVerdict, b.StatusFirstSeenAt, b.StatusClusterAt)
	obj.Status.Containers = containerStatusesOf(b.Containers)
	return obj
}

// containerStatusesOf projects a pod's stored container statuses, nil for any other kind's.
func containerStatusesOf(stored []kubestore.ContainerStatus) []ClusterCachedDataObjectContainerStatus {
	if stored == nil {
		return nil
	}
	out := make([]ClusterCachedDataObjectContainerStatus, len(stored))
	for i, c := range stored {
		out[i] = ClusterCachedDataObjectContainerStatus{Name: c.Name, Init: c.IsInit, Label: c.Label,
			Verdict: ClusterCachedDataObjectStatusVerdict(c.Verdict)}
	}
	return out
}

// objectOf projects one object row, with no body.
func objectOf(r kubestore.ObjectRow) ClusterCachedDataObject {
	return ClusterCachedDataObject{
		UID:               r.UID,
		APIVersion:        r.APIVersion,
		Kind:              r.Kind,
		Namespace:         r.Namespace,
		Name:              r.Name,
		CreationTimestamp: millisToTime(r.CreatedAt),
		Status:            objectStatusOf(r.StatusLabel, r.StatusVerdict, r.StatusFirstSeenAt, r.StatusClusterAt),
	}
}

// objectStatusOf projects a stored status; label and verdict are empty and the times 0 for an
// object with none.
func objectStatusOf(label, verdict string, firstSeenAt, clusterAt int64) ClusterCachedDataObjectStatus {
	return ClusterCachedDataObjectStatus{
		Label:       label,
		Verdict:     ClusterCachedDataObjectStatusVerdict(verdict),
		FirstSeenAt: millisToTime(firstSeenAt),
		ClusterAt:   millisToTime(clusterAt),
	}
}

// millisToTime turns a stored unix-millis stamp into a time; zero stays zero, which the
// field resolvers already map to null.
func millisToTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func (a cachedDataAPI) Query(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, sql string, maxRows, maxBytes int, args ...any) (ClusterCachedDataQueryResult, bool, error) {
	return a.query(ctx, clusterID, cacheID, sql, maxRows, maxBytes, args)
}

func (a cachedDataAPI) ListedKinds(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID) (map[KindRef]bool, bool, error) {
	store, ok, err := a.openQueried(ctx, clusterID, cacheID)
	if err != nil || !ok {
		return nil, false, err
	}
	defer store.Release()

	kinds, err := store.ListedKinds(ctx)
	if cacheGone(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read cache %d listed kinds: %w", cacheID, err)
	}
	listed := map[KindRef]bool{}
	for _, k := range kinds {
		listed[KindRef{APIVersion: k.APIVersion, Resource: k.Resource}] = true
	}
	return listed, true, nil
}

func (a cachedDataAPI) ReadOwn(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, read func(OwnQuery) error) (bool, error) {
	store, ok, err := a.openQueried(ctx, clusterID, cacheID)
	if err != nil || !ok {
		return false, err
	}
	defer store.Release()

	err = store.ReadOwn(ctx, func(r kubestore.Reading) error {
		return read(func(sql string, maxRows, maxBytes int, args ...any) (ClusterCachedDataQueryResult, error) {
			res, err := r.Query(sql, maxRows, maxBytes, args...)
			if cacheGone(err) { // coverage:ignore a statement a clear interrupts answers the driver's error; ReadOwn answers the clear
				return ClusterCachedDataQueryResult{}, ErrNoCache
			}
			return queryResult(cacheID, res, err)
		})
	})
	if cacheGone(err) {
		return false, nil
	}
	return true, err
}

// query runs sql over the cache on KubeQuery's pool.
func (a cachedDataAPI) query(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID, sql string, maxRows, maxBytes int, args []any) (ClusterCachedDataQueryResult, bool, error) {
	store, ok, err := a.openQueried(ctx, clusterID, cacheID)
	if err != nil || !ok {
		return ClusterCachedDataQueryResult{}, false, err
	}
	defer store.Release()

	res, err := store.Query(ctx, sql, maxRows, maxBytes, args...)
	if cacheGone(err) {
		return ClusterCachedDataQueryResult{}, false, nil
	}
	out, err := queryResult(cacheID, res, err)
	return out, err == nil, err
}

// openQueried claims the file of the cache the pair resolves to, false for one with
// none. It claims the file the way ListKinds does: a paused cache holds its rows with
// nothing keeping it open.
func (a cachedDataAPI) openQueried(ctx context.Context, clusterID ClusterID, cacheID ClusterCacheID) (*kubestore.Store, bool, error) {
	live, err := a.gate(ctx, clusterID, cacheID)
	if err != nil || !live {
		return nil, false, err
	}
	store, ok, err := a.s.kubestoreMgr.OpenExisting(ctx, int64(cacheID))
	switch {
	case err != nil && !cacheGone(err):
		return nil, false, err
	case err != nil, !ok:
		return nil, false, nil
	}
	return store, true, nil
}

// queryResult is a statement's answer as CachedData serves it, SQLite's refusal a
// *QueryError.
func queryResult(cacheID ClusterCacheID, res kubestore.QueryResult, err error) (ClusterCachedDataQueryResult, error) {
	var qe *kubestore.QueryError
	switch {
	case errors.As(err, &qe):
		return ClusterCachedDataQueryResult{}, &QueryError{Message: qe.Message}
	case err != nil:
		return ClusterCachedDataQueryResult{}, fmt.Errorf("query cache %d: %w", cacheID, err)
	}
	return ClusterCachedDataQueryResult{Columns: res.Columns, Rows: res.Rows, More: res.More}, nil
}

func (a cachedDataAPI) ReadActive(ctx context.Context, id ClusterID, serverUID string, maxRows, maxBytes int, read func(CacheReading, ActiveCluster) error) error {
	return ReadActiveCache(ctx, a.s, id, serverUID, maxRows, maxBytes, read)
}
