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
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/safe"
)

var endpointSliceKind = Kind{APIVersion: "discovery.k8s.io/v1", Kind: "EndpointSlice", Resource: "endpointslices"}

// settings is the ConfigMap settings in shop, holding level.
func settings(rv, level string) *unstructured.Unstructured {
	return obj(map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"uid": "cm", "name": "settings", "namespace": "shop", "resourceVersion": rv},
		"data":     map[string]any{"level": level},
	})
}

// endpointSlice is an EndpointSlice body with one endpoint, at address.
func endpointSlice(address string) map[string]any {
	return map[string]any{
		"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSlice",
		"metadata":  map[string]any{"uid": "es-1", "name": "api-x", "namespace": "shop", "resourceVersion": "3"},
		"endpoints": []any{map[string]any{"addresses": []any{address}}},
	}
}

// storedSpecHash is uid's objects.spec_hash, nil for NULL.
func storedSpecHash(t *testing.T, s *Store, uid string) []byte {
	t.Helper()
	var hash []byte
	require.NoError(t, db(t, s).QueryRowContext(context.Background(),
		`SELECT spec_hash FROM objects WHERE uid = ?`, uid).Scan(&hash))
	return hash
}

// deployment is a Deployment body whose spec runs image.
func deployment(uid, rv, image string) map[string]any {
	return map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{
			"uid": uid, "name": "api", "namespace": "shop", "resourceVersion": rv, "generation": int64(1),
			"labels":      map[string]any{"app": "api"},
			"annotations": map[string]any{"team": "core"},
		},
		"spec": map[string]any{
			"replicas": int64(2),
			"template": map[string]any{"spec": map[string]any{
				"containers": []any{map[string]any{"name": "app", "image": image}},
			}},
		},
		"status": map[string]any{"readyReplicas": int64(2)},
	}
}

func TestTheTrackedPartKeepsTheSpecLabelsAndAnnotations(t *testing.T) {
	t.Parallel()

	body := deployment("d-1", "7", "shop/api:1.4.1")
	body["data"] = map[string]any{"k": "v"}

	assert.Equal(t, map[string]any{
		"metadata": map[string]any{
			"labels":      map[string]any{"app": "api"},
			"annotations": map[string]any{"team": "core"},
		},
		"spec": body["spec"],
		"data": map[string]any{"k": "v"},
	}, trackedPart(body))

	// With neither labels nor annotations, the tracked part has no metadata at all.
	delete(body["metadata"].(map[string]any), "labels")
	delete(body["metadata"].(map[string]any), "annotations")
	assert.NotContains(t, trackedPart(body), "metadata")
}

// trackedHash is the SHA-256 of what json.Marshal writes of body's tracked part.
func trackedHash(t *testing.T, body map[string]any) []byte {
	t.Helper()
	tracked, err := json.Marshal(trackedPart(body))
	require.NoError(t, err)
	sum := sha256.Sum256(tracked)
	return sum[:]
}

// The body is marshalled member by member, so the tracked part costs no second marshal: the
// stored body must still be what json.Marshal writes, byte for byte, or every body_hash moves.
func TestMarshalBodyWritesWhatJSONMarshalWrites(t *testing.T) {
	t.Parallel()

	for _, body := range []map[string]any{
		templatePod("v1", "p-1").Object,
		deployment("d-1", "7", "<shop/api & co>"),
		{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "c"}},
		{},
	} {
		want, err := json.Marshal(body)
		require.NoError(t, err)

		raw, hash, err := marshalBody(body, true)
		require.NoError(t, err)
		assert.Equal(t, string(want), string(raw))
		assert.Equal(t, trackedHash(t, body), hash)

		raw, hash, err = marshalBody(body, false)
		require.NoError(t, err)
		assert.Equal(t, string(want), string(raw))
		assert.Nil(t, hash, "a kind that is not tracked")
	}
}

func TestTheSpecHashMovesOnlyWithTheTrackedPart(t *testing.T) {
	t.Parallel()

	hash := func(body map[string]any) []byte {
		_, hash, err := marshalBody(body, true)
		require.NoError(t, err)
		return hash
	}
	base := hash(deployment("d-1", "7", "shop/api:1.4.1"))

	same := deployment("d-1", "8", "shop/api:1.4.1")
	same["metadata"].(map[string]any)["generation"] = int64(2)
	same["status"] = map[string]any{"readyReplicas": int64(1)}
	assert.Equal(t, base, hash(same), "status, resourceVersion and generation are not tracked")

	assert.NotEqual(t, base, hash(deployment("d-1", "7", "shop/api:1.5.0")), "a spec change")
	labelled := deployment("d-1", "7", "shop/api:1.4.1")
	labelled["metadata"].(map[string]any)["labels"] = map[string]any{"app": "api", "tier": "web"}
	assert.NotEqual(t, base, hash(labelled), "a label change")
	annotated := deployment("d-1", "7", "shop/api:1.4.1")
	annotated["metadata"].(map[string]any)["annotations"] = map[string]any{"team": "edge"}
	assert.NotEqual(t, base, hash(annotated), "an annotation change")
}

func TestTheUpsertWritesTheSpecHash(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ctx := context.Background()

	body := deployment("d-1", "7", "shop/api:1.4.1")
	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Added, obj(body)))
	assert.Equal(t, trackedHash(t, sanitize(obj(body), nil).Object), storedSpecHash(t, s, "d-1"))

	require.NoError(t, s.ApplyChange(ctx, endpointSliceKind, watch.Added, obj(endpointSlice("10.0.0.1"))))
	assert.Nil(t, storedSpecHash(t, s, "es-1"))
}

// specChangeRow is one spec_changes row of uid as stored.
type specChangeRow struct {
	Seq, At   int64
	Relisted  bool
	Changes   string
	Truncated bool
}

// specChanges is uid's spec_changes rows in order.
func specChanges(t *testing.T, s *Store, uid string) []specChangeRow {
	t.Helper()
	rows, err := db(t, s).QueryContext(context.Background(), `
		SELECT seq, at, is_relisted, changes_json, is_truncated FROM spec_changes WHERE object_uid = ? ORDER BY seq`, uid)
	require.NoError(t, err)
	defer rows.Close()
	var out []specChangeRow
	for rows.Next() {
		var r specChangeRow
		require.NoError(t, rows.Scan(&r.Seq, &r.At, &r.Relisted, &r.Changes, &r.Truncated))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

// onlySpecChange is uid's one spec_changes row.
func onlySpecChange(t *testing.T, s *Store, uid string) specChangeRow {
	t.Helper()
	rows := specChanges(t, s, uid)
	require.Len(t, rows, 1)
	return rows[0]
}

func TestASpecChangeAddsOneRow(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	applyAll(t, s, deploymentKind, obj(deployment("d-1", "7", "shop/api:1.4.1")), obj(deployment("d-1", "8", "shop/api:1.5.0")))

	row := onlySpecChange(t, s, "d-1")
	assert.Equal(t, writeSeq(t, s, "d-1"), row.Seq)
	assert.Equal(t, changedAt(t, s, "d-1"), row.At)
	assert.False(t, row.Relisted)
	assert.False(t, row.Truncated)
	assert.JSONEq(t, `[{"path":"$.spec.template.spec.containers[name=app].image",
		"old":"shop/api:1.4.1","new":"shop/api:1.5.0"}]`, row.Changes)
}

// withField is body with value set at fields, which it creates as it goes.
func withField(t *testing.T, body map[string]any, value any, fields ...string) map[string]any {
	t.Helper()
	out := obj(body).DeepCopy()
	require.NoError(t, unstructured.SetNestedField(out.Object, value, fields...))
	return out.Object
}

func TestWhatIsNotASpecChangeAddsNoRow(t *testing.T) {
	t.Parallel()

	base := deployment("d-1", "7", "shop/api:1.4.1")
	for name, next := range map[string]map[string]any{
		"status only":            withField(t, withField(t, base, "8", "metadata", "resourceVersion"), int64(1), "status", "readyReplicas"),
		"resourceVersion only":   withField(t, base, "8", "metadata", "resourceVersion"),
		"generation only":        withField(t, base, int64(2), "metadata", "generation"),
		"managedFields only":     withField(t, base, []any{map[string]any{"manager": "kubectl", "operation": "Update"}}, "metadata", "managedFields"),
		"the last-applied alone": withField(t, base, "{}", "metadata", "annotations", "kubectl.kubernetes.io/last-applied-configuration"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			applyAll(t, s, deploymentKind, obj(base), obj(next))
			assert.Empty(t, specChanges(t, s, "d-1"))
		})
	}

	t.Run("a new object and an unchanged relist", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		relist(t, s, deploymentKind, obj(base))
		relist(t, s, deploymentKind, obj(base))
		assert.Empty(t, specChanges(t, s, "d-1"))
	})
}

func TestEachTrackedPartAddsOneRow(t *testing.T) {
	t.Parallel()

	roleKind := Kind{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role", Resource: "roles"}
	configMap := settings("1", "info")
	configMap.SetUID("u-1")
	role := map[string]any{
		"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
		"metadata": map[string]any{"uid": "u-1", "name": "r", "namespace": "shop", "resourceVersion": "1"},
		"rules":    []any{map[string]any{"verbs": []any{"get"}, "resources": []any{"pods"}}},
	}
	backup := map[string]any{
		"apiVersion": "example.com/v1", "kind": "Backup",
		"metadata": map[string]any{"uid": "u-1", "name": "b", "namespace": "shop", "resourceVersion": "1"},
		"spec":     map[string]any{"schedule": "@daily"},
		"status":   map[string]any{"phase": "Ready"},
	}
	base := deployment("u-1", "1", "shop/api:1.4.1")
	for name, c := range map[string]struct {
		k        Kind
		old, new map[string]any
		path     string
	}{
		"a ConfigMap's data":        {configMapKind, configMap.Object, withField(t, configMap.Object, "debug", "data", "level"), "$.data.level"},
		"a Role's rules":            {roleKind, role, withField(t, role, []any{map[string]any{"verbs": []any{"get", "list"}, "resources": []any{"pods"}}}, "rules"), "$.rules[0].verbs"},
		"a custom resource":         {backupKind, backup, withField(t, backup, "@hourly", "spec", "schedule"), "$.spec.schedule"},
		"a Deployment's label":      {deploymentKind, base, withField(t, base, "web", "metadata", "labels", "tier"), "$.metadata.labels.tier"},
		"a Deployment's annotation": {deploymentKind, base, withField(t, base, "edge", "metadata", "annotations", "team"), "$.metadata.annotations.team"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			applyAll(t, s, c.k, obj(c.old), obj(withField(t, c.new, "2", "metadata", "resourceVersion")))
			row := onlySpecChange(t, s, "u-1")
			var entries []map[string]any
			require.NoError(t, json.Unmarshal([]byte(row.Changes), &entries))
			require.Len(t, entries, 1)
			assert.Equal(t, c.path, entries[0]["path"])
		})
	}
}

func TestAnUntrackedOrConvertedObjectAddsNoRow(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	applyAll(t, s, endpointSliceKind, obj(endpointSlice("10.0.0.1")), obj(endpointSlice("10.0.0.2")))
	assert.Empty(t, specChanges(t, s, "es-1"))

	// The server converted a Deployment to another version: its spec reads differently, and
	// nobody changed it.
	v1beta1 := Kind{APIVersion: "apps/v1beta1", Kind: "Deployment", Resource: "deployments"}
	applyAll(t, s, deploymentKind, obj(deployment("d-1", "7", "shop/api:1.4.1")))
	converted := withField(t, deployment("d-1", "8", "shop/api:1.4.1"), "apps/v1beta1", "apiVersion")
	applyAll(t, s, v1beta1, obj(withField(t, converted, int64(9), "spec", "revisionHistoryLimit")))
	assert.Empty(t, specChanges(t, s, "d-1"))
}

func TestARelistedChangeIsMarked(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	relist(t, s, deploymentKind, obj(deployment("d-1", "7", "shop/api:1.4.1")))
	relist(t, s, deploymentKind, obj(deployment("d-1", "8", "shop/api:1.5.0")))

	row := onlySpecChange(t, s, "d-1")
	assert.True(t, row.Relisted)
}

// dbSecret is the Secret s-1, its password alpha.
func dbSecret(rv string) map[string]any {
	return secret("s-1", rv, map[string]any{"password": "YWxwaGE="}).Object
}

// ownedByAServiceAccount is body with a ServiceAccount as its owner, which is metadata the
// tracked part leaves out.
func ownedByAServiceAccount(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	return withField(t, body,
		[]any{map[string]any{"apiVersion": "v1", "kind": "ServiceAccount", "name": "api", "uid": "sa-1"}},
		"metadata", "ownerReferences")
}

func TestASecretChangeIsRecordedWithoutItsValues(t *testing.T) {
	t.Parallel()

	t.Run("a value", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		applyAll(t, s, secretKind, obj(dbSecret("1")), obj(withField(t, dbSecret("2"), "YnJhdm8=", "data", "password")))
		row := onlySpecChange(t, s, "s-1")
		assert.JSONEq(t, `[{"path":"$.data","redacted":true}]`, row.Changes)
	})

	t.Run("a key", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		applyAll(t, s, secretKind, obj(dbSecret("1")), obj(withField(t, dbSecret("2"), "Y2hhcmxpZQ==", "data", "user")))
		row := onlySpecChange(t, s, "s-1")
		assert.JSONEq(t, `[{"path":"$.data.user","new":"[redacted]"}]`, row.Changes)
	})

	t.Run("relisted unchanged", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		relist(t, s, secretKind, obj(dbSecret("1")))
		relist(t, s, secretKind, obj(dbSecret("1")))
		assert.Empty(t, specChanges(t, s, "s-1"))
	})
}

func TestASpecChangeSharesItsWritesSeq(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	pod := templatePod("v1", "p-1")
	applyAll(t, s, podKind, pod)
	next := pod.DeepCopy()
	next.SetResourceVersion("9")
	next.SetLabels(map[string]string{"rollout": "2"})
	flipStatus(next, false)
	applyAll(t, s, podKind, next)

	row := onlySpecChange(t, s, "p-1")
	assert.Equal(t, int64(countRows(t, s, `SELECT MAX(seq) FROM container_status_history WHERE pod_uid = 'p-1'`)), row.Seq)

	// The clock set back: seq still orders the object's rows.
	openFileOf(t, s).now = func() int64 { return 1000 }
	applyAll(t, s, deploymentKind, obj(deployment("d-1", "7", "a")), obj(deployment("d-1", "8", "b")))
	openFileOf(t, s).now = func() int64 { return 500 }
	applyAll(t, s, deploymentKind, obj(deployment("d-1", "9", "c")))
	rows := specChanges(t, s, "d-1")
	require.Len(t, rows, 2)
	assert.Less(t, rows[0].Seq, rows[1].Seq)
	assert.Greater(t, rows[0].At, rows[1].At)
	assert.Contains(t, rows[0].Changes, `"new":"b"`)
	assert.Contains(t, rows[1].Changes, `"new":"c"`)
}

func TestAChangeTooLargeForARowStillLeavesOne(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	key := strings.Repeat("k", specChangesMaxBytes)
	withKey := func(rv, value string) *unstructured.Unstructured {
		return obj(withField(t, settings(rv, "info").Object, value, "data", key))
	}
	applyAll(t, s, configMapKind, withKey("1", "a"), withKey("2", "b"))

	row := onlySpecChange(t, s, "cm")
	assert.Equal(t, "[]", row.Changes)
	assert.True(t, row.Truncated)
}

// deleteDeployment deletes the Deployment changedDeployment wrote, as the watch does.
func deleteDeployment(t *testing.T, s *Store, uid string) {
	t.Helper()
	require.NoError(t, s.ApplyChange(context.Background(), deploymentKind, watch.Deleted, obj(deployment(uid, "3", "b"))))
}

// changedDeployment writes uid as a Deployment and then changes its spec, leaving one row.
func changedDeployment(t *testing.T, s *Store, uid string) {
	t.Helper()
	applyAll(t, s, deploymentKind, obj(deployment(uid, "1", "a")), obj(deployment(uid, "2", "b")))
	onlySpecChange(t, s, uid)
}

func TestSpecChangesGoAsAHistoryDoes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("a delete leaves them", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		changedDeployment(t, s, "d-1")
		deleteDeployment(t, s, "d-1")
		assert.Len(t, specChanges(t, s, "d-1"), 1)
		requireHistoryReachable(t, s)
	})

	t.Run("ClearKind takes the kind's live and deleted objects' rows", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		changedDeployment(t, s, "live")
		changedDeployment(t, s, "gone")
		deleteDeployment(t, s, "gone")
		applyAll(t, s, configMapKind, settings("1", "info"), settings("2", "debug"))

		require.NoError(t, s.ClearKind(ctx, deploymentKind))

		assert.Empty(t, specChanges(t, s, "live"))
		assert.Empty(t, specChanges(t, s, "gone"))
		assert.Len(t, specChanges(t, s, "cm"), 1, "another kind's rows")
		requireHistoryReachable(t, s)
	})

	t.Run("a uid a relist pruned starts over", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		changedDeployment(t, s, "d-1")
		relist(t, s, deploymentKind)
		applyAll(t, s, deploymentKind, obj(deployment("d-1", "4", "b")))
		assert.Empty(t, specChanges(t, s, "d-1"))
		requireHistoryReachable(t, s)
	})

	t.Run("a uid the watch deleted and written again loses them", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		changedDeployment(t, s, "d-1")
		deleteDeployment(t, s, "d-1")
		applyAll(t, s, deploymentKind, obj(deployment("d-1", "2", "c")))
		assert.Empty(t, specChanges(t, s, "d-1"))
		requireHistoryReachable(t, s)
	})
}

// A credential in a diff is masked where it is stored: neither the table nor any query over
// the view, a scalar picked out of an entry included, holds the value.
func TestADiffsCredentialsReachNoQuery(t *testing.T) {
	t.Parallel()

	withEnv := func(rv string, env ...any) map[string]any {
		d := deployment("d-1", rv, "shop/api:1.4.1")
		containers := d["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)
		containers[0].(map[string]any)["env"] = append([]any{}, env...)
		return d
	}
	backup := func(rv string, spec map[string]any) map[string]any {
		return map[string]any{
			"apiVersion": "example.com/v1", "kind": "Backup",
			"metadata": map[string]any{"uid": "d-1", "name": "b", "namespace": "shop", "resourceVersion": rv},
			"spec":     spec,
		}
	}
	setting := func(rv, value string) map[string]any {
		return backup(rv, map[string]any{"setting": map[string]any{"name": "DB_PASSWORD", "value": value}})
	}
	// params repeats a name, so it is compared by index.
	params := func(rv, value string) map[string]any {
		return backup(rv, map[string]any{"params": []any{
			map[string]any{"name": "x", "value": "1"},
			map[string]any{"name": "x", "value": "2"},
			map[string]any{"name": "DB_PASSWORD", "value": value},
		}})
	}
	containers := func(rv string, containers ...any) map[string]any {
		return backup(rv, map[string]any{"containers": append([]any{}, containers...)})
	}
	// password is a list under a key named like a credential: its items' names are masked too.
	password := func(rv string, items ...any) map[string]any {
		return backup(rv, map[string]any{"password": append([]any{}, items...)})
	}
	item := func(name, v string) map[string]any { return map[string]any{"name": name, "v": v} }
	long := "bravo" + strings.Repeat("s", 2*specValueMaxBytes)
	configMap := func(rv, value string) map[string]any {
		return map[string]any{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]any{"uid": "d-1", "name": "c", "namespace": "shop", "resourceVersion": rv},
			"data":     map[string]any{"password": value},
		}
	}
	for name, c := range map[string]struct {
		k        Kind
		old, new map[string]any
		scalar   string
	}{
		"an env var's value": {deploymentKind,
			withEnv("1", map[string]any{"name": "DB_PASSWORD", "value": "alpha"}),
			withEnv("2", map[string]any{"name": "DB_PASSWORD", "value": "bravo"}),
			`changes_json ->> '$[0].new'`},
		"an added env var": {deploymentKind,
			withEnv("1"),
			withEnv("2", map[string]any{"name": "DB_PASSWORD", "value": "bravo"}),
			`changes_json ->> '$[0].new.value'`},
		"a ConfigMap's password": {configMapKind, configMap("1", "alpha"), configMap("2", "bravo"),
			`changes_json ->> '$[0].new'`},
		"a named setting outside a list": {backupKind, setting("1", "alpha"), setting("2", "bravo"),
			`changes_json ->> '$[0].new'`},
		"an item of a list compared by index": {backupKind, params("1", "alpha"), params("2", "bravo"),
			`changes_json ->> '$[0].new'`},
		"an added container": {backupKind,
			containers("1"),
			containers("2", map[string]any{"name": "app", "env": []any{map[string]any{"name": "DB_PASSWORD", "value": "bravo"}}}),
			`changes_json ->> '$[0].new.env[0].value'`},
		"an item under a credential edited": {backupKind,
			password("1", item("alpha", "1"), item("bravo", "1")),
			password("2", item("alpha", "2"), item("bravo", "1")),
			`changes_json ->> '$[0].new'`},
		"a list under a credential reordered": {backupKind,
			password("1", item("alpha", "1"), item("bravo", "1")),
			password("2", item("bravo", "1"), item("alpha", "1")),
			`changes_json ->> '$[0].new'`},
		"a value long only before it is masked": {backupKind,
			backup("1", map[string]any{}),
			backup("2", map[string]any{"auth": map[string]any{"token": long, "user": "bob"}}),
			`changes_json ->> '$[0].new.token'`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			applyAll(t, s, c.k, obj(c.old), obj(c.new))

			row := onlySpecChange(t, s, "d-1")
			viewed := query(t, s, `SELECT changes_json FROM spec_changes`).Rows
			scalar := query(t, s, `SELECT `+c.scalar+` FROM spec_changes`).Rows
			for _, text := range []string{row.Changes, fmt.Sprint(viewed), fmt.Sprint(scalar)} {
				assert.NotContains(t, text, "alpha")
				assert.NotContains(t, text, "bravo")
			}
			assert.Equal(t, [][]any{{safe.Redacted}}, scalar)
		})
	}
}

func TestAPlainEnvVarsValuesAreStored(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	withLevel := func(rv, level string) *unstructured.Unstructured {
		return obj(withField(t, deployment("d-1", rv, "a"), []any{map[string]any{
			"name": "app", "image": "a", "env": []any{map[string]any{"name": "LOG_LEVEL", "value": level}},
		}}, "spec", "template", "spec", "containers"))
	}
	applyAll(t, s, deploymentKind, withLevel("1", "info"), withLevel("2", "debug"))

	row := onlySpecChange(t, s, "d-1")
	assert.JSONEq(t, `[{"path":"$.spec.template.spec.containers[name=app].env[name=LOG_LEVEL].value",
		"old":"info","new":"debug"}]`, row.Changes)
}

func TestSwappedInitContainersAddOneReorderEntry(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	withInits := func(rv string, names ...string) *unstructured.Unstructured {
		var inits []any
		for _, name := range names {
			inits = append(inits, map[string]any{"name": name, "image": name})
		}
		return obj(withField(t, deployment("d-1", rv, "a"), inits, "spec", "template", "spec", "initContainers"))
	}
	applyAll(t, s, deploymentKind, withInits("1", "migrate", "seed"), withInits("2", "seed", "migrate"))

	row := onlySpecChange(t, s, "d-1")
	assert.JSONEq(t, `[{"path":"$.spec.template.spec.initContainers",
		"old_order":["migrate","seed"],"new_order":["seed","migrate"]}]`, row.Changes)
}

// A row the write cannot insert fails the write.
func TestASpecChangeThatCannotBeRecordedFailsTheWrite(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	applyAll(t, s, deploymentKind, obj(deployment("d-1", "1", "a")))
	dropTable(t, s, "spec_changes")
	assert.Error(t, s.ApplyChange(context.Background(), deploymentKind, watch.Modified, obj(deployment("d-1", "2", "b"))))
}

// A stored body the write cannot read back records no change and fails nothing: the write
// replaces it, and the next change is diffed against what it wrote.
func TestAnUnreadableStoredBodyIsReplacedWithoutARow(t *testing.T) {
	t.Parallel()

	compressed := func(body string) []byte {
		raw, err := compressRaw([]byte(body))
		require.NoError(t, err)
		return raw
	}
	for name, raw := range map[string][]byte{
		"not zlib":                {0},
		"not JSON":                compressed(`not json`),
		"null":                    compressed(`null`),
		"an object and then more": compressed(`{"spec":{}} x`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			applyAll(t, s, deploymentKind, obj(deployment("d-1", "1", "a")))
			_, err := db(t, s).ExecContext(context.Background(), `UPDATE objects SET raw_json = ?`, raw)
			require.NoError(t, err)

			applyAll(t, s, deploymentKind, obj(deployment("d-1", "2", "b")))
			assert.Empty(t, specChanges(t, s, "d-1"))

			applyAll(t, s, deploymentKind, obj(deployment("d-1", "3", "c")))
			row := onlySpecChange(t, s, "d-1")
			assert.Contains(t, row.Changes, `"old":"b","new":"c"`)
		})
	}
}

// A row is written when the diff finds a change, never because the hash differs.
func TestAHashThatDiffersAloneAddsNoRow(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	base := deployment("d-1", "1", "a")
	applyAll(t, s, deploymentKind, obj(base))
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE objects SET spec_hash = x'00'`)
	require.NoError(t, err)
	applyAll(t, s, deploymentKind, obj(withField(t, withField(t, base, "2", "metadata", "resourceVersion"), int64(1), "status", "readyReplicas")))

	assert.Empty(t, specChanges(t, s, "d-1"))
}

// An older build may have derived a different body from the same object, so what its row holds
// is no change anyone made.
func TestARowAnOlderBuildWroteIsRewrittenWithoutAChange(t *testing.T) {
	t.Parallel()

	olderBuild := func(t *testing.T, s *Store) {
		t.Helper()
		_, err := db(t, s).ExecContext(context.Background(), `UPDATE objects SET writer_version = 0, spec_hash = NULL`)
		require.NoError(t, err)
	}

	t.Run("a Secret", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		relist(t, s, secretKind, obj(dbSecret("1")))
		olderBuild(t, s)
		// A new resourceVersion would add the redacted entry, but for the guard.
		relist(t, s, secretKind, obj(dbSecret("2")))
		assert.Empty(t, specChanges(t, s, "s-1"))
	})

	t.Run("a body derived differently", func(t *testing.T) {
		t.Parallel()
		s := newTestStore(t)
		relist(t, s, deploymentKind, obj(withField(t, deployment("d-1", "7", "a"), "kept", "metadata", "annotations", "derived")))
		olderBuild(t, s)
		relist(t, s, deploymentKind, obj(deployment("d-1", "8", "a")))
		assert.Empty(t, specChanges(t, s, "d-1"))
	})
}

// A Secret whose stored body moved outside its tracked part, here in its owners, may have had
// its values changed in the same write, so it gets the redacted entry.
func TestASecretThatMovedOutsideItsTrackedPartMayHaveNewValues(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	applyAll(t, s, secretKind, obj(dbSecret("1")), obj(ownedByAServiceAccount(t, dbSecret("2"))))

	row := onlySpecChange(t, s, "s-1")
	assert.JSONEq(t, `[{"path":"$.data","redacted":true}]`, row.Changes)
}

// A Secret whose resourceVersion is not a string has an unknown one, never the same as another,
// so a write of it may have changed its values.
func TestASecretsResourceVersionThatIsNotAStringIsUnknown(t *testing.T) {
	t.Parallel()

	for name, rv := range map[string]any{
		"a map":   map[string]any{"v": "1"},
		"a list":  []any{"1"},
		"missing": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			body := withField(t, dbSecret("1"), rv, "metadata", "resourceVersion")
			applyAll(t, s, secretKind, obj(body), obj(ownedByAServiceAccount(t, body)))

			row := onlySpecChange(t, s, "s-1")
			assert.JSONEq(t, `[{"path":"$.data","redacted":true}]`, row.Changes)
		})
	}
}

// A new fingerprint key moves every fingerprint in the cache. Under an unchanged
// resourceVersion the server wrote nothing, so the relist that rewrites them records no change.
func TestANewFingerprintKeyAloneRecordsNoChange(t *testing.T) {
	t.Parallel()

	for name, from := range map[string]*Fingerprinter{"no key": nil, "another key": NewFingerprinter(otherKey())} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, current := newFingerprintedTestStore(t, from)
			s1 := secret("s-1", "1", map[string]any{"password": "aHVudGVyMg=="})
			c1 := certificate("c-1", "1", "hunter2")
			relist(t, s, secretKind, s1)
			relist(t, s, certificateKind, c1)

			current.Store(NewFingerprinter(testKey()))
			relist(t, s, secretKind, s1)
			relist(t, s, certificateKind, c1)

			assert.Equal(t, map[string]any{"password": fingerprintOf("hunter2")}, dataOf(t, s, "s-1"), "the relist rewrote the body")
			assert.Empty(t, specChanges(t, s, "s-1"))
			assert.Empty(t, specChanges(t, s, "c-1"))
		})
	}
}

// A value the server changed is recorded under the same key, its old and new fingerprints masked.
func TestAFingerprintedValueThatChangedIsRecorded(t *testing.T) {
	t.Parallel()
	s, _ := newFingerprintedTestStore(t, NewFingerprinter(testKey()))

	applyAll(t, s, certificateKind, certificate("c-1", "1", "hunter2"), certificate("c-1", "2", "hunter3"))

	row := onlySpecChange(t, s, "c-1")
	assert.JSONEq(t, `[{"path":"$.spec.keystores.jks.password","old":"[redacted]","new":"[redacted]"}]`, row.Changes)
}

// A change carries the resourceVersion of the write that made it, and none when the body had
// none.
func TestASpecChangeCarriesItsWritesResourceVersion(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	applyAll(t, s, deploymentKind,
		obj(deployment("d-1", "7", "shop/api:1.4.1")),
		obj(deployment("d-1", "8", "shop/api:1.5.0")),
		obj(deployment("d-1", "", "shop/api:1.6.0")))

	assert.Equal(t, [][]any{{"8"}, {nil}},
		rowsOf(t, s, `SELECT resource_version FROM spec_changes WHERE object_uid = 'd-1' ORDER BY seq`))
}
