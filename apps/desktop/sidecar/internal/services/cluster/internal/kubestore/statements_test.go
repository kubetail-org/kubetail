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
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlstmt"
)

// The pool is declared by hand beside the text, so a write filed as a read is invisible
// until SQLite answers "attempt to write a readonly database", and a read filed as a write
// queues behind the single write connection. Nothing but the text can say what a statement
// does, so the text is what this checks. No read here runs inside a write transaction, so
// none is OnBoth; adding one is a design decision, not a flag flip.
func TestEveryStatementDeclaresWhatItDoes(t *testing.T) {
	t.Parallel()

	// Reads the writer runs inside its own transaction, each with its reason.
	onWriter := map[stmtID]string{
		stmtStoredBodyOfChangedSpec:           "it must see the row the same transaction is about to replace",
		stmtSelectUIDsOfKind:                  "it picks the batch of rows the same transaction deletes",
		stmtSelectSweepPage:                   "it bounds the batch the same transaction records",
		stmtSelectContainerStatusHistoryOfPod: "it must see the history row the same transaction just wrote",
		stmtCountPodIncidents:                 "it reads the incident the same transaction rewrites",
		stmtSelectDueRecoveryPods:             "it reads the pods the same transaction writes again",
	}

	require.Len(t, statements, numStmts)
	for id, st := range statements {
		text := strings.TrimSpace(st.Text)
		// WITH counts: a read written as a CTE is still a read, and misfiling one as a
		// write would prepare it on the writer alone and queue it behind the single
		// write connection — the queuing the reader pool exists to prevent.
		want := sqlstmt.Writer
		if _, ok := onWriter[stmtID(id)]; !ok && (strings.HasPrefix(text, "SELECT") || strings.HasPrefix(text, "WITH")) {
			want = sqlstmt.Reader
		}
		assert.Equal(t, want, st.On, "declaration disagrees with the text: %s", text)
	}
}

// Beehive's rule, and the one this whole file exists to serve: a text at a call site is a
// text nothing prepared, so it is compiled on every call however constant it looks. The
// match is case-sensitive: every statement in the table is upper-case, and the helpers'
// error wraps ("delete rows: %w") open with the same verbs in lower case.
func TestNoSQLTextLivesOutsideTheTable(t *testing.T) {
	t.Parallel()

	// Statements that cannot be prepared here, each with its reason.
	exempt := map[string]string{
		"SELECT COALESCE(SUM(count), 0)": "the stats read also serves a CLOSED cache, " +
			"through a per-call read-only open that has no prepared set",
		"WITH q AS MATERIALIZED": "KubeQuery's wrap holds a statement the model wrote, " +
			"a new text on every call",
		"SELECT 1 UNION ALL SELECT 2": "KubeQuery holds it on a query connection, " +
			"which the prepared set does not reach",
	}

	names, err := filepath.Glob("*.go")
	require.NoError(t, err)

	fset := token.NewFileSet()
	sqlStart := regexp.MustCompile(`^(SELECT|INSERT|UPDATE|DELETE|WITH)\b`)
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") || name == "statements.go" {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, err)
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text := strings.TrimSpace(strings.Trim(lit.Value, "`\""))
			if !sqlStart.MatchString(text) {
				return true
			}
			for prefix := range exempt {
				if strings.HasPrefix(text, prefix) {
					return true
				}
			}
			t.Errorf("%s:%d: SQL text outside statements: %.60s…",
				name, fset.Position(lit.Pos()).Line, text)
			return true
		})
	}
}

// The relist prune evaluates its predicate once: the statement that records the deleted
// objects reads it, the log and the delete find those rows by the write's seq, and the
// cascades take the uids the delete returned.
func TestTheSweepEvaluatesItsPredicateOnce(t *testing.T) {
	t.Parallel()

	ids := []stmtID{stmtRecordSweptObjects, stmtLogSweepObjects, stmtSweepObjects}
	for _, c := range cascadeTables {
		ids = append(ids, c.byUIDs)
	}
	var predicates int
	for _, id := range ids {
		if strings.Contains(statements[id].Text, "updated_at <") {
			predicates++
		}
	}
	assert.Equal(t, 1, predicates)

	s := newTestStore(t)
	for _, id := range []stmtID{stmtLogSweepObjects, stmtSweepObjects} {
		plan := queryPlan(t, s, statements[id].Text, int64(1), int64(2), "v1", "Pod")
		assert.Regexp(t, `SEARCH deleted_objects USING INDEX deleted_objects_kind_seq \(api_version=\? AND kind=\? AND seq=\?\)`, plan, id)
	}
}

// A prune's page is read off objects_kind_ns_name alone, from where the page before it stopped,
// and its batch searches that page alone: a relist that keeps every object examines a page per
// transaction, not the whole kind in one.
func TestAPruneBatchExaminesOnePageOfTheKindsIndex(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	page := planDetails(t, db(t, s), statements[stmtSelectSweepPage].Text, "v1", "Pod", "prod", "api-0", int64(1), 800)
	// The page's own steps, under MATERIALIZE page, come before the first read of it. A sort
	// there would order the whole rest of the kind before the batch's first object.
	inner := page[:slices.Index(page, "SCAN page")]
	assert.Contains(t, inner, `SEARCH objects USING COVERING INDEX objects_kind_ns_name (api_version=? AND kind=? AND (namespace,name)>(?,?))`)
	assert.NotContains(t, inner, "USE TEMP B-TREE FOR ORDER BY")
	record := queryPlan(t, s, statements[stmtRecordSweptObjects].Text,
		int64(1), int64(2), nil, "v1", "Pod", int64(3), "prod", "api-0", int64(1), "prod", "api-9", int64(9))
	assert.Regexp(t, `SEARCH objects USING INDEX objects_kind_ns_name \(api_version=\? AND kind=\? AND \(namespace,name\)>\(\?,\?\) AND \(namespace,name\)<\(\?,\?\)\)`, record)
}

// A clear finds a batch of the kind's objects by an index on each table. A scan of
// deleted_objects would read every leaf page of the table, which holds the deleted objects'
// kept bodies, once per batch.
func TestAClearFindsItsBatchByIndexes(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	plan := queryPlan(t, s, statements[stmtSelectUIDsOfKind].Text, "v1", "Pod", 300)
	assert.Regexp(t, `SEARCH objects USING (COVERING )?INDEX objects_kind_\w+ \(api_version=\? AND kind=\?\)`, plan)
	assert.Regexp(t, `SEARCH deleted_objects USING (COVERING )?INDEX deleted_objects_kind_seq \(api_version=\? AND kind=\?\)`, plan)
	assert.NotRegexp(t, `SCAN (deleted_)?objects\b`, plan)
}
