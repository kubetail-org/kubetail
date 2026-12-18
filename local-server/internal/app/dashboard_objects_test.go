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

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/agent/chat"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/clustertest"
)

// cacheOf is a cluster service over one active cache: its health, and a store
// its statements run over, nil for a cache with no file.
type cacheOf struct {
	cluster.Service
	active  cluster.ActiveCluster
	readErr error
	health  cluster.ClusterCacheHealth
	store   *clustertest.Store
}

type (
	cacheOfClusters struct {
		cluster.Clusters
		*cacheOf
	}
	cacheOfCaches struct {
		cluster.Caches
		*cacheOf
	}
	cacheOfData struct {
		cluster.CachedData
		*cacheOf
	}
)

func (c *cacheOf) Clusters() cluster.Clusters     { return cacheOfClusters{cacheOf: c} }
func (c *cacheOf) Caches() cluster.Caches         { return cacheOfCaches{cacheOf: c} }
func (c *cacheOf) CachedData() cluster.CachedData { return cacheOfData{cacheOf: c} }

func (c cacheOfClusters) ReadActive(ctx context.Context, _ cluster.ClusterID, read func(context.Context, cluster.ActiveCluster) error) error {
	if c.readErr != nil {
		return c.readErr
	}
	return read(ctx, c.active)
}

func (c cacheOfCaches) Health(context.Context, cluster.ClusterID, cluster.ClusterCacheID) (cluster.ClusterCacheHealth, bool, error) {
	return c.health, true, nil
}

func (c cacheOfData) ReadOwn(ctx context.Context, _ cluster.ClusterID, _ cluster.ClusterCacheID, read func(cluster.OwnQuery) error) (bool, error) {
	if c.store == nil {
		return false, nil
	}
	return true, c.store.Read(ctx, read)
}

func (c cacheOfData) ReadActive(ctx context.Context, id cluster.ClusterID, serverUID string, maxRows, maxBytes int, read func(cluster.CacheReading, cluster.ActiveCluster) error) error {
	return cluster.ReadActiveCache(ctx, c.cacheOf, id, serverUID, maxRows, maxBytes, read)
}

// payments is a trusted cache of server-a, holding the pod webapp-1 in payments, failing in a crash loop, and an event
// about it, both kinds listed.
func payments(t *testing.T) *cacheOf {
	t.Helper()
	store := clustertest.NewStore(t)
	store.Apply(t, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "webapp-1", "namespace": "payments", "uid": "pod-1"},
	})
	store.Exec(t, `UPDATE objects SET status_label = 'CrashLoopBackOff', status_verdict = 'failing' WHERE uid = 'pod-1'`)
	store.Apply(t, map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"name": "webapp-1.17f", "namespace": "payments", "uid": "event-1"},
		"involvedObject": map[string]any{"apiVersion": "v1", "kind": "Pod", "namespace": "payments", "name": "webapp-1", "uid": "pod-1"},
		"type":           "Warning", "reason": "BackOff", "message": "Back-off restarting failed container", "count": int64(7),
		"lastTimestamp": "2026-12-16T09:14:00Z",
	})
	server := "server-a"
	return &cacheOf{
		active: cluster.ActiveCluster{Cluster: &cluster.Cluster{Status: cluster.ClusterStatus{Server: cluster.ClusterServer{UID: &server}}}, Cache: &cluster.ClusterCache{ID: 11}},
		health: cluster.ClusterCacheHealth{Reason: "Watching"},
		store:  store,
	}
}

// readDashboard is what c holds of d, which must read without error.
func readDashboard(t *testing.T, c *cacheOf, d chat.DashboardContext) chat.DashboardReading {
	t.Helper()
	r, err := dashboardObjects{c}.Read(t.Context(), "1", d)
	require.NoError(t, err)
	return r
}

func kindPage(apiVersion, resource string) chat.DashboardContext {
	return chat.DashboardContext{View: &chat.DashboardView{Page: chat.DashboardPageKind, APIVersion: apiVersion, Resource: resource}}
}

func objectRef(apiVersion, resource, uid string) chat.DashboardContext {
	return chat.DashboardContext{Object: &chat.DashboardObjectRef{APIVersion: apiVersion, Resource: resource, UID: uid}}
}

// A kind is found once its list has committed, named by its catalog, and the
// reading names the server the cache mirrors.
func TestADashboardKindIsOneTheCacheLists(t *testing.T) {
	t.Parallel()

	r := readDashboard(t, payments(t), kindPage("v1", "pods"))
	assert.Equal(t, chat.DashboardReading{
		ServerUID: "server-a",
		Kind:      chat.DashboardKind{APIVersion: "v1", Resource: "pods", Kind: "Pod"}, KindRead: chat.DashboardFound,
	}, r)
}

// A kind the cache cannot name is unread, never absent: one the catalog lacks,
// which a partial sweep or a clear may have left out, and one cataloged but not
// yet listed.
func TestADashboardKindTheCacheCannotNameIsUnread(t *testing.T) {
	t.Parallel()

	listing := payments(t)
	listing.store.Mirror(t, "apps/v1", "Deployment")
	for name, c := range map[string]*cacheOf{
		"not in the catalog":     payments(t),
		"a listing not finished": listing,
	} {
		r := readDashboard(t, c, kindPage("apps/v1", "deployments"))
		assert.Equal(t, chat.DashboardUnread, r.KindRead, name)
		assert.Zero(t, r.Kind, name)
	}
}

// A catalog row past the reading's byte bound is unread, never a missing kind.
func TestADashboardKindPastTheByteBoundIsUnread(t *testing.T) {
	t.Parallel()

	c := payments(t)
	huge := make([]byte, dashboardMaxBytes)
	for i := range huge {
		huge[i] = 'X'
	}
	c.store.Exec(t, `INSERT INTO kind_catalog (api_version, kind, resource, scope, is_crd) VALUES ('example.com/v1', ?, 'widgets', 'Namespaced', 1)`, string(huge))
	assert.Equal(t, chat.DashboardUnread, readDashboard(t, c, kindPage("example.com/v1", "widgets")).KindRead)
}

// A cache whose rows are withheld reads nothing: no cache, no file, one still
// connecting, one answering as another cluster or failed, a gone cluster, and
// one gone or moved under the reading. Nothing of its rows is read.
func TestADashboardReadOfAWithheldCacheReadsNothing(t *testing.T) {
	t.Parallel()

	withHealth := func(reason string) *cacheOf {
		c := payments(t)
		c.health = cluster.ClusterCacheHealth{Reason: reason}
		return c
	}
	noFile := payments(t)
	noFile.store = nil
	for name, c := range map[string]*cacheOf{
		"no cache":              {active: cluster.ActiveCluster{Cluster: &cluster.Cluster{}}},
		"no file":               noFile,
		"connecting":            withHealth(cluster.ReasonConnecting),
		"another cluster":       withHealth("IdentityMismatch"),
		"a failed file":         withHealth("StoreFailed"),
		"a gone cluster":        {readErr: cluster.ErrNotFound},
		"a cache gone under it": {readErr: cluster.ErrNoCache},
		"an identity moved":     {readErr: cluster.ErrIdentityMoved},
	} {
		d := kindPage("v1", "pods")
		d.Object = objectRef("v1", "events", "event-1").Object
		assert.Zero(t, readDashboard(t, c, d), name)
	}
}

// A failed read is its error.
func TestAFailedDashboardReadIsItsError(t *testing.T) {
	t.Parallel()

	failing := errors.New("disk")
	_, err := dashboardObjects{&cacheOf{readErr: failing}}.Read(t.Context(), "1", objectRef("v1", "pods", "pod-1"))
	assert.ErrorIs(t, err, failing)

	noCookies := payments(t)
	noCookies.store.Exec(t, `DROP TABLE kind_cookies`)
	_, err = dashboardObjects{noCookies}.Read(t.Context(), "1", kindPage("v1", "pods"))
	assert.ErrorContains(t, err, "kind_cookies", "a failed kind query")

	noEvents := payments(t)
	noEvents.store.Exec(t, `DROP TABLE events`)
	_, err = dashboardObjects{noEvents}.Read(t.Context(), "1", objectRef("v1", "events", "event-1"))
	assert.ErrorContains(t, err, "events", "a failed object query")
}

// An object is its row's identity and status, read by uid, and only when the
// row is of the kind the send names; any other of a listed kind is absent.
func TestADashboardObjectIsItsRow(t *testing.T) {
	t.Parallel()

	c := payments(t)
	r := readDashboard(t, c, objectRef("v1", "pods", "pod-1"))
	assert.Equal(t, chat.DashboardFound, r.ObjectRead)
	assert.Equal(t, chat.DashboardObject{
		APIVersion: "v1", Kind: "Pod", Namespace: "payments", Name: "webapp-1", StatusLabel: "CrashLoopBackOff", StatusVerdict: "failing",
	}, r.Object)

	for name, d := range map[string]chat.DashboardContext{
		"no such uid":       objectRef("v1", "pods", "pod-2"),
		"an event as a pod": objectRef("v1", "pods", "event-1"),
		"a pod as an event": objectRef("v1", "events", "pod-1"),
	} {
		assert.Equal(t, chat.DashboardAbsent, readDashboard(t, c, d).ObjectRead, name)
	}
}

// A miss says nothing until the kind's first list has committed: a kind the
// cache has not listed, the catalog's or not, may yet hold the object.
func TestADashboardObjectOfAKindNotYetListedIsUnread(t *testing.T) {
	t.Parallel()

	c := payments(t)
	c.store.Exec(t, `DELETE FROM kind_cookies WHERE resource = 'pods'`)
	assert.Equal(t, chat.DashboardUnread, readDashboard(t, c, objectRef("v1", "pods", "pod-2")).ObjectRead, "a relisting kind")
	assert.Equal(t, chat.DashboardUnread, readDashboard(t, c, objectRef("apps/v1", "deployments", "dep-1")).ObjectRead, "a kind the catalog lacks")
}

// A row past the reading's byte bound is cut, never not found.
func TestADashboardObjectPastTheByteBoundIsUnread(t *testing.T) {
	t.Parallel()

	c := payments(t)
	huge := make([]byte, dashboardMaxBytes)
	for i := range huge {
		huge[i] = 'x'
	}
	c.store.Exec(t, `UPDATE events SET message = ? WHERE uid = 'event-1'`, string(huge))
	c.store.Exec(t, `UPDATE objects SET status_label = ? WHERE uid = 'pod-1'`, string(huge))
	assert.Equal(t, chat.DashboardUnread, readDashboard(t, c, objectRef("v1", "events", "event-1")).ObjectRead, "an event")
	assert.Equal(t, chat.DashboardUnread, readDashboard(t, c, objectRef("v1", "pods", "pod-1")).ObjectRead, "an object")
}

// An event is read from its own row: its own namespace, type, reason, message,
// count, last seen and what it is about.
func TestADashboardEventIsItsRow(t *testing.T) {
	t.Parallel()

	r := readDashboard(t, payments(t), objectRef("v1", "events", "event-1"))
	assert.Equal(t, chat.DashboardFound, r.ObjectRead)
	assert.Equal(t, chat.DashboardObject{APIVersion: "v1", Kind: "Event", Namespace: "payments", Name: "webapp-1.17f", Event: &chat.DashboardEvent{
		Type: "Warning", Reason: "BackOff", Message: "Back-off restarting failed container", Count: 7,
		LastSeen:     time.Date(2026, 12, 16, 9, 14, 0, 0, time.UTC),
		InvolvedKind: "Pod", InvolvedNamespace: "payments", InvolvedName: "webapp-1",
	}}, r.Object)
}

// An event about a cluster-scoped object keeps its own namespace, which its
// involved object has none of.
func TestADashboardEventAboutANodeKeepsItsOwnNamespace(t *testing.T) {
	t.Parallel()

	c := payments(t)
	c.store.Apply(t, map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"name": "node-1.18a", "namespace": "default", "uid": "event-2"},
		"involvedObject": map[string]any{"apiVersion": "v1", "kind": "Node", "name": "node-1", "uid": "node-1"},
		"type":           "Normal", "reason": "Starting",
	})
	r := readDashboard(t, c, objectRef("v1", "events", "event-2"))
	assert.Equal(t, "default", r.Object.Namespace)
	assert.Empty(t, r.Object.Event.InvolvedNamespace)
}
