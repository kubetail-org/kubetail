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

package chat

import (
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
)

// The pool is declared by hand, so a write filed as a read is invisible until SQLite
// answers "attempt to write a readonly database", and a read filed as a write queues
// behind the single write connection. Nothing but the text can say what a statement
// does, so the text is what this checks. Whether a read is OnReader or OnBoth is not
// the text's to say; the service tests answer that by driving every in-transaction
// path.
func TestEveryStatementDeclaresWhatItDoes(t *testing.T) {
	t.Parallel()

	require.Len(t, statements, numStmts)
	for _, st := range statements {
		text := strings.TrimSpace(st.Text)
		reads := strings.HasPrefix(text, "SELECT")
		assert.Equal(t, !reads, st.On == sqlstmt.Writer, "declaration disagrees with the text: %s", text)
	}
}

// A text at a call site is a text nothing prepared, so it is compiled on every call
// however constant it looks. The match is case-sensitive: every statement in the
// table is upper-case, and the helpers' error wraps ("delete chat: %w") open
// with the same verbs in lower case.
func TestNoSQLTextLivesOutsideTheTable(t *testing.T) {
	t.Parallel()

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
			if sqlStart.MatchString(text) {
				t.Errorf("%s:%d: SQL text outside statements: %.60s…",
					name, fset.Position(lit.Pos()).Line, text)
			}
			return true
		})
	}
}

// The chat list is read on every change to any chat, and the startup sweeps run on
// every launch over all history: each reads its rows off an index, never sorting
// or scanning the table.
func TestTheChatListAndTheStartupSweepsAreServedByIndexes(t *testing.T) {
	t.Parallel()

	db := appdbtest.Open(t).Read.DB
	for _, tc := range []struct {
		id    stmtID
		args  []any
		index string
	}{
		{stmtSelectChats, nil, "chats_updated_at"},
		{stmtFailStrandedRuns, []any{"", 0}, "agent_runs_unfinished"},
		{stmtCloseStrandedLLMCalls, []any{"", 0}, "llm_calls_unfinished"},
		{stmtCloseStrandedToolCalls, []any{"", 0}, "tool_calls_unfinished"},
	} {
		plan := queryPlan(t, db, statements[tc.id].Text, tc.args...)
		assert.Contains(t, plan, "INDEX "+tc.index, tc.index)
		assert.NotContains(t, plan, "TEMP B-TREE", tc.index)
	}
}

// The read of a chat's rule uses runs after each action a rule decides, so it
// reaches the chat's approvals by index and scans no table.
func TestTheRuleUsesReadScansNoTable(t *testing.T) {
	t.Parallel()

	plan := queryPlan(t, appdbtest.Open(t).Read.DB, statements[stmtSelectRuleUses].Text, "")
	assert.Contains(t, plan, "INDEX agent_runs_chat")
	assert.NotContains(t, plan, "SCAN")
}

// queryPlan is SQLite's plan for q with args bound, its steps' details joined by lines.
func queryPlan(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	rows, err := db.Query(`EXPLAIN QUERY PLAN `+q, args...)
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
	return strings.Join(plan, "\n")
}
