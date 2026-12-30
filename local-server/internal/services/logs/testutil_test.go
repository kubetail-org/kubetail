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

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/rawjson"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitepool"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/clustertest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// fakeService is the cluster service as the logs service reads it: one active
// cache, its health, its statements run over a real store, and the lease
// AcquireConnection hands out. Every method it
// does not set panics on the nil embedded service. Each call answers its error
// when one is set, and Health and Query answer no cache when told so. A test that
// changes a field while a tail runs does so through set.
type fakeService struct {
	cluster.Service
	mu     sync.Mutex
	active cluster.ActiveCluster
	health cluster.ClusterCacheHealth
	store  *clustertest.Store
	lease  *fakeLease
	// logDir is where serviceIn has the service keep its log files.
	logDir string
	// frames is what the record's watch sends, the watch failing once it is closed;
	// nil sends nothing.
	frames chan cluster.ClusterCollectionWatchFrame
	// pods is what the pods watch sends; closing it ends the watch with podsErr.
	pods    chan cluster.ClusterCachedDataObjectCollectionWatchFrame
	podsErr error
	// podNamespaces is what the pods watch was narrowed to.
	podNamespaces []string
	// podsDone closes once the pods watch's context has ended.
	podsDone chan struct{}
	// podsOpened, when set, fires as each pods watch opens.
	podsOpened *testutil.Probe[struct{}]
	// opening, when set, runs as each mirror watch opens, by resource, and refuses it
	// with what it returns.
	opening func(resource string) error
	// nodes is what the nodes watch sends; closing it ends the watch with nodesErr.
	nodes    chan cluster.ClusterCachedDataObjectCollectionWatchFrame
	nodesErr error
	// workloads is what each other kind's watch sends, by its resource, made on
	// first use; closing one ends that watch with workloadsErr.
	workloads    map[string]chan cluster.ClusterCachedDataObjectCollectionWatchFrame
	workloadsErr error
	// watching, when set, runs as each watch of the mirror or the record opens, handed
	// its resource ("clusters" for the record's). The func it returns runs as the watch
	// ends, before its frames close.
	watching func(resource string) (ended func())

	acquireErr, watchErr, watchObjectsErr, readActiveErr, healthErr, queryErr error
	// onAcquire runs as a claim is acquired, before the lease is handed out.
	onAcquire func()
	// queryErrOn is the statement text queryErr applies to, "" for every one.
	queryErrOn        string
	noHealth, noQuery bool
	// healthRead, when set, has each health the fake hands out.
	healthRead *testutil.Probe[cluster.ClusterCacheHealth]
	// mirrorRead, when set, fires as each reading of the mirror returns.
	mirrorRead *testutil.Probe[struct{}]
	// moreOn is the statement text whose answer says rows were left out.
	moreOn string
	// statements is every statement the mirror was asked, its args inlined, in
	// order.
	statements []string
	// beforeStatement, when set, runs before each statement a reading runs, handed
	// its text with its args inlined.
	beforeStatement func(text string)
	// beforeReading, when set, runs as each reading of the mirror starts, under the
	// reading's context, before it takes its snapshot.
	beforeReading func(ctx context.Context)
	// answers, when not nil, keeps each statement's answer by its text and bounds,
	// for a test whose mirror does not change while it reads it.
	answers map[string]cluster.ClusterCachedDataQueryResult
	// readings counts the readings of the mirror ReadActive has started, and reading
	// the ones running.
	readings, reading atomic.Int32
	// readingMu is held shared by each reading of the mirror, for betweenReadings.
	readingMu sync.RWMutex
}

// betweenReadings runs change while no reading of the mirror runs, so each reading
// sees the mirror and the fake wholly before change or wholly after it.
func (f *fakeService) betweenReadings(change func()) {
	f.readingMu.Lock()
	defer f.readingMu.Unlock()
	change()
}

// workload is the channel the watch of resource sends from.
func (f *fakeService) workload(resource string) chan cluster.ClusterCachedDataObjectCollectionWatchFrame {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.workloadLocked(resource)
}

func (f *fakeService) workloadLocked(resource string) chan cluster.ClusterCachedDataObjectCollectionWatchFrame {
	if f.workloads == nil {
		f.workloads = map[string]chan cluster.ClusterCachedDataObjectCollectionWatchFrame{}
	}
	if f.workloads[resource] == nil {
		f.workloads[resource] = make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame)
	}
	return f.workloads[resource]
}

// set runs change under the fake's lock.
func (f *fakeService) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeService) Caches() cluster.Caches         { return fakeCaches{f: f} }
func (f *fakeService) CachedData() cluster.CachedData { return fakeCachedData{f: f} }
func (f *fakeService) Clusters() cluster.Clusters     { return fakeClusters{f: f} }

func (f *fakeService) AcquireConnection(context.Context, cluster.ClusterID) (cluster.Lease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onAcquire != nil {
		f.onAcquire()
	}
	if f.acquireErr != nil {
		return nil, f.acquireErr
	}
	return f.lease, nil
}

type fakeCaches struct {
	cluster.Caches
	f *fakeService
}

// goneCache is a cache id the fake's Caches().Get no longer knows, and
// unreadableCache one it fails to read.
const (
	goneCache       = 404
	unreadableCache = 500
)

// Get is any cache but goneCache and unreadableCache, filed under the cluster "7".
func (fc fakeCaches) Get(_ context.Context, id cluster.ClusterCacheID) (*cluster.ClusterCache, error) {
	switch id {
	case goneCache:
		return nil, nil
	case unreadableCache:
		return nil, errors.New("db closed")
	}
	return &cluster.ClusterCache{ID: id, Spec: cluster.ClusterCacheSpec{ClusterID: "7"}}, nil
}

func (fc fakeCaches) Health(context.Context, cluster.ClusterID, cluster.ClusterCacheID) (cluster.ClusterCacheHealth, bool, error) {
	fc.f.mu.Lock()
	defer fc.f.mu.Unlock()
	if fc.f.healthRead != nil {
		fc.f.healthRead.Fire(fc.f.health)
	}
	return fc.f.health, !fc.f.noHealth, fc.f.healthErr
}

type fakeCachedData struct {
	cluster.CachedData
	f *fakeService
}

func (fc fakeCachedData) ReadOwn(ctx context.Context, _ cluster.ClusterID, _ cluster.ClusterCacheID, read func(cluster.OwnQuery) error) (bool, error) {
	fc.f.mu.Lock()
	noQuery := fc.f.noQuery
	fc.f.mu.Unlock()
	if noQuery {
		return false, nil
	}
	return true, fc.f.store.Read(ctx, func(query cluster.OwnQuery) error {
		return read(func(sql string, maxRows, maxBytes int, args ...any) (cluster.ClusterCachedDataQueryResult, error) {
			text := inlined(sql, args)
			key := fmt.Sprint(maxRows, " ", maxBytes, " ", text)
			fc.f.mu.Lock()
			fc.f.statements = append(fc.f.statements, text)
			queryErr, more := fc.f.queryErr, fc.f.moreOn != "" && strings.Contains(text, fc.f.moreOn)
			if !strings.Contains(text, fc.f.queryErrOn) {
				queryErr = nil
			}
			before := fc.f.beforeStatement
			res, kept := fc.f.answers[key]
			fc.f.mu.Unlock()
			if before != nil {
				before(text)
			}
			if queryErr != nil {
				return cluster.ClusterCachedDataQueryResult{}, queryErr
			}
			if !kept {
				var err error
				if res, err = query(sql, maxRows, maxBytes, args...); err != nil {
					return cluster.ClusterCachedDataQueryResult{}, err
				}
				fc.f.mu.Lock()
				if fc.f.answers != nil {
					fc.f.answers[key] = res
				}
				fc.f.mu.Unlock()
			}
			res.More = res.More || more
			return res, nil
		})
	})
}

func (fc fakeCachedData) ReadActive(ctx context.Context, id cluster.ClusterID, serverUID string, maxRows, maxBytes int, read func(cluster.CacheReading, cluster.ActiveCluster) error) error {
	fc.f.mu.Lock()
	before := fc.f.beforeReading
	fc.f.mu.Unlock()
	if before != nil {
		before(ctx)
	}
	fc.f.readingMu.RLock()
	defer fc.f.readingMu.RUnlock()
	fc.f.readings.Add(1)
	fc.f.reading.Add(1)
	defer fc.f.reading.Add(-1)
	defer func() {
		fc.f.mu.Lock()
		defer fc.f.mu.Unlock()
		if fc.f.mirrorRead != nil {
			fc.f.mirrorRead.Fire(struct{}{})
		}
	}()
	return cluster.ReadActiveCache(ctx, fc.f, id, serverUID, maxRows, maxBytes, read)
}

func (fc fakeCachedData) WatchObjectCollectionByNamespaces(ctx context.Context, id cluster.ClusterID, cacheID cluster.ClusterCacheID, apiVersion, resource string, namespaces []string) (*cluster.Stream[cluster.ClusterCachedDataObjectCollectionWatchFrame], error) {
	if resource == "pods" {
		fc.f.mu.Lock()
		fc.f.podNamespaces = namespaces
		fc.f.mu.Unlock()
	}
	return fc.WatchObjectCollection(ctx, id, cacheID, apiVersion, resource)
}

func (fc fakeCachedData) WatchObjectCollection(ctx context.Context, _ cluster.ClusterID, _ cluster.ClusterCacheID, _, resource string) (*cluster.Stream[cluster.ClusterCachedDataObjectCollectionWatchFrame], error) {
	fc.f.mu.Lock()
	watchErr, frames, framesErr, podsDone, opened, opening, watching := fc.f.watchObjectsErr, fc.f.pods, fc.f.podsErr, fc.f.podsDone, fc.f.podsOpened, fc.f.opening, fc.f.watching
	switch resource {
	case "pods":
	case "nodes":
		frames, framesErr, podsDone, opened = fc.f.nodes, fc.f.nodesErr, nil, nil
	default:
		frames, framesErr, podsDone, opened = fc.f.workloadLocked(resource), fc.f.workloadsErr, nil, nil
	}
	fc.f.mu.Unlock()
	if opening != nil && watchErr == nil {
		watchErr = opening(resource)
	}
	if watchErr != nil {
		return nil, watchErr
	}
	if opened != nil {
		opened.Fire(struct{}{})
	}
	ended := startWatch(watching, resource)
	if podsDone != nil {
		context.AfterFunc(ctx, func() { close(podsDone) })
	}
	return cluster.NewStream(ctx, func(ctx context.Context, out chan<- cluster.ClusterCachedDataObjectCollectionWatchFrame) error {
		defer ended()
		for {
			select {
			case frame, ok := <-frames:
				if !ok {
					return framesErr
				}
				out <- frame
			case <-ctx.Done():
				return nil
			}
		}
	}), nil
}

// startWatch runs watching, when set, as a watch of resource opens, and returns what
// to run as the watch ends.
func startWatch(watching func(resource string) (ended func()), resource string) (ended func()) {
	if watching == nil {
		return func() {}
	}
	return watching(resource)
}

type fakeClusters struct {
	cluster.Clusters
	f *fakeService
}

func (fc fakeClusters) ReadActive(ctx context.Context, _ cluster.ClusterID, read func(context.Context, cluster.ActiveCluster) error) error {
	fc.f.mu.Lock()
	active, err := fc.f.active, fc.f.readActiveErr
	fc.f.mu.Unlock()
	if err != nil {
		return err
	}
	return read(ctx, active)
}

func (fc fakeClusters) WatchCollectionByID(ctx context.Context, _ cluster.ClusterID) (*cluster.Stream[cluster.ClusterCollectionWatchFrame], error) {
	fc.f.mu.Lock()
	frames, err, watching := fc.f.frames, fc.f.watchErr, fc.f.watching
	fc.f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ended := startWatch(watching, "clusters")
	return cluster.NewStream(ctx, func(ctx context.Context, out chan<- cluster.ClusterCollectionWatchFrame) error {
		defer ended()
		if frames == nil {
			<-ctx.Done()
			return nil
		}
		for {
			select {
			case f, ok := <-frames:
				if !ok {
					return fmt.Errorf("watch failed")
				}
				out <- f
			case <-ctx.Done():
				return nil
			}
		}
	}), nil
}

// fakeLease is a claim on a cluster whose connection is conn, reached by serverUID
// alone; any other UID answers a mismatch.
type fakeLease struct {
	cluster.Lease
	serverUID string
	conn      *cluster.Connection
	released  atomic.Int32
	// asked runs in each ConnFor, nil for none.
	asked func()
}

func (l *fakeLease) ConnFor(_ context.Context, serverUID string) (*cluster.Connection, error) {
	if l.asked != nil {
		l.asked()
	}
	if serverUID != l.serverUID {
		return nil, fmt.Errorf("%w: another cluster", cluster.ErrIdentityMismatch)
	}
	return l.conn, nil
}

func (l *fakeLease) Release() { l.released.Add(1) }

// serving is a service whose cluster uid-1 is reached at h.
func serving(t testing.TB, h http.Handler) *fakeService {
	t.Helper()
	// HTTP/2, as an API server speaks it: a read that closes its body early drops
	// one stream rather than its connection, so a test paging many logs dials a
	// handful of connections, not one per GET, and leaves the machine's ports alone.
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeService{lease: &fakeLease{serverUID: "uid-1", conn: &cluster.Connection{BaseURL: base, HTTPClient: srv.Client()}}}
}

// inMemory is a lease on cluster uid-1 whose connection reads log with no socket,
// for a service under testing/synctest: a goroutine reading a socket is never durably
// blocked, so the bubble would never settle.
func inMemory(log *logstest.Backend) *fakeLease {
	client := &http.Client{Transport: backendTransport{log}}
	return &fakeLease{serverUID: "uid-1", conn: &cluster.Connection{BaseURL: &url.URL{Scheme: "https", Host: "api.test"}, HTTPClient: client}}
}

// backendTransport answers each request from log: a 200 with the body it gives, or
// the refusal it returns.
type backendTransport struct{ log *logstest.Backend }

func (b backendTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := b.log.Get(req.Context(), req.URL.Path, req.URL.Query())
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body, Request: req}, nil
}

// recordAt is a cluster record whose last probe reached serverUID's server.
func recordAt(serverUID string) *cluster.Cluster {
	c := &cluster.Cluster{}
	c.Status.Server.UID = &serverUID
	return c
}

// newMirror is a cluster whose cache is watching, its server uid-1, holding objects,
// with nothing yet on its pods and nodes watches.
func newMirror(t testing.TB, objects ...map[string]any) *fakeService {
	t.Helper()
	f := mirrorOf(clustertest.NewStore(t))
	for _, o := range objects {
		f.store.Apply(t, o)
	}
	return f
}

// mirrorOf is a cluster whose cache is watching, its server uid-1, holding what
// store holds, with nothing yet on its pods and nodes watches.
func mirrorOf(store *clustertest.Store) *fakeService {
	return &fakeService{
		active: cluster.ActiveCluster{Cluster: recordAt("uid-1"), Cache: &cluster.ClusterCache{ID: 11, Spec: cluster.ClusterCacheSpec{ServerUID: "uid-1"}}},
		health: cluster.ClusterCacheHealth{Reason: "Watching"},
		store:  store,
		pods:   make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame),
		nodes:  make(chan cluster.ClusterCachedDataObjectCollectionWatchFrame),
	}
}

// shared is webMirror's store, built on the first sharedMirror and closed by
// TestMain.
var shared struct {
	once       sync.Once
	store      *clustertest.Store
	closeStore func() error
	err        error
}

// sharedMirror is webMirror over one store every test of the binary shares. A
// test that changes the mirror fails: it builds its own with webMirror.
func sharedMirror(t testing.TB) *fakeService {
	t.Helper()
	shared.once.Do(func() {
		shared.store, shared.closeStore, shared.err = clustertest.NewSharedStore(append(webObjects(), webNodes()...)...)
	})
	require.NoError(t, shared.err)
	return mirrorOf(shared.store)
}

func TestMain(m *testing.M) {
	code := m.Run()
	if shared.closeStore != nil {
		if err := shared.closeStore(); err != nil {
			fmt.Fprintln(os.Stderr, "closing the shared mirror:", err)
			code = 1
		}
	}
	os.Exit(code)
}

// webObjects is a deployment web in prod whose replica set runs two pods, each
// with app and istio-proxy, on node-a and node-b, and a lone pod job-1 on no node
// yet.
func webObjects() []map[string]any {
	return []map[string]any{
		workload("apps/v1", "Deployment", "web", "dep-web", nil),
		workload("apps/v1", "ReplicaSet", "web-7d9f", "rs-web", controller("apps/v1", "Deployment", "web", "dep-web")),
		pod("web-1", "uid-web-1", "node-a", webReplicaSet(), container{name: "app"}, container{name: "istio-proxy"}),
		pod("web-2", "uid-web-2", "node-b", webReplicaSet(), container{name: "app"}, container{name: "istio-proxy"}),
		pod("job-1", "uid-job-1", "", nil, container{name: "main"}),
	}
}

// webReplicaSet is the controller reference onto web's replica set.
func webReplicaSet() map[string]any {
	return controller("apps/v1", "ReplicaSet", "web-7d9f", "rs-web")
}

// webNodes are node-a and node-b, in two zones of one region.
func webNodes() []map[string]any {
	return []map[string]any{
		node("node-a", "eu", "eu-1a", "linux", "amd64"),
		node("node-b", "eu", "eu-1b", "linux", "arm64"),
	}
}

// webMirror is webObjects and webNodes.
func webMirror(t testing.TB) *fakeService {
	t.Helper()
	return newMirror(t, append(webObjects(), webNodes()...)...)
}

// enabledCluster is a record Kubetail connects to.
func enabledCluster() *cluster.Cluster {
	return &cluster.Cluster{Spec: cluster.ClusterSpec{
		Enabled: true,
		Source:  cluster.ClusterSpecSource{Kubeconfig: &cluster.ClusterSpecSourceKubeconfig{Context: "dev"}},
	}}
}

// at is a moment on 2026-10-08 at 10:00, offset by d.
func at(d time.Duration) time.Time {
	return time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC).Add(d)
}

// webScope reads the app container of deployment web in prod.
var webScope = Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", Containers: []string{"app"}}}}

// addPods adds n pods under web's replica set, each with one app container.
func addPods(t *testing.T, f *fakeService, n int) {
	t.Helper()
	for i := range n {
		name := "many-" + strconv.Itoa(i)
		f.store.Apply(t, pod(name, "uid-"+name, "node-a", webReplicaSet(), container{name: "app"}))
	}
}

// container is one running container of a fixture pod, with a previous instance
// when restarted is set. id is its runtime id, for a test that names it.
type container struct {
	name      string
	restarted bool
	id        string
}

// controller is an owner reference that controls its object.
func controller(apiVersion, kind, name, uid string) map[string]any {
	return map[string]any{"apiVersion": apiVersion, "kind": kind, "name": name, "uid": uid, "controller": true}
}

// workload is a body of kind in prod, owned by owner when it is not nil.
func workload(apiVersion, kind, name, uid string, owner map[string]any) map[string]any {
	meta := map[string]any{"uid": uid, "name": name, "namespace": "prod"}
	if owner != nil {
		meta["ownerReferences"] = []any{owner}
	}
	return map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": meta}
}

// pod is a Pod in prod on node ("" for none yet), owned by owner, running
// containers.
func pod(name, uid, node string, owner map[string]any, containers ...container) map[string]any {
	body := workload("v1", "Pod", name, uid, owner)
	var specs, statuses []any
	for _, c := range containers {
		specs = append(specs, map[string]any{"name": c.name, "image": c.name + ":1"})
		statuses = append(statuses, containerStatus(uid, c))
	}
	spec := map[string]any{"containers": specs}
	if node != "" {
		spec["nodeName"] = node
	}
	body["spec"] = spec
	body["status"] = map[string]any{"phase": "Running", "containerStatuses": statuses}
	return body
}

// containerStatus is c's status in the pod uid, with a runtime id per instance,
// as a runtime gives them: the last one's beside the running one's when it
// restarted.
func containerStatus(uid string, c container) map[string]any {
	id := func(instance int) string { return containerID(uid, c.name, instance) }
	status := map[string]any{"name": c.name, "restartCount": int64(0), "containerID": id(0), "state": map[string]any{"running": map[string]any{}}}
	if c.restarted {
		status["restartCount"] = int64(1)
		status["containerID"] = id(1)
		status["lastState"] = map[string]any{"terminated": map[string]any{"containerID": id(0)}}
	}
	if c.id != "" {
		status["containerID"] = c.id
	}
	return status
}

// containerID is the runtime id of the instance-th instance of the container
// name in the pod uid, as containerStatus writes it.
func containerID(uid, name string, instance int) string {
	return fmt.Sprintf("containerd://%s-%s-%d", uid, name, instance)
}

// appInstance is the key of the instance-th instance of pod's app container, in prod.
func appInstance(pod string, instance int) InstanceKey {
	return InstanceKey{Namespace: "prod", PodName: pod, ContainerName: "app", ContainerID: containerID("uid-"+pod, "app", instance)}
}

// web1A and web1B are the instances of web-1's app before and after its first restart,
// and web2A web-2's first.
var web1A, web1B, web2A = appInstance("web-1", 0), appInstance("web-1", 1), appInstance("web-2", 0)

// tailReaderOf is tl's reader of the instance key.
func tailReaderOf(t *testing.T, tl *tail, key InstanceKey) *tailReader {
	t.Helper()
	tr := tl.byKey[key]
	require.NotNil(t, tr, "no reader of %v", key)
	return tr
}

// secondsOfInstance is the seconds of records' lines of the instance key, in the order
// they came.
func secondsOfInstance(records []logline.Record, key InstanceKey) []int {
	return secondsOf(slices.DeleteFunc(slices.Clone(records), func(rec logline.Record) bool { return rec.ContainerID != key.ContainerID }))
}

// withInit is body, a pod, with a terminated init container named name.
func withInit(body map[string]any, name string) map[string]any {
	body["spec"].(map[string]any)["initContainers"] = []any{map[string]any{"name": name, "image": name + ":1"}}
	body["status"].(map[string]any)["initContainerStatuses"] = []any{map[string]any{"name": name, "restartCount": int64(0), "state": map[string]any{"terminated": map[string]any{"containerID": "containerd://" + name}}}}
	return body
}

// finished is body, a pod, with every container terminated: its last instance's
// log is whole.
func finished(body map[string]any) map[string]any {
	for _, s := range body["status"].(map[string]any)["containerStatuses"].([]any) {
		status := s.(map[string]any)
		status["state"] = map[string]any{"terminated": map[string]any{"containerID": status["containerID"]}}
	}
	return body
}

// inPhase is body, a pod, with every container terminated and its phase phase.
func inPhase(body map[string]any, phase string) map[string]any {
	body = finished(body)
	body["status"].(map[string]any)["phase"] = phase
	return body
}

// batchJob is the Job name in prod, controlled by owner when it is not nil, with a
// condition of type cond that holds, none when cond is empty.
func batchJob(name, uid string, owner map[string]any, cond string) map[string]any {
	body := workload("batch/v1", "Job", name, uid, owner)
	if cond != "" {
		body["status"] = map[string]any{"conditions": []any{map[string]any{"type": cond, "status": "True"}}}
	}
	return body
}

// batchPod is the pod name of the Job job, whose UID is uid, on node-a, running app.
func batchPod(name, job, uid string) map[string]any {
	return pod(name, "uid-"+name, "node-a", controller("batch/v1", "Job", job, uid), container{name: "app"})
}

// waiting is body, a pod, with every container waiting to start: no instance
// yet, so no log.
func waiting(body map[string]any) map[string]any {
	for _, s := range body["status"].(map[string]any)["containerStatuses"].([]any) {
		status := s.(map[string]any)
		delete(status, "containerID")
		status["state"] = map[string]any{"waiting": map[string]any{"reason": "ContainerCreating"}}
	}
	return body
}

// podFrame is a pods watch frame of the pod name in prod, and uidFrame one of
// the pod of that UID.
func podFrame(typ cluster.CollectionWatchFrameType, name string) cluster.ClusterCachedDataObjectCollectionWatchFrame {
	return uidFrame(typ, name, "")
}

func uidFrame(typ cluster.CollectionWatchFrameType, name, uid string) cluster.ClusterCachedDataObjectCollectionWatchFrame {
	return cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: typ, Object: &cluster.ClusterCachedDataObject{UID: uid, APIVersion: "v1", Kind: "Pod", Namespace: "prod", Name: name}}
}

// nodeFrame is a nodes watch frame carrying body, a node.
func nodeFrame(typ cluster.CollectionWatchFrameType, body map[string]any) cluster.ClusterCachedDataObjectCollectionWatchFrame {
	raw, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	name := body["metadata"].(map[string]any)["name"].(string)
	return cluster.ClusterCachedDataObjectCollectionWatchFrame{Type: typ, Object: &cluster.ClusterCachedDataObject{
		APIVersion: "v1", Kind: "Node", Name: name, RawJSON: rawjson.RawJSON(raw),
	}}
}

// node is a Node with the well-known topology, OS and architecture labels.
func node(name, region, zone, os, arch string) map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{"uid": "uid-" + name, "name": name, "labels": map[string]any{
			labelRegion: region, labelZone: zone, labelOS: os, labelArch: arch,
		}},
	}
}

// inlined is sql with each placeholder replaced by its arg as a SQL literal, so a
// test reads a statement whole.
func inlined(sql string, args []any) string {
	if n := strings.Count(sql, "?"); n != len(args) {
		panic(fmt.Sprintf("%d placeholders and %d args in %s", n, len(args), sql))
	}
	for _, a := range args {
		sql = strings.Replace(sql, "?", "'"+strings.ReplaceAll(fmt.Sprint(a), "'", "''")+"'", 1)
	}
	return sql
}

// lineAt is the line cursor of key's line at d past 10:00, from the first instance
// of a fixture pod, the ordinal-th of its moment.
func lineAt(key logline.StreamKey, d time.Duration, ordinal int) logline.Cursor {
	return logline.Cursor{Namespace: key.Namespace, PodName: key.PodName, ContainerName: key.ContainerName, ContainerID: containerID("uid-"+key.PodName, key.ContainerName, 0), Timestamp: at(d), Ordinal: ordinal}
}

// keysOf is each of resolved's streams' key, in order.
func keysOf(resolved resolvedScope) []logline.StreamKey {
	keys := make([]logline.StreamKey, len(resolved.streams))
	for i, s := range resolved.streams {
		keys[i] = s.lineKey()
	}
	return keys
}

// placesOf is each of resolved's streams' place, in order.
func placesOf(resolved resolvedScope) []logline.Place {
	places := make([]logline.Place, len(resolved.streams))
	for i, s := range resolved.streams {
		places[i] = s.place
	}
	return places
}

// line is a record of pod/container in prod at d past 10:00, from the first
// instance of a fixture pod, the first line of its moment, and nth the
// ordinal-th.
func line(pod, container string, d time.Duration, msg string) logline.Record {
	return nth(pod, container, d, 0, msg)
}

func nth(pod, container string, d time.Duration, ordinal int, msg string) logline.Record {
	return logline.Record{Timestamp: at(d), Message: msg, Stream: logline.StreamKey{Namespace: "prod", PodName: pod, ContainerName: container}, ContainerID: containerID("uid-"+pod, container, 0), Ordinal: ordinal}
}

// testRetention is the production setting with no janitor, which a test about
// anything else opens its log files with: no tail grace, and a writer that writes
// within milliseconds. A follow waits on that writer as long as a test waits, so a
// loaded run never has it fall behind, cut its chunk and leave its backlog to a
// demand; the logsync tests pin falling behind.
var testRetention = func() logstore.Retention {
	r := logstore.DefaultRetention
	r.Interval, r.TailGrace, r.WriteTick, r.WriteWait = 0, 0, 5*time.Millisecond, testutil.Timeout
	return r
}()

// serviceOver is the service over f's mirror and the API server h.
func serviceOver(t testing.TB, f *fakeService, h http.Handler) (*Service, *fakeService) {
	t.Helper()
	return serviceIn(t, f, h, t.TempDir(), testRetention)
}

// serviceIn is serviceOver with its log files in dir, kept to ret.
func serviceIn(t testing.TB, f *fakeService, h http.Handler, dir string, ret logstore.Retention) (*Service, *fakeService) {
	t.Helper()
	f.lease, f.logDir = serving(t, h).lease, dir
	svc := New(f, dir, ret)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })
	return svc, f
}

// rowOf is the file row of pod/container's first instance, of a fixture pod.
func rowOf(pod, container string) logstore.Stream {
	return logstore.Stream{
		Namespace: "prod", PodName: pod, PodUID: "uid-" + pod,
		ContainerName: container, ContainerID: containerID("uid-"+pod, container, 0),
	}
}

// seed files row in the file behind svc and writes fills to it, as earlier pages
// would have, and answers its id.
func seed(t *testing.T, svc *Service, f *fakeService, row logstore.Stream, fills ...logstore.Fill) int64 {
	t.Helper()
	file := fileOf(t, svc, f)
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{row})
	require.NoError(t, err)
	// Callers pass shared fixtures (twoHoles), so the stream is set on a copy: parallel
	// tests would race.
	fills = slices.Clone(fills)
	for i := range fills {
		fills[i].Stream = ids[0]
	}
	_, err = file.Write(t.Context(), fills)
	require.NoError(t, err)
	return ids[0]
}

// restartedWeb1 is web-1 after its app container restarted, the instance before
// finished at 10:00:05.
func restartedWeb1() map[string]any {
	body := webPod("web-1", "node-a", container{name: "app", restarted: true}, container{name: "istio-proxy"})
	app := body["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)
	app["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "2026-10-08T10:00:05Z"
	return body
}

// restartWeb1 restarts web-1's app container in f's mirror and in s: the instance
// that ran becomes the previous one, and a new one runs, writing lines.
func restartWeb1(t *testing.T, f *fakeService, s *logstest.Server, lines ...string) {
	f.store.Apply(t, webPod("web-1", "node-a", container{name: "app", restarted: true}, container{name: "istio-proxy"}))
	s.Restart("prod/web-1/app", lines...)
}

// newLogServer is a fake log server whose refusals are the status errors a claim
// answers.
func newLogServer() *logstest.Server {
	s := logstest.New()
	s.Refused = func(d logstest.Denial) error {
		return &kubelet.StatusError{Code: d.Code, Message: d.Message, PodGone: d.PodGone, RetryAfter: d.RetryAfter}
	}
	return s
}

// web1At is web-1 with its app container running its nth instance, from 0, the one
// before it as its last.
func web1At(n int) map[string]any {
	body := webPod("web-1", "node-a", container{name: "app", restarted: n > 0}, container{name: "istio-proxy"})
	if n > 0 {
		app := appStatus(body)
		app["containerID"], app["restartCount"] = containerID("uid-web-1", "app", n), int64(n)
		app["lastState"] = map[string]any{"terminated": map[string]any{"containerID": containerID("uid-web-1", "app", n-1)}}
	}
	return body
}

// appStatus is the status of body's first container.
func appStatus(body map[string]any) map[string]any {
	return body["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)
}

// restartWeb1To has web-1's app container run its nth instance, writing lines, in f's
// mirror and in s, where the log it had becomes its previous one, and tells the tail.
func restartWeb1To(t *testing.T, f *fakeService, s *logstest.Server, n int, lines ...string) {
	t.Helper()
	restartWeb1(t, f, s, lines...)
	f.store.Apply(t, web1At(n))
	sendPod(t, f, "web-1")
}

// sendPod tells the tail the pod name changed.
func sendPod(t *testing.T, f *fakeService, name string) {
	t.Helper()
	select {
	case f.pods <- podFrame(cluster.CollectionWatchFrameModified, name):
	case <-time.After(testutil.Timeout):
		t.Fatal("timed out sending a pod's change")
	}
}

// podSource is a view of the pod name in prod, reading containers, every one with
// none named and all set, previous when asked.
func podSource(name string, previous bool, containers ...string) Scope {
	return Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: name, Containers: containers, Previous: previous}}}
}

// web1Scope reads the app container of the pod web-1 in prod.
var web1Scope = Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{"app"}}}}

// sweepFile runs one sweep of the file behind svc.
func sweepFile(t *testing.T, svc *Service, f *fakeService) {
	t.Helper()
	require.NoError(t, fileOf(t, svc, f).Sweep(t.Context()))
}

// rowsOf is the id of each row the log file of f's active cache holds of the pod
// namespace/name, by its instance's id. It reads the file on a connection of its own.
func rowsOf(t *testing.T, f *fakeService, namespace, name string) map[string]int64 {
	t.Helper()
	db := sqlitepool.OpenReader(filepath.Join(f.logDir, fmt.Sprint(f.active.Cache.ID)+".db"), 1)
	defer func() { assert.NoError(t, db.Close()) }()
	rows, err := db.QueryContext(t.Context(), `SELECT container_id, id FROM streams WHERE namespace = ? AND pod_name = ?`, namespace, name)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var instance string
		var id int64
		require.NoError(t, rows.Scan(&instance, &id))
		out[instance] = id
	}
	require.NoError(t, rows.Err())
	return out
}

// fileOf is the log file of f's active cache, for a test to read.
func fileOf(t testing.TB, svc *Service, f *fakeService) *logstore.Store {
	t.Helper()
	file, err := svc.files.OpenOrCreate(int64(f.active.Cache.ID))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, file.Close()) })
	return file
}

// servesBy is a Serves that checks a write by locate's answer.
func servesBy(locate logsync.Locate) logsync.Serves {
	return func(ctx context.Context, inst logsync.Instance, read kubelet.Log) (int64, bool, error) {
		log, ok, err := locate(ctx, inst)
		if !ok || log.Key != read.Key || log.Previous != read.Previous {
			return 0, false, err
		}
		return log.FinishedAt, true, err
	}
}

// webPod is a pod under web's replica set on node, running containers.
func webPod(name, node string, containers ...container) map[string]any {
	return pod(name, "uid-"+name, node, webReplicaSet(), containers...)
}

// Two tests that call sharedMirror read one store, and a write to it fails the
// test (clustertest's TestAWriteToASharedStoreFailsItsTest).
func TestSharedMirrorIsOneStore(t *testing.T) {
	t.Parallel()
	first := sharedMirror(t).store
	got, err := resolveOf(t, mirrorOf(first), webScope)
	require.NoError(t, err)
	assert.Len(t, got.streams, 2)

	t.Run("another test", func(t *testing.T) {
		assert.Same(t, first, sharedMirror(t).store)
	})
}
