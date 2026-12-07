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
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The events table's write path. Events are their own table because they carry columns
// no object has (first_seen_at, last_seen_at, count) and are read by a different query —
// newest-first across the cache, not a kind's contents.

// eventRow is one row of the events table, flattened from an Event body.
type eventRow struct {
	UID  string
	Name string
	// ResourceVersion is the event's own, and the fact the stamp moves on.
	ResourceVersion     string
	InvolvedUID         string
	InvolvedAPIGroup    *string
	InvolvedKind        string
	InvolvedNamespace   string
	InvolvedName        string
	Type                string
	Reason              string
	Message             string
	FirstSeenAt         int64
	LastSeenAt          int64
	Count               int
	ReportingController string
	ReportingInstance   string
	RawJSON             []byte
}

// extractEvent flattens an Event body into the events columns, normalising both the
// core/v1 and events.k8s.io/v1 spellings of the same data into one row shape. A body
// whose own identity names redacted fields is fingerprinted as an object's would be.
func extractEvent(u *unstructured.Unstructured, fingerprinter *Fingerprinter) (eventRow, error) {
	if u == nil || u.Object == nil {
		return eventRow{}, fmt.Errorf("%w: event is empty", errUnprojectable)
	}
	// Through the same sanitize as an object: an event carries managedFields like
	// anything else, and this is the highest-volume table in the file.
	rawJSON, err := json.Marshal(sanitize(u, fingerprinter).Object)
	if err != nil {
		return eventRow{}, fmt.Errorf("%w: %w", errUnprojectable, err)
	}
	row := eventRow{
		UID:             string(u.GetUID()),
		Name:            u.GetName(),
		ResourceVersion: u.GetResourceVersion(),
		RawJSON:         rawJSON,
	}
	if row.UID == "" {
		return eventRow{}, fmt.Errorf("%w: event has empty UID", errUnprojectable)
	}

	// Branch on which field group is present, not on the UID: involvedObject.uid is
	// optional, so a missing one must not be read as the `regarding` spelling.
	group := "regarding"
	if _, ok := u.Object["involvedObject"]; ok {
		group = "involvedObject"
	}
	row.InvolvedUID, _, _ = unstructured.NestedString(u.Object, group, "uid")
	// A reference that names no apiVersion leaves the group unknown, not core.
	if apiVersion, _, _ := unstructured.NestedString(u.Object, group, "apiVersion"); apiVersion != "" {
		row.InvolvedAPIGroup = new(apiGroup(apiVersion))
	}
	row.InvolvedKind, _, _ = unstructured.NestedString(u.Object, group, "kind")
	row.InvolvedNamespace, _, _ = unstructured.NestedString(u.Object, group, "namespace")
	row.InvolvedName, _, _ = unstructured.NestedString(u.Object, group, "name")

	row.Type, _, _ = unstructured.NestedString(u.Object, "type")
	row.Reason, _, _ = unstructured.NestedString(u.Object, "reason")
	row.Message, _, _ = unstructured.NestedString(u.Object, "message")
	if row.Message == "" {
		row.Message, _, _ = unstructured.NestedString(u.Object, "note")
	}

	// events.k8s.io/v1 reports through reportingController and keeps core/v1's source as
	// deprecatedSource.
	row.ReportingController = firstString(u,
		[]string{"reportingController"},
		[]string{"reportingComponent"},
		[]string{"source", "component"},
		[]string{"deprecatedSource", "component"},
	)
	// The reporter's instance: the node for a kubelet, else the controller's own identity.
	row.ReportingInstance = firstString(u,
		[]string{"reportingInstance"},
		[]string{"source", "host"},
		[]string{"deprecatedSource", "host"},
	)

	// Take the first spelling PRESENT, so a genuine 0 is not read as absent; default to
	// 1 only when none carries it.
	count, found, _ := unstructured.NestedInt64(u.Object, "count")
	if !found {
		count, found, _ = unstructured.NestedInt64(u.Object, "series", "count")
	}
	if !found {
		count, found, _ = unstructured.NestedInt64(u.Object, "deprecatedCount")
	}
	if !found {
		count = 1
	}
	row.Count = int(count)

	row.FirstSeenAt = firstParsedTime(u, []string{"firstTimestamp"})
	row.LastSeenAt = firstParsedTime(u,
		[]string{"lastTimestamp"},
		[]string{"series", "lastObservedTime"},
		[]string{"deprecatedLastTimestamp"},
		[]string{"eventTime"},
	)
	if row.FirstSeenAt == 0 {
		row.FirstSeenAt = row.LastSeenAt
	}
	return row, nil
}

// firstString returns the first of the given fields that is a non-empty string ("" if
// none).
func firstString(u *unstructured.Unstructured, paths ...[]string) string {
	for _, path := range paths {
		if s, _, _ := unstructured.NestedString(u.Object, path...); s != "" {
			return s
		}
	}
	return ""
}

// firstParsedTime returns the first of the given fields that is present AND parses, as
// epoch millis (0 if none). Advancing past an unparseable — not merely absent — value is
// load-bearing: a malformed series.lastObservedTime would otherwise store a NULL
// last_seen_at and sort the cluster's newest event below every timestamped row.
func firstParsedTime(u *unstructured.Unstructured, paths ...[]string) int64 {
	for _, path := range paths {
		s, _, _ := unstructured.NestedString(u.Object, path...)
		if ms, ok := parseMillis(s); ok {
			return ms
		}
	}
	return 0
}

// parseMillis reads a Kubernetes timestamp as epoch millis. RFC3339Nano also accepts
// plain RFC3339, so second-precision spellings need no extra pass.
func parseMillis(s string) (int64, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0, false
	}
	return t.UnixMilli(), true
}

// insertEventRow upserts one event by UID — the chokepoint both the watch-delta and
// relist-page paths route through.
func insertEventRow(ctx context.Context, st stmts, row eventRow, stamp writeStamp) error {
	rawJSON, err := compressRaw(row.RawJSON)
	if err != nil { // coverage:ignore zlib into a bytes.Buffer cannot fail
		return err
	}
	_, err = st.Exec(ctx, stmtUpsertEvent,
		row.UID, nullIfEmpty(row.InvolvedUID), nullIfEmpty(row.InvolvedKind),
		nullIfEmpty(row.InvolvedNamespace), nullIfEmpty(row.InvolvedName),
		nullIfEmpty(row.Type), nullIfEmpty(row.Reason), nullIfEmpty(row.Message),
		nullableInt64(row.FirstSeenAt), nullableInt64(row.LastSeenAt), row.Count, rawJSON, stamp.at,
		row.ResourceVersion, stamp.seq,
		nullIfEmpty(row.Name), nullIfEmpty(row.ReportingController), nullIfEmpty(row.ReportingInstance),
		row.InvolvedAPIGroup,
	)
	return err
}

// nullableInt64 writes NULL for a zero timestamp, so a missing time reads as absence
// rather than a bogus 1970 instant.
func nullableInt64(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

// deleteEventRow removes one event, keeping it in deleted_events and logging its delete. A
// delete of an event the cache does not hold writes nothing.
func deleteEventRow(ctx context.Context, st stmts, uid string, stamp writeStamp) error {
	if _, err := st.Exec(ctx, stmtRecordDeletedEvent, stamp.seq, stamp.wall, uid); err != nil {
		return fmt.Errorf("keep event: %w", err)
	}
	if err := logDeletes(ctx, st, stmtLogDeleteEvent, stamp, uid); err != nil {
		return fmt.Errorf("log event: %w", err)
	}
	if _, err := st.Exec(ctx, stmtDeleteEvent, uid); err != nil {
		return fmt.Errorf("delete event: %w", err)
	}
	return nil
}

// pruneEvents is the relist prune of the events table, which the Event sync owns outright:
// it removes every event the relist left behind mark, keeping each in deleted_events and
// logging its delete, and returns how many went.
func pruneEvents(ctx context.Context, st stmts, mark int64, stamp writeStamp) (int, error) {
	if _, err := st.Exec(ctx, stmtRecordPrunedEvents, stamp.seq, stamp.wall, mark); err != nil {
		return 0, fmt.Errorf("keep pruned events: %w", err)
	}
	if err := logDeletes(ctx, st, stmtLogPruneEvents, stamp, mark); err != nil {
		return 0, fmt.Errorf("log pruned events: %w", err)
	}
	n, err := execAffected(ctx, st, stmtPruneEvents, mark)
	if err != nil {
		return 0, fmt.Errorf("prune events: %w", err)
	}
	return int(n), nil
}
