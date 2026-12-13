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
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
)

// body decodes a projected row's stored JSON back into a map.
func body(t *testing.T, row objectRow) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(row.RawJSON, &out))
	return out
}

func TestProjectReadsTheIdentityColumns(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{
			"uid": "uid-1", "name": "api-0", "namespace": "prod",
			"resourceVersion": "42", "generation": int64(3),
			"creationTimestamp": "2026-08-01T00:00:00Z",
			"labels":            map[string]any{"app": "api"},
		},
	})

	row, err := projectObject(u, nil)

	require.NoError(t, err)
	assert.Equal(t, "uid-1", row.UID)
	assert.Equal(t, "prod", row.Namespace)
	assert.Equal(t, "api-0", row.Name)
	assert.Equal(t, "42", row.ResourceVersion)
	assert.Equal(t, int64(3), row.Generation)
	assert.NotZero(t, row.CreatedAt)
	assert.Equal(t, map[string]string{"app": "api"}, row.Labels)
}

// managedFields and the kubectl last-applied annotation are roughly half a typical
// object's bytes and nothing reads them — stripping is what lets the stored body be
// served verbatim.
func TestProjectStripsServerNoise(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{
			"uid": "uid-1", "name": "cm",
			"managedFields": []any{map[string]any{"manager": "kubectl"}},
			"annotations": map[string]any{
				"kubectl.kubernetes.io/last-applied-configuration": "{}",
			},
		},
	})

	row, err := projectObject(u, nil)

	require.NoError(t, err)
	meta := body(t, row)["metadata"].(map[string]any)
	assert.NotContains(t, meta, "managedFields")
	// The annotations map emptied by that removal is noise of its own.
	assert.NotContains(t, meta, "annotations")
}

// The cache file must never hold the cluster's credentials. Keys survive so a UI can
// list what a Secret holds.
func TestProjectRedactsSecretValues(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata":   map[string]any{"uid": "uid-1", "name": "creds"},
		"data":       map[string]any{"password": "aHVudGVyMg=="},
		"stringData": map[string]any{"password": "hunter2"},
	})

	row, err := projectObject(u, nil)

	require.NoError(t, err)
	stored := body(t, row)
	assert.Equal(t, map[string]any{"password": redactedValue}, stored["data"])
	assert.NotContains(t, stored, "stringData")
	// The caller's body is the live watch object; projecting must not mutate it.
	assert.Equal(t, "hunter2", u.Object["stringData"].(map[string]any)["password"])
}

// Redaction reads the BODY's own kind, so it cannot be bypassed by how the collection
// was addressed.
func TestProjectRedactsOnlyCoreSecrets(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "example.com/v1", "kind": "Secret",
		"metadata": map[string]any{"uid": "uid-1", "name": "not-a-secret"},
		"data":     map[string]any{"password": "kept"},
	})

	row, err := projectObject(u, nil)

	require.NoError(t, err)
	assert.Equal(t, map[string]any{"password": "kept"}, body(t, row)["data"])
}

// A CRD that inlines a credential rather than referencing one is redacted at the path its
// own schema names, and the rest of the body is left intact.
func TestProjectRedactsInlineCRDCredentials(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"uid": "uid-1", "name": "tls"},
		"spec": map[string]any{
			"dnsNames":  []any{"api.example.com"},
			"keystores": map[string]any{"jks": map[string]any{"create": true, "password": "hunter2"}},
		},
	})

	row, err := projectObject(u, nil)

	require.NoError(t, err)
	jks := body(t, row)["spec"].(map[string]any)["keystores"].(map[string]any)["jks"].(map[string]any)
	assert.Equal(t, redactedValue, jks["password"])
	assert.Equal(t, true, jks["create"], "the rest of the body survives")
}

// A map-valued entry keeps its keys, so a reader can still list what the object holds.
func TestProjectRedactsCRDCredentialMapValuesKeepingKeys(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "grafana.integreatly.org/v1beta1", "kind": "GrafanaDatasource",
		"metadata": map[string]any{"uid": "uid-1", "name": "prom"},
		"spec": map[string]any{"datasource": map[string]any{
			"jsonData":       map[string]any{"timeInterval": "5s"},
			"secureJsonData": map[string]any{"basicAuthPassword": "hunter2"},
		}},
	})

	row, err := projectObject(u, nil)

	require.NoError(t, err)
	ds := body(t, row)["spec"].(map[string]any)["datasource"].(map[string]any)
	assert.Equal(t, map[string]any{"basicAuthPassword": redactedValue}, ds["secureJsonData"])
	assert.Equal(t, map[string]any{"timeInterval": "5s"}, ds["jsonData"], "configuration is not a credential")
}

// A redaction whose path the body does not carry is a no-op, not an invented field.
func TestSanitizeLeavesABodyMissingARedactedPath(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"uid": "uid-1", "name": "tls"},
		"spec":     map[string]any{"dnsNames": []any{"api.example.com"}},
	})

	got := sanitize(u, nil)

	assert.NotContains(t, got.Object["spec"], "keystores")
}

func TestProjectKeepsOnlyOwnerRefsThatCarryAUID(t *testing.T) {
	t.Parallel()

	yes := true
	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": "uid-1", "name": "api-0", "ownerReferences": []any{
			map[string]any{"uid": "owner-1", "controller": yes},
			map[string]any{"name": "no-uid"},
		}},
	})

	row, err := projectObject(u, nil)

	require.NoError(t, err)
	assert.Equal(t, []ownerRef{{UID: "owner-1", IsController: true}}, row.OwnerRefs)
}

// A body with no UID is unkeyable: nothing could address the row later, and a delta
// for it would book progress against a row that was never written.
func TestProjectRefusesAnObjectWithNoUID(t *testing.T) {
	t.Parallel()

	_, err := projectObject(obj(map[string]any{"apiVersion": "v1", "kind": "Pod"}), nil)

	assert.Error(t, err)
}

func TestProjectRefusesAnEmptyBody(t *testing.T) {
	t.Parallel()

	_, err := projectObject(&unstructured.Unstructured{}, nil)

	assert.Error(t, err)
}

// podWith builds a Pod carrying the given owner references and labels. A nil for either
// is the shape apimachinery hands back for an object that has none.
func podWith(uid string, owners []any, labels map[string]any) *unstructured.Unstructured {
	meta := map[string]any{"uid": uid, "name": "api-0", "namespace": "prod", "resourceVersion": "1"}
	if owners != nil {
		meta["ownerReferences"] = owners
	}
	if labels != nil {
		meta["labels"] = labels
	}
	return obj(map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta})
}

// atVersion is u at resourceVersion rv: a write of the version the cache holds touches only
// its stamp.
func atVersion(u *unstructured.Unstructured, rv string) *unstructured.Unstructured {
	u.SetResourceVersion(rv)
	return u
}

// owner is one ownerReferences entry.
func owner(uid string, controller bool) map[string]any {
	return map[string]any{"uid": uid, "apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "rs", "controller": controller}
}

func TestInsertRoundTripsEveryOwnerRef(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	u := podWith("uid-1", []any{owner("o-1", true), owner("o-2", false), owner("o-3", false)}, nil)

	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added, u))

	assert.Equal(t, 3, countRows(t, s, `SELECT COUNT(*) FROM owner_refs WHERE child_uid='uid-1'`))
	assert.Equal(t, 1, countRows(t, s,
		`SELECT is_controller FROM owner_refs WHERE child_uid='uid-1' AND owner_uid='o-1'`))
	assert.Zero(t, countRows(t, s,
		`SELECT is_controller FROM owner_refs WHERE child_uid='uid-1' AND owner_uid='o-2'`))
}

// The insert upserts, so only the DELETE ahead of it can retire an edge the object dropped.
func TestInsertDropsAnOwnerRefTheObjectNoLongerCarries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added,
		podWith("uid-1", []any{owner("o-1", true), owner("o-2", false)}, nil)))

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified,
		atVersion(podWith("uid-1", []any{owner("o-1", true)}, nil), "2")))

	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM owner_refs WHERE child_uid='uid-1'`))
}

// The nil guard: OwnerRefs is built by append, so an object with no owner marshals to
// `null`, and json_each('null') yields one all-NULL row — a NOT NULL violation under
// STRICT, inside the relist page's transaction, for every unowned object in the cluster.
func TestInsertTakesAnObjectWithNoOwnerRefs(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added,
		podWith("uid-1", nil, nil)))

	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM owner_refs WHERE child_uid='uid-1'`))
}

func TestInsertRoundTripsEveryLabel(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	u := podWith("uid-1", nil, map[string]any{"app": "api", "tier": "web", "env": "prod"})

	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added, u))

	assert.Equal(t, 3, countRows(t, s, `SELECT COUNT(*) FROM labels WHERE object_uid='uid-1'`))
	assert.Equal(t, 1, countRows(t, s,
		`SELECT COUNT(*) FROM labels WHERE object_uid='uid-1' AND key='tier' AND value='web'`))
}

// The insert upserts, so only the DELETE ahead of it can retire a label the object dropped.
func TestInsertDropsALabelTheObjectNoLongerCarries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added,
		podWith("uid-1", nil, map[string]any{"app": "api", "tier": "web"})))

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified,
		atVersion(podWith("uid-1", nil, map[string]any{"app": "api"}), "2")))

	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM labels WHERE object_uid='uid-1'`))
}

// The other half of the nil guard: an unlabelled object's Labels is the nil map
// apimachinery returns, which marshals to `null` exactly as the ref slice does.
func TestInsertTakesAnObjectWithNoLabels(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added,
		podWith("uid-1", nil, nil)))

	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM labels WHERE object_uid='uid-1'`))
}

// objects.phase is the object's status.phase, and NULL for an object without one.
func TestAnObjectRowCarriesItsPhase(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-pod", "api-0", "1")))
	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Added, obj(map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"uid": "uid-dep", "name": "api", "resourceVersion": "1"},
	})))

	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects WHERE uid = 'uid-pod' AND phase = 'Running'`))
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects WHERE uid = 'uid-dep' AND phase IS NULL`))
}

// A body carrying a value JSON cannot represent is skipped, not fatal: a relist drops it
// until the next pass, where failing would hand the same body back forever.
func TestProjectObjectRefusesABodyThatWillNotMarshal(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": "uid-1", "name": "api-0"},
		// A float64 the copier carries happily and the encoder rejects.
		"spec": map[string]any{"weight": math.NaN()},
	})

	_, err := projectObject(u, nil)

	assert.ErrorIs(t, err, errUnprojectable)
}

// A value we cannot read is a value we cannot prove is safe: the field goes, rather than
// being stored because it did not parse.
func TestSanitizeDropsASecretWhoseDataIsNotAMap(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"uid": "uid-1", "name": "creds"},
		"data":     "not-a-map",
	})

	got := sanitize(u, nil)

	assert.NotContains(t, got.Object, "data")
}

func TestSanitizeDropsAPasswordThatIsNotAString(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"uid": "uid-1", "name": "tls"},
		"spec": map[string]any{"keystores": map[string]any{
			"jks": map[string]any{"password": map[string]any{"value": "hunter2"}},
		}},
	})

	got := sanitize(u, nil)

	jks, _, err := unstructured.NestedMap(got.Object, "spec", "keystores", "jks")
	require.NoError(t, err)
	assert.NotContains(t, jks, "password")
}

// The discrimination is the err a Nested* read returns, not its found boolean: "absent"
// and "there but unreadable" are the same boolean, and only one of them is safe to skip.
// Collapse this back into !ok and the two cases above store the value again.
func TestNestedReadsDistinguishAnAbsentPathFromAnUnreadableOne(t *testing.T) {
	t.Parallel()

	body := map[string]any{"data": "not-a-map"}

	_, missing, missingErr := unstructured.NestedMap(body, "absent")
	_, present, presentErr := unstructured.NestedMap(body, "data")

	assert.False(t, missing)
	assert.NoError(t, missingErr)
	assert.False(t, present)
	assert.Error(t, presentErr, "a wrong-typed value is reported by the error alone")
}

// Redaction reads the body's own group and kind, so a Secret mirrored under some other
// kind's worker is still redacted, and a body that merely claims a redacted kind's name in
// another group is not.
func TestSanitizeRedactsByTheBodysOwnGroupAndKind(t *testing.T) {
	t.Parallel()

	secret := sanitize(obj(map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"uid": "uid-1", "name": "creds"},
		"data":     map[string]any{"password": "aHVudGVyMg=="},
	}), nil)
	lookalike := sanitize(obj(map[string]any{
		"apiVersion": "example.com/v1", "kind": "Secret",
		"metadata": map[string]any{"uid": "uid-2", "name": "creds"},
		"data":     map[string]any{"password": "aHVudGVyMg=="},
	}), nil)

	assert.Equal(t, map[string]any{"password": redactedValue}, secret.Object["data"])
	assert.Equal(t, map[string]any{"password": "aHVudGVyMg=="}, lookalike.Object["data"])
}

// writeSeq is one object's stamp, and 0 when the row is gone.
func writeSeq(t *testing.T, s *Store, uid string) int64 {
	t.Helper()
	return int64(countRows(t, s, `SELECT COALESCE(MAX(write_seq), 0) FROM objects WHERE uid = ?`, uid))
}

// The stamp is what a reader resumes from: it must move for a write that changed the
// object, and stay put for one that did not.
func TestAnObjectIsStampedWithItsWritePosition(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))
	first := writeSeq(t, s, "uid-1")
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("uid-1", "api-0", "42")))
	same := writeSeq(t, s, "uid-1")
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("uid-1", "api-0", "43")))
	moved := writeSeq(t, s, "uid-1")

	assert.Positive(t, first)
	assert.Equal(t, first, same, "the same body carries no news")
	assert.Greater(t, moved, first, "a new resourceVersion is a change")
}

// Nothing upstream rejects a body with no resourceVersion, and an empty one is equal to
// itself forever — so the body decides. A changed one must move the stamp, or the row
// would keep the stamp of its first write and no reader past that position would see it.
func TestAnObjectWithNoResourceVersionMovesWithItsBody(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "")))
	first := writeSeq(t, s, "uid-1")

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("uid-1", "api-0", "")))
	assert.Equal(t, first, writeSeq(t, s, "uid-1"), "the same body")

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, podInPhase("uid-1", "", "Pending")))
	assert.Greater(t, writeSeq(t, s, "uid-1"), first, "a changed body")
}

// A CRD's conversion or defaults can change the body the server returns while its version
// stays. The new body is written whole, and its stamp moves, since a reader reads the body.
func TestABodyThatChangedUnderItsVersionIsWrittenAndMoves(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, podWith("uid-1", nil, map[string]any{"app": "api"}))
	first := writeSeq(t, s, "uid-1")

	relist(t, s, podKind, podWith("uid-1", nil, map[string]any{"app": "web"}))

	assert.Equal(t, [][]any{{"app", "web"}}, labelsOf(t, s, "uid-1"))
	assert.Greater(t, writeSeq(t, s, "uid-1"), first)
}

// The upsert rewrites api_version and kind, so the stamp has to move when they do: a
// preferred-version flip reaching the write path before the old kind's rows are cleared
// would otherwise leave the row below every reader of the kind it now belongs to, with no
// delete logged under the kind it left.
func TestAnObjectThatChangesKindMovesItsStamp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	renamed := Kind{APIVersion: "v1beta1", Kind: "Pod", Resource: "pods"}

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))
	first := writeSeq(t, s, "uid-1")
	require.NoError(t, s.ApplyChange(ctx, renamed, watch.Modified, pod("uid-1", "api-0", "42")))

	assert.Greater(t, writeSeq(t, s, "uid-1"), first)
}

// A relist rewrites every row of a kind. Moving the stamp on each rewrite would turn a
// cold list into one change per object, and a reader would take all of them to learn
// that nothing moved.
func TestARelistThatChangesNothingLeavesEveryStamp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	rows := []*unstructured.Unstructured{pod("uid-1", "api-0", "42"), pod("uid-2", "api-1", "43")}
	session := beginReplace(t, s, podKind)
	require.NoError(t, session.WritePage(ctx, rows))
	_, err := session.Commit(ctx, "100")
	require.NoError(t, err)
	before := []int64{writeSeq(t, s, "uid-1"), writeSeq(t, s, "uid-2")}

	again := beginReplace(t, s, podKind)
	require.NoError(t, again.WritePage(ctx, rows))
	_, err = again.Commit(ctx, "101")
	require.NoError(t, err)

	assert.Equal(t, before, []int64{writeSeq(t, s, "uid-1"), writeSeq(t, s, "uid-2")})
	assert.NotZero(t, before[0])
}

// An object's edges are rewritten on every write, so a table that will not take them fails
// the write: a row whose labels or owners silently stopped being written would serve stale
// edges for as long as the object lived.
func TestInsertObjectRowReportsAnEdgeItCouldNotWrite(t *testing.T) {
	t.Parallel()

	for _, table := range []string{"owner_refs", "labels"} {
		t.Run(table, func(t *testing.T) {
			s := newTestStore(t)
			dropTable(t, s, table)

			err := s.ApplyChange(context.Background(), podKind, watch.Added, pod("uid-1", "api-0", "42"))

			assert.Error(t, err)
		})
	}
	// A Pod's containers and an object's conditions are rewritten the same way: the DELETE
	// failing, and the INSERT after a DELETE that worked. The object is seeded, since a
	// BEFORE DELETE trigger fires per row.
	for _, table := range []string{"containers", "conditions"} {
		for _, op := range []string{"DELETE", "INSERT"} {
			t.Run(table+" "+op, func(t *testing.T) {
				ctx := context.Background()
				s := newTestStore(t)
				require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, templatePod("v1", "uid-1")))
				failWrites(t, s, table, op)

				assert.Error(t, s.ApplyChange(ctx, podKind, watch.Modified, atVersion(templatePod("v1", "uid-1"), "2")))
			})
		}
	}
	// Each history, and the conditions it compares against, are part of the same write.
	for _, table := range []string{"phase_history", "condition_history", "container_status_history", "conditions"} {
		t.Run(table, func(t *testing.T) {
			s := newTestStore(t)
			dropTable(t, s, table)

			assert.Error(t, s.ApplyChange(context.Background(), podKind, watch.Added, templatePod("v1", "uid-1")))
		})
	}
	// A write of the held version touches the row, which can fail too.
	t.Run("objects touch", func(t *testing.T) {
		ctx := context.Background()
		s := newTestStore(t)
		require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))
		failWrites(t, s, "objects", "UPDATE")

		assert.Error(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("uid-1", "api-0", "42")))
	})
	// The references and the selector are side tables of the same write.
	t.Run("refs", func(t *testing.T) {
		s := newTestStore(t)
		dropTable(t, s, "refs")

		assert.Error(t, s.ApplyChange(context.Background(), podKind, watch.Added, pod("uid-1", "api-0", "42")))
	})
	for _, table := range []string{"selectors", "selector_terms"} {
		t.Run(table, func(t *testing.T) {
			s := newTestStore(t)
			dropTable(t, s, table)

			assert.Error(t, s.ApplyChange(context.Background(), serviceKind, watch.Added, service("svc", "1", map[string]any{"app": "web"})))
		})
	}
	t.Run("selectors insert", func(t *testing.T) {
		s := newTestStore(t)
		failWrites(t, s, "selectors", "INSERT")

		assert.Error(t, s.ApplyChange(context.Background(), serviceKind, watch.Added, service("svc", "1", map[string]any{"app": "web"})))
		assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM objects`), "the object went in without its selector")
	})
}

// The log is written before the row goes and in the same transaction, so a log that will
// not take the entry must fail the delete outright — the alternative is a row gone with no
// record that it went, which is the one thing a resuming reader cannot recover from.
func TestADeleteThatCannotBeLoggedFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))
	dropTable(t, s, "deletes")

	err := s.ApplyChange(ctx, podKind, watch.Deleted, pod("uid-1", "api-0", "42"))

	assert.Error(t, err)
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects`), "the row went unlogged")
}

// The same promise for the relist's prune, which takes every row the list did not carry.
func TestAPruneThatCannotBeLoggedFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))
	session := beginReplace(t, s, podKind)
	dropTable(t, s, "deletes")

	_, err := session.Commit(ctx, "100")

	assert.Error(t, err)
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects`), "the rows went unlogged")
}

// changedAt is one object's changed_at, and 0 when the row is gone.
func changedAt(t *testing.T, s *Store, uid string) int64 {
	t.Helper()
	return int64(countRows(t, s, `SELECT COALESCE(MAX(changed_at), 0) FROM objects WHERE uid = ?`, uid))
}

// changed_at is the clock as read at the write that last changed the row, so it agrees
// with write_seq on what a change is: a rewrite of the same body keeps it, and a new body or
// a new identity moves it to that write's clock. updated_at is the relist's mark, forced
// upward, so a clock set back leaves changed_at below it.
func TestChangedAtMovesOnlyWhenTheRowChanges(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	var clock int64
	openFileOf(t, s).now = func() int64 { return clock }
	updatedAt := func() int64 {
		return int64(countRows(t, s, `SELECT updated_at FROM objects WHERE uid = 'uid-1'`))
	}

	clock = 1000
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "42")))
	assert.Equal(t, int64(1000), changedAt(t, s, "uid-1"), "the first write is a change")

	clock = 2000
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("uid-1", "api-0", "42")))
	relist(t, s, podKind, pod("uid-1", "api-0", "42"))
	assert.Equal(t, int64(1000), changedAt(t, s, "uid-1"), "a rewrite of the same body")
	assert.Greater(t, updatedAt(), int64(1000))

	clock = 500
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("uid-1", "api-0", "43")))
	assert.Equal(t, int64(500), changedAt(t, s, "uid-1"), "a new body, under a clock set back")
	assert.Greater(t, updatedAt(), int64(2000), "the mark keeps rising")

	clock = 3000
	renamed := Kind{APIVersion: "v1beta1", Kind: "Pod", Resource: "pods"}
	require.NoError(t, s.ApplyChange(ctx, renamed, watch.Modified, pod("uid-1", "api-0", "43")))
	assert.Equal(t, int64(3000), changedAt(t, s, "uid-1"), "a new identity")
}

// labelsOf is uid's labels as the labels table holds them.
func labelsOf(t *testing.T, s *Store, uid string) [][]any {
	t.Helper()
	return rowsOf(t, s, `SELECT key, value FROM labels WHERE object_uid = ? ORDER BY key`, uid)
}

// relist writes bodies as one relist page of k and commits it, pruning every object of k it
// does not carry.
func relist(t *testing.T, s *Store, k Kind, bodies ...*unstructured.Unstructured) {
	t.Helper()
	session := beginReplace(t, s, k)
	require.NoError(t, session.WritePage(context.Background(), bodies))
	_, err := session.Commit(context.Background(), "9")
	require.NoError(t, err)
}

// A relist that finds the body the cache holds moves only the object's stamp, so the prune
// keeps it and nothing derived from the body is written again: the label row deleted below
// stays gone, where a rewrite would put it back.
func TestAWriteOfTheHeldBodyTouchesOnlyItsStamp(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, podWith("uid-1", nil, map[string]any{"app": "api"}))
	before := countRows(t, s, `SELECT updated_at FROM objects WHERE uid = 'uid-1'`)
	_, err := db(t, s).ExecContext(context.Background(), `DELETE FROM labels`)
	require.NoError(t, err)

	relist(t, s, podKind, podWith("uid-1", nil, map[string]any{"app": "api"}))

	assert.Empty(t, labelsOf(t, s, "uid-1"))
	assert.Greater(t, countRows(t, s, `SELECT updated_at FROM objects WHERE uid = 'uid-1'`), before)
}

// A row an older build derived is written whole at its next relist, though its body has not
// moved: the label row deleted below comes back. The body is the same, so no reader is told
// of a change, with a resourceVersion or without one.
func TestARowAnOlderBuildDerivedIsRewritten(t *testing.T) {
	t.Parallel()

	for _, rv := range []string{"1", ""} {
		t.Run("version "+rv, func(t *testing.T) {
			s := newTestStore(t)
			body := func() *unstructured.Unstructured {
				return atVersion(podWith("uid-1", nil, map[string]any{"app": "api"}), rv)
			}
			applyAll(t, s, podKind, body())
			seq, changed := writeSeq(t, s, "uid-1"), changedAt(t, s, "uid-1")
			_, err := db(t, s).ExecContext(context.Background(), `DELETE FROM labels; UPDATE objects SET writer_version = 0`)
			require.NoError(t, err)

			relist(t, s, podKind, body())

			assert.Equal(t, [][]any{{"app", "api"}}, labelsOf(t, s, "uid-1"))
			assert.Equal(t, writerVersion, countRows(t, s, `SELECT writer_version FROM objects WHERE uid = 'uid-1'`))
			assert.Equal(t, seq, writeSeq(t, s, "uid-1"))
			assert.Equal(t, changed, changedAt(t, s, "uid-1"))
		})
	}
}

// fingerprintOf is value's fingerprint under testKey.
func fingerprintOf(value any) string {
	return NewFingerprinter(testKey()).forBody().fingerprintValue(value)
}

// secret is a core Secret whose data holds each value, base64-encoded as the server sends it.
func secret(uid, rv string, data map[string]any) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"uid": uid, "name": "creds-" + uid, "namespace": "shop", "resourceVersion": rv},
		"data":     data,
	})
}

// certificate is a cert-manager Certificate with a literal JKS keystore password.
func certificate(uid, rv, password string) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"uid": uid, "name": "tls", "namespace": "shop", "resourceVersion": rv},
		"spec": map[string]any{"keystores": map[string]any{
			"jks": map[string]any{"create": true, "password": password},
		}},
	})
}

// datasource is a GrafanaDatasource whose secureJsonData is secure.
func datasource(uid, rv string, secure map[string]any) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "grafana.integreatly.org/v1beta1", "kind": "GrafanaDatasource",
		"metadata": map[string]any{"uid": uid, "name": "prom", "namespace": "shop", "resourceVersion": rv},
		"spec": map[string]any{"datasource": map[string]any{
			"jsonData":       map[string]any{"timeInterval": "5s"},
			"secureJsonData": secure,
		}},
	})
}

func TestSanitizeFingerprintsEachSecretValueKeepingItsKey(t *testing.T) {
	t.Parallel()

	got := sanitize(secret("uid-1", "1", map[string]any{
		"username": "YWRtaW4=",     // admin
		"password": "aHVudGVyMg==", // hunter2
	}), NewFingerprinter(testKey()))

	assert.Equal(t, map[string]any{
		"username": fingerprintOf("admin"),
		"password": fingerprintOf("hunter2"),
	}, got.Object["data"])
}

// A Secret's password and a keystore's password that hold the same text get the same fingerprint.
func TestTheSameTextInASecretAndAKeystoreGetsTheSameFingerprint(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey())
	s := sanitize(secret("uid-1", "1", map[string]any{"password": "aHVudGVyMg=="}), fp)
	c := sanitize(certificate("uid-2", "1", "hunter2"), fp)

	jks, _, err := unstructured.NestedMap(c.Object, "spec", "keystores", "jks")
	require.NoError(t, err)
	assert.Equal(t, s.Object["data"].(map[string]any)["password"], jks["password"])
	assert.Equal(t, true, jks["create"], "the rest of the body survives")
}

// secureJsonData's values may be any JSON: each is fingerprinted by its JSON, keys kept.
func TestSanitizeFingerprintsADatasourcesSecureValuesByTheirJSON(t *testing.T) {
	t.Parallel()

	got := sanitize(datasource("uid-1", "1", map[string]any{
		"basicAuthPassword": "hunter2",
		"port":              int64(5),
	}), NewFingerprinter(testKey()))

	ds, _, err := unstructured.NestedMap(got.Object, "spec", "datasource")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"basicAuthPassword": fingerprintOf("hunter2"),
		"port":              fingerprintOf(int64(5)),
	}, ds["secureJsonData"])
	assert.Equal(t, map[string]any{"timeInterval": "5s"}, ds["jsonData"])
}

// A fingerprint of nothing would say the same thing in more bytes.
func TestSanitizeStoresAnEmptyValueAsItIs(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey())

	s := sanitize(secret("uid-1", "1", map[string]any{"empty": ""}), fp)
	assert.Equal(t, map[string]any{"empty": ""}, s.Object["data"])

	d := sanitize(datasource("uid-2", "1", map[string]any{
		"s": "", "null": nil, "object": map[string]any{}, "list": []any{},
	}), fp)
	secure, _, err := unstructured.NestedMap(d.Object, "spec", "datasource", "secureJsonData")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"s": "", "null": nil, "object": map[string]any{}, "list": []any{}}, secure)

	none := sanitize(datasource("uid-3", "1", map[string]any{}), fp)
	secure, _, err = unstructured.NestedMap(none.Object, "spec", "datasource", "secureJsonData")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{}, secure)

	c := sanitize(certificate("uid-4", "1", ""), fp)
	password, _, err := unstructured.NestedString(c.Object, "spec", "keystores", "jks", "password")
	require.NoError(t, err)
	assert.Empty(t, password)
}

// With no fingerprinter the body is today's, byte for byte: every value is the bare mark, an
// empty one included.
func TestSanitizeWithNoFingerprinterStoresTheBareMark(t *testing.T) {
	t.Parallel()

	got := sanitize(secret("uid-1", "1", map[string]any{"password": "aHVudGVyMg==", "empty": ""}), nil)

	assert.Equal(t, map[string]any{"password": redactedValue, "empty": redactedValue}, got.Object["data"])
}

// A field the redactor cannot read is dropped with a fingerprinter as without one.
func TestSanitizeWithAFingerprinterStillDropsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey())
	s := sanitize(obj(map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"uid": "uid-1", "name": "creds"},
		"data":     "not-a-map",
	}), fp)
	assert.NotContains(t, s.Object, "data")

	c := sanitize(obj(map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"uid": "uid-2", "name": "tls"},
		"spec": map[string]any{"keystores": map[string]any{
			"jks": map[string]any{"password": map[string]any{"value": "hunter2"}},
		}},
	}), fp)
	jks, _, err := unstructured.NestedMap(c.Object, "spec", "keystores", "jks")
	require.NoError(t, err)
	assert.NotContains(t, jks, "password")
}

// The bad bytes are the server's never to send, so the write does not fail over them.
func TestASecretValueThatIsNotBase64IsStoredAsTheFingerprintOfItsText(t *testing.T) {
	t.Parallel()

	row, err := projectObject(secret("uid-1", "1", map[string]any{"password": "aHVudGVy!!!"}), NewFingerprinter(testKey()))

	require.NoError(t, err)
	assert.Equal(t, map[string]any{"password": fingerprintOf("aHVudGVy!!!")}, body(t, row)["data"])
}

// body_hash is the stored body's, fingerprints included: a relist under the key that
// fingerprinted a row finds the same hash and takes the touch.
func TestTheBodyHashIsOfTheStoredBody(t *testing.T) {
	t.Parallel()

	u := secret("uid-1", "1", map[string]any{"password": "aHVudGVyMg=="})
	for _, fingerprinter := range []*Fingerprinter{nil, NewFingerprinter(testKey())} {
		row, err := projectObject(u, fingerprinter)
		require.NoError(t, err)

		want := sha256.Sum256(row.RawJSON)
		assert.Equal(t, want[:], row.bodyHash)
	}
}

// stamps is uid's write_seq and changed_at.
func stamps(t *testing.T, s *Store, uid string) [2]int64 {
	t.Helper()
	return [2]int64{writeSeq(t, s, uid), changedAt(t, s, uid)}
}

// dataOf is uid's stored Secret data.
func dataOf(t *testing.T, s *Store, uid string) any {
	t.Helper()
	return storedBody(t, s, uid)["data"]
}

// keystorePasswordOf is uid's stored JKS keystore password.
func keystorePasswordOf(t *testing.T, s *Store, uid string) any {
	t.Helper()
	spec := storedBody(t, s, uid)["spec"].(map[string]any)
	return spec["keystores"].(map[string]any)["jks"].(map[string]any)["password"]
}

// An unchanged Secret relisted under the key that fingerprinted it takes the touch: the name
// changed below stays as it is, where a rewrite would put the body's back.
func TestAnUnchangedSecretRelistedUnderItsKeyIsOnlyTouched(t *testing.T) {
	t.Parallel()

	s, _ := newFingerprintedTestStore(t, NewFingerprinter(testKey()))
	u := secret("uid-1", "1", map[string]any{"password": "aHVudGVyMg=="})
	applyAll(t, s, secretKind, u)
	before := stamps(t, s, "uid-1")
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE objects SET name = 'touched only'`)
	require.NoError(t, err)

	relist(t, s, secretKind, u)

	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects WHERE name = 'touched only'`))
	assert.Equal(t, before, stamps(t, s, "uid-1"))
}

// A fingerprint is part of the body, so a new key is a change to every redacted value: the next
// relist writes the new fingerprints and moves both stamps, as it does when a key first
// arrives.
func TestARelistUnderANewKeyRewritesTheFingerprintsAndMovesTheStamps(t *testing.T) {
	t.Parallel()

	for name, from := range map[string]*Fingerprinter{"no key": nil, "another key": NewFingerprinter(otherKey())} {
		t.Run(name, func(t *testing.T) {
			s, current := newFingerprintedTestStore(t, from)
			var clock int64 = 1000
			openFileOf(t, s).now = func() int64 { return clock }
			u := secret("uid-1", "1", map[string]any{"password": "aHVudGVyMg=="})
			applyAll(t, s, secretKind, u)
			before := stamps(t, s, "uid-1")

			clock = 2000
			current.Store(NewFingerprinter(testKey()))
			relist(t, s, secretKind, u)

			assert.Equal(t, map[string]any{"password": fingerprintOf("hunter2")}, dataOf(t, s, "uid-1"))
			after := stamps(t, s, "uid-1")
			assert.Greater(t, after[0], before[0])
			assert.Equal(t, int64(2000), after[1])
		})
	}
}

// With no key, a row is stored with the bare mark, whatever fingerprinted it before.
func TestAKeylessRelistStoresTheBareMark(t *testing.T) {
	t.Parallel()

	s, current := newFingerprintedTestStore(t, NewFingerprinter(testKey()))
	applyAll(t, s, certificateKind, certificate("uid-1", "1", "hunter2"))

	current.Store(nil)
	relist(t, s, certificateKind, certificate("uid-1", "1", "hunter2"))

	assert.Equal(t, redactedValue, keystorePasswordOf(t, s, "uid-1"))
}

func TestAChangedSecretValueMovesBothStampsAndOnlyItsOwnFingerprint(t *testing.T) {
	t.Parallel()

	s, _ := newFingerprintedTestStore(t, NewFingerprinter(testKey()))
	var clock int64 = 1000
	openFileOf(t, s).now = func() int64 { return clock }
	applyAll(t, s, secretKind, secret("uid-1", "1", map[string]any{
		"username": "YWRtaW4=", "password": "aHVudGVyMg==",
	}))
	before := stamps(t, s, "uid-1")

	clock = 2000
	applyAll(t, s, secretKind, secret("uid-1", "2", map[string]any{
		"username": "YWRtaW4=", "password": "aHVudGVyMw==", // hunter3
	}))

	assert.Equal(t, map[string]any{"username": fingerprintOf("admin"), "password": fingerprintOf("hunter3")}, dataOf(t, s, "uid-1"))
	after := stamps(t, s, "uid-1")
	assert.Greater(t, after[0], before[0])
	assert.Equal(t, int64(2000), after[1])
}

// A Pod has nothing to redact, so a key changes nothing about its relist: the label row
// deleted below stays gone, where a rewrite would put it back.
func TestAnUnchangedPodRelistedWithAKeyIsOnlyTouched(t *testing.T) {
	t.Parallel()

	s, _ := newFingerprintedTestStore(t, NewFingerprinter(testKey()))
	applyAll(t, s, podKind, podWith("uid-1", nil, map[string]any{"app": "api"}))
	_, err := db(t, s).ExecContext(context.Background(), `DELETE FROM labels`)
	require.NoError(t, err)

	relist(t, s, podKind, podWith("uid-1", nil, map[string]any{"app": "api"}))

	assert.Empty(t, labelsOf(t, s, "uid-1"))
}

// everyColumn is every value of every column of every table in s's file, as text, a
// compressed body inflated.
func everyColumn(t *testing.T, s *Store) []string {
	t.Helper()
	ctx := context.Background()
	tables := column(rowsOf(t, s, `SELECT name FROM sqlite_master WHERE type = 'table'`), 0)
	var out []string
	for _, name := range tables {
		rows, err := db(t, s).QueryContext(ctx, `SELECT * FROM "`+name.(string)+`"`)
		require.NoError(t, err)
		cols, err := rows.Columns()
		require.NoError(t, err)
		for rows.Next() {
			values := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			require.NoError(t, rows.Scan(ptrs...))
			for _, v := range values {
				switch v := v.(type) {
				case []byte:
					if raw, err := decompressRaw(v); err == nil {
						out = append(out, string(raw))
					}
					out = append(out, string(v))
				case string:
					out = append(out, v)
				}
			}
		}
		require.NoError(t, errors.Join(rows.Err(), rows.Close()))
	}
	return out
}

// assertNoColumnHolds fails if any column of s's file holds any of values.
func assertNoColumnHolds(t *testing.T, s *Store, values ...string) {
	t.Helper()
	for _, cell := range everyColumn(t, s) {
		for _, v := range values {
			assert.NotContains(t, cell, v)
		}
	}
}

// What the redaction table names never reaches the cache file, in any table: not when an
// object is written, not when its credentials change, and not once it is deleted.
func TestNoRedactedValueReachesTheCacheFile(t *testing.T) {
	t.Parallel()

	s, _ := newFingerprintedTestStore(t, NewFingerprinter(testKey()))
	ctx := context.Background()
	write := func(rv, password, keystore, datasourcePassword string) {
		applyAll(t, s, secretKind, secret("uid-s", rv, map[string]any{
			"password": base64.StdEncoding.EncodeToString([]byte(password)),
		}))
		applyAll(t, s, certificateKind, certificate("uid-c", rv, keystore))
		applyAll(t, s, datasourceKind, datasource("uid-d", rv, map[string]any{
			"basicAuthPassword": datasourcePassword,
		}))
	}
	// withBase64 is vs and the base64 of each.
	withBase64 := func(vs ...string) []string {
		out := slices.Clone(vs)
		for _, v := range vs {
			out = append(out, base64.StdEncoding.EncodeToString([]byte(v)))
		}
		return out
	}
	first := withBase64("first-secret-password", "first-keystore-password", "first-datasource-password")
	second := withBase64("second-secret-password", "second-keystore-password", "second-datasource-password")

	write("1", "first-secret-password", "first-keystore-password", "first-datasource-password")
	assertNoColumnHolds(t, s, first...)

	write("2", "second-secret-password", "second-keystore-password", "second-datasource-password")
	assertNoColumnHolds(t, s, slices.Concat(first, second)...)

	for _, d := range []struct {
		k   Kind
		uid string
	}{{secretKind, "uid-s"}, {certificateKind, "uid-c"}, {datasourceKind, "uid-d"}} {
		require.NoError(t, s.ApplyChange(ctx, d.k, watch.Deleted, obj(map[string]any{
			"apiVersion": d.k.APIVersion, "kind": d.k.Kind,
			"metadata": map[string]any{"uid": d.uid, "name": "gone"},
		})))
	}
	assertNoColumnHolds(t, s, slices.Concat(first, second)...)
}

// The key is the install's, held in its file under <data> and in memory: neither it nor its
// base64 is written to the cache file, its WAL, or any column.
func TestTheFingerprintKeyNeverReachesTheCacheFile(t *testing.T) {
	t.Parallel()

	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	s, _ := newFingerprintedTestStore(t, NewFingerprinter(key))
	applyAll(t, s, secretKind, secret("uid-1", "1", map[string]any{"password": "aHVudGVyMg=="}))
	applyAll(t, s, certificateKind, certificate("uid-2", "1", "hunter2"))
	encoded := base64.StdEncoding.EncodeToString(key)

	path := openFileOf(t, s).path
	for _, p := range []string{path, path + "-wal"} {
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		assert.False(t, bytes.Contains(data, key), "%s holds the key", p)
		assert.False(t, bytes.Contains(data, []byte(encoded)), "%s holds the key's base64", p)
	}
	assertNoColumnHolds(t, s, string(key), encoded)
}

// benchmarkSecretPage relists page, a page of one kind the cache already holds, unchanged,
// under fingerprinter: the cost of a relist that writes each redacted body whole.
func benchmarkSecretPage(b *testing.B, fingerprinter *Fingerprinter, page []*unstructured.Unstructured) {
	b.Helper()
	s := newTestStore(b, WithFingerprinter(func() *Fingerprinter { return fingerprinter }))
	ctx := context.Background()
	relist := func() {
		session, err := s.BeginReplace(secretKind)
		require.NoError(b, err)
		require.NoError(b, session.WritePage(ctx, page))
		_, err = session.Commit(ctx, "1")
		require.NoError(b, err)
	}
	relist()
	for b.Loop() {
		relist()
	}
}

// The projection of one Pod of three containers and an init container, as each write of it
// projects it.
func BenchmarkProjectAPod(b *testing.B) {
	u := templatePod("v1", "pod-1")
	for b.Loop() {
		_, err := projectObject(u, nil)
		require.NoError(b, err)
	}
}

// A relist of 500 Secrets of a few short values each, unchanged, without a key and with one: each
// takes the touch, and fingerprinted hashes every value.
func BenchmarkWriteASecretPage(b *testing.B) {
	page := make([]*unstructured.Unstructured, 500)
	for i := range page {
		page[i] = secret(fmt.Sprintf("uid-%03d", i), "1", map[string]any{
			"username": "YWRtaW4=", "password": "aHVudGVyMg==", "host": "ZGIuc2hvcC5zdmM=",
		})
	}
	b.Run("without a key", func(b *testing.B) { benchmarkSecretPage(b, nil, page) })
	b.Run("with a key", func(b *testing.B) { benchmarkSecretPage(b, NewFingerprinter(testKey()), page) })
}

// helmRelease is a Helm release Secret whose one value is 1 MiB of base64.
func helmRelease(uid string) *unstructured.Unstructured {
	value := make([]byte, 3<<18) // 768 KiB, which base64 writes as 1 MiB
	for i := range value {
		value[i] = byte(i)
	}
	return secret(uid, "1", map[string]any{"release": base64.StdEncoding.EncodeToString(value)})
}

// The fingerprint of one Helm release's value, by itself: b.SetBytes makes the MB/s the cost of a
// fingerprint per MiB of base64.
func BenchmarkFingerprintAHelmRelease(b *testing.B) {
	value := helmRelease("uid-1").Object["data"].(map[string]any)["release"].(string)
	fp := NewFingerprinter(testKey()).forBody()
	b.SetBytes(int64(len(value)))
	for b.Loop() {
		fp.fingerprintSecretValue(value)
	}
}

// A relist of a page of 10 Helm release Secrets of 1 MiB each, unchanged, without a key and
// with one.
func BenchmarkWriteAHelmReleasePage(b *testing.B) {
	page := make([]*unstructured.Unstructured, 10)
	for i := range page {
		page[i] = helmRelease(fmt.Sprintf("uid-%02d", i))
	}
	b.Run("without a key", func(b *testing.B) { benchmarkSecretPage(b, nil, page) })
	b.Run("with a key", func(b *testing.B) { benchmarkSecretPage(b, NewFingerprinter(testKey()), page) })
}

// An object's controller is a column of its own row, read off its own ownerReferences.
func TestAnObjectsControllerIsWrittenWithIt(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	notController := owned(podKind, "uid-2", "api-1", "rs")
	notController.Object["metadata"].(map[string]any)["ownerReferences"].([]any)[0].(map[string]any)["controller"] = false
	applyAll(t, s, podKind, owned(podKind, "uid-1", "api-0", "rs"), notController, owned(podKind, "uid-3", "api-2", ""))

	assert.Equal(t, [][]any{{"uid-1", "rs"}, {"uid-2", nil}, {"uid-3", nil}},
		rowsOf(t, s, `SELECT uid, owner_uid FROM objects ORDER BY uid`))
}

// deletedObject is uid's deleted_objects row without its body: api_version, kind, namespace,
// name, owner_uid, node_name, created_at, relisted. Nil when it has none.
func deletedObject(t *testing.T, s *Store, uid string) []any {
	t.Helper()
	rows := rowsOf(t, s, `SELECT api_version, kind, namespace, name, owner_uid, node_name, created_at, is_relisted
		FROM deleted_objects WHERE uid = ?`, uid)
	if len(rows) == 0 {
		return nil
	}
	return rows[0]
}

// A watch delete leaves a row naming what the object was, at the delete's position and the
// clock as read.
func TestAWatchDeleteLeavesADeletedObject(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	openFileOf(t, s).now = func() int64 { return 5000 }
	applyAll(t, s, podKind, templatePod("v1", "uid-1"))

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, templatePod("v1", "uid-1")))

	assert.Equal(t, []any{"v1", "Pod", "prod", "api-7d9f8c6b5-uid-1", "rs-uid-1", "node-1",
		int64(1790503200000), int64(0)}, deletedObject(t, s, "uid-1"))
	assert.Equal(t, [][]any{{int64(5000), int64(1)}}, rowsOf(t, s, `
		SELECT d.deleted_at, d.seq = (SELECT MAX(seq) FROM deletes) FROM deleted_objects d`))
}

// A relist's prune leaves the same row, marked as found missing by a relist.
func TestARelistPruneLeavesADeletedObject(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, templatePod("v1", "uid-1"), templatePod("v1", "uid-2"))

	relist(t, s, podKind, templatePod("v1", "uid-2"))

	assert.Equal(t, []any{"v1", "Pod", "prod", "api-7d9f8c6b5-uid-1", "rs-uid-1", "node-1",
		int64(1790503200000), int64(1)}, deletedObject(t, s, "uid-1"))
	assert.Nil(t, deletedObject(t, s, "uid-2"))
}

// deletedBody is uid's kept body, decoded; nil when none was kept.
func deletedBody(t *testing.T, s *Store, uid string) map[string]any {
	t.Helper()
	rows := rowsOf(t, s, `SELECT raw_json FROM deleted_objects WHERE uid = ?`, uid)
	require.Len(t, rows, 1)
	if rows[0][0] == nil {
		return nil
	}
	raw, err := decompressRaw(rows[0][0].([]byte))
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// withNoise is u with an annotation of n random hex characters, which compress to about half.
func withNoise(u *unstructured.Unstructured, n int) *unstructured.Unstructured {
	noise := make([]byte, n/2)
	_, _ = rand.Read(noise)
	u.SetAnnotations(map[string]string{"noise": hex.EncodeToString(noise)})
	return u
}

// Only a top-level object keeps its last body, and only one under the size bound, whichever
// way it went.
func TestOnlyATopLevelObjectKeepsItsBody(t *testing.T) {
	t.Parallel()

	for name, remove := range map[string]func(t *testing.T, s *Store){
		"delete": func(t *testing.T, s *Store) {
			for _, uid := range []string{"top", "controlled", "large"} {
				require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, owned(podKind, uid, uid, "")))
			}
		},
		"prune": func(t *testing.T, s *Store) { relist(t, s, podKind) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			applyAll(t, s, podKind, owned(podKind, "top", "top", ""), owned(podKind, "controlled", "controlled", "rs"),
				withNoise(owned(podKind, "large", "large", ""), 200<<10))

			remove(t, s)

			assert.Equal(t, "top", deletedBody(t, s, "top")["metadata"].(map[string]any)["name"])
			assert.Nil(t, deletedBody(t, s, "controlled"))
			assert.Nil(t, deletedBody(t, s, "large"))
		})
	}
}

// The kept body is the stored one, redacted when it was written.
func TestADeletedSecretsBodyIsRedacted(t *testing.T) {
	t.Parallel()

	secret := obj(map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"uid": "uid-1", "name": "db", "namespace": "prod", "resourceVersion": "1"},
		"data":     map[string]any{"password": "aHVudGVyMg==", "user": "YWRtaW4="},
	})
	s := newTestStore(t)
	applyAll(t, s, secretKind, secret)

	require.NoError(t, s.ApplyChange(context.Background(), secretKind, watch.Deleted, secret))

	assert.Equal(t, map[string]any{"password": redactedValue, "user": redactedValue}, deletedBody(t, s, "uid-1")["data"])
}

// Events are not objects: their deletes leave no row.
func TestADeletedEventLeavesNoDeletedObject(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, eventsKind, event("ev-1", "2026-09-27T10:00:00Z"), event("ev-2", "2026-09-27T10:00:00Z"))

	require.NoError(t, s.ApplyChange(context.Background(), eventsKind, watch.Deleted, event("ev-1", "")))
	relist(t, s, eventsKind)

	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM deleted_objects`))
}

// A ReplicaSet deleted before its Pod leaves the Pod controlled: the Pod's row names the
// ReplicaSet and keeps no body, whether a watch or a relist took each.
func TestADeletedPodNamesItsDeletedOwner(t *testing.T) {
	t.Parallel()

	for name, remove := range map[string]func(t *testing.T, s *Store){
		"delete": func(t *testing.T, s *Store) {
			require.NoError(t, s.ApplyChange(context.Background(), replicaSetKind, watch.Deleted, owned(replicaSetKind, "rs", "api", "")))
			require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, owned(podKind, "pod", "api-0", "rs")))
		},
		"prune": func(t *testing.T, s *Store) {
			relist(t, s, replicaSetKind)
			relist(t, s, podKind)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			applyAll(t, s, replicaSetKind, owned(replicaSetKind, "rs", "api", ""))
			applyAll(t, s, podKind, owned(podKind, "pod", "api-0", "rs"))

			remove(t, s)

			assert.Equal(t, [][]any{{"rs"}}, rowsOf(t, s, `SELECT owner_uid FROM deleted_objects WHERE uid = 'pod'`))
			assert.Nil(t, deletedBody(t, s, "pod"))
			assert.NotNil(t, deletedBody(t, s, "rs"))
		})
	}
}

// An object whose api_version moved is still in the cluster, under its new version: it
// leaves no row, and the clear of its old version does not take it.
func TestAnObjectWhoseAPIVersionMovedLeavesNoDeletedObject(t *testing.T) {
	t.Parallel()

	v1beta1 := Kind{APIVersion: "example.com/v1beta1", Kind: "Backup", Resource: "backups"}
	s := newTestStore(t)
	applyAll(t, s, v1beta1, backup("uid-1", "1"))
	moved := backup("uid-1", "2")
	moved.SetAPIVersion("example.com/v1")
	applyAll(t, s, backupKind, moved)

	require.NoError(t, s.ClearKind(context.Background(), v1beta1))

	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM deleted_objects`))
	assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects WHERE uid = 'uid-1'`))
}

// The deleted object's row is part of the delete: a delete that cannot write it fails whole.
func TestADeleteThatCannotRecordItsObjectFails(t *testing.T) {
	t.Parallel()

	t.Run("delete", func(t *testing.T) {
		ctx := context.Background()
		s := newTestStore(t)
		applyAll(t, s, podKind, templatePod("v1", "uid-1"))
		failWrites(t, s, "deleted_objects", "INSERT")

		assert.Error(t, s.ApplyChange(ctx, podKind, watch.Deleted, templatePod("v1", "uid-1")))
		assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects`))
	})
	t.Run("prune", func(t *testing.T) {
		s := newTestStore(t)
		applyAll(t, s, podKind, templatePod("v1", "uid-1"))
		session := beginReplace(t, s, podKind)
		failWrites(t, s, "deleted_objects", "INSERT")

		_, err := session.Commit(context.Background(), "100")

		assert.Error(t, err)
		assert.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM objects`))
	})
}

// Starting again is part of the write: one that cannot take the uid's deleted_objects row or
// its history fails whole, and the row stays.
func TestAWriteThatCannotStartItsObjectAgainFails(t *testing.T) {
	t.Parallel()

	for _, table := range []string{"deleted_objects", "phase_history"} {
		t.Run(table, func(t *testing.T) {
			s := newTestStore(t)
			applyAll(t, s, podKind, templatePod("v1", "uid-1"))
			relist(t, s, podKind)
			failWrites(t, s, table, "DELETE")

			assert.Error(t, s.ApplyChange(context.Background(), podKind, watch.Added, templatePod("v1", "uid-1")))
			assert.NotNil(t, deletedObject(t, s, "uid-1"))
		})
	}
}

// A watch delete that cannot confirm a prune's record fails, and the record stays the prune's.
func TestAWatchDeleteThatCannotConfirmAPruneFails(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, podKind, templatePod("v1", "uid-1"))
	relist(t, s, podKind)
	failWrites(t, s, "deleted_objects", "UPDATE")

	assert.Error(t, s.ApplyChange(context.Background(), podKind, watch.Deleted, templatePod("v1", "uid-1")))
	assert.Equal(t, 1, countRows(t, s, `SELECT is_relisted FROM deleted_objects WHERE uid = 'uid-1'`))
}

// A relist prune that deletes a page of 500 Pods the cache holds, each leaving its
// deleted_objects row and keeping its history. The page is written before the timer starts,
// under the same uids each time, so the write brings each back and every prune meets the same
// tables; the short-lived deletes log is emptied with it.
func BenchmarkPruneAPodPage(b *testing.B) {
	s := newTestStore(b)
	f, err := s.file()
	require.NoError(b, err)
	ctx := context.Background()
	page := make([]*unstructured.Unstructured, 500)
	for i := range page {
		page[i] = templatePod("v1", fmt.Sprintf("pod-%03d", i))
	}
	for b.Loop() {
		b.StopTimer()
		session, err := s.BeginReplace(podKind)
		require.NoError(b, err)
		require.NoError(b, session.WritePage(ctx, page))
		_, err = session.Commit(ctx, "1")
		require.NoError(b, err)
		_, err = f.db.ExecContext(ctx, `DELETE FROM deletes`)
		require.NoError(b, err)
		session, err = s.BeginReplace(podKind)
		require.NoError(b, err)
		b.StartTimer()

		require.NoError(b, session.WritePage(ctx, nil))
		pruned, err := session.Commit(ctx, "2")
		require.NoError(b, err)
		require.Equal(b, 500, pruned)
	}
}

// The kind sizes the writer-hold benchmarks measure a clear and a relist prune at.
var writerHoldSizes = []int{1_000, 10_000, 100_000}

// fillPods writes n Pods into s as two relists, the first of each scheduled and the second of
// each running, so every Pod holds a body, its side tables, a spec change and phase, condition
// and container history, as a Pod a cache has watched start does. The uids are 36-character
// UUIDs, as the cluster's are.
func fillPods(b *testing.B, s *Store, n int) {
	b.Helper()
	ctx := context.Background()
	page := make([]*unstructured.Unstructured, 0, 500)
	for step := 1; step <= 2; step++ {
		session, err := s.BeginReplace(podKind)
		require.NoError(b, err)
		for i := range n {
			page = append(page, podLife(fmt.Sprintf("00000000-0000-4000-8000-%012x", i), step))
			if len(page) == cap(page) || i == n-1 {
				require.NoError(b, session.WritePage(ctx, page))
				page = page[:0]
			}
		}
		_, err = session.Commit(ctx, strconv.Itoa(step))
		require.NoError(b, err)
	}
}

// longestBatch reports the longest any transaction of a clear or a prune on f held the cache's
// one writer, from taking it to the commit.
type longestBatch struct {
	longest time.Duration
}

// start times the transactions on f from now.
func (l *longestBatch) start(f *file) {
	f.afterBatch = func(held time.Duration) { l.longest = max(l.longest, held) }
}

func (l *longestBatch) report(b *testing.B) {
	b.ReportMetric(float64(l.longest.Microseconds())/1000, "ms-longest-tx")
}

// ClearKind of a Pod kind of each size, reporting its longest transaction, the longest it holds
// the cache's writer. Run the large sizes with a small -benchtime count (3x): each op first
// fills the kind again, untimed.
func BenchmarkClearAKindOfPods(b *testing.B) {
	for _, n := range writerHoldSizes {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			s := newTestStore(b)
			f, err := s.file()
			require.NoError(b, err)
			ctx := context.Background()
			var longest longestBatch
			for b.Loop() {
				b.StopTimer()
				f.afterBatch = nil
				fillPods(b, s, n)
				longest.start(f)
				b.StartTimer()

				require.NoError(b, s.ClearKind(ctx, podKind))
			}
			longest.report(b)
		})
	}
}

// A relist that carries none of a Pod kind of each size, so its commit prunes them all: what the
// first relist after a long time closed pays. It reports the commit's longest transaction, the
// longest it holds the cache's writer. Run the large sizes with a small -benchtime count (3x):
// each op first fills the kind again, untimed, and empties the deletes log the last prune wrote.
func BenchmarkPruneAKindOfPods(b *testing.B) {
	for _, n := range writerHoldSizes {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			s := newTestStore(b)
			f, err := s.file()
			require.NoError(b, err)
			ctx := context.Background()
			var longest longestBatch
			for b.Loop() {
				b.StopTimer()
				f.afterBatch = nil
				fillPods(b, s, n)
				_, err = f.db.ExecContext(ctx, `DELETE FROM deletes`)
				require.NoError(b, err)
				session, err := s.BeginReplace(podKind)
				require.NoError(b, err)
				longest.start(f)
				b.StartTimer()

				pruned, err := session.Commit(ctx, "3")
				require.NoError(b, err)
				require.Equal(b, n, pruned)
			}
			longest.report(b)
		})
	}
}

// A relist that carries every other Pod of a kind of each size, so its commit prunes half, each
// pruned Pod between two it keeps. It reports the commit's longest transaction.
func BenchmarkPruneHalfAKindOfPods(b *testing.B) {
	benchmarkRelistKeeping(b, 2)
}

// A relist that carries every Pod of a kind of each size, so its commit prunes none but still
// examines each. It reports the commit's longest transaction.
func BenchmarkPruneNoneOfAKindOfPods(b *testing.B) {
	benchmarkRelistKeeping(b, 1)
}

// benchmarkRelistKeeping commits a relist that carries every keep-th Pod of a kind of each size,
// and reports its longest transaction. Run the large sizes with a small -benchtime count (3x):
// each op first fills the kind again and writes the relist's pages, untimed.
func benchmarkRelistKeeping(b *testing.B, keep int) {
	for _, n := range writerHoldSizes {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			s := newTestStore(b)
			f, err := s.file()
			require.NoError(b, err)
			ctx := context.Background()
			var longest longestBatch
			for b.Loop() {
				b.StopTimer()
				f.afterBatch = nil
				fillPods(b, s, n)
				_, err = f.db.ExecContext(ctx, `DELETE FROM deletes`)
				require.NoError(b, err)
				session, err := s.BeginReplace(podKind)
				require.NoError(b, err)
				page := make([]*unstructured.Unstructured, 0, 500)
				for i := 0; i < n; i += keep {
					page = append(page, podLife(fmt.Sprintf("00000000-0000-4000-8000-%012x", i), 2))
					if len(page) == cap(page) || i+keep >= n {
						require.NoError(b, session.WritePage(ctx, page))
						page = page[:0]
					}
				}
				longest.start(f)
				b.StartTimer()

				pruned, err := session.Commit(ctx, "3")
				require.NoError(b, err)
				require.Equal(b, n-n/keep, pruned)
			}
			longest.report(b)
		})
	}
}

// ClearKind of a kind with no rows, over a cache holding DefaultRetention's count of deleted
// Pods, each with ten history rows: what a clear of any kind pays for the deleted objects of
// the others. With bodies, the Pods share DefaultRetention's body budget evenly, in random
// bytes, since a kept body is compressed.
func BenchmarkClearAKindBesideDeletedObjects(b *testing.B) {
	for name, bodyBytes := range map[string]int64{
		"no bodies": 0,
		"bodies":    DefaultRetention.DeletedBodiesMaxBytes / int64(DefaultRetention.DeletedObjectsMax),
	} {
		b.Run(name, func(b *testing.B) {
			s := newTestStore(b)
			f, err := s.file()
			require.NoError(b, err)
			ctx := context.Background()
			addDeletedPods(b, f, 1, DefaultRetention.DeletedObjectsMax)
			if bodyBytes > 0 {
				_, err = f.db.ExecContext(ctx, `UPDATE deleted_objects SET raw_json = randomblob(?)`, bodyBytes)
				require.NoError(b, err)
			}

			for b.Loop() {
				require.NoError(b, s.ClearKind(ctx, serviceKind))
			}
		})
	}
}

// An owner ref keeps the owner's group, its apiVersion less the version, and an empty one for
// the core group.
func TestAnOwnerRefCarriesTheOwnersGroupAndKind(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	node := map[string]any{"uid": "o-2", "apiVersion": "v1", "kind": "Node", "name": "node-1"}
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added,
		podWith("uid-1", []any{owner("o-1", true), node}, nil)))

	assert.Equal(t, [][]any{{"o-1", "apps", "ReplicaSet"}, {"o-2", "", "Node"}},
		rowsOf(t, s, `SELECT owner_uid, owner_api_group, owner_kind FROM owner_refs ORDER BY owner_uid`))
}

// An object is first seen deleting at the cache's clock on the first write whose body carries
// a deletionTimestamp, and keeps that time through later writes, whatever the
// deletionTimestamp says.
func TestAnObjectIsFirstSeenDeletingAtTheWriteThatShowsIt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	f := openFileOf(t, s)
	pod := func(rv, deletion string) *unstructured.Unstructured {
		return jsonBody(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop",
			"resourceVersion":"`+rv+`"`+deletion+`},"status":{"phase":"Running"}}`)
	}
	deletionFirstSeenAt := func() any {
		return rowsOf(t, s, `SELECT deletion_first_seen_at FROM objects WHERE uid = 'p'`)[0][0]
	}
	f.now = func() int64 { return 1000 }
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("1", "")))
	assert.Nil(t, deletionFirstSeenAt())

	f.now = func() int64 { return 2000 }
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("2", `,"deletionTimestamp":"2020-01-01T00:00:00Z"`)))
	f.now = func() int64 { return 3000 }
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("3", `,"deletionTimestamp":"2020-01-01T00:00:00Z","finalizers":["x"]`)))

	assert.Equal(t, int64(2000), deletionFirstSeenAt())
}
