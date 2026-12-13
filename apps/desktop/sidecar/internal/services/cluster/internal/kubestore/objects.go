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
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The objects table's write path: how one body becomes a row, and the statements that
// land it. Every statement is kind-scoped — the table is shared by every kind a cache
// mirrors, and concurrent workers touch disjoint rows.

// redactedValue replaces a credential at write time when there is no key to fingerprint it
// under, so the cache file never holds one. What it replaces is named by the redactions table
// below; with a key, each value is replaced by its fingerprint (fingerprint.go).
const redactedValue = "[redacted]"

// objectRow is one row of the objects table, flattened from an object body.
type objectRow struct {
	UID             string
	Namespace       string
	Name            string
	ResourceVersion string
	Generation      int64
	CreatedAt       int64
	RawJSON         []byte
	OwnerRefs       []ownerRef
	// OwnerUID is the controller owner's uid, empty for none.
	OwnerUID string
	Labels   map[string]string
	// Pod says the body is a core Pod, whose containers are written with it.
	Pod        bool
	Containers []containerRow
	// Conditions are the body's status.conditions, written with it for every kind.
	Conditions []conditionRow
	// conditionsJSON and containersJSON are Conditions and Containers as the statements
	// bind them, `[]` for none, marshalled once for the statements that share them.
	conditionsJSON, containersJSON string
	// bodyHash is RawJSON's SHA-256, fingerprints included: what a write compares with the
	// stored body's.
	bodyHash []byte
	// specHash is the SHA-256 of RawJSON's tracked part, nil for a kind that is not tracked.
	specHash []byte
	// secret says the body is a core Secret, whose values the cache does not store.
	secret bool
	// deleting says the body carries a metadata.deletionTimestamp.
	deleting bool
	// Referring says the body's kind can make references, which are written with it.
	Referring bool
	Refs      []refRow
	// Selecting says the body's kind can carry a Pod selector, written with it; Selector is
	// the one it carries, nil for none.
	Selecting bool
	Selector  *selectorRow
	// facts holds the materialized phase, count and node columns (objectfacts.go).
	facts objectFacts
	// objectStatus is the status as the dashboard draws it (objectstatus.go), empty for a
	// kind with none.
	objectStatus objectStatus
	// pod is a Pod's reading (podstatus.go), whose retries the write resolves against the
	// containers rows it replaces (podrecovery.go).
	pod podReading
}

type ownerRef struct {
	UID          string
	APIGroup     string
	Kind         string
	IsController bool
}

// projectObject flattens an object body into the objects columns, redacting and
// stripping the body along the way.
// errUnprojectable marks a body the projection cannot turn into a row. Every writer skips one
// rather than failing over it: a body a relist drops is simply missing until the next one, where
// a delta the server replays from its position would be handed back forever.
var errUnprojectable = errors.New("kubestore: unprojectable body")

func projectObject(u *unstructured.Unstructured, fingerprinter *Fingerprinter) (objectRow, error) {
	// A nil body would panic on GetUID inside a worker goroutine, taking the process
	// with it.
	if u == nil || u.Object == nil {
		return objectRow{}, fmt.Errorf("%w: object is empty", errUnprojectable)
	}
	uid := string(u.GetUID())
	if uid == "" {
		return objectRow{}, fmt.Errorf("%w: %s has empty UID", errUnprojectable, u.GetKind())
	}

	// Every side table read from the body is read from the sanitized copy: a table a query
	// reads must never hold what redaction removed.
	sanitized := sanitize(u, fingerprinter)
	tracked := !untrackedKinds[groupKindOf(u)]
	rawJSON, specHash, err := marshalBody(sanitized.Object, tracked)
	if err != nil {
		return objectRow{}, fmt.Errorf("%w: %w", errUnprojectable, err)
	}
	// SHA-256, not a cheaper hash: the body is the cluster's to choose, and a collision
	// someone made would keep a stale body in the cache.
	bodyHash := sha256.Sum256(rawJSON)

	row := objectRow{
		UID:             uid,
		Namespace:       u.GetNamespace(),
		Name:            u.GetName(),
		ResourceVersion: u.GetResourceVersion(),
		Generation:      u.GetGeneration(),
		RawJSON:         rawJSON,
		bodyHash:        bodyHash[:],
		deleting:        u.GetDeletionTimestamp() != nil,
		specHash:        specHash,
		secret:          isCoreSecret(u),
		Labels:          u.GetLabels(),
		Pod:             isCorePod(u),
		Conditions:      conditionsOf(sanitized),
		Referring:       refersByKind(u),
		Refs:            refsOf(sanitized),
		Selecting:       selectsByKind(u),
	}
	if sel, ok := selectorOf(sanitized); ok {
		row.Selector = &sel
	}
	if ts := u.GetCreationTimestamp(); !ts.IsZero() {
		row.CreatedAt = ts.UnixMilli()
	}
	// The facts read the ORIGINAL body, not the sanitized copy, whose redaction and strips
	// could drop a field one depends on. The conditions are the sanitized copy's, which
	// keeps status.conditions whole. The status is text a reader sees, so it is read off the
	// sanitized copy, as the side tables are: a redaction that reaches a field a reader uses
	// changes that kind's status.
	if row.Pod {
		// A Pod's containerStatuses lists are read once, for its facts, its containers
		// rows and its status alike. They are the sanitized copy's, which no redaction reaches.
		kubeStatuses := readKubeContainerStatuses(sanitized.Object)
		row.facts = podFacts(u, kubeStatuses)
		row.pod = readPodWith(sanitized.Object, row.Conditions, kubeStatuses)
		row.objectStatus = row.pod.status()
		row.Containers = withStatuses(readContainerRows(sanitized.Object, kubeStatuses), row.pod.statusRows())
	} else {
		row.facts = readObjectFacts(u, row.Conditions)
		row.objectStatus = readObjectStatus(sanitized, row.Conditions)
	}
	if row.conditionsJSON, err = rowsJSON(row.Conditions); err != nil { // coverage:ignore plain values always marshal
		return objectRow{}, fmt.Errorf("%w: %w", errUnprojectable, err)
	}
	if row.containersJSON, err = rowsJSON(row.Containers); err != nil { // coverage:ignore plain values always marshal
		return objectRow{}, fmt.Errorf("%w: %w", errUnprojectable, err)
	}
	for _, ref := range u.GetOwnerReferences() {
		if ref.UID == "" {
			continue
		}
		isController := ref.Controller != nil && *ref.Controller
		row.OwnerRefs = append(row.OwnerRefs, ownerRef{UID: string(ref.UID), APIGroup: apiGroup(ref.APIVersion), Kind: ref.Kind, IsController: isController})
		if isController {
			row.OwnerUID = string(ref.UID)
		}
	}
	return row, nil
}

// sanitize returns the body as it should be stored: server noise removed, Secret values
// redacted, each replaced by its fingerprint or, with a nil fingerprinter, by redactedValue. It
// deep-copies because the caller's body is the live watch object.
//
// Stripping is a real saving — managedFields plus the last-applied annotation are
// roughly half a typical object's bytes and nothing reads them. Reads are then pure
// pass-through, which is what lets ClusterCachedDataObject serve raw_json verbatim.
func sanitize(u *unstructured.Unstructured, fingerprinter *Fingerprinter) *unstructured.Unstructured {
	out := u.DeepCopy()
	unstructured.RemoveNestedField(out.Object, "metadata", "managedFields")
	unstructured.RemoveNestedField(out.Object, "metadata", "annotations",
		"kubectl.kubernetes.io/last-applied-configuration")
	// An annotations map emptied by that removal is noise of its own.
	if ann, ok, _ := unstructured.NestedMap(out.Object, "metadata", "annotations"); ok && len(ann) == 0 {
		unstructured.RemoveNestedField(out.Object, "metadata", "annotations")
	}
	bf := fingerprinter.forBody()
	for _, r := range redactionsFor(out) {
		redact(out, r, bf)
	}
	return out
}

// How one redaction treats the field it names.
const (
	// redactValue replaces a scalar, keeping the field so a reader sees it was set.
	redactValue = iota
	// redactMapValues replaces every value in a map, keeping the keys so a reader can
	// list what the object holds without seeing any of it.
	redactMapValues
	// dropField removes the field outright, for one the stored object should not claim
	// to carry at all.
	dropField
)

// redaction is one path into a body and what to do at the end of it.
type redaction struct {
	path []string
	mode int
	// base64 says each value is a core Secret's, fingerprinted as the bytes it decodes to.
	base64 bool
}

// redactions names every field a mirrored body carries in the clear, keyed by api group —
// empty for the core group — and Kind. A path that is absent costs nothing, so an entry is
// cheap; what it must be is CORRECT, since redacting a field that merely sounds sensitive
// throws away the diagnostic value the mirror exists for.
//
// **This table is necessarily incomplete, and is not the only defence.** Most operators
// reference credentials rather than inlining them (a `secretRef`, a `key`/`name` selector),
// and those need no entry — but a long tail offers an inline value beside the reference, and
// no table enumerates every operator. Add an entry when a real one turns up; the shape of
// the cache does not depend on this list being exhaustive.
//
// Every entry below was read off the CRD's own schema, not inferred from the field's name.
var redactions = map[[2]string][]redaction{
	{"", "Secret"}: {
		{path: []string{"data"}, mode: redactMapValues, base64: true},
		// Write-only server-side: a stored object claiming to hold it would be a lie.
		{path: []string{"stringData"}, mode: dropField},
	},
	{"cert-manager.io", "Certificate"}: {
		// "Password provides a literal password", the alternative to passwordSecretRef.
		{path: []string{"spec", "keystores", "jks", "password"}, mode: redactValue},
		{path: []string{"spec", "keystores", "pkcs12", "password"}, mode: redactValue},
	},
	{"grafana.integreatly.org", "GrafanaDatasource"}: {
		// Grafana's own split: jsonData is configuration, secureJsonData the credentials.
		{path: []string{"spec", "datasource", "secureJsonData"}, mode: redactMapValues},
	},
	{"grafana.integreatly.org", "GrafanaDashboard"}: {
		{path: []string{"spec", "publicSharing", "accessToken"}, mode: redactValue},
	},
}

// redactionsFor reads the BODY's own group and kind, not the worker's configured ones, so
// redaction cannot be bypassed by how the object was addressed.
func redactionsFor(u *unstructured.Unstructured) []redaction {
	return redactions[groupKindOf(u)]
}

// redact applies one entry.
//
// A value we cannot read is a value we cannot prove is safe. Dropping it loses a
// diagnostic; keeping it can store a credential. An err from a Nested* read means the
// path is occupied by the wrong type — not that it is missing, which stays a no-op.
func redact(u *unstructured.Unstructured, r redaction, bf *bodyFingerprinter) {
	switch r.mode {
	case dropField:
		unstructured.RemoveNestedField(u.Object, r.path...)
	case redactValue:
		v, ok, err := unstructured.NestedString(u.Object, r.path...)
		switch {
		case ok:
			_ = unstructured.SetNestedField(u.Object, redacted(v, r, bf), r.path...)
		case err != nil:
			unstructured.RemoveNestedField(u.Object, r.path...)
		}
	case redactMapValues:
		m, ok, err := unstructured.NestedMap(u.Object, r.path...)
		if !ok {
			if err != nil {
				unstructured.RemoveNestedField(u.Object, r.path...)
			}
			return
		}
		for k, v := range m {
			m[k] = redacted(v, r, bf)
		}
		_ = unstructured.SetNestedMap(u.Object, m, r.path...)
	}
}

// redacted is what v is stored as: redactedValue with no fingerprinter, else v's fingerprint.
// An empty value is stored as it is, since a fingerprint of nothing would say the same in more
// bytes.
func redacted(v any, r redaction, bf *bodyFingerprinter) any {
	if bf == nil {
		return redactedValue
	}
	if isEmptyValue(v) {
		return v
	}
	if s, ok := v.(string); ok && r.base64 {
		return bf.fingerprintSecretValue(s)
	}
	return bf.fingerprintValue(v)
}

// isEmptyValue says v is an empty string, null, {} or [].
func isEmptyValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case map[string]any:
		return len(v) == 0
	case []any:
		return len(v) == 0
	}
	return false
}

// insertObjectRow upserts one object and rewrites its edges — the chokepoint both the
// watch-delta and relist-page paths route through.
//
// Edges are DELETEd then re-inserted, not upserted: an object that lost a label or an
// ownerReference must lose the row too. Both tables are uid-keyed, so it is a point
// lookup.
func insertObjectRow(ctx context.Context, st stmts, k Kind, row objectRow, stamp writeStamp) error {
	// A relist rewrites every object, and most come back as the body the cache holds: only
	// the stamp the prune reads moves.
	touched, err := st.Exec(ctx, stmtTouchUnchangedObject,
		row.UID, stamp.at, row.bodyHash, k.APIVersion, k.Kind, writerVersion)
	if err != nil {
		return err
	}
	n, err := touched.RowsAffected()
	if err != nil { // coverage:ignore SQLite always counts the rows an UPDATE changed
		return err
	}
	if n == 1 {
		return nil
	}

	if err := reviveObject(ctx, st, row.UID); err != nil {
		return err
	}
	if row.specHash != nil {
		if err := recordSpecChange(ctx, st, k, row, stamp); err != nil {
			return err
		}
	}
	// First: each history compares against the rows the statements below replace.
	if err := recordHistory(ctx, st, row, stamp); err != nil {
		return err
	}
	status, statusExpiresAt, containersJSON, err := resolveStatus(ctx, st, row, stamp)
	if err != nil { // coverage:ignore the writer that ran the history statements in this transaction runs this read
		return err
	}
	rawJSON, err := compressRaw(row.RawJSON)
	if err != nil { // coverage:ignore zlib into a bytes.Buffer cannot fail
		return err
	}
	_, err = st.Exec(ctx, stmtUpsertObject,
		row.UID, k.APIVersion, k.Kind, row.Namespace, row.Name,
		row.ResourceVersion, row.Generation, row.CreatedAt, stamp.at, rawJSON,
		nullIfEmpty(row.facts.Phase), row.facts.ReadyCount, row.facts.TotalCount,
		row.facts.RestartCount, nullIfEmpty(row.facts.NodeName), stamp.seq, stamp.wall,
		writerVersion, row.bodyHash, nullIfEmpty(row.OwnerUID), row.specHash,
		nullIfEmpty(status.Label), nullIfEmpty(status.Verdict), nullableInt64(status.ClusterAt),
		nullableInt64(statusExpiresAt), row.deleting,
	)
	if err != nil {
		return err
	}

	// At most two statements per edge table (one DELETE, one multi-row INSERT), not one
	// per row: a 500-object relist page runs in one transaction on the cache's shared
	// writer, where per-row statements would mean thousands.
	if _, err := st.Exec(ctx, stmtDeleteOwnerRefsOfChild, row.UID); err != nil {
		return err
	}
	// Guard, not an optimization: OwnerRefs is built by append, so an unowned object
	// marshals to `null`, and json_each('null') yields one all-NULL row — a NOT NULL
	// violation under STRICT. An *empty* array would expand to nothing; a nil does not.
	if len(row.OwnerRefs) > 0 {
		refs := make([][4]any, len(row.OwnerRefs))
		for i, ref := range row.OwnerRefs {
			refs[i] = [4]any{ref.UID, ref.IsController, ref.APIGroup, ref.Kind}
		}
		// Tuples, so the columns come out of the element's positions. Marshalling
		// []ownerRef instead gives an array of objects, where `value ->> 0` is NULL.
		refsJSON, err := json.Marshal(refs)
		if err != nil { // coverage:ignore tuples of strings and a bool always marshal
			return err
		}
		if _, err := st.Exec(ctx, stmtUpsertOwnerRefs, row.UID, string(refsJSON)); err != nil {
			return err
		}
	}

	if _, err := st.Exec(ctx, stmtDeleteLabelsOfObject, row.UID); err != nil {
		return err
	}
	// Same guard: an unlabelled object's Labels is the nil map apimachinery returns, and
	// it marshals to `null` exactly as the ref slice does.
	if len(row.Labels) > 0 {
		labelsJSON, err := json.Marshal(row.Labels)
		if err != nil { // coverage:ignore a map of strings always marshals
			return err
		}
		// A map marshals to an object, so stmtUpsertLabels reads json_each's own
		// key/value. `value ->> 0` here is not merely empty — it fails with "malformed JSON".
		if _, err := st.Exec(ctx, stmtUpsertLabels, row.UID, string(labelsJSON)); err != nil {
			return err
		}
	}

	if _, err := st.Exec(ctx, stmtDeleteConditionsOfObject, row.UID); err != nil {
		return err
	}
	if len(row.Conditions) > 0 {
		if _, err := st.Exec(ctx, stmtInsertConditions, row.UID, row.conditionsJSON); err != nil {
			return err
		}
	}

	// Like the containers, written only for the kinds that can have them.
	if row.Referring {
		if err := writeRefs(ctx, st, row); err != nil {
			return err
		}
	}
	if row.Selecting {
		if err := writeSelector(ctx, st, row); err != nil {
			return err
		}
	}

	if row.Pod {
		if _, err := st.Exec(ctx, stmtDeleteContainersOfPod, row.UID); err != nil {
			return err
		}
		if len(row.Containers) > 0 {
			if _, err := st.Exec(ctx, stmtInsertContainers, row.UID, containersJSON); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolveStatus is the status the write stores, when it expires, 0 for never, and the
// containers rows as stmtInsertContainers takes them. Only a pod with a container whose retry
// can still read as recovering reads the containers rows it replaces; any other stores the rows
// its projection encoded.
func resolveStatus(ctx context.Context, st stmts, row objectRow, stamp writeStamp) (objectStatus, int64, string, error) {
	if !row.pod.needsStoredRows(stamp.wall) {
		return row.objectStatus, 0, row.containersJSON, nil
	}
	stored, err := storedContainersOf(ctx, st, row.UID)
	if err != nil { // coverage:ignore the writer that ran the history statements in this transaction runs this read
		return objectStatus{}, 0, "", err
	}
	pod := row.pod.resolve(stamp.wall, stored)
	containersJSON, err := rowsJSON(withStatuses(row.Containers, pod.statusRows()))
	if err != nil { // coverage:ignore plain values always marshal
		return objectStatus{}, 0, "", err
	}
	return pod.status(), pod.statusExpiresAt(), containersJSON, nil
}

// reviveObject writes a uid the cache recorded as deleted as live again: its deleted_objects
// row and its history go, and it is written as a new object. The object is one the cluster
// has, such as one a relist pruned as unprojectable or one an etcd restore brought back, and
// what happened to it in between is unknown.
//
// A write of a uid is never stale: the one writer, kubesync, runs a kind's list and its watch
// in turn, never at once, and commits the cookie with each row, so a resumed watch starts past
// any delete it applied. A second writer per kind would break that, and the history with it.
func reviveObject(ctx context.Context, st stmts, uid string) error {
	n, err := execAffected(ctx, st, stmtReviveObject, uid)
	if err != nil || n == 0 {
		return err
	}
	return deleteKeptRows(ctx, st, []string{uid})
}

// cascadeTables are the tables of what an object is now, as the pair of statements that clears
// one. Every deleter walks this list before the objects row, so it lives here once and no
// deleter can silently skip a table. A deleted object keeps its history (historyTables) and
// its links (linkTables).
var cascadeTables = []struct {
	// byUID deletes one object's rows; byUIDs deletes every row of a bound uid list.
	byUID, byUIDs stmtID
}{
	{stmtDeleteContainersOfPod, stmtDeleteContainersOfPods},
	{stmtDeleteConditionsOfObject, stmtDeleteConditionsOfObjects},
}

// cascadeByUIDs is each cascade table's delete of a bound uid list.
func cascadeByUIDs() []stmtID {
	ids := make([]stmtID, len(cascadeTables))
	for i, c := range cascadeTables {
		ids[i] = c.byUIDs
	}
	return ids
}

// linkTables are the tables of an object's links, each by the statement that deletes a bound
// uid list's rows. A deleted object keeps them as they stood, so what it named, what selected
// it and what owned it stay readable: they go with its deleted_objects row, as its history
// does. An edge into an owner is its child's, and goes only with the child's rows.
var linkTables = []stmtID{
	stmtDeleteLabelsOfObjects,
	stmtDeleteRefsOfObjects,
	stmtDeleteSelectorsOfObjects,
	stmtDeleteSelectorTermsOfObjects,
	stmtDeleteOwnerRefsOfChildren,
}

// deleteKeptRows deletes what each uid in uids kept beside its deleted_objects row: its history
// and its links.
func deleteKeptRows(ctx context.Context, st stmts, uids []string) error {
	if err := deleteHistories(ctx, st, uids); err != nil {
		return err
	}
	return deleteByUIDs(ctx, st, linkTables, uids)
}

// deletedBodyMaxBytes is the largest body, compressed, a deleted top-level object keeps.
const deletedBodyMaxBytes = 64 << 10

// deleteObjectRow removes one object and what it is now, leaving its deleted_objects row; the
// objects delete fires the kind_counts trigger, keeping the per-kind tally exact. A delete of
// an object the cache does not hold live, such as a replay or one a relist pruned, confirms
// the prune and touches nothing else: a live child's edge to it is its own.
func deleteObjectRow(ctx context.Context, st stmts, uid, resourceVersion string, stamp writeStamp) error {
	if err := logDeletes(ctx, st, stmtLogDeleteObject, stamp, uid); err != nil {
		return err
	}
	rv := nullIfEmpty(resourceVersion)
	recorded, err := execAffected(ctx, st, stmtRecordDeletedObject, stamp.seq, stamp.wall, rv, uid)
	if err != nil {
		return err
	}
	if recorded == 0 {
		_, err = st.Exec(ctx, stmtConfirmDeletedObject, stamp.wall, rv, uid)
		return err
	}
	for _, c := range cascadeTables {
		if _, err := st.Exec(ctx, c.byUID, uid); err != nil {
			return err
		}
	}
	_, err = st.Exec(ctx, stmtDeleteObject, uid)
	return err
}

// objectKey is an object's place in the order a relist's prune pages through a kind's objects.
// The rowid breaks a tie: nothing renumbers one, since the janitor's vacuum is incremental.
type objectKey struct {
	namespace, name string
	rowid           int64
}

// sweepObjects is one batch of the relist prune: it examines the next batch of one kind's
// objects past after and deletes those left behind by the mark, plus what each is now, leaving
// their deleted_objects rows. It returns how many objects went, the last object it examined,
// which the next batch resumes past, and whether this batch was the kind's last. A batch is
// bounded by the objects it examines, not by those it takes, so a relist that keeps most of a
// kind holds the writer a page at a time too.
//
// The prune's predicate is evaluated once, by the statement that records the deleted objects:
// the deletes log and the objects delete read the rows it wrote at the transaction's seq, and
// the side tables take the uids the delete returned. Safe in that order because nothing
// references objects — the side tables are uid-keyed with no foreign key — and the caller's
// transaction rolls the whole batch back on any failure.
func sweepObjects(ctx context.Context, st stmts, k Kind, mark int64, after objectKey, stamp writeStamp, batch int) (n int, end objectKey, last bool, err error) {
	var examined int
	err = st.QueryRow(ctx, stmtSelectSweepPage, k.APIVersion, k.Kind, after.namespace, after.name, after.rowid, batch).
		Scan(&end.namespace, &end.name, &end.rowid, &examined)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, after, true, nil
	}
	if err != nil {
		return 0, objectKey{}, false, err
	}
	if _, err := st.Exec(ctx, stmtRecordSweptObjects, stamp.seq, stamp.wall, nil, k.APIVersion, k.Kind, mark,
		after.namespace, after.name, after.rowid, end.namespace, end.name, end.rowid); err != nil {
		return 0, objectKey{}, false, err
	}
	if err := logDeletes(ctx, st, stmtLogSweepObjects, stamp, k.APIVersion, k.Kind); err != nil {
		return 0, objectKey{}, false, err
	}
	uids, err := returnedUIDs(ctx, st, stmtSweepObjects, stamp.seq, k.APIVersion, k.Kind)
	if err != nil {
		return 0, objectKey{}, false, err
	}
	if err := deleteByUIDs(ctx, st, cascadeByUIDs(), uids); err != nil {
		return 0, objectKey{}, false, err
	}
	return len(uids), end, examined < batch, nil
}

// clearObjects deletes up to batch of one kind's objects, live and deleted, with what each is
// now and what each kept, and returns how many it took. It logs each live object's delete and
// records none, since clearing is not a deletion in the cluster.
//
// It deletes by uid alone, which takes only this kind's rows because a uid is never in objects
// and deleted_objects at once: a write of a deleted uid revives it (reviveObject).
//
// owner_refs go by child_uid only, as linkTables has it: a retained child's edge into a
// cleared owner is still what that child says, and a missing owner reads the same as one
// whose kind is not mirrored at all.
func clearObjects(ctx context.Context, st stmts, k Kind, stamp writeStamp, batch int) (int, error) {
	uids, err := returnedUIDs(ctx, st, stmtSelectUIDsOfKind, k.APIVersion, k.Kind, batch)
	if err != nil {
		return 0, fmt.Errorf("select rows: %w", err)
	}
	uidsJSON, err := rowsJSON(uids)
	if err != nil { // coverage:ignore a list of strings always marshals
		return 0, err
	}
	if err := logDeletes(ctx, st, stmtLogDeleteObjects, stamp, uidsJSON); err != nil {
		return 0, fmt.Errorf("log rows: %w", err)
	}
	// The histories and links before the objects and deleted objects that name their uids.
	ids := slices.Concat(cascadeByUIDs(), historyByUIDs(), linkTables,
		[]stmtID{stmtDeleteObjects, stmtDeleteDeletedObjects})
	if err := deleteByUIDs(ctx, st, ids, uids); err != nil {
		return 0, fmt.Errorf("delete rows: %w", err)
	}
	return len(uids), nil
}

// returnedUIDs runs a statement that answers uids, a SELECT or a DELETE ... RETURNING uid, and
// returns them.
//
// Drained to the end, and Err checked: the delete runs whether or not its rows are read, so
// a short read yields a short uid list and orphans every row the caller deletes by it —
// silently, since the delete itself succeeded.
func returnedUIDs(ctx context.Context, st stmts, id stmtID, args ...any) ([]string, error) {
	rows, err := st.Query(ctx, id, args...)
	if err != nil {
		return nil, err
	}
	uids := []string{}
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil { // coverage:ignore uid is a STRICT table's primary key, never NULL
			rows.Close()
			return nil, err
		}
		uids = append(uids, uid)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil { // coverage:ignore RETURNING makes every change at the first step, which Query takes
		return nil, err
	}
	return uids, nil
}

// deleteByUIDs runs each statement of ids, a delete of every row of a bound uid list, on uids.
func deleteByUIDs(ctx context.Context, st stmts, ids []stmtID, uids []string) error {
	uidsJSON, err := rowsJSON(uids)
	if err != nil { // coverage:ignore a list of strings always marshals
		return err
	}
	for _, id := range ids {
		if _, err := st.Exec(ctx, id, uidsJSON); err != nil {
			return err
		}
	}
	return nil
}

// rowsJSON is rows as the one JSON array a statement binds, `[]` for none: a nil slice
// marshals to `null`, and json_each('null') yields one all-NULL row.
func rowsJSON[T any](rows []T) (string, error) {
	if len(rows) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(rows)
	return string(b), err
}

// writerVersion is the version of what a write derives from a body: the objects columns
// and the side tables. It is not the release's version: bump it only when that derivation
// changes, so a relist rewrites each object whose rows an older build wrote, though its body
// has not moved. A kind that resumes from its cookie lists nothing, so a bump in a release
// ships with a migration that deletes the affected kinds' cookies.
const writerVersion = 4

// runningImageWriterVersion is the first writerVersion that stores a container's running_image.
const runningImageWriterVersion = 2

// nullIfEmpty writes NULL for an empty string, so an absent reading reads as absence
// rather than as a value of "".
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
