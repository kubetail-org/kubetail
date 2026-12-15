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
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate/sqlitemigratetest"
)

// shippedMigrations is every file in migrations/ by SHA-256. A new migration adds its
// line in the PR that writes it. Once a desktop release carries a migration, every
// installed cache has run it, so its line never changes again.
var shippedMigrations = map[string]string{
	"0001_init.sql": "51eb225d8d90c587638fa26e48af9f5d6a5728b3855d86bfcfad6cfb57da903f",
}

func TestAShippedMigrationIsNeverEdited(t *testing.T) {
	t.Parallel()
	assert.Equal(t, shippedMigrations, sqlitemigratetest.Checksums(t, migrationsFS, "migrations"))
}

func TestEveryTableIsStrict(t *testing.T) {
	t.Parallel()
	assert.Empty(t, sqlitemigratetest.TablesNotStrict(t, db(t, newTestStore(t))))
}

func TestEveryFlagIsZeroOrOne(t *testing.T) {
	t.Parallel()
	assert.Empty(t, sqlitemigratetest.FlagsNotZeroOrOne(t, db(t, newTestStore(t))))
}

// A namespace's events are found through events_involved_namespace.
func TestTheEventsAreIndexedByInvolvedNamespace(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	m := NewManager(t.TempDir(), Retention{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(s.Release)
	_, err = db(t, s).ExecContext(ctx, `
		INSERT INTO events (uid, resource_version, write_seq, involved_kind, involved_namespace, raw_json, updated_at)
		VALUES ('ev-pod', '1', 1, 'Pod', 'prod', x'', 0), ('ev-node', '2', 2, 'Node', NULL, x'', 0)`)
	require.NoError(t, err)

	const inProd = `SELECT uid FROM events WHERE involved_namespace = 'prod'`
	var uid string
	require.NoError(t, db(t, s).QueryRowContext(ctx, inProd).Scan(&uid))
	assert.Equal(t, "ev-pod", uid)
	assert.Equal(t, 2, countRows(t, s, `SELECT count(*) FROM events`))
	assert.Contains(t, queryPlan(t, s, inProd), "events_involved_namespace")
}

// A lookup of one object's events by group, kind, namespace and name searches the index on the last three.
func TestTheEventsAreIndexedByInvolvedObject(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for _, table := range []string{"events", "deleted_events"} {
		plan := queryPlan(t, s, `SELECT uid FROM `+table+`
			WHERE involved_api_group = 'batch' AND involved_kind = 'Job' AND involved_namespace = 'prod' AND involved_name = 'migrate'`)
		assert.Contains(t, plan, table+"_kind_namespace_name (involved_kind=? AND involved_namespace=? AND involved_name=?)")
	}
}

// storesRowid reports whether the table keeps SQLite's implicit rowid. pragma_table_list's
// wr column is the declared form itself, so this reads the schema rather than inferring it.
func storesRowid(t *testing.T, s *Store, table string) bool {
	t.Helper()
	var withoutRowid bool
	require.NoError(t, db(t, s).QueryRowContext(context.Background(),
		`SELECT wr FROM pragma_table_list WHERE schema = 'main' AND name = ?`, table,
	).Scan(&withoutRowid))
	return !withoutRowid
}

// The all-key tables store their key once, in the table's own b-tree, rather than
// under a rowid with a second copy in an autoindex.
func TestTheAllKeyTablesHaveNoRowid(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	for _, table := range []string{"kind_cookies", "deletes_trimmed", "owner_refs",
		"labels", "kind_counts", "refs", "selectors", "selector_terms"} {
		assert.False(t, storesRowid(t, s, table), "%s should be WITHOUT ROWID", table)
	}
}

// tableColumns is the names of table's columns in main.
func tableColumns(t *testing.T, s *Store, table string) []string {
	t.Helper()
	rows, err := db(t, s).QueryContext(context.Background(),
		`SELECT name FROM pragma_table_info(?, 'main')`, table)
	require.NoError(t, err)
	defer rows.Close()

	var columns []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		columns = append(columns, name)
	}
	require.NoError(t, rows.Err())
	return columns
}

// uid is only a row's own id: a column that points at an object is named for what it points
// at, so a join reads which object each side is.
func TestAColumnThatPointsAtAnObjectIsNamedForIt(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	for _, tc := range []struct{ table, column string }{
		{"labels", "object_uid"},
		{"refs", "object_uid"},
		{"selectors", "object_uid"},
		{"selector_terms", "object_uid"},
		{"conditions", "object_uid"},
		{"phase_history", "object_uid"},
		{"condition_history", "object_uid"},
		{"spec_changes", "object_uid"},
		{"deletes", "deleted_uid"},
	} {
		t.Run(tc.table, func(t *testing.T) {
			columns := tableColumns(t, s, tc.table)
			assert.Contains(t, columns, tc.column)
			assert.NotContains(t, columns, "uid")
		})
	}
}

// A table whose rows are objects of their own is the only one with a uid column: a new table
// that points at an object names its column for it.
func TestOnlyATableOfObjectsHasAUIDColumn(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	assert.Equal(t, [][]any{{"deleted_events"}, {"deleted_objects"}, {"events"}, {"objects"}}, rowsOf(t, s, `
		SELECT t.name FROM pragma_table_list t, pragma_table_info(t.name, t.schema) c
		WHERE t.schema = 'main' AND c.name = 'uid' ORDER BY t.name`))
}

// The exclusions, each for its own reason — a wide row or a table with no key at all. The schema states which beside each; this is what would notice
// one of them being swept into the change.
func TestTheWideAndKeylessTablesKeepTheirRowid(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	for _, table := range []string{"objects", "events", "kind_catalog", "containers",
		"phase_history", "condition_history", "container_status_history"} {
		assert.True(t, storesRowid(t, s, table), "%s should keep its rowid", table)
	}
}

// kind_counts is reached only through triggers, so no other test's failure would name it:
// a form that broke them leaves the nav's per-kind badge frozen while every write succeeds.
func TestTheKindCounterMovesInBothDirections(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	counted := func() int {
		return countRows(t, s,
			`SELECT object_count FROM kind_counts WHERE api_version = ? AND kind = ?`,
			podKind.APIVersion, podKind.Kind)
	}

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("uid-1", "api-0", "1")))
	assert.Equal(t, 1, counted())

	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, pod("uid-1", "api-0", "2")))
	assert.Equal(t, 0, counted())
}

// queryPlan is what SQLite would do to answer a statement with args bound.
func queryPlan(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	return strings.Join(planDetails(t, db(t, s), query, args...), "\n")
}

// planDetails is each step of what SQLite would do to answer a statement on q, a database or
// one of its connections, with args bound.
func planDetails(t *testing.T, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, query string, args ...any) []string {
	t.Helper()
	rows, err := q.QueryContext(context.Background(), `EXPLAIN QUERY PLAN `+query, args...)
	require.NoError(t, err)
	defer rows.Close()

	var plan []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	return plan
}

// The events snapshot is the largest read in the file — nothing ages events out and nothing
// bounds the read — and its order has to be total, so it sorts by the uid tiebreak as well.
// The index carries that tiebreak IN THE SAME DIRECTION: an ascending one leaves the last
// term to a temp b-tree, which is a full sort of the table on every snapshot.
func TestTheEventsOrderIsServedByItsIndex(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	plan := queryPlan(t, s, statements[stmtSelectEvents].Text)

	assert.Contains(t, plan, "events_last_seen_at")
	assert.NotContains(t, plan, "TEMP B-TREE")
}

// The namespace scope recounts on every write ping, so each count is an index range,
// never a scan of objects or events.
func TestTheNamespacedKindCountsAreServedByIndexes(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	plan := queryPlan(t, s, statements[stmtSelectKindCatalogIn].Text, "prod")

	assert.Contains(t, plan, "events_involved_namespace")
	assert.Contains(t, plan, "objects_namespace_kind")
	assert.NotContains(t, plan, "SCAN e")
	assert.NotContains(t, plan, "SCAN o")
}

// The failing count is counted on every catalog read, so it is a range of objects_kind_verdict,
// whose key leads with the kind, the verdict and the namespace: the read visits only the objects
// counted, and never a body. The plan holds both CASE branches, the whole cache's and a
// namespace's.
func TestTheFailingCountIsServedByTheVerdictIndex(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	plan := queryPlan(t, s, statements[stmtSelectKindCatalogIn].Text, "prod")

	assert.Contains(t, plan, "COVERING INDEX objects_kind_verdict (api_version=? AND kind=? AND status_verdict=?)")
	assert.Contains(t, plan, "COVERING INDEX objects_kind_verdict (api_version=? AND kind=? AND status_verdict=? AND namespace=?)")
	assert.NotContains(t, plan, "SCAN o")
}

// A watch resumes from its cursor on every write ping, so each read of the deletes log is a
// range of its key with the uid in it: no table fetch per entry and no sort for a tie on seq.
func TestTheDeletesCursorReadsAreServedByTheKey(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	require.False(t, storesRowid(t, s, "deletes"), "deletes should be WITHOUT ROWID")

	for _, tc := range []struct {
		name string
		id   stmtID
		args []any
	}{
		{"objects", stmtSelectObjectDeletesSince, []any{"v1", "Pod", 0}},
		{"events", stmtSelectEventDeletesSince, []any{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := queryPlan(t, s, statements[tc.id].Text, tc.args...)

			assert.Contains(t, plan, "SEARCH deletes USING PRIMARY KEY (api_version=? AND kind=? AND seq>?)")
			assert.NotContains(t, plan, "TEMP B-TREE")
		})
	}
}

// The trim reads each kind's highest trimmed position in one pass over the log; the key's
// order is the GROUP BY's, so the pass never sorts.
func TestTheDeletesTrimPositionScansInKeyOrder(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)

	plan := queryPlan(t, s, statements[stmtRaiseTrimmedThrough].Text, 0)

	assert.Contains(t, plan, "SCAN deletes")
	assert.NotContains(t, plan, "TEMP B-TREE")
}
