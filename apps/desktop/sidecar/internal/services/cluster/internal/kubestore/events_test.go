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

package kubestore

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
)

func TestExtractEventReadsTheCoreSpelling(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"uid": "ev-1", "name": "api-0.1879c2a4f3e1b2d0"},
		"involvedObject": map[string]any{"uid": "pod-1", "kind": "Pod", "namespace": "prod", "name": "api-0"},
		"type":           "Warning", "reason": "BackOff", "message": "restarting",
		"count":          int64(3),
		"firstTimestamp": "2026-08-01T00:00:00Z",
		"lastTimestamp":  "2026-08-01T00:05:00Z",
	})

	row, err := extractEvent(u, nil)

	require.NoError(t, err)
	assert.Equal(t, "ev-1", row.UID)
	assert.Equal(t, "api-0.1879c2a4f3e1b2d0", row.Name)
	assert.Equal(t, "pod-1", row.InvolvedUID)
	assert.Equal(t, "Pod", row.InvolvedKind)
	assert.Equal(t, "prod", row.InvolvedNS)
	assert.Equal(t, "api-0", row.InvolvedName)
	assert.Equal(t, "Warning", row.Type)
	assert.Equal(t, "restarting", row.Message)
	assert.Equal(t, 3, row.Count)
	assert.Equal(t, time.Date(2026, 8, 1, 0, 5, 0, 0, time.UTC).UnixMilli(), row.LastSeen)
}

// The events.k8s.io spelling of the same data: `regarding`, `note`, `series.count`.
func TestExtractEventReadsTheNewSpelling(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "events.k8s.io/v1", "kind": "Event",
		"metadata":  map[string]any{"uid": "ev-2"},
		"regarding": map[string]any{"uid": "pod-2", "kind": "Pod", "name": "api-1"},
		"note":      "pulled image",
		"series":    map[string]any{"count": int64(5), "lastObservedTime": "2026-08-01T00:09:00Z"},
	})

	row, err := extractEvent(u, nil)

	require.NoError(t, err)
	assert.Equal(t, "pod-2", row.InvolvedUID)
	assert.Equal(t, "pulled image", row.Message)
	assert.Equal(t, 5, row.Count)
	assert.Equal(t, time.Date(2026, 8, 1, 0, 9, 0, 0, time.UTC).UnixMilli(), row.LastSeen)
}

// Which field group is present decides the spelling, never the UID: involvedObject.uid
// is optional, so a missing one must not be read as the `regarding` shape.
func TestExtractEventPrefersTheGroupThatIsPresent(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"uid": "ev-3"},
		"involvedObject": map[string]any{"kind": "Pod", "name": "api-2"},
		"regarding":      map[string]any{"uid": "wrong", "name": "wrong"},
	})

	row, err := extractEvent(u, nil)

	require.NoError(t, err)
	assert.Empty(t, row.InvolvedUID)
	assert.Equal(t, "api-2", row.InvolvedName)
}

// The first spelling PRESENT wins, so a genuine 0 is not read as absent.
func TestExtractEventKeepsAnExplicitZeroCount(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"uid": "ev-4"},
		"count":    int64(0),
		"series":   map[string]any{"count": int64(9)},
	})

	row, err := extractEvent(u, nil)

	require.NoError(t, err)
	assert.Equal(t, 0, row.Count)
}

// An event carrying no time at all still needs a count; nothing else defaults it.
func TestExtractEventDefaultsTheCountToOne(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"uid": "ev-5"},
	})

	row, err := extractEvent(u, nil)

	require.NoError(t, err)
	assert.Equal(t, 1, row.Count)
}

// Advancing past an unparseable — not merely absent — time is load-bearing: a
// malformed series.lastObservedTime would otherwise store a null last_seen and sort
// the cluster's newest event below every timestamped row.
func TestExtractEventSkipsAnUnparseableTime(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":  map[string]any{"uid": "ev-6"},
		"series":    map[string]any{"lastObservedTime": "not-a-time"},
		"eventTime": "2026-08-01T01:00:00Z",
	})

	row, err := extractEvent(u, nil)

	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 8, 1, 1, 0, 0, 0, time.UTC).UnixMilli(), row.LastSeen)
	// first_seen falls back to last_seen rather than reading as 1970.
	assert.Equal(t, row.LastSeen, row.FirstSeen)
}

func TestExtractEventRefusesAnEventWithNoUID(t *testing.T) {
	t.Parallel()

	_, err := extractEvent(obj(map[string]any{"apiVersion": "v1", "kind": "Event"}), nil)

	assert.Error(t, err)
}

// An event's body is stored like any other: server noise stripped. Events are the
// highest-volume table, so managedFields kept there is the most bytes nothing reads —
// and a body shaped unlike every other kind's is one a reader has to special-case.
func TestExtractEventStripsServerNoise(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{
			"uid": "ev-1", "name": "api-0.17f",
			"managedFields": []any{map[string]any{"manager": "kube-controller-manager"}},
			"annotations": map[string]any{
				"kubectl.kubernetes.io/last-applied-configuration": "{}",
			},
		},
		"involvedObject": map[string]any{"kind": "Pod", "name": "api-0"},
		"reason":         "BackOff",
	})

	row, err := extractEvent(u, nil)

	require.NoError(t, err)
	var stored map[string]any
	require.NoError(t, json.Unmarshal(row.RawJSON, &stored))
	meta := stored["metadata"].(map[string]any)
	assert.NotContains(t, meta, "managedFields")
	assert.NotContains(t, meta, "annotations")
}

// Redaction reads the body's own identity, so a body on the event path that names redacted
// fields is fingerprinted under the install's key, as on the object path.
func TestAnEventPathBodyThatNamesRedactedFieldsIsFingerprinted(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"uid": "ev-1"},
		"data":     map[string]any{"password": "aHVudGVyMg=="},
	})

	row, err := extractEvent(u, NewFingerprinter(testKey()))

	require.NoError(t, err)
	assert.Contains(t, string(row.RawJSON), `"password":"[redacted-70dc2fc656fc]"`)
	assert.NotContains(t, string(row.RawJSON), "aHVudGVyMg==")
}

// A nil body would panic on the projection, taking the worker's goroutine with it.
func TestExtractEventRefusesAnEmptyBody(t *testing.T) {
	t.Parallel()

	_, err := extractEvent(nil, nil)

	assert.ErrorIs(t, err, errUnprojectable)
}

// An event carrying a value JSON cannot represent is skipped like any other unprojectable
// body — events are the highest-volume stream, and one bad body must not stop the rest.
func TestExtractEventRefusesABodyThatWillNotMarshal(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"uid": "ev-1"},
		"count":    math.NaN(),
	})

	_, err := extractEvent(u, nil)

	assert.ErrorIs(t, err, errUnprojectable)
}

// An event with no times stores NULL rather than the epoch, so "never seen" is absence
// and not a 1970 instant sorting to the bottom of every window.
func TestAnEventWithNoTimesStoresNull(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"uid": "ev-1"},
		"involvedObject": map[string]any{"uid": "pod-1"},
		"reason":         "BackOff",
	})

	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, u))

	assert.Equal(t, 1, countRows(t, s,
		`SELECT COUNT(*) FROM events WHERE first_seen IS NULL AND last_seen IS NULL`))
}

// eventSeq is one event's stamp, and 0 when the row is gone.
func eventSeq(t *testing.T, s *Store, uid string) int64 {
	t.Helper()
	return int64(countRows(t, s, `SELECT COALESCE(MAX(write_seq), 0) FROM events WHERE uid = ?`, uid))
}

// firing re-fires an event: same uid, a higher count, and the resourceVersion the server
// moves along with it.
func firing(uid, rv string, count int64) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"uid": uid, "resourceVersion": rv},
		"involvedObject": map[string]any{"uid": "pod-1", "kind": "Pod", "name": "api-0"},
		"reason":         "BackOff", "message": "restarting", "count": count,
		"lastTimestamp": "2026-08-01T00:05:00Z",
	})
}

// Events carry the same "did it change" fact as objects, so the stamp answers the same
// question on both tables: an event that re-fires moves it, a re-observed one does not.
func TestAReFiringEventMovesItsStamp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)

	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, firing("ev-1", "10", 1)))
	first := eventSeq(t, s, "ev-1")
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Modified, firing("ev-1", "10", 1)))
	same := eventSeq(t, s, "ev-1")
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Modified, firing("ev-1", "11", 2)))
	moved := eventSeq(t, s, "ev-1")

	assert.Positive(t, first)
	assert.Equal(t, first, same)
	assert.Greater(t, moved, first, "a count bump moves the resourceVersion with it")
}

// As on objects: an empty resourceVersion is equal to itself forever, so reading it as
// "unchanged" would pin the row at the position of its first write.
func TestAnEventWithNoResourceVersionIsAlwaysAChange(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)

	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, firing("ev-1", "", 1)))
	first := eventSeq(t, s, "ev-1")
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Modified, firing("ev-1", "", 2)))

	assert.Greater(t, eventSeq(t, s, "ev-1"), first)
}

func TestExtractEventReadsTheResourceVersion(t *testing.T) {
	t.Parallel()

	row, err := extractEvent(firing("ev-1", "10", 1), nil)

	require.NoError(t, err)
	assert.Equal(t, "10", row.ResourceVersion)
}

// Core and events.k8s.io Events spell the source differently; the first spelling present
// wins.
func TestExtractEventReadsEachSpellingOfTheSource(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		fields    map[string]any
		component string
		instance  string
	}{
		{"reportingController", map[string]any{"reportingController": "kubelet", "reportingInstance": "node-1"}, "kubelet", "node-1"},
		{"reportingComponent", map[string]any{"reportingComponent": "kubelet"}, "kubelet", ""},
		{"source", map[string]any{"source": map[string]any{"component": "kubelet", "host": "node-1"}}, "kubelet", "node-1"},
		{"deprecatedSource", map[string]any{"deprecatedSource": map[string]any{"component": "kubelet", "host": "node-1"}}, "kubelet", "node-1"},
		{"a controller's instance identity", map[string]any{
			"reportingController": "deployment-controller", "reportingInstance": "kube-controller-manager-cp-1",
		}, "deployment-controller", "kube-controller-manager-cp-1"},
		{"the first spelling wins", map[string]any{
			"reportingController": "kubelet", "reportingInstance": "node-1",
			"source": map[string]any{"component": "scheduler", "host": "node-2"},
		}, "kubelet", "node-1"},
		{"none", map[string]any{}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			row, err := extractEvent(bodyOf("v1", "Event", tc.fields), nil)

			require.NoError(t, err)
			assert.Equal(t, tc.component, row.ReportingController)
			assert.Equal(t, tc.instance, row.ReportingInstance)
		})
	}
}

// The name and source are columns, so the events reads serve them without loading a body.
func TestAnEventsNameAndSourceAreStoredAndRead(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"uid": "ev-1", "name": "api-0.1879c2a4f3e1b2d0"},
		"source":   map[string]any{"component": "kubelet", "host": "kind-worker2"},
	})))

	snapshot, _, err := s.EventsWithCursor(ctx)
	require.NoError(t, err)
	changes, err := s.EventChanges(ctx, 0)
	require.NoError(t, err)

	for _, rows := range [][]EventRow{snapshot, changes.Written} {
		require.Len(t, rows, 1)
		assert.Equal(t, "api-0.1879c2a4f3e1b2d0", rows[0].Name)
		assert.Equal(t, "kubelet", rows[0].ReportingController)
		assert.Equal(t, "kind-worker2", rows[0].ReportingInstance)
	}
}

// warning is an event with every column the events table reads from a body.
func warning(uid string) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"uid": uid, "name": "api-0.1879c2a4f3e1b2d0", "resourceVersion": "10"},
		"involvedObject": map[string]any{"uid": "pod-1", "kind": "Pod", "namespace": "prod", "name": "api-0"},
		"type":           "Warning", "reason": "BackOff", "message": "restarting",
		"count":          int64(3),
		"firstTimestamp": "2026-08-01T00:00:00Z",
		"lastTimestamp":  "2026-08-01T00:05:00Z",
		"source":         map[string]any{"component": "kubelet", "host": "node-1"},
	})
}

// eventColumnsOf is an event's columns as its row in table holds them, the ones a
// deleted_events row copies.
func eventColumnsOf(t *testing.T, s *Store, table, uid string) [][]any {
	t.Helper()
	return rowsOf(t, s, `
		SELECT id, uid, name, involved_uid, involved_kind, involved_ns, involved_name, type, reason,
		       message, first_seen, last_seen, count, reporting_controller, reporting_instance
		FROM `+table+` WHERE uid = ?`, uid)
}

// deletedEventStamp is the seq and at a deleted_events row holds.
func deletedEventStamp(t *testing.T, s *Store, uid string) (seq, at int64) {
	t.Helper()
	rows := rowsOf(t, s, `SELECT seq, at FROM deleted_events WHERE uid = ?`, uid)
	require.Len(t, rows, 1)
	return rows[0][0].(int64), rows[0][1].(int64)
}

func TestAWatchDeleteKeepsTheEvent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	openFileOf(t, s).now = func() int64 { return 5000 }
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, warning("ev-1")))
	live := eventColumnsOf(t, s, "events", "ev-1")

	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, warning("ev-1")))

	assert.Empty(t, eventColumnsOf(t, s, "events", "ev-1"))
	assert.Equal(t, live, eventColumnsOf(t, s, "deleted_events", "ev-1"))
	entries := loggedDeletes(t, s)
	require.Len(t, entries, 1)
	seq, at := deletedEventStamp(t, s, "ev-1")
	assert.Equal(t, entries[0].Seq, seq, "the delete's own position")
	assert.Equal(t, int64(5000), at, "the clock as read")
}

func TestAWatchDeleteOfAnEventTheCacheDoesNotHoldKeepsNothing(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	require.NoError(t, s.ApplyChange(context.Background(), eventsKind, watch.Deleted, warning("ev-gone")))

	assert.Zero(t, countRows(t, s, `SELECT count(*) FROM deleted_events`))
}

func TestARelistPruneKeepsEachEventItRemoves(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	relist(t, s, eventsKind, warning("ev-1"), firing("ev-2", "11", 1), firing("ev-3", "12", 1))
	live := eventColumnsOf(t, s, "events", "ev-1")

	relist(t, s, eventsKind, firing("ev-3", "12", 1))

	assert.Equal(t, live, eventColumnsOf(t, s, "deleted_events", "ev-1"))
	assert.Equal(t, [][]any{{"ev-1"}, {"ev-2"}}, rowsOf(t, s, `SELECT uid FROM deleted_events ORDER BY uid`))
	entries := loggedDeletes(t, s)
	require.Len(t, entries, 2)
	for _, uid := range []string{"ev-1", "ev-2"} {
		seq, _ := deletedEventStamp(t, s, uid)
		assert.Equal(t, entries[0].Seq, seq, "%s at the prune's position", uid)
	}
}

// searchEvents is the ids events_fts matches for query, in order, as KubeQuery reads them.
func searchEvents(t *testing.T, s *Store, query string) [][]any {
	t.Helper()
	res, err := s.Query(context.Background(), `SELECT rowid FROM events_fts(?) ORDER BY rowid`, 10, 1<<20, query)
	require.NoError(t, err)
	return res.Rows
}

// requireSearchIndexIntact fails unless events_fts holds exactly what its content says.
func requireSearchIndexIntact(t *testing.T, s *Store) {
	t.Helper()
	_, err := db(t, s).ExecContext(context.Background(),
		`INSERT INTO events_fts(events_fts, rank) VALUES ('integrity-check', 1)`)
	require.NoError(t, err)
}

// eventID is the id an event's row in table holds.
func eventID(t *testing.T, s *Store, table, uid string) int64 {
	t.Helper()
	rows := rowsOf(t, s, `SELECT id FROM `+table+` WHERE uid = ?`, uid)
	require.Len(t, rows, 1)
	return rows[0][0].(int64)
}

// The entry an event's write put in events_fts stays as it was: the delete keeps the row it
// indexes, under the same id.
func TestADeletedEventIsStillSearchable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, warning("ev-1")))
	id := eventID(t, s, "events", "ev-1")
	index := rowsOf(t, s, `SELECT id, block FROM events_fts_data ORDER BY id`)

	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, warning("ev-1")))

	assert.Equal(t, index, rowsOf(t, s, `SELECT id, block FROM events_fts_data ORDER BY id`),
		"the delete wrote nothing to the index")
	assert.Equal(t, [][]any{{id}}, searchEvents(t, s, "restarting"))
	requireSearchIndexIntact(t, s)
}

// A deleted event keeps its id, so a new event must never be given it: SQLite would otherwise
// give the next insert the id of the newest row once that row is gone.
func TestAnEventWrittenAfterTheNewestWasDeletedGetsANewID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, firing("ev-1", "10", 1)))
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, firing("ev-2", "11", 1)))
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, firing("ev-2", "11", 1)))

	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, firing("ev-3", "12", 1)))

	assert.NotEqual(t, eventID(t, s, "deleted_events", "ev-2"), eventID(t, s, "events", "ev-3"))
	requireSearchIndexIntact(t, s)
}

// saying is warning(uid) with message as its message.
func saying(uid, message string) *unstructured.Unstructured {
	u := warning(uid)
	u.Object["message"] = message
	return u
}

// A relist that could not read an event prunes it while the cluster still has it. Its next write
// makes it live again, as a new row, and search finds only what it says now.
func TestAnEventThatComesBackIsLiveAgain(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	relist(t, s, eventsKind, saying("ev-1", "pulling oldimage"))
	relist(t, s, eventsKind)
	gone := eventID(t, s, "deleted_events", "ev-1")

	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Added, saying("ev-1", "pulling newimage")))

	assert.Zero(t, countRows(t, s, `SELECT count(*) FROM deleted_events`))
	assert.Equal(t, 1, countRows(t, s, `SELECT count(*) FROM events WHERE uid = 'ev-1'`))
	live := eventID(t, s, "events", "ev-1")
	assert.Greater(t, live, gone)
	for term, want := range map[string][][]any{"oldimage": nil, "newimage": {{live}}, "pulling": {{live}}} {
		assert.Equal(t, want, searchEvents(t, s, term), term)
	}
	requireSearchIndexIntact(t, s)
}

// eventUIDs is every uid events and deleted_events hold, each table's in order.
func eventUIDs(t *testing.T, s *Store) [][]any {
	t.Helper()
	return rowsOf(t, s, `
		SELECT 'events', uid FROM events
		UNION ALL SELECT 'deleted_events', uid FROM deleted_events
		ORDER BY 1 DESC, 2`)
}

// Clearing is not a deletion in the cluster, so a cleared Event sync keeps nothing, and leaves
// nothing in the index.
func TestClearingTheEventsKindTakesTheDeletedEvents(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	applyAll(t, s, eventsKind, warning("ev-1"), warning("ev-2"))
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, warning("ev-2")))

	require.NoError(t, s.ClearKind(ctx, eventsKind))

	assert.Equal(t, [][]any{}, eventUIDs(t, s))
	assert.Empty(t, searchEvents(t, s, "restarting"))
	requireSearchIndexIntact(t, s)
}

// The events about a kind's objects are the Event sync's, live or deleted.
func TestClearingAnotherKindLeavesTheEventsAboutItsObjects(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	applyAll(t, s, podKind, pod("pod-1", "api-0", "1"))
	applyAll(t, s, eventsKind, warning("ev-1"), warning("ev-2"))
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, warning("ev-2")))

	require.NoError(t, s.ClearKind(ctx, podKind))

	assert.Equal(t, [][]any{{"events", "ev-1"}, {"deleted_events", "ev-2"}}, eventUIDs(t, s))
}

// eventRowUIDs is the uids of rows, in order.
func eventRowUIDs(rows []EventRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.UID)
	}
	return out
}

// The dashboard shows what the cluster has now, so a kept event is in no read of the live ones.
func TestTheLiveReadsSkipADeletedEvent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	eventRow := KindRow{APIVersion: "v1", Kind: "Event", Resource: "events", Scope: ScopeNamespaced}
	require.NoError(t, s.SyncKinds(ctx, []KindRow{eventRow}, true, 7))
	applyAll(t, s, eventsKind, warning("ev-1"), warning("ev-2"))

	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, warning("ev-2")))

	snapshot, _, err := s.EventsWithCursor(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-1"}, eventRowUIDs(snapshot))
	changes, err := s.EventChanges(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-1"}, eventRowUIDs(changes.Written))
	assert.Equal(t, []string{"ev-2"}, changes.Deleted)
	kinds, err := s.KindsIn(ctx, "prod")
	require.NoError(t, err)
	eventRow.Count = 1
	assert.Equal(t, []KindRow{eventRow}, kinds)
	assert.Equal(t, 1, countRows(t, s, `SELECT count FROM kind_counts WHERE api_version = 'v1' AND kind = 'Event'`))
}

// A deleted event is kept by its own limits alone: its object's delete, revival and trim leave
// the events about it, live and deleted.
func TestTheEventsAboutAnObjectOutliveItsDeletedRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	applyAll(t, s, podKind, pod("pod-1", "api-0", "1"))
	applyAll(t, s, eventsKind, warning("ev-1"), warning("ev-2"))
	require.NoError(t, s.ApplyChange(ctx, eventsKind, watch.Deleted, warning("ev-2")))
	want := eventUIDs(t, s)

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, pod("pod-1", "api-0", "2")))
	assert.Equal(t, want, eventUIDs(t, s), "after the delete")

	applyAll(t, s, podKind, pod("pod-1", "api-0", "3"))
	assert.Equal(t, want, eventUIDs(t, s), "after the revival")

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, pod("pod-1", "api-0", "4")))
	_, err := db(t, s).ExecContext(ctx, `UPDATE deleted_objects SET at = 0`)
	require.NoError(t, err)
	trimDeletedObjects(ctx, openFileOf(t, s), Retention{HistoryTTL: time.Hour}, 2)
	require.Nil(t, deletedObject(t, s, "pod-1"))
	assert.Equal(t, want, eventUIDs(t, s), "after the trim")
}
