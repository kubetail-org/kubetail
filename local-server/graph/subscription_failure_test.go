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

package graph_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/graph"
	"github.com/kubetail-org/kubetail/local-server/internal/agent/chat"
	"github.com/kubetail-org/kubetail/local-server/internal/agent/monitor"
	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/oauth"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/memory"
)

const clustersWatchQuery = `subscription { clusterCollectionWatch { type cluster { id } } }`

// newFailingWatchServer wires a fixture service whose every watch ends with err once
// its snapshot has been replayed — a source dying mid-stream.
func newFailingWatchServer(t *testing.T, err error) *httptest.Server {
	t.Helper()
	svc := newFakeClusterService(clusterFixtures())
	svc.watchFail = err
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{
		ClusterSvc: svc,
		Auth:       newFakeAuth(oauth.Identity{}),
	}))
	t.Cleanup(srv.Close)
	return srv
}

// collectSSE drains a subscription to the end of its body, returning every event. Safe
// to run unbounded only because a failing watch ends its own stream; the failsafe is
// there so a regression that leaves it open fails instead of hanging.
func collectSSE(t *testing.T, events <-chan sseEvent) []sseEvent {
	t.Helper()
	var got []sseEvent
	deadline := time.After(testutil.Timeout)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return got
			}
			got = append(got, ev)
		case <-deadline:
			t.Fatal("the subscription never ended")
			return nil
		}
	}
}

// A watch whose source dies must reach the client as a GraphQL error. gqlgen ends a
// subscription the moment its resolver channel closes and cannot emit an error from
// there, so without the extension a broken watch is byte-identical to a graceful end:
// the webview reconnects silently and a permanently broken watch loops forever with
// nothing shown to the user.
func TestFailedSubscriptionEndsTheSubscriptionWithAnError(t *testing.T) {
	srv := newFailingWatchServer(t, errors.New("Cluster watch ended: watch too old"))

	resp := openSSESubscription(t, srv.URL, "", clustersWatchQuery)
	defer resp.Body.Close()

	got := collectSSE(t, sseEvents(t, resp))
	require.NotEmpty(t, got)
	assert.Equal(t, "complete", got[len(got)-1].event, "the transport still closes the stream")

	// The reason rides the LAST data frame: everything before it is real state the
	// client must still fold in, so an error that pre-empted the snapshot would lose it.
	data := got[:len(got)-1]
	require.NotEmpty(t, data)
	assert.Contains(t, data[len(data)-1].data, "watch too old")

	for _, ev := range data[:len(data)-1] {
		assert.NotContains(t, ev.data, "errors", "only the terminal frame carries the reason")
	}
}

// A subscription whose resolver fails to open it never has a stream to end. gqlgen
// answers with one errors-only response, which must carry the marker too: unmarked,
// the client reconnects silently and a watch that cannot open reads as one still
// loading.
func TestSubscriptionThatFailsToOpenEndsMarkedFailed(t *testing.T) {
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{
		ClusterSvc: errClusterService{err: errors.New("cluster store unreadable")},
		Auth:       newFakeAuth(oauth.Identity{}),
	}))
	t.Cleanup(srv.Close)

	resp := openSSESubscription(t, srv.URL, "", clustersWatchQuery)
	defer resp.Body.Close()

	got := collectSSE(t, sseEvents(t, resp))
	require.Len(t, got, 2)
	assert.Equal(t, "next", got[0].event)
	assert.Contains(t, got[0].data, `"subscriptionFailed":"open"`)
	assert.Contains(t, got[0].data, "cluster store unreadable")
	assert.Equal(t, "complete", got[1].event)
}

// A cached-data watch whose store will not open fails at the open, so the client reads a
// failed open rather than a stream to reconnect.
func TestACachedDataWatchWhoseStoreWillNotOpenEndsMarkedFailedOnOpen(t *testing.T) {
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{
		ClusterSvc: errClusterService{err: errors.New("open cache 101: permission denied")},
		Auth:       newFakeAuth(oauth.Identity{}),
	}))
	t.Cleanup(srv.Close)

	for _, query := range []string{
		`subscription { clusterCachedDataKindCollectionWatch(id: "1", cacheID: "101") { type } }`,
		`subscription { clusterCachedDataEventCollectionWatch(id: "1", cacheID: "101") { type } }`,
		`subscription { clusterCachedDataObjectCollectionWatch(id: "1", cacheID: "101", apiVersion: "v1", resource: "pods") { type } }`,
		`subscription { clusterCachedDataObjectStateWatch(id: "1", cacheID: "101", apiVersion: "v1", resource: "pods", uid: "uid-1") { uid } }`,
	} {
		resp := openSSESubscription(t, srv.URL, "", query)
		got := collectSSE(t, sseEvents(t, resp))
		resp.Body.Close()
		require.Len(t, got, 2, query)
		assert.Contains(t, got[0].data, `"subscriptionFailed":"open"`, query)
		assert.Contains(t, got[0].data, "permission denied", query)
	}
}

// A coded failure is still a failure: a monitor that is stopping answers
// service-unavailable, and the incidents list must read it as failed, not loading.
func TestWatchThatFailsToOpenWithACodeEndsMarkedFailed(t *testing.T) {
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{
		Monitor: errMonitor{err: monitor.ErrStopping},
	}))
	t.Cleanup(srv.Close)

	resp := openSSESubscription(t, srv.URL, "", `subscription { incidentCollectionWatch { type } }`)
	defer resp.Body.Close()

	got := collectSSE(t, sseEvents(t, resp))
	require.NotEmpty(t, got)
	assert.Contains(t, got[0].data, `"subscriptionFailed":"open"`)
	assert.Contains(t, got[0].data, "KUBETAIL_SERVICE_UNAVAILABLE")
}

// A tail that fails to open is marked as a watch is, whatever the error: the marker
// tells a failed open from a later death, and the client decides what to do with each.
func TestTailThatFailsToOpenEndsMarkedFailed(t *testing.T) {
	fake := &fakeLogs{refused: errors.New("open log file: permission denied")}
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{Logs: fake}))
	t.Cleanup(srv.Close)

	resp := openSSESubscription(t, srv.URL, "", `subscription { logsTail(id: "7", request: {scope: `+logsScope+`, since: "2026-10-08T10:00:00Z"}) { type } }`)
	defer resp.Body.Close()

	got := collectSSE(t, sseEvents(t, resp))
	require.NotEmpty(t, got)
	assert.Contains(t, got[0].data, "permission denied")
	assert.Contains(t, got[0].data, `"subscriptionFailed":"open"`)
}

// gqlgen refuses an argument it cannot coerce before the resolver runs. That is a
// failed open too: unmarked, the client would dial the same bad request without end.
func TestSubscriptionWithAnArgumentItCannotCoerceEndsMarkedFailed(t *testing.T) {
	fake := &fakeLogs{}
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{Logs: fake}))
	t.Cleanup(srv.Close)

	resp := openSSESubscription(t, srv.URL, "", `subscription { logsTail(id: "7", request: {scope: `+logsScope+`, since: "yesterday"}) { type } }`)
	defer resp.Body.Close()

	got := collectSSE(t, sseEvents(t, resp))
	require.NotEmpty(t, got)
	assert.Contains(t, got[0].data, `"subscriptionFailed":"open"`)
	assert.Zero(t, fake.follow, "the resolver never ran")
}

// gqlgen rejects variables that fail validation before it dispatches the operation,
// so no operation interceptor runs. That is a failed open as well.
func TestSubscriptionWithVariablesItRejectsEndsMarkedFailed(t *testing.T) {
	fake := &fakeLogs{}
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{Logs: fake}))
	t.Cleanup(srv.Close)

	query := `subscription($request: LogsTailInput!) { logsTail(id: "7", request: $request) { type } }`
	resp := openSSERequest(t, srv.URL, "", fmt.Sprintf(`{"query":%q,"variables":{"request":null}}`, query))
	defer resp.Body.Close()

	got := collectSSE(t, sseEvents(t, resp))
	require.Len(t, got, 2)
	assert.Contains(t, got[0].data, `"subscriptionFailed":"open"`)
	assert.Equal(t, "complete", got[1].event)
	assert.Zero(t, fake.follow, "the resolver never ran")
}

// A request body gqlgen cannot decode has no operation context at all. The error
// presenter must answer it, and its error is a failed open.
func TestSubscriptionWithABodyItCannotDecodeEndsMarkedFailed(t *testing.T) {
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{}))
	t.Cleanup(srv.Close)

	raw := postSSE(t, srv.URL, `{"query":"subscription { clusterCollectionWatch { type } }","variables":[]}`)
	assert.Contains(t, raw, `"subscriptionFailed":"open"`)
}

// A mutation sent with the SSE header is still a mutation: gqlgen had found its
// operation before it rejected the variables.
func TestMutationRejectedOverSSEIsNotMarkedFailed(t *testing.T) {
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{}))
	t.Cleanup(srv.Close)

	raw := postSSE(t, srv.URL, `{"query":"mutation($id: ClusterID!) { clusterDelete(id: $id) }","variables":{"id":null}}`)
	assert.Contains(t, raw, "errors")
	assert.NotContains(t, raw, "subscriptionFailed")
}

// postSSE posts body as a subscription is posted and returns the whole response,
// whatever its status.
func postSSE(t *testing.T, srvURL, body string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srvURL+"/graphql", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(raw)
}

// openingLogs is a logs service whose tail is still opening when its request ends.
type openingLogs struct {
	*fakeLogs
	opening chan struct{}
}

func (f openingLogs) TailFromCursor(ctx context.Context, _ cluster.ClusterID, _ logs.TailRequest) (logs.TailResponse, error) {
	close(f.opening)
	<-ctx.Done()
	return logs.TailResponse{}, ctx.Err()
}

// A shutdown that catches a subscription while it opens is no refusal: the stream
// completes with no frame, so the webview reports no failed watch.
func TestSubscriptionCancelledWhileOpeningEndsWithNoFrame(t *testing.T) {
	streamsCtx, stop := context.WithCancel(context.Background())
	defer stop()
	fake := openingLogs{fakeLogs: &fakeLogs{}, opening: make(chan struct{})}
	srv := httptest.NewServer(graph.NewServer(streamsCtx, &graph.Resolver{Logs: fake}))
	t.Cleanup(srv.Close)

	resp := openSSESubscription(t, srv.URL, "", `subscription { logsTail(id: "7", request: {scope: `+logsScope+`, since: "2026-10-08T10:00:00Z"}) { type } }`)
	defer resp.Body.Close()
	events := sseEvents(t, resp)
	testutil.Wait(t, fake.opening, "the tail to start opening")
	stop()

	got := collectSSE(t, events)
	require.Len(t, got, 1)
	assert.Equal(t, "complete", got[0].event)
}

// The marker is for subscriptions alone: a refused mutation is an ordinary error.
func TestRefusedMutationIsNotMarkedFailed(t *testing.T) {
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{
		ClusterSvc: errClusterService{err: errors.New("cluster store unreadable")},
		Auth:       newFakeAuth(oauth.Identity{}),
	}))
	t.Cleanup(srv.Close)

	raw := postGQL(t, srv.URL, `{"query":"mutation { clusterDelete(id: \"1\") }"}`)
	assert.Contains(t, string(raw), "errors")
	assert.NotContains(t, string(raw), "subscriptionFailed")
}

// A chat watch that dies after its snapshot says so once, in a frame that carries no
// data: the client routes on the marker, and a failure frame that held data would
// fold the last frame's data twice.
func TestChatCollectionWatchReportsItsFailure(t *testing.T) {
	srv, db, _ := newChatServerOver(t)
	sent := mutate(t, srv, `mutation { chatSend(mode: Chat, clusterID: "1", sandbox: { enabled: true, capabilities: { fullNetwork: false } }, permissionMode: Manual, sandboxDefaultsRevision: 0, providerID: "fake", modelID: "fake", effort: "high",
		requestID: "`+appdb.NewID()+`", content: "hi") { chatID } }`)
	chatID := sent["chatSend"].(map[string]any)["chatID"].(string)

	// The answer settles first, so no turn is left to read the closed reader.
	transcript, messages := chatFrames(t, srv, `subscription { chatMessageCollectionWatch(chatID: "`+chatID+`") { message { seq status } } }`)
	defer transcript.Body.Close()
	awaitChatFrame(t, messages, func(f map[string]any) bool {
		msg, ok := f["message"].(map[string]any)
		return ok && msg["seq"] == float64(1) && msg["status"] == "Complete"
	})
	transcript.Body.Close()

	resp, events := chatFrames(t, srv, `subscription { chatCollectionWatch { type chat { id } } }`)
	defer resp.Body.Close()
	awaitChatFrame(t, events, func(f map[string]any) bool { return f["type"] == "Bookmark" })

	// The reader alone: closing the database closes the change hub too, which ends
	// the watch cleanly.
	require.NoError(t, db.Read.Close())
	db.Notify(appdb.KeyChats)

	var failed []sseEvent
	for _, ev := range collectSSE(t, events) {
		if strings.Contains(ev.data, `"subscriptionFailed":"stream"`) {
			failed = append(failed, ev)
		}
	}
	require.Len(t, failed, 1)
	assert.Equal(t, "next", failed[0].event)
	assert.Contains(t, failed[0].data, `"data":null`)
}

// A frame whose item went null is not sent: the stream ends with one
// errors-only frame marked as a failed stream, though the source is still
// open, and the source is torn down. The Bookmark behind it is never sent.
func TestAFrameWhoseItemWentNullEndsTheStream(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*fakeClusterService)
		query  string
	}{
		"a zero time on the item": {
			change: func(svc *fakeClusterService) { svc.clusters["1"].CreatedAt = time.Time{} },
			query:  `subscription { clusterCollectionWatch { type id cluster { id createdAt } } }`,
		},
		"an aliased watch and item": {
			change: func(svc *fakeClusterService) { svc.clusters["1"].CreatedAt = time.Time{} },
			query:  `subscription { w: clusterCollectionWatch { type id c: cluster { id made: createdAt } } }`,
		},
		"a zero time down a list of non-null items": {
			change: func(svc *fakeClusterService) {
				svc.clusters["1"].Conditions = []cluster.Condition{{Type: "Connected", Status: "True", Reason: "Probed"}}
			},
			query: `subscription { clusterCollectionWatch { type id cluster { id conditions { type transitionedAt } } } }`,
		},
		"an item selected through fragments": {
			change: func(svc *fakeClusterService) { svc.clusters["1"].CreatedAt = time.Time{} },
			query:  `subscription { clusterCollectionWatch { ...F } } fragment F on ClusterCollectionWatchFrame { type cluster { ... on Cluster { createdAt } } }`,
		},
		"a watch selected through fragments": {
			change: func(svc *fakeClusterService) { svc.clusters["1"].CreatedAt = time.Time{} },
			query:  `subscription { ...R } fragment R on Subscription { ... on Subscription { clusterCollectionWatch { type cluster { createdAt } } } }`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			url, svc := clusterServer(t, tc.change, nil)

			resp := openSSESubscription(t, url, "", tc.query)
			defer resp.Body.Close()
			got := collectSSE(t, sseEvents(t, resp))
			require.Len(t, got, 2, "one frame, then complete")
			assert.Equal(t, "complete", got[1].event)
			f := decodeFrame(t, got[0])
			assert.Nil(t, f.Data, "errors-only")
			assert.Equal(t, "stream", f.Extensions["subscriptionFailed"])
			require.NotEmpty(t, f.Errors)
			testutil.Wait(t, svc.watchEnded, "the source to be torn down")
		})
	}
}

// An error under a nullable field below the item nulls that field alone: the
// frame carries its item, and the stream goes on.
func TestAnErrorUnderANullableFieldOfTheItemKeepsTheStream(t *testing.T) {
	url, _ := clusterServer(t, func(svc *fakeClusterService) { svc.caches[0].CreatedAt = time.Time{} }, nil)

	resp := openSSESubscription(t, url, "", `subscription { clusterCollectionWatch { type cluster { id caches { createdAt } } } }`)
	defer resp.Body.Close()
	events := sseEvents(t, resp)

	f := decodeFrame(t, nextSSE(t, events))
	item := f.Data["clusterCollectionWatch"].(map[string]any)["cluster"].(map[string]any)
	assert.Equal(t, "1", item["id"])
	assert.Nil(t, item["caches"])
	require.Len(t, f.Errors, 1)
	assert.Equal(t, []any{"cluster", "caches", float64(0), "createdAt"}, f.Errors[0].Path)
	assertBookmarkNext(t, events, "clusterCollectionWatch")
}

// assertBookmarkNext asserts the watch's next frame is its Bookmark: the stream
// went on.
func assertBookmarkNext(t *testing.T, events <-chan sseEvent, watch string) {
	t.Helper()
	frame, _ := decodeFrame(t, nextSSE(t, events)).Data[watch].(map[string]any)
	assert.Equal(t, "Bookmark", frame["type"])
}

// sendThenWait sends frames, then holds the stream open until ctx ends, as a
// live watch does.
func sendThenWait[T any](ctx context.Context, frames ...T) <-chan T {
	ch := make(chan T)
	go func() {
		defer close(ch)
		for _, f := range frames {
			select {
			case ch <- f:
			case <-ctx.Done():
				return
			}
		}
		<-ctx.Done()
	}()
	return ch
}

// watchingChat serves each chat watch from its frames.
type watchingChat struct {
	chat.Service
	chats    []chat.ChatCollectionWatchFrame
	messages []chat.ChatMessageCollectionWatchFrame
	runs     []chat.ChatRunCollectionWatchFrame
}

func (c watchingChat) WatchCollection(ctx context.Context) (*chat.Stream[chat.ChatCollectionWatchFrame], error) {
	return &chat.Stream[chat.ChatCollectionWatchFrame]{Frames: sendThenWait(ctx, c.chats...)}, nil
}

func (c watchingChat) WatchMessageCollection(ctx context.Context, _ chat.ChatID) (*chat.Stream[chat.ChatMessageCollectionWatchFrame], error) {
	return &chat.Stream[chat.ChatMessageCollectionWatchFrame]{Frames: sendThenWait(ctx, c.messages...)}, nil
}

func (c watchingChat) WatchRunCollection(ctx context.Context, _ chat.ChatID) (*chat.Stream[chat.ChatRunCollectionWatchFrame], error) {
	return &chat.Stream[chat.ChatRunCollectionWatchFrame]{Frames: sendThenWait(ctx, c.runs...)}, nil
}

// watchingMonitor serves each monitor collection watch from its frames.
type watchingMonitor struct {
	errMonitor
	targets   []monitor.MonitorTargetCollectionWatchFrame
	incidents []monitor.IncidentCollectionWatchFrame
}

func (m watchingMonitor) WatchTargetCollection(ctx context.Context) (*monitor.Stream[monitor.MonitorTargetCollectionWatchFrame], error) {
	return &monitor.Stream[monitor.MonitorTargetCollectionWatchFrame]{Frames: sendThenWait(ctx, m.targets...)}, nil
}

func (m watchingMonitor) WatchIncidentCollection(ctx context.Context) (*monitor.Stream[monitor.IncidentCollectionWatchFrame], error) {
	return &monitor.Stream[monitor.IncidentCollectionWatchFrame]{Frames: sendThenWait(ctx, m.incidents...)}, nil
}

// watchingMemory serves the memory watch from its frames.
type watchingMemory struct {
	memory.Service
	frames []memory.MemoryCollectionWatchFrame
}

func (m watchingMemory) WatchCollectionByCluster(ctx context.Context, _ *apimeta.ClusterID) (*memory.Stream[memory.MemoryCollectionWatchFrame], error) {
	return &memory.Stream[memory.MemoryCollectionWatchFrame]{Frames: sendThenWait(ctx, m.frames...)}, nil
}

// failField fails one field of one type wherever it resolves.
func failField(object, field string) graphql.FieldMiddleware {
	return func(ctx context.Context, next graphql.Resolver) (any, error) {
		if fc := graphql.GetFieldContext(ctx); fc.Object == object && fc.Field.Name == field {
			return nil, errors.New("injected failure")
		}
		return next(ctx)
	}
}

// clusterServer serves a fake cluster service holding fixture "1" as change
// leaves it, with aroundFields around every field unless nil.
func clusterServer(t *testing.T, change func(*fakeClusterService), aroundFields graphql.FieldMiddleware) (string, *fakeClusterService) {
	t.Helper()
	svc := newFakeClusterService(clusterFixtures()[:1])
	svc.watchEnded = make(chan struct{})
	change(svc)
	srv := httptest.NewServer(graph.NewServerAroundFields(context.Background(), &graph.Resolver{ClusterSvc: svc, Auth: newFakeAuth(oauth.Identity{})}, aroundFields))
	t.Cleanup(srv.Close)
	return srv.URL, svc
}

// resolverServer serves r.
func resolverServer(t *testing.T, r *graph.Resolver) string {
	t.Helper()
	srv := httptest.NewServer(graph.NewServer(context.Background(), r))
	t.Cleanup(srv.Close)
	return srv.URL
}

// No collection watch sends an Added whose item went null, however its item
// fails: the stream ends with one errors-only frame marked as a failed stream.
// A case per watch, so a new watch needs one.
func TestACollectionWatchEndsOnAFrameWhoseItemWentNull(t *testing.T) {
	added := apimeta.CollectionWatchFrameAdded
	cases := map[string]struct {
		server func(t *testing.T) string
		query  string
	}{
		"clusterCollectionWatch": {
			server: func(t *testing.T) string {
				url, _ := clusterServer(t, func(svc *fakeClusterService) { svc.clusters["1"].CreatedAt = time.Time{} }, nil)
				return url
			},
			query: `subscription { clusterCollectionWatch { type id cluster { id createdAt } } }`,
		},
		"clusterCacheCollectionWatch": {
			server: func(t *testing.T) string {
				url, _ := clusterServer(t, func(svc *fakeClusterService) { svc.caches[0].CreatedAt = time.Time{} }, nil)
				return url
			},
			query: `subscription { clusterCacheCollectionWatch { type id cache { id createdAt } } }`,
		},
		"clusterCachedKindCollectionWatch": {
			server: func(t *testing.T) string {
				url, _ := clusterServer(t, func(svc *fakeClusterService) { svc.cachedKinds[0].CreatedAt = time.Time{} }, nil)
				return url
			},
			query: `subscription { clusterCachedKindCollectionWatch(cacheID: "101") { type id kind { id createdAt } } }`,
		},
		"clusterCachedDataKindCollectionWatch": {
			server: func(t *testing.T) string {
				url, _ := clusterServer(t, func(svc *fakeClusterService) {
					svc.kinds = map[cluster.ClusterID][]cluster.ClusterCachedDataKind{"1": {{APIVersion: "apps/v1", Kind: "Deployment", Resource: "deployments"}}}
				}, failField("ClusterCachedDataKind", "resource"))
				return url
			},
			query: `subscription { clusterCachedDataKindCollectionWatch(id: "1", cacheID: "101") { type id kind { resource } } }`,
		},
		"clusterCachedDataEventCollectionWatch": {
			server: func(t *testing.T) string {
				url, _ := clusterServer(t, func(svc *fakeClusterService) {
					svc.dataEvents = map[cluster.ClusterID][]cluster.ClusterCachedDataEvent{"1": {{UID: "e1"}}}
				}, failField("ClusterCachedDataEvent", "uid"))
				return url
			},
			query: `subscription { clusterCachedDataEventCollectionWatch(id: "1", cacheID: "101") { type id event { uid } } }`,
		},
		"clusterCachedDataObjectCollectionWatch": {
			server: func(t *testing.T) string {
				url, _ := clusterServer(t, func(svc *fakeClusterService) {
					svc.dataObjects = map[cluster.ClusterID][]cluster.ClusterCachedDataObject{"1": {{UID: "o1"}}}
				}, failField("ClusterCachedDataObject", "uid"))
				return url
			},
			query: `subscription { clusterCachedDataObjectCollectionWatch(id: "1", cacheID: "101", apiVersion: "apps/v1", resource: "deployments") { type id object { uid } } }`,
		},
		"chatCollectionWatch": {
			server: func(t *testing.T) string {
				return resolverServer(t, &graph.Resolver{ChatSvc: watchingChat{chats: []chat.ChatCollectionWatchFrame{{Type: added, Chat: &chat.Chat{ID: "c1"}}}}})
			},
			query: `subscription { chatCollectionWatch { type id chat { id createdAt } } }`,
		},
		"chatMessageCollectionWatch": {
			server: func(t *testing.T) string {
				return resolverServer(t, &graph.Resolver{ChatSvc: watchingChat{messages: []chat.ChatMessageCollectionWatchFrame{{Type: added, Message: &chat.ChatMessage{ID: "m1"}}}}})
			},
			query: `subscription { chatMessageCollectionWatch(chatID: "c1") { type id message { id createdAt } } }`,
		},
		"chatRunCollectionWatch": {
			server: func(t *testing.T) string {
				return resolverServer(t, &graph.Resolver{ChatSvc: watchingChat{runs: []chat.ChatRunCollectionWatchFrame{{Type: added, Run: &chat.ChatRun{ID: "r1", Status: chat.RunQueued}}}}})
			},
			query: `subscription { chatRunCollectionWatch(chatID: "c1") { type id run { id createdAt } } }`,
		},
		"monitorTargetCollectionWatch": {
			server: func(t *testing.T) string {
				return resolverServer(t, &graph.Resolver{Monitor: watchingMonitor{targets: []monitor.MonitorTargetCollectionWatchFrame{
					{Type: added, Target: &monitor.MonitorTarget{ID: "t1", Integration: "other"}},
				}}})
			},
			query: `subscription { monitorTargetCollectionWatch { type id target { id integration } } }`,
		},
		"incidentCollectionWatch": {
			server: func(t *testing.T) string {
				return resolverServer(t, &graph.Resolver{Monitor: watchingMonitor{incidents: []monitor.IncidentCollectionWatchFrame{
					{Type: added, Incident: &monitor.Incident{ID: "i1"}},
				}}})
			},
			query: `subscription { incidentCollectionWatch { type id incident { id firstSeenAt } } }`,
		},
		"memoryCollectionWatch": {
			server: func(t *testing.T) string {
				return resolverServer(t, &graph.Resolver{MemorySvc: watchingMemory{frames: []memory.MemoryCollectionWatchFrame{
					{Type: added, Memory: &memory.Memory{ID: "m1"}},
				}}})
			},
			query: `subscription { memoryCollectionWatch(clusterID: "1") { type id memory { id updatedAt } } }`,
		},
		"logsStreamCollectionWatch": {
			server: func(t *testing.T) string {
				fake := &fakeLogs{streams: []logs.StreamCollectionWatchFrame{{Type: added, Stream: &logs.ScopeStream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}}}}
				srv := httptest.NewServer(graph.NewServerAroundFields(context.Background(), &graph.Resolver{Logs: fake}, failField("LogsScopeStream", "namespace")))
				t.Cleanup(srv.Close)
				return srv.URL
			},
			query: `subscription { logsStreamCollectionWatch(id: "7", scope: ` + logsScope + `) { type id stream { namespace } } }`,
		},
		"notificationCollectionWatch": {
			server: func(t *testing.T) string {
				srv, db, _ := newNotificationServer(t)
				_, err := db.Write.Exec(`UPDATE notifications SET occurred_at = ? WHERE id = 'n-i1'`, time.Time{}.UnixMilli())
				require.NoError(t, err)
				return srv.URL
			},
			query: `subscription { notificationCollectionWatch { type id notification { id occurredAt } } }`,
		},
	}
	assert.ElementsMatch(t, graph.CollectionWatchFields(), slices.Collect(maps.Keys(cases)), "a case per collection watch")

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resp := openSSESubscription(t, tc.server(t), "", tc.query)
			defer resp.Body.Close()

			got := collectSSE(t, sseEvents(t, resp))
			require.NotEmpty(t, got)
			assert.Equal(t, "complete", got[len(got)-1].event)
			data := got[:len(got)-1]
			require.NotEmpty(t, data)
			for _, ev := range data[:len(data)-1] {
				f := decodeFrame(t, ev)
				frame, _ := f.Data[name].(map[string]any)
				assert.False(t, frame["id"] != nil && frame[itemKey(frame)] == nil, "a frame with an id and a null item: %s", ev.data)
			}
			last := decodeFrame(t, data[len(data)-1])
			assert.Nil(t, last.Data, "errors-only")
			assert.NotEmpty(t, last.Errors)
			assert.Equal(t, "stream", last.Extensions["subscriptionFailed"])
		})
	}
}

// itemKey is a frame's item field: every key but type, id and cacheID.
func itemKey(frame map[string]any) string {
	for k := range frame {
		if k != "type" && k != "id" && k != "cacheID" {
			return k
		}
	}
	return ""
}

// A notification whose destination has no union member arrives whole but for a
// null destination and its error, and the stream goes on.
func TestANotificationWithAnUnknownDestinationKeepsTheStream(t *testing.T) {
	srv, db, _ := newNotificationServer(t)
	_, err := db.Write.Exec(`UPDATE notifications SET destination_json = '{"type":"elsewhere"}' WHERE id = 'n-i1'`)
	require.NoError(t, err)

	resp := openSSESubscription(t, srv.URL, "", `subscription { notificationCollectionWatch { type id notification { id destination { __typename } } } }`)
	defer resp.Body.Close()
	events := sseEvents(t, resp)

	var bad gqlFrame
	for range 2 {
		f := decodeFrame(t, nextSSE(t, events))
		if len(f.Errors) > 0 {
			bad = f
		}
	}
	require.Len(t, bad.Errors, 1)
	n := bad.Data["notificationCollectionWatch"].(map[string]any)["notification"].(map[string]any)
	assert.Equal(t, "n-i1", n["id"])
	assert.Nil(t, n["destination"])
	assert.NotContains(t, bad.Extensions, "subscriptionFailed")
	assertBookmarkNext(t, events, "notificationCollectionWatch")
}

// Only a collection watch's frame is guarded: a state watch's frame with a
// field error is sent as it is.
func TestAStateWatchFrameWithAFieldErrorIsSentAsItIs(t *testing.T) {
	url, _ := clusterServer(t, func(*fakeClusterService) {}, failField("ClusterCacheStats", "bytes"))

	resp := openSSESubscription(t, url, "", `subscription { clusterCacheStatsStateWatch(id: "1", cacheID: "101") { exists bytes } }`)
	defer resp.Body.Close()
	f := decodeFrame(t, nextSSE(t, sseEvents(t, resp)))
	require.Len(t, f.Errors, 1)
	assert.Contains(t, f.Errors[0].Message, "injected failure")
	assert.NotContains(t, f.Extensions, "subscriptionFailed")
}

// An error on a frame's own field, beside the item, nulls that field alone.
func TestAnErrorBesideTheItemKeepsTheStream(t *testing.T) {
	url, _ := clusterServer(t, func(*fakeClusterService) {}, failField("ClusterCollectionWatchFrame", "id"))

	resp := openSSESubscription(t, url, "", `subscription { clusterCollectionWatch { type id cluster { id } } }`)
	defer resp.Body.Close()
	events := sseEvents(t, resp)
	f := decodeFrame(t, nextSSE(t, events))
	require.Len(t, f.Errors, 1)
	frame := f.Data["clusterCollectionWatch"].(map[string]any)
	assert.Nil(t, frame["id"])
	assert.NotNil(t, frame["cluster"])
	assertBookmarkNext(t, events, "clusterCollectionWatch")
}

// nestedListWatches are the collection watches whose item carries a list read
// on selection, each with every such list selected.
var nestedListWatches = []struct {
	watch, query, item string
	lists              []string
}{
	{"clusterCollectionWatch", `subscription { clusterCollectionWatch { type cluster { id caches { id } events { id } } } }`, "cluster", []string{"caches", "events"}},
	{"clusterCacheCollectionWatch", `subscription { clusterCacheCollectionWatch { type cache { id kinds { resource } cachedKinds { id } events { id } } } }`, "cache", []string{"kinds", "cachedKinds", "events"}},
	{"clusterCachedKindCollectionWatch", `subscription { clusterCachedKindCollectionWatch(cacheID: "101") { type kind { id events { id } } } }`, "kind", []string{"events"}},
}

// A list read under an item that fails nulls that list alone: the frame carries
// its item and the error, and the stream goes on.
func TestAFailedListReadUnderAnItemNullsTheListAlone(t *testing.T) {
	for _, tc := range nestedListWatches {
		t.Run(tc.watch, func(t *testing.T) {
			url, _ := clusterServer(t, func(svc *fakeClusterService) { svc.nestedErr = errors.New("beehive read failed") }, nil)

			resp := openSSESubscription(t, url, "", tc.query)
			defer resp.Body.Close()
			events := sseEvents(t, resp)

			f := decodeFrame(t, nextSSE(t, events))
			item, ok := f.Data[tc.watch].(map[string]any)[tc.item].(map[string]any)
			require.True(t, ok, "the item is served")
			for _, list := range tc.lists {
				assert.Contains(t, item, list)
				assert.Nil(t, item[list], list)
			}
			require.Len(t, f.Errors, len(tc.lists))
			assert.Contains(t, f.Errors[0].Message, "beehive read failed")
			assert.NotContains(t, f.Extensions, "subscriptionFailed")
			assertBookmarkNext(t, events, tc.watch)
		})
	}
}

// A list read under an item that finds nothing answers [], never null.
func TestAnEmptyListReadUnderAnItemAnswersAnEmptyList(t *testing.T) {
	for _, tc := range nestedListWatches {
		t.Run(tc.watch, func(t *testing.T) {
			url, _ := clusterServer(t, func(svc *fakeClusterService) {
				if tc.item == "cluster" {
					svc.caches = nil
				} else {
					svc.cachedKinds = []cluster.ClusterCachedKind{{ID: fixtureKindID("1"), Owner: cluster.ObjectRef{ID: fixtureCacheID("1"), Kind: "ClusterCache"}}}
				}
			}, nil)

			resp := openSSESubscription(t, url, "", tc.query)
			defer resp.Body.Close()
			f := decodeFrame(t, nextSSE(t, sseEvents(t, resp)))
			require.Empty(t, f.Errors)
			item := f.Data[tc.watch].(map[string]any)[tc.item].(map[string]any)
			for _, list := range tc.lists {
				if tc.item == "cache" && list == "cachedKinds" {
					continue // the fixture's one kind, so the cached kind watch has an item
				}
				assert.Equal(t, []any{}, item[list], list)
			}
		})
	}
}

// The complement: a healthy watch's frames stay clean, so a consumer treating any
// `errors` key as a dead watch can't be tripped by ordinary traffic.
func TestHealthySubscriptionFramesCarryNoError(t *testing.T) {
	srv := newTestServer(t, clusterFixtures())

	resp := openSSESubscription(t, srv.URL, "", clustersWatchQuery)
	defer resp.Body.Close()

	events := sseEvents(t, resp)
	// One frame per fixture cluster; a healthy watch then holds the stream open, so
	// read exactly that many rather than draining to a close that never comes.
	for range clusterFixtures() {
		assert.NotContains(t, nextSSE(t, events).data, "errors")
	}
}

// The extension names itself for gqlgen's registry; the name is part of the
// server wiring, not decoration.
func TestSubscriptionFailureExtensionName(t *testing.T) {
	if got := (graph.SubscriptionFailureExtension{}).ExtensionName(); got != "SubscriptionFailure" {
		t.Errorf("ExtensionName() = %q, want %q", got, "SubscriptionFailure")
	}
}

// A response reaching the interceptor without the operation context it installs
// falls straight through. Nothing in production skips InterceptOperation, so
// this is the arm that keeps a misconfigured server serving rather than panicking.
func TestSubscriptionFailureInterceptResponseIgnoresAnUninstrumentedContext(t *testing.T) {
	got := (graph.SubscriptionFailureExtension{}).InterceptResponse(
		context.Background(),
		func(context.Context) *graphql.Response { return nil },
	)
	if got != nil {
		t.Errorf("InterceptResponse = %+v, want nil", got)
	}
}
