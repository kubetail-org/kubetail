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

package clustertest

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
)

// A read answers what was applied, and a statement SQLite refuses is a
// *cluster.QueryError, as CachedData's ReadOwn answers it.
func TestReadAnswersAsTheServiceDoes(t *testing.T) {
	s := NewStore(t)
	s.Apply(t, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": "uid-1", "name": "api-0", "namespace": "prod"},
	})

	var got cluster.ClusterCachedDataQueryResult
	require.NoError(t, s.Read(context.Background(), func(query cluster.OwnQuery) error {
		var err error
		got, err = query(`SELECT name FROM objects`, 10, 1<<20)
		return err
	}))
	assert.Equal(t, [][]any{{"api-0"}}, got.Rows)

	err := s.Read(context.Background(), func(query cluster.OwnQuery) error {
		_, err := query(`SELECT nope FROM objects`, 10, 1<<20)
		return err
	})
	var qe *cluster.QueryError
	require.ErrorAs(t, err, &qe)
	assert.Contains(t, qe.Message, "no such column: nope")
}

// SetBody replaces the stored body alone: a statement that decompresses it reads
// the new one, and the columns written from the old one stay as they were.
func TestSetBodyReplacesTheBodyAlone(t *testing.T) {
	s := NewStore(t)
	s.Apply(t, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": "uid-1", "name": "api-0", "namespace": "prod"},
		"status":   map[string]any{"phase": "Running"},
	})

	s.SetBody(t, "uid-1", map[string]any{"status": map[string]any{"phase": "Pending"}})

	var got cluster.ClusterCachedDataQueryResult
	require.NoError(t, s.Read(context.Background(), func(query cluster.OwnQuery) error {
		var err error
		got, err = query(`SELECT phase, body(raw_json) ->> '$.status.phase' FROM main.objects`, 10, 1<<20)
		return err
	}))
	assert.Equal(t, [][]any{{"Running", "Pending"}}, got.Rows)
}

// Exec writes the store's file: a statement over main.objects reads what it set.
func TestExecWritesTheStoresFile(t *testing.T) {
	s := NewStore(t)
	s.Apply(t, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": "uid-1", "name": "api-0", "namespace": "prod"},
	})

	s.Exec(t, `UPDATE objects SET deletion_first_seen_at = ? WHERE uid = ?`, 1000, "uid-1")

	var got cluster.ClusterCachedDataQueryResult
	require.NoError(t, s.Read(context.Background(), func(query cluster.OwnQuery) error {
		var err error
		got, err = query(`SELECT deletion_first_seen_at FROM main.objects`, 10, 1<<20)
		return err
	}))
	assert.Equal(t, [][]any{{int64(1000)}}, got.Rows)
}

// A plan names how SQLite runs a statement, the tables by their main. names.
func TestPlanNamesTheIndexAStatementSearches(t *testing.T) {
	s := NewStore(t)

	plan := s.Plan(t, `SELECT name FROM main.objects WHERE api_version = 'v1' AND kind = 'Pod'`)

	assert.Contains(t, strings.Join(plan, "\n"), "INDEX objects_kind_namespace_name (api_version=? AND kind=?)")
}

// apiPod is a pod api-0 in prod.
func apiPod() map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"uid": "uid-1", "name": "api-0", "namespace": "prod"},
	}
}

// A shared store answers the objects it was built with, and its close removes its
// file.
func TestASharedStoreAnswersItsObjects(t *testing.T) {
	s, closeStore, err := NewSharedStore(apiPod())
	require.NoError(t, err)

	assert.Equal(t, [][]any{{"api-0"}}, s.Query(t, `SELECT name FROM objects`))

	require.NoError(t, closeStore())
	assert.NoFileExists(t, s.path)
}

// fatalTB stands in for *testing.T: its Fatal records what it was told and ends the
// goroutine, as *testing.T's does. Embedding testing.TB (nil) satisfies the
// interface's unexported method.
type fatalTB struct {
	testing.TB
	failed string
}

func (f *fatalTB) Helper() {}

func (f *fatalTB) Fatal(args ...any) {
	f.failed = fmt.Sprint(args...)
	runtime.Goexit()
}

// Every write to a shared store fails its test, and leaves the store as it was.
func TestAWriteToASharedStoreFailsItsTest(t *testing.T) {
	s, closeStore, err := NewSharedStore(apiPod())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, closeStore()) })

	writes := map[string]func(testing.TB){
		"Apply":   func(t testing.TB) { s.Apply(t, apiPod()) },
		"Delete":  func(t testing.TB) { s.Delete(t, apiPod()) },
		"Mirror":  func(t testing.TB) { s.Mirror(t, "apps/v1", "Deployment") },
		"SetBody": func(t testing.TB) { s.SetBody(t, "uid-1", apiPod()) },
		"Exec":    func(t testing.TB) { s.Exec(t, `DELETE FROM objects`) },
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			f := &fatalTB{}
			testutil.WaitReturn(t, func() { write(f) }, name+" to return")

			assert.Contains(t, f.failed, "a write to a shared store")
			assert.Equal(t, [][]any{{"api-0"}}, s.Query(t, `SELECT name FROM objects`))
		})
	}
}
