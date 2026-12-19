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

package clustercard

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
)

var errRead = errors.New("boom")

// fakeService is the cluster service as the card reads it: one reading handed to
// read, canned answers for the cache reads, one knob for a read that fails, and
// every other method left to panic since nothing calls it.
type fakeService struct {
	cluster.Service
	// active is what ReadActive hands read; readErr, when set, is its answer instead.
	active  cluster.ActiveCluster
	readErr error
	health  cluster.ClusterCacheHealth
	sync    cluster.ClusterCacheSyncState
	kinds   []cluster.ClusterCachedDataKind
	names   []string
	// fail names the cache read that errors: health, sync, kinds or objects.
	fail string
	// gone names the cache read — health or sync — that finds no row, as for a
	// cache that does not exist; the list read then answers no file either.
	gone string
	// asked is every cache id the cache reads were given.
	asked []cluster.ClusterCacheID
}

// The three families the card reads, each over the one fake.
type (
	fakeClusters struct {
		cluster.Clusters
		*fakeService
	}
	fakeCaches struct {
		cluster.Caches
		*fakeService
	}
	fakeCachedData struct {
		cluster.CachedData
		*fakeService
	}
)

func (f *fakeService) Clusters() cluster.Clusters     { return fakeClusters{fakeService: f} }
func (f *fakeService) Caches() cluster.Caches         { return fakeCaches{fakeService: f} }
func (f *fakeService) CachedData() cluster.CachedData { return fakeCachedData{fakeService: f} }

func (f fakeClusters) ReadActive(ctx context.Context, _ cluster.ClusterID, read func(context.Context, cluster.ActiveCluster) error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if f.readErr != nil {
		return f.readErr
	}
	return read(ctx, f.active)
}

func (f fakeClusters) Get(context.Context, cluster.ClusterID) (*cluster.Cluster, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.active.Cluster, nil
}

func (f fakeCaches) Health(_ context.Context, _ cluster.ClusterID, cacheID cluster.ClusterCacheID) (cluster.ClusterCacheHealth, bool, error) {
	f.asked = append(f.asked, cacheID)
	if f.fail == "health" {
		return cluster.ClusterCacheHealth{}, false, errRead
	}
	return f.health, f.gone != "health", nil
}

func (f fakeCaches) SyncState(context.Context, cluster.ClusterID, cluster.ClusterCacheID) (cluster.ClusterCacheSyncState, bool, error) {
	if f.fail == "sync" {
		return cluster.ClusterCacheSyncState{}, false, errRead
	}
	return f.sync, f.gone != "sync", nil
}

// ListKinds counts each kind's failing objects, which the card never shows.
func (f fakeCachedData) ListKinds(context.Context, cluster.ClusterID, cluster.ClusterCacheID, string) ([]cluster.ClusterCachedDataKind, error) {
	return nil, errors.New("the card read the failing counts")
}

func (f fakeCachedData) ListKindCatalog(context.Context, cluster.ClusterID, cluster.ClusterCacheID) ([]cluster.ClusterCachedDataKind, error) {
	if f.fail == "kinds" {
		return nil, errRead
	}
	return f.kinds, nil
}

func (f fakeCachedData) ListObjects(context.Context, cluster.ClusterID, cluster.ClusterCacheID, string, string) ([]cluster.ClusterCachedDataObject, bool, error) {
	if f.fail == "objects" {
		return nil, false, errRead
	}
	var out []cluster.ClusterCachedDataObject
	for _, n := range f.names {
		out = append(out, cluster.ClusterCachedDataObject{Name: n})
	}
	return out, f.gone == "", nil
}

// clusterRecord is a reachable, identified record whose server UID is uid ("" for a
// cluster never identified).
func clusterRecord(uid string) *cluster.Cluster {
	c := &cluster.Cluster{
		ID: "7", Conditions: []cluster.Condition{
			{Type: "Connected", Status: cluster.ConditionTrue, Reason: "Connected"},
			{Type: "Identified", Status: cluster.ConditionTrue, Reason: "Identified"},
		},
		Spec: cluster.ClusterSpec{
			Name:   new("prod"),
			Source: cluster.ClusterSpecSource{Kubeconfig: &cluster.ClusterSpecSourceKubeconfig{Context: "prod-admin"}},
		},
		Status: cluster.ClusterStatus{
			Server: cluster.ClusterServer{Version: new("v1.31.2")},
			Source: cluster.ClusterStatusSource{Kubeconfig: &cluster.ClusterStatusSourceKubeconfig{
				Cluster: cluster.ClusterStatusSourceKubeconfigCluster{Entry: &cluster.ClusterStatusSourceKubeconfigClusterEntry{Server: "https://10.0.0.1:6443"}},
			}},
		},
	}
	if uid != "" {
		c.Status.Server.UID = &uid
	}
	return c
}

// healthy is a reachable, identified cluster read with its active cache.
func healthy() *fakeService {
	return &fakeService{
		active: cluster.ActiveCluster{
			Cluster: clusterRecord("uid-2"),
			Cache:   &cluster.ClusterCache{ID: 11, Spec: cluster.ClusterCacheSpec{ServerUID: "uid-2"}},
		},
		health: cluster.ClusterCacheHealth{Reason: "Watching", TotalKinds: 2},
		sync: cluster.ClusterCacheSyncState{
			Discovery: cluster.ClusterCacheDiscoveryStatus{Reason: "Discovered"},
			Kinds: []cluster.ClusterCacheKindSyncStatus{
				{APIVersion: "v1", Resource: "namespaces", Reason: "Watching"},
				{APIVersion: "v1", Resource: "nodes", Reason: "Watching", ObjectCount: 3},
			},
		},
		kinds: []cluster.ClusterCachedDataKind{
			{APIVersion: "v1", Kind: "Namespace", Resource: "namespaces", Scope: "Cluster"},
			{APIVersion: "v1", Kind: "Node", Resource: "nodes", Scope: "Cluster", Count: 3},
			{APIVersion: "v1", Kind: "Pod", Resource: "pods", Scope: "Namespaced"},
			{APIVersion: "networking.istio.io/v1", Kind: "VirtualService", Resource: "virtualservices", Scope: "Namespaced"},
		},
		names: []string{"default", "kube-system"},
	}
}

func cardOf(f *fakeService) string { return New(f).ClusterCard(context.Background(), "7") }

func TestCardReadsTheActiveCache(t *testing.T) {
	f := healthy()
	got := cardOf(f)

	assert.Equal(t, []cluster.ClusterCacheID{11}, f.asked, "the cache the reading handed")
	assert.Contains(t, got, `{"cluster":{"name":"prod","context":"prod-admin","kubernetes":"v1.31.2"},"connection":{"status":"Connected","tls":"verified"},"freshness":{"status":"watching"},"inventory":{"namespaces":{"status":"watching","names":["default","kube-system"]},"apiGroups":`)
	assert.Contains(t, got, `"apiGroups":{"status":"discovered","names":["networking.istio.io"]}`)
}

// The posture is read the way client-go will dial: an explicit scheme is taken as
// given, and a schemeless server is https only when the kubeconfig names a CA or a
// client certificate or skips verifying — else plain http. A server with no TLS is
// "none", not one that skipped verifying it. The server URL stays behind — the
// endpoint the card withholds.
func TestCardReadsTheTLSPostureOffTheKubeconfigEntry(t *testing.T) {
	type entry = cluster.ClusterStatusSourceKubeconfigClusterEntry
	tests := map[string]struct {
		entry      *entry
		clientCert bool
		want       string
	}{
		"verified":                        {entry: &entry{Server: "https://10.0.0.1:6443"}, want: `"tls":"verified"}`},
		"skip verify":                     {entry: &entry{Server: "https://10.0.0.1:6443", InsecureSkipTLSVerify: true}, want: `"tls":"unverified"}`},
		"plain http":                      {entry: &entry{Server: "HTTP://10.0.0.1:8080", InsecureSkipTLSVerify: true}, want: `"tls":"none"}`},
		"schemeless with nothing":         {entry: &entry{Server: "10.0.0.1:8080"}, want: `"tls":"none"}`},
		"schemeless with a CA":            {entry: &entry{Server: "10.0.0.1:6443", HasCertificateAuthority: true}, want: `"tls":"verified"}`},
		"schemeless with a client cert":   {entry: &entry{Server: "10.0.0.1:6443"}, clientCert: true, want: `"tls":"verified"}`},
		"schemeless skipping verify":      {entry: &entry{Server: "10.0.0.1:6443", InsecureSkipTLSVerify: true}, want: `"tls":"unverified"}`},
		"a server client-go cannot parse": {entry: &entry{Server: "10.0.0.1:6443/with/a/path"}, want: `"connection":{"status":"Connected"}`},
		"no entry":                        {entry: nil, want: `"connection":{"status":"Connected"}`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := healthy()
			f.active.Cluster.Status.Source.Kubeconfig.Cluster.Entry = tc.entry
			f.active.Cluster.Status.Source.Kubeconfig.User.HasClientCertificate = tc.clientCert
			got := cardOf(f)
			assert.Contains(t, got, tc.want)
			assert.NotContains(t, got, "10.0.0.1")
		})
	}
	t.Run("a record of another source", func(t *testing.T) {
		f := healthy()
		f.active.Cluster.Status.Source.Kubeconfig = nil
		assert.Contains(t, cardOf(f), `"connection":{"status":"Connected"}`)
	})
}

// The card's cluster.context is ContextName, the one spelling a sandboxed run's
// kubeconfig names its context by: the record's kube-context cut as the card
// cuts it, and none for a record that names none, since no such context exists
// outside a sandboxed run.
func TestTheCardRendersContextName(t *testing.T) {
	long := strings.Repeat("c", 100)
	for name, context := range map[string]string{"short": "prod-admin", "100 bytes": long, "none": ""} {
		t.Run(name, func(t *testing.T) {
			f := healthy()
			f.active.Cluster.Spec.Source.Kubeconfig.Context = context
			want := ContextName(f.active.Cluster)

			var card struct {
				Cluster struct {
					Context string `json:"context"`
				} `json:"cluster"`
			}
			got := cardOf(f)
			body := strings.TrimSuffix(strings.TrimPrefix(got, cardHead), fenceClose)
			require.NoError(t, json.Unmarshal([]byte(body), &card))
			assert.Equal(t, want, card.Cluster.Context)
		})
	}
	assert.Equal(t, "prod-admin", ContextName(clusterRecord("")))
	c := clusterRecord("")
	c.Spec.Source.Kubeconfig.Context = long
	assert.Equal(t, cut(long, contextMax), ContextName(c))
	c.Spec.Source.Kubeconfig = nil
	assert.Empty(t, ContextName(c))
}

// The longest context a cloud names, an EKS ARN of a cluster name at its limit,
// comes through whole: a command outside the sandbox names it in the user's
// own kubeconfig, where a cut one names nothing.
func TestAnEKSContextIsNotCut(t *testing.T) {
	arn := "arn:aws:eks:ap-southeast-2:123456789012:cluster/" + strings.Repeat("c", 100)
	c := clusterRecord("")
	c.Spec.Source.Kubeconfig.Context = arn

	assert.Equal(t, arn, ContextName(c))
}

func TestCardOfAClusterTheUserNeverNamed(t *testing.T) {
	f := healthy()
	f.active.Cluster.Spec.Name = nil
	assert.Contains(t, cardOf(f), `{"cluster":{"context":"prod-admin","kubernetes"`)
}

func TestCardSaysWhenTheIdentityCannotBeRead(t *testing.T) {
	f := healthy()
	f.active.Cluster.Conditions[1] = cluster.Condition{Type: "Identified", Status: cluster.ConditionFalse, Reason: "UIDUnreadable"}
	assert.Contains(t, cardOf(f), `"connection":{"status":"UIDUnreadable","tls":"verified"}`)
}

func TestCardOfANeverIdentifiedCluster(t *testing.T) {
	f := healthy()
	f.active = cluster.ActiveCluster{Cluster: clusterRecord("")}
	f.active.Cluster.Conditions = []cluster.Condition{{Type: "Connected", Status: cluster.ConditionFalse, Reason: "Connecting"}}
	assert.Equal(t, cardHead+`{"cluster":{"name":"prod","context":"prod-admin","kubernetes":"v1.31.2"},"connection":{"status":"Connecting","tls":"verified"},"freshness":{"status":"syncing"}}`+fenceClose, cardOf(f))
	assert.Empty(t, f.asked)
}

func TestCardOfAClusterWithNoVerdictYet(t *testing.T) {
	f := healthy()
	f.active = cluster.ActiveCluster{Cluster: clusterRecord("")}
	f.active.Cluster.Conditions = nil
	assert.Contains(t, cardOf(f), `"connection":{"status":"Connecting","tls":"verified"}`)
}

func TestCardOfAnIdentifiedClusterWhoseCacheIsNotYetCreated(t *testing.T) {
	f := healthy()
	f.active.Cache = nil
	assert.Contains(t, cardOf(f), `"freshness":{"status":"syncing"}}`)
}

// Resolving the cluster and guarding its identity are ReadActive's; whatever it
// answers instead of a reading, the card is unavailable.
func TestCardIsUnavailableWhenTheReadingFails(t *testing.T) {
	for _, err := range []error{cluster.ErrNotFound, cluster.ErrIdentityMoved, errRead} {
		f := healthy()
		f.readErr = err
		assert.Equal(t, Unavailable, cardOf(f), err.Error())
	}
}

func TestCardIsUnavailableWhenAnyReadFails(t *testing.T) {
	for _, read := range []string{"health", "sync", "kinds", "objects"} {
		t.Run(read, func(t *testing.T) {
			f := healthy()
			f.fail = read
			assert.Equal(t, Unavailable, cardOf(f))
		})
	}
	for _, read := range []string{"health", "sync"} {
		t.Run("the "+read+" read finds no cache", func(t *testing.T) {
			f := healthy()
			f.gone = read
			assert.Equal(t, Unavailable, cardOf(f))
		})
	}
}

func TestCardIsUnavailableWhenItsBoundExpires(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.Equal(t, Unavailable, New(healthy()).ClusterCard(ctx, "7"))
}

func TestCardFoldsTheSyncRowsOntoTheCatalog(t *testing.T) {
	f := healthy()
	at := time.Date(2026, 9, 14, 7, 30, 15, 0, time.UTC)
	f.health = cluster.ClusterCacheHealth{Reason: "SyncFailed", LastLiveAt: &at, TotalKinds: 2, PausedKinds: 1,
		UnhealthyKindRefs: []cluster.UnhealthyKindRef{{APIVersion: "v1", Resource: "nodes"}}}
	f.sync.Kinds[0].Reason = "Paused"
	f.sync.Kinds[1].Reason = "SyncFailed"
	got := cardOf(f)
	require.Contains(t, got, `"freshness":{"status":"last-known","reason":"SyncFailed","since":"2026-09-14T07:30:15Z"}`, "one of two kinds paused, the other behind")
	assert.Contains(t, got, `"namespaces":{"status":"paused","names":["default","kube-system"]}`)
}

// A cache whose cluster has sync switched off is reported Paused; its rows are
// still there, and the card lists them as paused.
func TestCardOfAPausedCacheListsWhatItHolds(t *testing.T) {
	f := healthy()
	f.health = cluster.ClusterCacheHealth{Reason: "Paused"}
	f.sync.Kinds[0].Reason = "Paused"
	f.sync.Kinds[1].Reason = ""
	got := cardOf(f)
	assert.Contains(t, got, `"freshness":{"status":"paused"}`)
	assert.Contains(t, got, `"namespaces":{"status":"paused","names":["default","kube-system"]}`)
}

// Read gathers the facts of the reading it is handed and resolves nothing: the
// card is Render of them.
func TestReadGathersTheFactsOfTheReadingItIsHanded(t *testing.T) {
	f := healthy()
	facts, err := Read(context.Background(), f, f.active)

	require.NoError(t, err)
	assert.Equal(t, cardOf(healthy()), Render(facts))
	assert.Equal(t, "Namespaced", facts.Cache.FindKind("v1", "pods").Scope)
}

func TestReadOfAClusterWithNoCacheReadsNoCache(t *testing.T) {
	f := healthy()
	f.active.Cache = nil

	facts, err := Read(context.Background(), f, f.active)

	require.NoError(t, err)
	assert.Nil(t, facts.Cache)
	assert.Empty(t, f.asked)
}

// A card read at a server is the card while the record names that server, and
// no card once it names another: a monitor run reads the server its incident
// opened on, or nothing.
func TestCardAtAServerIsRefusedForAnother(t *testing.T) {
	card, ok := New(healthy()).ClusterCardAt(context.Background(), "7", "uid-2")
	assert.True(t, ok)
	assert.Equal(t, cardOf(healthy()), card)

	f := healthy()
	card, ok = New(f).ClusterCardAt(context.Background(), "7", "uid-1")
	assert.False(t, ok, "the context moved to another server")
	assert.Empty(t, card)
	assert.Empty(t, f.asked, "nothing of the other server's cache is read")

	f = healthy()
	f.readErr = errRead
	card, ok = New(f).ClusterCardAt(context.Background(), "7", "uid-2")
	assert.True(t, ok, "a failed read is no other server")
	assert.Equal(t, Unavailable, card)
	f = healthy()
	f.readErr = cluster.ErrIdentityMoved
	card, ok = New(f).ClusterCardAt(context.Background(), "7", "uid-2")
	assert.False(t, ok, "an identity that moved under the reading")
	assert.Empty(t, card)
	card, ok = New(f).ClusterCardAt(context.Background(), "7", "")
	assert.True(t, ok, "a chat's card, read at whichever server")
	assert.Equal(t, Unavailable, card)
}

// A send is refused on a record that names no kubeconfig context, or one the
// kubeconfig no longer holds; a record whose context has not been looked for
// yet, or that is marked for deletion, is not. A failed read is an error.
func TestNotInKubeconfigReadsTheObservedContext(t *testing.T) {
	present := clusterRecord("uid-2")
	present.Status.Source.Kubeconfig.IsPresent = true
	gone := clusterRecord("uid-2")
	unobserved := clusterRecord("uid-2")
	unobserved.Status.Source.Kubeconfig = nil
	sourceless := clusterRecord("uid-2")
	sourceless.Spec.Source.Kubeconfig = nil
	marked := clusterRecord("uid-2")
	marked.DeletionRequestedAt = new(time.Now())
	for name, tc := range map[string]struct {
		record *cluster.Cluster
		want   bool
	}{
		"present":    {present, false},
		"gone":       {gone, true},
		"unobserved": {unobserved, false},
		"sourceless": {sourceless, true},
		"marked":     {marked, false},
	} {
		f := &fakeService{active: cluster.ActiveCluster{Cluster: tc.record}}
		got, err := New(f).NotInKubeconfig(context.Background(), "7")
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
	_, err := New(&fakeService{readErr: errRead}).NotInKubeconfig(context.Background(), "7")
	assert.ErrorIs(t, err, errRead)
}
