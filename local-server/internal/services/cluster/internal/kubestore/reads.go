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

// The read side: what a watch re-reads on every ping, and what a list serves once.
// Every query here rides the reader pool, never the writer.
package kubestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// readerPoolSize caps concurrent read connections per cache. Each open connection costs
// memory and a file descriptor, and the readers are the watches — a handful per window.
const readerPoolSize = 4

// KindCatalog reads the discovered kind catalog, ordered for stable display.
//
// The join is OUTER because the two tables answer different questions: kind_catalog is what
// the cluster serves, kind_counts is what has been cached. An advertised kind with nothing
// synced yet reads Count 0 rather than dropping out of the nav. Count comes off the
// trigger-maintained counts, so this is O(kinds) and never a scan of objects. FailingCount is
// left 0: only KindCatalogIn counts it.
func (s *Store) KindCatalog(ctx context.Context) ([]KindCatalogRow, error) {
	return s.readKindCatalog(ctx, stmtSelectKindCatalog)
}

// KindCatalogWithHash is KindCatalog beside the hash of the sweep that wrote the rows, and
// ok reports whether a sweep recorded one at all. **Both come out of one read
// transaction**: a caller compares the hash to decide whether the rows are the sweep's
// answer, and a pair read from two snapshots can pass that check while carrying a wipe's
// empty table — which reads as a cluster that serves nothing.
//
// An unrecorded hash is a table no sweep has written. It is not an error: it is what a
// fresh file, and a wiped one, look like.
func (s *Store) KindCatalogWithHash(ctx context.Context) ([]KindCatalogRow, uint64, bool, error) {
	f, done, err := s.use()
	if err != nil {
		return nil, 0, false, err
	}
	defer done()
	var (
		out       []KindCatalogRow
		kindsHash int64
		ok        bool
	)
	err = inReadTx(ctx, f, "read kind catalog", func(st stmts) error {
		var err error
		if out, err = scanKindCatalog(ctx, st, stmtSelectKindCatalog); err != nil {
			return err
		}
		err = st.QueryRow(ctx, stmtSelectKindsHash).Scan(&kindsHash)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("kinds hash: %w", err)
		}
		ok = true
		return nil
	})
	if err != nil {
		return nil, 0, false, err
	}
	return out, uint64(kindsHash), ok, nil
}

// KindCatalogIn is KindCatalog with each kind's FailingCount. A namespaced kind's counts are
// taken in namespace alone, or in the whole cache when it is "". A cluster-scoped kind keeps its
// whole counts. Each count taken is an index range read per kind, so the read grows with the
// namespace's objects and events and with the failing objects, where KindCatalog is O(kinds).
func (s *Store) KindCatalogIn(ctx context.Context, namespace string) ([]KindCatalogRow, error) {
	return s.readKindCatalog(ctx, stmtSelectKindCatalogIn, namespace)
}

// readKindCatalog runs one of the catalog reads in a read transaction of its own.
func (s *Store) readKindCatalog(ctx context.Context, id stmtID, args ...any) ([]KindCatalogRow, error) {
	f, done, err := s.use()
	if err != nil {
		return nil, err
	}
	defer done()
	var out []KindCatalogRow
	err = inReadTx(ctx, f, "read kind catalog", func(st stmts) error {
		var err error
		out, err = scanKindCatalog(ctx, st, id, args...)
		return err
	})
	return out, err
}

// scanKindCatalog runs one of the catalog reads and collects its rows.
func scanKindCatalog(ctx context.Context, st stmts, id stmtID, args ...any) ([]KindCatalogRow, error) {
	rows, err := st.Query(ctx, id, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []KindCatalogRow
	for rows.Next() {
		var r KindCatalogRow
		if err := rows.Scan(&r.APIVersion, &r.Kind, &r.Resource, &r.Scope, &r.IsCRD,
			&r.PrinterColumns, &r.Count, &r.FailingCount); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// EventRow is one cached Kubernetes Event, flattened for display. The compressed body is
// deliberately not read: nothing serves it.
type EventRow struct {
	// UID is the Event's own object UID — the watch key.
	UID string
	// Name is the Event's own object name.
	Name    string
	Type    string
	Reason  string
	Message string
	// Count is the coalesced series count, >= 1.
	Count int
	// FirstSeenAt and LastSeenAt are unix-millis, 0 when the source carried none.
	FirstSeenAt int64
	LastSeenAt  int64
	// The object the event is about; any of these may be empty. InvolvedAPIGroup is empty for
	// the core group and nil when the reference names no apiVersion.
	InvolvedUID       string
	InvolvedAPIGroup  *string
	InvolvedKind      string
	InvolvedNamespace string
	InvolvedName      string
	// What reported the event and on which host; either may be empty.
	ReportingController string
	ReportingInstance   string
}

// EventsWithCursor reads every cached event, newest first, beside the position it is current
// at. The uid tiebreak makes that order total: last_seen_at has one-second resolution, so rows
// tied on a second would otherwise come out in any order. `events_last_seen_at` carries that tiebreak in the same
// direction, or this sorts the whole table on every read.
//
// **The rows and the cursor come out of one transaction**, as in KindCatalogWithHash: the
// caller resumes from that position, so a write landing between two reads would leave the
// cursor claiming rows nobody was sent.
func (s *Store) EventsWithCursor(ctx context.Context) ([]EventRow, Cursor, error) {
	f, done, err := s.use()
	if err != nil {
		return nil, Cursor{}, err
	}
	defer done()
	var (
		out []EventRow
		at  = Cursor{Kind: eventsLogKind}
	)
	err = inReadTx(ctx, f, "read events", func(st stmts) error {
		var err error
		if out, err = scanEvents(ctx, st, stmtSelectEvents); err != nil {
			return err
		}
		at.Seq, err = head(ctx, st)
		return err
	})
	return out, at, err
}

// inReadTx runs fn inside one read-only transaction on the reader pool, wrapping whatever
// it returns with what. Every read that pairs rows with a position takes one: the two must
// come out of the same snapshot, or the position covers rows the caller was never handed.
func inReadTx(ctx context.Context, f *file, what string, fn func(st stmts) error) error {
	if err := f.set.InReadTx(ctx, fn); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// scanEvents runs one of the events reads and collects its rows.
func scanEvents(ctx context.Context, st stmts, id stmtID, args ...any) ([]EventRow, error) {
	rows, err := st.Query(ctx, id, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []EventRow
	for rows.Next() {
		var r EventRow
		if err := rows.Scan(
			&r.UID, &r.Type, &r.Reason, &r.Message, &r.Count,
			&r.FirstSeenAt, &r.LastSeenAt, &r.InvolvedUID, &r.InvolvedAPIGroup, &r.InvolvedKind, &r.InvolvedNamespace, &r.InvolvedName,
			&r.Name, &r.ReportingController, &r.ReportingInstance,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ObjectRow is one cached object of any kind: the identity a table renders and sorts on.
// The body is deliberately absent — a watch re-reads the whole collection on every ping and
// only the rows that become frames need one, which ObjectBody fetches by uid.
type ObjectRow struct {
	UID        string
	APIVersion string
	Kind       string
	// Namespace is empty for a cluster-scoped kind.
	Namespace string
	Name      string
	// ResourceVersion is what the objects diff keys on beside the UID and WriteSeq: the
	// server bumps it on every write, so it says an in-place edit happened without
	// inflating the body.
	ResourceVersion string
	// CreatedAt is creationTimestamp as unix-millis, 0 if absent.
	CreatedAt int64
	// WriteSeq is the position of the write that last changed the object. A diff compares
	// it because a body can change under one ResourceVersion, as a CRD's conversion can
	// make it; it is the store's alone and never sent.
	WriteSeq int64
	// StatusLabel and StatusVerdict are the object's status and what it amounts to, as the
	// dashboard draws them, empty for a kind with none and an object with none yet.
	// StatusFirstSeenAt is the cache's clock at the first write that showed the verdict, and
	// StatusClusterAt the cluster's own time on the fact the status came from; both unix
	// milliseconds, 0 for none.
	StatusLabel       string
	StatusVerdict     string
	StatusFirstSeenAt int64
	StatusClusterAt   int64
}

// ObjectBody is an object's body with the status stored beside it, and a Pod's containers'
// statuses. All are one write's.
type ObjectBody struct {
	RawJSON           []byte
	StatusLabel       string
	StatusVerdict     string
	StatusFirstSeenAt int64
	StatusClusterAt   int64
	// Containers are a Pod's containers that have a status, init containers first, each list in
	// its order; nil for every other kind.
	Containers []ContainerStatus
}

// ContainerStatus is one container's status, as its containers row stores it.
type ContainerStatus struct {
	Name    string `json:"name"`
	IsInit  bool   `json:"is_init"`
	Label   string `json:"label"`
	Verdict string `json:"verdict"`
}

// ObjectBody is one object's stored body, decompressed, and its status. Separate from the row
// because the watch diffs on the row and only the rows that become frames need one.
//
// The bool is false when the row is gone — deleted between the diff read that named it and
// this call, where the next resync's Deleted frame is the answer and a read failure would
// be reporting a race as a breakage.
func (s *Store) ObjectBody(ctx context.Context, uid string) (ObjectBody, bool, error) {
	f, done, err := s.use()
	if err != nil {
		return ObjectBody{}, false, err
	}
	defer done()
	return readObjectBody(ctx, f.set.Stmts(), uid)
}

// readObjectBody reads one object's body and status on st.
func readObjectBody(ctx context.Context, st stmts, uid string) (ObjectBody, bool, error) {
	var (
		stored     []byte
		body       ObjectBody
		containers sql.NullString
	)
	err := st.QueryRow(ctx, stmtSelectObjectBodyWithStatus, uid).Scan(&stored, &body.StatusLabel, &body.StatusVerdict,
		&body.StatusFirstSeenAt, &body.StatusClusterAt, &containers)
	if errors.Is(err, sql.ErrNoRows) {
		return ObjectBody{}, false, nil
	}
	if err != nil {
		return ObjectBody{}, false, fmt.Errorf("read object body %s: %w", uid, err)
	}
	body.RawJSON, err = decompressRaw(stored)
	if err != nil {
		return ObjectBody{}, false, fmt.Errorf("read object body %s: %w", uid, err)
	}
	if containers.Valid {
		if err := json.Unmarshal([]byte(containers.String), &body.Containers); err != nil { // coverage:ignore SQLite's json_group_array always builds a list of these objects
			return ObjectBody{}, false, fmt.Errorf("read object body %s: %w", uid, err)
		}
	}
	return body, true, nil
}

// GetObject reads one object by uid, its row and its body from one snapshot, false when the kind
// the plural names holds none of that uid. The plural translates through kind_catalog, as for
// ObjectsWithCursor.
func (s *Store) GetObject(ctx context.Context, apiVersion, resource, uid string) (ObjectRow, ObjectBody, bool, error) {
	f, done, err := s.use()
	if err != nil {
		return ObjectRow{}, ObjectBody{}, false, err
	}
	defer done()
	var (
		row  ObjectRow
		body ObjectBody
		ok   bool
	)
	err = inReadTx(ctx, f, "read object", func(st stmts) error {
		if row, ok, err = getObject(ctx, st, apiVersion, resource, uid); err != nil || !ok {
			return err
		}
		body, ok, err = readObjectBody(ctx, st, uid)
		return err
	})
	if !ok {
		return ObjectRow{}, ObjectBody{}, false, err
	}
	return row, body, true, err
}

// getObject reads one object's row on st, within the kind the plural names.
func getObject(ctx context.Context, st stmts, apiVersion, resource, uid string) (ObjectRow, bool, error) {
	kind, _, err := resolveKind(ctx, st, apiVersion, resource)
	if err != nil {
		return ObjectRow{}, false, err
	}
	rows, err := scanObjects(ctx, st, stmtSelectObject, uid, apiVersion, kind)
	if err != nil || len(rows) == 0 {
		return ObjectRow{}, false, err
	}
	return rows[0], true, nil
}

// ObjectsWithCursor reads one kind's whole cached set, ordered by (namespace, name), beside
// the cursor it is current at — one transaction, for the reason EventsWithCursor states.
//
// The caller names the plural while the table is keyed by Kind, so the resource translates
// through kind_catalog — whose one writer is the discovery sweep. A kind with no catalog row
// therefore reads empty, however many rows its worker has synced.
//
// **No body.** A caller that wants whole rows gets its own query rather than putting
// raw_json back on this one — the watch's diff would then hold and re-read every body in the
// collection to learn that three rows moved.
// The cursor carries the Kind the plural resolved to, which is what a later changes read is
// compared against: a rename remaps the plural, and the rows read here are the old Kind's.
// A plural naming no catalog row reads empty under an empty Kind, and the first changes read
// that resolves one is then a difference — which is a full read, correctly.
func (s *Store) ObjectsWithCursor(ctx context.Context, apiVersion, resource string) ([]ObjectRow, Cursor, error) {
	f, done, err := s.use()
	if err != nil {
		return nil, Cursor{}, err
	}
	defer done()
	var (
		out []ObjectRow
		at  Cursor
	)
	err = inReadTx(ctx, f, "read objects", func(st stmts) error {
		kind, _, err := resolveKind(ctx, st, apiVersion, resource)
		if err != nil {
			return err
		}
		at.Kind = kind
		if out, err = scanObjects(ctx, st, stmtSelectObjects, apiVersion, kind); err != nil {
			return err
		}
		at.Seq, err = head(ctx, st)
		return err
	})
	return out, at, err
}

// scanObjects runs one of the object reads and collects its rows.
func scanObjects(ctx context.Context, st stmts, id stmtID, args ...any) ([]ObjectRow, error) {
	rows, err := st.Query(ctx, id, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ObjectRow
	for rows.Next() {
		var r ObjectRow
		if err := rows.Scan(&r.UID, &r.APIVersion, &r.Kind, &r.Namespace, &r.Name, // coverage:ignore each column is a STRICT NOT NULL one of the type it scans into
			&r.ResourceVersion, &r.CreatedAt, &r.WriteSeq, &r.StatusLabel, &r.StatusVerdict, &r.StatusFirstSeenAt, &r.StatusClusterAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
