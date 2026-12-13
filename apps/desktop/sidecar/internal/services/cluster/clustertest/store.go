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

// Package clustertest is a cache store for tests outside the cluster package: the
// real schema and query views, holding the objects a test applies; and a connection
// such a test can retire. Test-only.
package clustertest

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlitepool"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster/internal/kubestore"
)

// Store is one cache's store, open for the test's life.
type Store struct {
	m    *kubestore.Manager
	s    *kubestore.Store
	path string
	// applied counts the bodies applied, the resourceVersion the next one takes.
	applied int
}

// NewStore opens an empty store in a directory of the test's. The file starts as a
// copy of one migrated once per process, since migrating is most of what opening a
// store costs, many times over under the race detector.
func NewStore(t testing.TB) *Store {
	t.Helper()
	return newStore(t)
}

// NewFingerprintedStore is NewStore fingerprinting every redacted value under one fixed key, as an
// install with its key file does.
func NewFingerprintedStore(t testing.TB) *Store {
	t.Helper()
	fingerprinter := kubestore.NewFingerprinter([]byte("clustertest's fixed 32-byte fingerprint!"))
	return newStore(t, kubestore.WithFingerprinter(func() *kubestore.Fingerprinter { return fingerprinter }))
}

func newStore(t testing.TB, opts ...kubestore.Option) *Store {
	t.Helper()
	empty, err := emptyStore()
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.db"), empty, 0o600))
	m := kubestore.NewManager(dir, kubestore.Retention{}, opts...)
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(s.Release)
	return &Store{m: m, s: s, path: filepath.Join(dir, "1.db")}
}

// emptyStore is the bytes of cache 1's file, migrated and closed, made on first use.
var emptyStore = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "clustertest-")
	if err != nil { // coverage:ignore the system temp directory is writable wherever tests run
		return nil, err
	}
	defer os.RemoveAll(dir)
	m := kubestore.NewManager(dir, kubestore.Retention{})
	s, err := m.OpenOrCreate(1)
	if err != nil { // coverage:ignore a fresh directory always takes a new store
		m.Close()
		return nil, err
	}
	s.Release()
	if err := m.Close(); err != nil { // coverage:ignore closing a manager whose one store was released fails on nothing
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, "1.db"))
})

// Apply adds or replaces body, as a watch's Added would, and mirrors its kind,
// cluster-scoped when the body names no namespace. Its resource is its kind's
// lower-case plural, and its resourceVersion a fresh one, written into body,
// since a body applied again under the one it had is no change to the store.
func (s *Store) Apply(t testing.TB, body map[string]any) {
	t.Helper()
	u := &unstructured.Unstructured{Object: body}
	s.applied++
	u.SetResourceVersion(strconv.Itoa(s.applied))
	scope := kubestore.ScopeNamespaced
	if u.GetNamespace() == "" {
		scope = kubestore.ScopeCluster
	}
	s.mirror(t, u.GetAPIVersion(), u.GetKind(), scope)
	k := kubestore.Kind{APIVersion: u.GetAPIVersion(), Kind: u.GetKind(), Resource: strings.ToLower(u.GetKind()) + "s"}
	require.NoError(t, s.s.ApplyChange(context.Background(), k, watch.Added, u))
}

// Delete takes body out of the store, as a watch's Deleted would.
func (s *Store) Delete(t testing.TB, body map[string]any) {
	t.Helper()
	u := &unstructured.Unstructured{Object: body}
	k := kubestore.Kind{APIVersion: u.GetAPIVersion(), Kind: u.GetKind(), Resource: strings.ToLower(u.GetKind()) + "s"}
	require.NoError(t, s.s.ApplyChange(context.Background(), k, watch.Deleted, u))
}

// Query runs sql as KubeQuery does, over the query views, and answers its rows.
func (s *Store) Query(t testing.TB, sql string, args ...any) [][]any {
	t.Helper()
	res, err := s.s.Query(context.Background(), sql, 1000, 1<<20, args...)
	require.NoError(t, err)
	return res.Rows
}

// BodyCalls is how many times the statements on the store have called body(), each
// call a decompression of one object's body.
func (s *Store) BodyCalls() int64 {
	return s.m.BodyCalls()
}

// Mirror adds a namespaced kind to the kinds the cache mirrors, as its sync does
// when it starts, so the kinds view holds it with no object of it applied.
func (s *Store) Mirror(t testing.TB, apiVersion, kind string) {
	t.Helper()
	s.mirror(t, apiVersion, kind, kubestore.ScopeNamespaced)
}

func (s *Store) mirror(t testing.TB, apiVersion, kind, scope string) {
	t.Helper()
	row := kubestore.KindCatalogRow{APIVersion: apiVersion, Kind: kind, Resource: strings.ToLower(kind) + "s", Scope: scope}
	require.NoError(t, s.s.SyncKindCatalog(context.Background(), []kubestore.KindCatalogRow{row}, false, 0))
}

// Read runs read over one snapshot of the query views, as CachedData's ReadOwn does
// for a CacheReading.
func (s *Store) Read(ctx context.Context, read func(cluster.OwnQuery) error) error {
	return s.s.ReadOwn(ctx, func(r kubestore.Reading) error {
		return read(func(sql string, maxRows, maxBytes int, args ...any) (cluster.ClusterCachedDataQueryResult, error) {
			res, err := r.Query(sql, maxRows, maxBytes, args...)
			if qe := (*kubestore.QueryError)(nil); errors.As(err, &qe) {
				return cluster.ClusterCachedDataQueryResult{}, &cluster.QueryError{Message: qe.Message}
			}
			if err != nil {
				return cluster.ClusterCachedDataQueryResult{}, err
			}
			return cluster.ClusterCachedDataQueryResult{Columns: res.Columns, Rows: res.Rows, More: res.More}, nil
		})
	})
}

// SetBody stores body as uid's raw_json, compressed as the store compresses it,
// and leaves every column the store wrote from the old body as it was: a test
// tells by it whether a statement decompressed a body.
func (s *Store) SetBody(t testing.TB, uid string, body map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	_, err = w.Write(raw)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	db, err := sqlitepool.OpenWriter(s.path)
	require.NoError(t, err)
	defer db.Close()
	res, err := db.Exec(`UPDATE objects SET raw_json = ? WHERE uid = ?`, buf.Bytes(), uid)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(1), n, "no object %s", uid)
}

// Exec runs sql on the store's file, for a column no body sets, such as a time the
// store read off its own clock.
func (s *Store) Exec(t testing.TB, sql string, args ...any) {
	t.Helper()
	db, err := sqlitepool.OpenWriter(s.path)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(sql, args...)
	require.NoError(t, err)
}

// Plan is the query plan of sql, its parameters bound to args, over the store's
// file, a line per step, for a test that pins the index a statement searches.
func (s *Store) Plan(t testing.TB, sql string, args ...any) []string {
	t.Helper()
	db, err := sqlitepool.OpenWriter(s.path)
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(`EXPLAIN QUERY PLAN `+sql, args...)
	require.NoError(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	return plan
}
