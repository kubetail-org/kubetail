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

package appdb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amorey/gobus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate/sqlitemigratetest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// Open creates a missing parent dir, runs the embedded migrations (recording
// the sequence in schema_migrations), and the file survives a close/reopen
// cycle.
func TestOpenCreatesMigratesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "app.db")

	db, err := Open(path, 0)
	require.NoError(t, err)
	require.FileExists(t, path)

	// Migrations ran: the schema_migrations sequence is at version 1.
	var v int
	require.NoError(t, db.Write.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v))
	require.Equal(t, 1, v)
	requireTables(t, db.Write.DB)
	require.NoError(t, db.Close())

	// Reopening the same file is idempotent — migrations are not re-applied.
	db2, err := Open(path, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db2.Close() })
	require.NoError(t, db2.Write.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v))
	require.Equal(t, 1, v)
	requireTables(t, db2.Write.DB)
}

// The reader is opened through OpenReader, not a second OpenWriter: query_only is in
// its DSN, so a write there is refused — and a read there sees what the writer
// committed, which is the two pools sharing one file.
func TestOpenReturnsAWriterAndAReader(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Write.Exec(`INSERT INTO clusters (id, source, created_at, updated_at) VALUES ('c', 'cloud', 0, 0)`)
	require.NoError(t, err)
	const insert = `INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES (?, 'c', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`
	_, err = db.Read.Exec(insert, "r")
	require.ErrorContains(t, err, "attempt to write a readonly database")
	_, err = db.Write.Exec(insert, "w")
	require.NoError(t, err)

	var id string
	require.NoError(t, db.Read.QueryRow(`SELECT id FROM chats`).Scan(&id))
	require.Equal(t, "w", id)
}

// A chat's messages and runs reference each other both ways, and neither
// cascades off the other: the run keeps its message, the answer keeps its run. One
// DELETE of the chat takes all of them, because SQLite checks a foreign key
// at the end of the statement — after the cascade off chats has removed
// both sides.
func TestDeletingAChatTakesItsMessagesAndRuns(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	for _, q := range []string{
		`INSERT INTO clusters (id, source, created_at, updated_at) VALUES ('k', 'cloud', 0, 0)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('c', 'k', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`,
		`INSERT INTO messages (id, chat_id, seq, role, content_json, request_key, created_at) VALUES ('u', 'c', 0, 'user', '[]', 'key', 0)`,
		`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, chat_id, trigger_message_id, provider, model, dialect, created_at)
		 VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'r', 'chat', 'dev', 'chat', 'c', 'u', 'p', 'm', 'fake', 0)`,
		`INSERT INTO messages (id, chat_id, seq, role, content_json, run_id, created_at) VALUES ('a', 'c', 1, 'assistant', '[]', 'r', 0)`,
	} {
		_, err := db.Write.Exec(q)
		require.NoError(t, err, q)
	}

	_, err = db.Write.Exec(`DELETE FROM chats WHERE id = 'c'`)
	require.NoError(t, err)
	for _, table := range []string{"messages", "agent_runs"} {
		var n int
		require.NoError(t, db.Read.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&n))
		require.Zero(t, n, table)
	}
}

// The two keys the send transaction relies on: a seq handed out twice in one
// chat is refused, and a message starts at most one run.
func TestMessagesAndRunsAreKeyedForOneTurn(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	for _, q := range []string{
		`INSERT INTO clusters (id, source, created_at, updated_at) VALUES ('k', 'cloud', 0, 0)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('c', 'k', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`,
		`INSERT INTO messages (id, chat_id, seq, role, content_json, created_at) VALUES ('u', 'c', 0, 'user', '[]', 0)`,
		`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, chat_id, trigger_message_id, provider, model, dialect, created_at)
		 VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'r', 'chat', 'dev', 'chat', 'c', 'u', 'p', 'm', 'fake', 0)`,
	} {
		_, err := db.Write.Exec(q)
		require.NoError(t, err, q)
	}

	_, err = db.Write.Exec(`INSERT INTO messages (id, chat_id, seq, role, content_json, created_at) VALUES ('u2', 'c', 0, 'user', '[]', 0)`)
	require.ErrorContains(t, err, "UNIQUE")
	_, err = db.Write.Exec(`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, chat_id, trigger_message_id, provider, model, dialect, created_at)
		 VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'r2', 'chat', 'dev', 'chat', 'c', 'u', 'p', 'm', 'fake', 0)`)
	require.ErrorContains(t, err, "UNIQUE")
}

// requireTables asserts the schema the migrations create: exactly the
// application tables (schema_migrations is the migrator's), each STRICT,
// the small-row ones WITHOUT ROWID, and the named indexes as declared — partial
// WHEREs and column order included.
func requireTables(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.Query(`SELECT name, wr, strict FROM pragma_table_list
		WHERE schema = 'main' AND type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'schema_migrations' ORDER BY name`)
	require.NoError(t, err)
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		var withoutRowid, strict int
		require.NoError(t, rows.Scan(&name, &withoutRowid, &strict))
		tables = append(tables, fmt.Sprintf("%s wr=%d strict=%d", name, withoutRowid, strict))
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{
		"agent_runs wr=0 strict=1",
		"approvals wr=1 strict=1",
		"background_tasks wr=1 strict=1",
		"chats wr=1 strict=1",
		"clusters wr=1 strict=1",
		"custom_instructions wr=0 strict=1",
		"env_vars wr=0 strict=1",
		"executables wr=0 strict=1",
		"folder_grants wr=0 strict=1",
		"incident_occurrences wr=1 strict=1",
		"incidents wr=0 strict=1",
		"llm_calls wr=0 strict=1",
		"memories wr=0 strict=1",
		"messages wr=0 strict=1",
		"monitor_targets wr=0 strict=1",
		"monitor_triage_starts wr=0 strict=1",
		"notifications wr=0 strict=1",
		"oauth_connections wr=1 strict=1",
		"os_notification_deliveries wr=0 strict=1",
		"permission_modes wr=0 strict=1",
		"permission_rules wr=0 strict=1",
		"rewound_requests wr=1 strict=1",
		"settings wr=0 strict=1",
		"shell_path wr=0 strict=1",
		"tool_calls wr=0 strict=1",
	}, tables)

	idx, err := db.Query(`SELECT sql FROM sqlite_master WHERE type = 'index' AND sql IS NOT NULL ORDER BY name`)
	require.NoError(t, err)
	defer idx.Close()
	var indexes []string
	for idx.Next() {
		var ddl string
		require.NoError(t, idx.Scan(&ddl))
		indexes = append(indexes, strings.Join(strings.Fields(ddl), " "))
	}
	require.NoError(t, idx.Err())
	require.Equal(t, []string{
		"CREATE INDEX agent_runs_chat ON agent_runs (chat_id)",
		"CREATE INDEX agent_runs_cluster ON agent_runs (cluster_id)",
		"CREATE INDEX agent_runs_parent_run ON agent_runs (parent_run_id)",
		"CREATE INDEX agent_runs_unfinished ON agent_runs (status) WHERE status IN ('queued', 'running', 'waiting_approval')",
		"CREATE INDEX agent_runs_waiting_approval ON agent_runs (chat_id) WHERE status = 'waiting_approval'",
		"CREATE UNIQUE INDEX approvals_call ON approvals (tool_call_id) WHERE kind = 'call'",
		"CREATE INDEX approvals_tool_call ON approvals (tool_call_id)",
		"CREATE INDEX background_tasks_chat ON background_tasks (chat_id)",
		"CREATE INDEX chats_cluster ON chats (cluster_id)",
		"CREATE INDEX chats_updated_at ON chats (updated_at, id)",
		"CREATE UNIQUE INDEX clusters_is_default ON clusters (is_default) WHERE is_default = 1",
		"CREATE UNIQUE INDEX custom_instructions_cluster ON custom_instructions (ifnull(cluster_id, ''))",
		"CREATE INDEX custom_instructions_cluster_id ON custom_instructions (cluster_id)",
		"CREATE INDEX env_vars_cluster ON env_vars (cluster_id)",
		"CREATE UNIQUE INDEX env_vars_cluster_name ON env_vars (ifnull(cluster_id, ''), name)",
		"CREATE INDEX folder_grants_chat ON folder_grants (chat_id, created_at, id)",
		"CREATE UNIQUE INDEX folder_grants_chat_cluster_folder ON folder_grants (ifnull(chat_id, ''), ifnull(cluster_id, ''), folder)",
		"CREATE INDEX folder_grants_cluster ON folder_grants (cluster_id)",
		"CREATE UNIQUE INDEX incident_occurrences_open ON incident_occurrences (incident_id) WHERE ended_at IS NULL",
		"CREATE INDEX incidents_last_seen_at ON incidents (last_seen_at)",
		"CREATE INDEX incidents_target_signal_subject ON incidents (target_id, target_uid, signal, subject_key)",
		"CREATE INDEX incidents_triage_run ON incidents (triage_run_id) WHERE triage_run_id IS NOT NULL",
		"CREATE UNIQUE INDEX llm_calls_run_seq ON llm_calls (run_id, seq)",
		"CREATE INDEX llm_calls_unfinished ON llm_calls (id) WHERE finished_at IS NULL",
		"CREATE INDEX memories_chat ON memories (chat_id)",
		"CREATE INDEX memories_cluster ON memories (cluster_id)",
		"CREATE UNIQUE INDEX memories_cluster_name ON memories (ifnull(cluster_id, ''), name)",
		"CREATE INDEX messages_run ON messages (run_id)",
		"CREATE INDEX monitor_triage_starts_target ON monitor_triage_starts (target_id, started_at)",
		"CREATE INDEX notifications_created_at ON notifications (created_at, id)",
		"CREATE UNIQUE INDEX notifications_event_key ON notifications (event_key)",
		"CREATE INDEX notifications_unread ON notifications (created_at, id) WHERE read_at IS NULL",
		"CREATE INDEX permission_rules_chat ON permission_rules (chat_id, created_at, id)",
		"CREATE INDEX rewound_requests_chat ON rewound_requests (chat_id)",
		"CREATE INDEX settings_cluster ON settings (cluster_id)",
		"CREATE UNIQUE INDEX settings_cluster_key ON settings (ifnull(cluster_id, ''), key)",
		"CREATE UNIQUE INDEX tool_calls_llm_call_position ON tool_calls (llm_call_id, position)",
		"CREATE INDEX tool_calls_spawned_run ON tool_calls (spawned_run_id)",
		"CREATE INDEX tool_calls_unfinished ON tool_calls (id) WHERE finished_at IS NULL AND runs_on = 'local_server'",
	}, indexes)
}

// foreignKeys is a table's references as (column → table.column, on delete).
func foreignKeys(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT "from", "table", "to", on_delete FROM pragma_foreign_key_list(?) ORDER BY id`, table)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var from, to, col, onDelete string
		require.NoError(t, rows.Scan(&from, &to, &col, &onDelete))
		out = append(out, fmt.Sprintf("%s -> %s.%s %s", from, to, col, onDelete))
	}
	require.NoError(t, rows.Err())
	return out
}

// Deleting a parent row looks up its children by the foreign key's column once per
// row deleted, so a column no index leads scans the child table each time: deleting
// a chat once scanned approvals for each of its tool calls. A partial index serves
// the lookup only if an equality on the column implies its WHERE.
func TestEachForeignKeysChildrenAreFoundByIndex(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	rows, err := db.Read.Query(`
		SELECT m.name, f."from" FROM sqlite_schema m, pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' ORDER BY m.name, f.id`)
	require.NoError(t, err)
	type foreignKey struct{ table, column string }
	var keys []foreignKey
	for rows.Next() {
		var k foreignKey
		require.NoError(t, rows.Scan(&k.table, &k.column))
		keys = append(keys, k)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.NotEmpty(t, keys)

	for _, k := range keys {
		plan := queryPlan(t, db.Read.DB, `SELECT 1 FROM `+k.table+` WHERE `+k.column+` = ?`, "x")
		assert.Regexp(t, `^SEARCH `+k.table+` USING (COVERING )?INDEX \S+ \(`+k.column+`=\?`, plan, "%s.%s", k.table, k.column)
	}
}

// queryPlan is SQLite's plan for q, its steps' details joined by lines.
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

// The call tables hang off the runs: a model call cascades off its run, a tool
// call off its model call, an approval off its tool call, and a spawned run's
// deletion nulls the tool call that spawned it. One DELETE of the chat
// takes every row of the turn, and the foreign keys check clean before and after.
func TestTheCallTablesCascadeOffTheRun(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.Equal(t, []string{"run_id -> agent_runs.id CASCADE"}, foreignKeys(t, db.Read.DB, "llm_calls"))
	require.Equal(t, []string{"spawned_run_id -> agent_runs.id SET NULL", "llm_call_id -> llm_calls.id CASCADE"}, foreignKeys(t, db.Read.DB, "tool_calls"))
	require.Equal(t, []string{"tool_call_id -> tool_calls.id CASCADE"}, foreignKeys(t, db.Read.DB, "approvals"))
	require.Equal(t, []string{"tool_call_id -> tool_calls.id CASCADE", "chat_id -> chats.id CASCADE"},
		foreignKeys(t, db.Read.DB, "background_tasks"))

	for _, q := range []string{
		`INSERT INTO clusters (id, source, created_at, updated_at) VALUES ('k', 'cloud', 0, 0)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('c', 'k', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`,
		`INSERT INTO messages (id, chat_id, seq, role, content_json, request_key, created_at) VALUES ('u', 'c', 0, 'user', '[]', 'key', 0)`,
		`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, chat_id, trigger_message_id, provider, model, dialect, created_at)
		 VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'r', 'chat', 'dev', 'chat', 'c', 'u', 'p', 'm', 'fake', 0)`,
		`INSERT INTO agent_runs (sandbox_json, permission_mode, id, parent_run_id, agent_type, app_version, trigger, chat_id, provider, model, dialect, created_at)
		 VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'child', 'r', 'chat', 'dev', 'agent', 'c', 'p', 'm', 'fake', 0)`,
		`INSERT INTO llm_calls (id, run_id, seq, provider, model, started_at) VALUES ('l', 'r', 0, 'p', 'm', 0)`,
		`INSERT INTO tool_calls (id, llm_call_id, position, tool_name, status, spawned_run_id, created_at) VALUES ('t', 'l', 0, 'spawn', 'running', 'child', 0)`,
		`INSERT INTO approvals (id, tool_call_id, created_at) VALUES ('a', 't', 0)`,
		`INSERT INTO background_tasks (id, chat_id, tool_call_id, output_path, status, started_at) VALUES ('b', 'c', 't', '/o', 'running', 0)`,
		`INSERT INTO rewound_requests (request_key, chat_id) VALUES ('rewound', 'c')`,
	} {
		_, err := db.Write.Exec(q)
		require.NoError(t, err, q)
	}
	requireForeignKeysClean(t, db.Read.DB)

	_, err = db.Write.Exec(`DELETE FROM agent_runs WHERE id = 'child'`)
	require.NoError(t, err)
	var spawned *string
	require.NoError(t, db.Read.QueryRow(`SELECT spawned_run_id FROM tool_calls WHERE id = 't'`).Scan(&spawned))
	require.Nil(t, spawned, "the spawned run's deletion nulls the pointer")

	_, err = db.Write.Exec(`DELETE FROM chats WHERE id = 'c'`)
	require.NoError(t, err)
	for _, table := range []string{"messages", "agent_runs", "llm_calls", "tool_calls", "approvals", "background_tasks", "rewound_requests"} {
		var n int
		require.NoError(t, db.Read.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&n))
		require.Zero(t, n, table)
	}
	requireForeignKeysClean(t, db.Read.DB)
}

// A cluster's memories go with its row; a chat's delete leaves the memories it
// wrote and clears the pointer. A name is unique within a scope, the global scope
// included, though NULL never equals NULL.
func TestMemoriesHangOffTheirClusterAndOutliveTheirChat(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.Equal(t, []string{"chat_id -> chats.id SET NULL", "cluster_id -> clusters.id CASCADE"},
		foreignKeys(t, db.Read.DB, "memories"))

	for _, q := range []string{
		`INSERT INTO clusters (id, source, created_at, updated_at) VALUES ('k', 'cloud', 0, 0)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('c', 'k', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`,
		`INSERT INTO memories (id, cluster_id, name, body, written_by, chat_id, created_at, updated_at)
		 VALUES ('m1', 'k', 'n', 'b', 'model', 'c', 0, 0)`,
		`INSERT INTO memories (id, cluster_id, name, body, written_by, created_at, updated_at)
		 VALUES ('m2', NULL, 'n', 'b', 'user', 0, 0)`,
		`INSERT INTO memories (id, cluster_id, name, body, written_by, created_at, updated_at)
		 VALUES ('m4', NULL, 'o', 'b', 'model', 0, 0)`,
	} {
		_, err := db.Write.Exec(q)
		require.NoError(t, err, q)
	}
	_, err = db.Write.Exec(`INSERT INTO memories (id, cluster_id, name, body, written_by, created_at, updated_at)
		VALUES ('m3', NULL, 'n', 'b', 'user', 0, 0)`)
	require.Error(t, err, "a second global memory under one name")

	_, err = db.Write.Exec(`DELETE FROM chats WHERE id = 'c'`)
	require.NoError(t, err)
	var chatID *string
	require.NoError(t, db.Read.QueryRow(`SELECT chat_id FROM memories WHERE id = 'm1'`).Scan(&chatID))
	require.Nil(t, chatID)

	_, err = db.Write.Exec(`DELETE FROM clusters WHERE id = 'k'`)
	require.NoError(t, err)
	var ids []string
	rows, err := db.Read.Query(`SELECT id FROM memories`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{"m2", "m4"}, ids)
	requireForeignKeysClean(t, db.Read.DB)
}

func requireForeignKeysClean(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	require.NoError(t, err)
	defer rows.Close()
	require.False(t, rows.Next(), "foreign_key_check reported a violation")
}

// The CHECK constraints refuse what the app never writes: a status, trigger, mode
// or role outside its list, and a flag that is not 0 or 1.
func TestTheChecksRefuseValuesOutsideTheirLists(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, q := range []string{
		`INSERT INTO clusters (id, source, created_at, updated_at) VALUES ('k', 'cloud', 0, 0)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('c', 'k', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`,
		`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, chat_id, provider, model, dialect, created_at) VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'r', 'chat', 'dev', 'chat', 'c', 'p', 'm', 'fake', 0)`,
		`INSERT INTO llm_calls (id, run_id, seq, provider, model, started_at) VALUES ('l', 'r', 0, 'p', 'm', 0)`,
		`INSERT INTO tool_calls (id, llm_call_id, position, tool_name, created_at) VALUES ('t', 'l', 0, 'list', 0)`,
	} {
		_, err := db.Write.Exec(q)
		require.NoError(t, err, q)
	}
	for _, q := range []string{
		`INSERT INTO clusters (id, source, created_at, updated_at) VALUES ('k2', 'file', 0, 0)`,
		`INSERT INTO clusters (id, source, is_enabled, created_at, updated_at) VALUES ('k2', 'cloud', 2, 0, 0)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('c2', 'k', 'monitor', '{}', 'manual', 'fake', 'fake', 0, 0)`,
		`INSERT INTO messages (id, chat_id, seq, role, content_json, created_at) VALUES ('m', 'c', 0, 'system', '[]', 0)`,
		`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, chat_id, provider, model, dialect, created_at) VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'r2', 'chat', 'dev', 'cron', 'c', 'p', 'm', 'fake', 0)`,
		`UPDATE agent_runs SET status = 'done' WHERE id = 'r'`,
		`UPDATE tool_calls SET status = 'ok' WHERE id = 't'`,
		`UPDATE tool_calls SET is_mutating = 2 WHERE id = 't'`,
		`INSERT INTO approvals (id, tool_call_id, status, created_at) VALUES ('a', 't', 'maybe', 0)`,
	} {
		_, err := db.Write.Exec(q)
		require.ErrorContains(t, err, "CHECK", q)
	}
	var status string
	require.NoError(t, db.Read.QueryRow(`SELECT status FROM tool_calls WHERE id = 't'`).Scan(&status))
	require.Equal(t, "pending", status, "the column's default")
}

// The clusters table's defaults: a row inserted with nothing but its identity and
// stamps is enabled and syncing; the source claim is unique.
func TestClustersTableDefaultsAndClaim(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	const insert = `INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES (?, 'kubeconfig', 'dev', 0, 0)`
	_, err = db.Write.Exec(insert, NewID())
	require.NoError(t, err)
	_, err = db.Write.Exec(insert, NewID())
	require.ErrorContains(t, err, "UNIQUE")

	var enabled, syncEnabled int
	var deleteRequestedAt *int64
	require.NoError(t, db.Read.QueryRow(`SELECT is_enabled, is_sync_enabled, delete_requested_at FROM clusters`).
		Scan(&enabled, &syncEnabled, &deleteRequestedAt))
	require.Equal(t, []int{1, 1}, []int{enabled, syncEnabled})
	require.Nil(t, deleteRequestedAt)
}

// The monitor's tables: a target is enabled by default with an empty read state,
// held as an object, one row per integration's key; an incident and its occurrences go with their
// target; an incident holds one open occurrence at most, and an occurrence's end
// and its reason come together, never before its start.
func TestTheMonitorTablesHoldWhatTheirChecksAllow(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	exec := func(q string, args ...any) error { _, err := db.Write.Exec(q, args...); return err }

	const target = `INSERT INTO monitor_targets (id, integration, key, label, created_at, updated_at) VALUES (?, 'kubernetes', ?, 'dev', 0, 0)`
	require.NoError(t, exec(target, "t1", "c1"))
	require.ErrorContains(t, exec(target, "t2", "c1"), "UNIQUE")
	var enabled, generation int
	var unknown string
	var uid, readAt *string
	require.NoError(t, db.Read.QueryRow(`SELECT is_enabled, generation, unknown_signals_json, current_uid, last_read_at FROM monitor_targets`).
		Scan(&enabled, &generation, &unknown, &uid, &readAt))
	assert.Equal(t, []any{1, 0, "{}"}, []any{enabled, generation, unknown})
	assert.Nil(t, uid)
	assert.Nil(t, readAt)
	assert.ErrorContains(t, exec(`UPDATE monitor_targets SET unknown_signals_json = 'nope'`), "CHECK")
	assert.ErrorContains(t, exec(`UPDATE monitor_targets SET unknown_signals_json = '[]'`), "CHECK")

	const incident = `INSERT INTO incidents (id, target_id, target_uid, subject_key, subject_label, signal, signal_label, severity, first_seen_at, last_seen_at, occurrence_count)
		VALUES (?, 't1', 'uid', 'apps/Deployment/default/web', 'Deployment default/web', 'kubernetes.crash_loop', 'Crash loop', ?, 0, 0, 1)`
	require.NoError(t, exec(incident, "i1", "warning"))
	assert.ErrorContains(t, exec(incident, "i2", "loud"), "CHECK")
	var alertedAt *int64
	require.NoError(t, db.Read.QueryRow(`SELECT alerted_at FROM incidents`).Scan(&alertedAt))
	assert.Nil(t, alertedAt)
	var triageState string
	require.NoError(t, db.Read.QueryRow(`SELECT triage_state FROM incidents`).Scan(&triageState))
	assert.Equal(t, "none", triageState)
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_state = 'maybe'`), "CHECK")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_state = 'queued'`), "CHECK", "a queued triage has its request")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_request_id = 'r1'`), "CHECK", "and only a queued one")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_state = 'done'`), "CHECK", "a done triage has its verdict")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_state = 'done', triage_verdict = 'shrug'`), "CHECK")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_state = 'failed'`), "CHECK", "a failed triage has its error")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_run_id = 'nope'`), "FOREIGN KEY")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_trigger = 'manual'`), "CHECK", "a triage never asked for has no trigger")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_state = 'failed', triage_error = 'x'`), "CHECK", "and one asked for has one")
	assert.ErrorContains(t, exec(`UPDATE incidents SET triage_state = 'failed', triage_error = 'x', triage_trigger = 'whim'`), "CHECK")
	require.NoError(t, exec(`INSERT INTO clusters (id, source, created_at, updated_at) VALUES ('c1', 'kubeconfig', 0, 0)`))
	require.NoError(t, exec(`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, cluster_id, provider, model, dialect, created_at)
		VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'r1', 'monitor', 'test', 'monitor', 'c1', 'fake', 'fake', 'fake', 0)`))
	require.NoError(t, exec(`UPDATE incidents SET triage_state = 'done', triage_verdict = 'dismiss', triage_run_id = 'r1', triage_trigger = 'automatic'`))
	require.NoError(t, exec(`DELETE FROM agent_runs WHERE id = 'r1'`))
	var runID *string
	require.NoError(t, db.Read.QueryRow(`SELECT triage_run_id FROM incidents`).Scan(&runID))
	assert.Nil(t, runID, "a run's delete leaves its triage")

	const occurrence = `INSERT INTO incident_occurrences (id, incident_id, seq, started_at, ended_at, end_reason) VALUES (?, 'i1', ?, 10, ?, ?)`
	require.NoError(t, exec(occurrence, "o1", 1, 20, "resolved"))
	require.NoError(t, exec(occurrence, "o2", 2, nil, nil))
	assert.ErrorContains(t, exec(occurrence, "o3", 3, nil, nil), "UNIQUE", "one open occurrence")
	assert.ErrorContains(t, exec(occurrence, "o4", 2, 30, "stale"), "UNIQUE", "a seq is never reused")
	assert.ErrorContains(t, exec(occurrence, "o5", 5, 30, nil), "CHECK", "an end has its reason")
	assert.ErrorContains(t, exec(occurrence, "o6", 6, 5, "stopped"), "CHECK", "no end before the start")
	assert.ErrorContains(t, exec(occurrence, "o7", 7, 30, "gone"), "CHECK")

	const start = `INSERT INTO monitor_triage_starts (target_id, started_at) VALUES (?, 0)`
	require.NoError(t, exec(start, "t1"))
	assert.ErrorContains(t, exec(start, "nope"), "FOREIGN KEY")

	require.NoError(t, exec(`DELETE FROM monitor_targets WHERE id = 't1'`))
	var left int
	require.NoError(t, db.Read.QueryRow(`SELECT (SELECT count(*) FROM incidents) + (SELECT count(*) FROM incident_occurrences)
		+ (SELECT count(*) FROM monitor_triage_starts)`).Scan(&left))
	assert.Zero(t, left, "a target's delete takes its incidents, their occurrences and its triage starts")
}

func TestTheNotificationTablesHoldWhatTheirChecksAllow(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	exec := func(q string, args ...any) error { _, err := db.Write.Exec(q, args...); return err }

	const notification = `INSERT INTO notifications (id, event_key, category, event_type, severity, title, body,
		source_type, source_id, labels_json, destination_json, occurred_at, created_at)
		VALUES (?, ?, 'monitoring', 'incident_alerted', ?, 'Crash loop', 'web on dev', ?, ?, ?, ?, 0, 0)`
	require.NoError(t, exec(notification, "n1", "k1", "warning", "incident", "i1", `{"subject":"web"}`, `{"type":"incident","incidentID":"i1"}`))
	require.NoError(t, exec(notification, "n2", "k2", "info", nil, nil, "{}", nil), "a notification may have no source and no destination")
	assert.ErrorContains(t, exec(notification, "n3", "k1", "info", nil, nil, "{}", nil), "UNIQUE", "one row per event")
	assert.ErrorContains(t, exec(notification, "n4", "k4", "loud", nil, nil, "{}", nil), "CHECK")
	assert.ErrorContains(t, exec(notification, "n5", "k5", "info", "incident", nil, "{}", nil), "CHECK", "a source has its id")
	assert.ErrorContains(t, exec(notification, "n6", "k6", "info", nil, "i1", "{}", nil), "CHECK", "and an id its type")
	assert.ErrorContains(t, exec(notification, "n7", "k7", "info", nil, nil, "nope", nil), "CHECK")
	assert.ErrorContains(t, exec(notification, "n8", "k8", "info", nil, nil, "[]", nil), "CHECK", "labels are an object")
	assert.ErrorContains(t, exec(notification, "n9", "k9", "info", nil, nil, "{}", "nope"), "CHECK")
	var readAt *int64
	require.NoError(t, db.Read.QueryRow(`SELECT read_at FROM notifications WHERE id = 'n1'`).Scan(&readAt))
	assert.Nil(t, readAt, "a notification starts unread")

	const delivery = `INSERT INTO os_notification_deliveries (notification_id) VALUES (?)`
	require.NoError(t, exec(delivery, "n1"))
	assert.ErrorContains(t, exec(delivery, "n1"), "UNIQUE", "one delivery per notification")
	assert.ErrorContains(t, exec(delivery, "nope"), "FOREIGN KEY")
	require.NoError(t, exec(delivery, "n2"))
	require.NoError(t, exec(`DELETE FROM notifications WHERE id = 'n2'`))
	var deliveries int
	require.NoError(t, db.Read.QueryRow(`SELECT count(*) FROM os_notification_deliveries`).Scan(&deliveries))
	assert.Equal(t, 1, deliveries, "a delivery goes with its notification")
	require.NoError(t, exec(notification, "n2", "k2", "info", nil, nil, "{}", nil))
	require.NoError(t, exec(delivery, "n2"))
	var seqs []int64
	rows, err := db.Read.Query(`SELECT seq FROM os_notification_deliveries ORDER BY seq`)
	require.NoError(t, err)
	for rows.Next() {
		var seq int64
		require.NoError(t, rows.Scan(&seq))
		seqs = append(seqs, seq)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []int64{1, 3}, seqs, "a deleted delivery's seq is never given again")
}

// A data dir that cannot hold app.db fails the open — both when the parent path
// cannot be created and when the file itself cannot be an SQLite database.
func TestOpenFailsOnAnUnusablePath(t *testing.T) {
	dir := t.TempDir()

	notADir := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(notADir, []byte("x"), 0o600))
	_, err := Open(filepath.Join(notADir, "app.db"), 0)
	require.ErrorContains(t, err, "mkdir")

	// A directory where the database file belongs: the dir already exists, so the
	// failure comes from the pool's first connection.
	_, err = Open(dir, 0)
	require.Error(t, err)
}

// A file a newer build migrated is refused with the runner's typed error, so a caller
// can name it to the user.
func TestOpenRefusesANewerFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := Open(path, 0)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	sqlitemigratetest.StampNewer(t, path)

	_, err = Open(path, 0)

	require.ErrorAs(t, err, new(*sqlitemigrate.NewerSchemaError))
}

// shippedMigrations is every file in migrations/ by SHA-256. A new migration adds its
// line in the PR that writes it. Once a desktop release carries a migration, every
// installed app.db has run it, so its line never changes again.
var shippedMigrations = map[string]string{
	"0001_init.sql": "55099e544d3b51ad43c2b9955d209388058a3ab3f2a225ec23587e39b92191ff",
}

func TestAShippedMigrationIsNeverEdited(t *testing.T) {
	assert.Equal(t, shippedMigrations, sqlitemigratetest.Checksums(t, migrationsFS, "migrations"))
}

// A chat names its sandbox record, which is a JSON object.
func TestAChatsSandboxIsAnObject(t *testing.T) {
	db, _ := openTestDB(t)
	_, err := db.Write.Exec(`INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES ('k', 'kubeconfig', 'k', 0, 0)`)
	require.NoError(t, err)
	const insert = `INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES (?, 'k', 'chat', ?, 'manual', 'fake', 'fake', 0, 0)`

	for _, refused := range []any{nil, "", "{", "[]", "true"} {
		_, err := db.Write.Exec(insert, "c", refused)
		assert.Error(t, err, "%v", refused)
	}
	_, err = db.Write.Exec(insert, "c", "{}")
	assert.NoError(t, err)
}

// A tool call's sandbox record is NULL or a JSON object.
func TestAToolCallsSandboxIsNullOrAnObject(t *testing.T) {
	db, _ := openTestDB(t)
	for _, seed := range []string{
		`INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES ('k', 'kubeconfig', 'k', 0, 0)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('h', 'k', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`,
		`INSERT INTO messages (id, chat_id, seq, role, content_json, created_at) VALUES ('m', 'h', 0, 'user', '[]', 0)`,
		`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, chat_id, trigger_message_id, provider, model, dialect, created_at)
		 VALUES ('{}', 'manual', 'r', 'chat', 'dev', 'chat', 'h', 'm', 'p', 'm', 'fake', 0)`,
		`INSERT INTO llm_calls (id, run_id, seq, provider, model, started_at) VALUES ('l', 'r', 0, 'p', 'm', 0)`,
	} {
		_, err := db.Write.Exec(seed)
		require.NoError(t, err, seed)
	}
	const insert = `INSERT INTO tool_calls (id, llm_call_id, position, tool_name, sandbox_json, created_at) VALUES (?, 'l', ?, 'Bash', ?, 0)`

	for i, refused := range []any{"", "{", "[]", "true"} {
		_, err := db.Write.Exec(insert, "refused", i, refused)
		assert.Error(t, err, "%v", refused)
	}
	_, err := db.Write.Exec(insert, "none", 10, nil)
	assert.NoError(t, err)
	_, err = db.Write.Exec(insert, "object", 11, "{}")
	assert.NoError(t, err)
}

func TestEveryTableIsStrict(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	assert.Empty(t, sqlitemigratetest.TablesNotStrict(t, db.Write.DB))
}

func TestEveryFlagIsZeroOrOne(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	assert.Empty(t, sqlitemigratetest.FlagsNotZeroOrOne(t, db.Write.DB))
}

// oauth_connections holds one row per provider, and a row's name is NULL until a
// sign-in writes it.
func TestTheOAuthConnectionsHoldOneRowPerProvider(t *testing.T) {
	ctx := context.Background()
	h, _ := openTestDB(t)
	db := h.Write

	_, err := db.ExecContext(ctx, `INSERT INTO oauth_connections (provider, created_at, updated_at) VALUES ('chatgpt', 0, 0)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO oauth_connections (provider, created_at, updated_at) VALUES ('chatgpt', 0, 0)`)
	assert.Error(t, err, "one row per provider")

	var name *string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT name FROM oauth_connections`).Scan(&name))
	assert.Nil(t, name)
	_, err = db.ExecContext(ctx, `UPDATE oauth_connections SET name = 'Ada' WHERE provider = 'chatgpt'`)
	require.NoError(t, err)
}

// The user's variables hold one name per scope, a cluster's going with it, and a
// tool call is shown none unless it says so.
func TestTheUsersVariablesHoldOneNamePerScope(t *testing.T) {
	ctx := context.Background()
	h, _ := openTestDB(t)
	db := h.Write
	for _, seed := range []string{
		`INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES ('c1', 'kubeconfig', 'ctx', 0, 0)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('h1', 'c1', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`,
		`INSERT INTO messages (id, chat_id, seq, role, content_json, request_key, created_at) VALUES ('m1', 'h1', 0, 'user', '[]', 'key', 0)`,
		`INSERT INTO agent_runs (sandbox_json, permission_mode, id, agent_type, app_version, trigger, chat_id, trigger_message_id, provider, model, dialect, created_at)
		 VALUES ('{"schemaVersion":1,"enabled":true,"capabilities":{}}', 'manual', 'r1', 'chat', 'dev', 'chat', 'h1', 'm1', 'p', 'm', 'fake', 0)`,
		`INSERT INTO llm_calls (id, run_id, seq, provider, model, started_at) VALUES ('l1', 'r1', 0, 'p', 'm', 0)`,
		`INSERT INTO tool_calls (id, llm_call_id, position, tool_name, status, working_directory, created_at) VALUES ('t1', 'l1', 0, 'Bash', 'running', '/w', 0)`,
	} {
		_, err := db.ExecContext(ctx, seed)
		require.NoError(t, err, seed)
	}

	var cwd string
	var env *string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT working_directory, environment_json FROM tool_calls WHERE id = 't1'`).Scan(&cwd, &env))
	assert.Equal(t, "/w", cwd)
	assert.Nil(t, env, "a call written without environment_json was shown no variables")

	insert := func(id string, cluster any, target string) error {
		_, err := db.ExecContext(ctx, `INSERT INTO env_vars (id, cluster_id, name, value, target, created_at, updated_at)
			VALUES (?, ?, 'HELM_NAMESPACE', 'apps', ?, 0, 0)`, id, cluster, target)
		return err
	}
	require.NoError(t, insert("every", nil, "both"))
	assert.Error(t, insert("every-again", nil, "sandbox"), "a second row of one name for every cluster")
	require.NoError(t, insert("cluster", "c1", "outside"), "the name again, in a cluster")
	assert.Error(t, insert("nowhere", "c1", "chat"), "a target outside the list")

	_, err := db.ExecContext(ctx, `DELETE FROM clusters WHERE id = 'c1'`)
	require.NoError(t, err)
	var ids string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT group_concat(id) FROM env_vars`).Scan(&ids))
	assert.Equal(t, "every", ids, "the cluster's row goes with it")
}

// A subscriber hears the keys it asked for and nothing else, and a burst on one key
// arrives as one ping.
func TestNotifyReachesASubscriberAndConflates(t *testing.T) {
	h, _ := openTestDB(t)
	rx := h.ListenForChanges("a", "b")
	defer rx.Close()

	for range 3 {
		h.Notify("a")
	}
	h.Notify("other")
	h.Notify("b")

	ev, err := rx.RecvContext(t.Context())
	require.NoError(t, err)
	require.Equal(t, "a", ev.Key)
	ev, err = rx.RecvContext(t.Context())
	require.NoError(t, err)
	require.Equal(t, "b", ev.Key)

	// Nothing else is pending: "other" was not subscribed to and the burst on "a"
	// collapsed.
	_, err = rx.TryRecv()
	require.Error(t, err)
}

// Closing the DB ends every subscription, so a receiver parked on RecvContext
// returns rather than outliving the pools it would read.
func TestSubscriptionsEndOnClose(t *testing.T) {
	h, err := Open(filepath.Join(t.TempDir(), "app.db"), 0)
	require.NoError(t, err)
	rx := h.ListenForChanges("a")

	done := make(chan error, 1)
	go func() {
		_, err := rx.RecvContext(context.Background())
		done <- err
	}()
	// Whether the receive parks before Close or finds the hub already closed, it
	// returns with the bus's error.
	require.NoError(t, h.Close())
	require.ErrorIs(t, testutil.Recv(t, done, "receiver woken by close"), gobus.ErrClosed)
	rx.Close()
}

// A subscription to no keys would wait forever: a caller error.
func TestListenForChangesWithNoKeysPanics(t *testing.T) {
	h, _ := openTestDB(t)
	require.Panics(t, func() { h.ListenForChanges() })
}

// The settings tables hold what their keys, checks and triggers allow, and a
// chat's or a cluster's rows go with it.
func TestTheSettingsTablesHoldWhatTheirChecksAllow(t *testing.T) {
	ctx := context.Background()
	h, _ := openTestDB(t)
	db := h.Write
	for _, seed := range []string{
		`INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES ('c1', 'kubeconfig', 'ctx', 1, 2)`,
		`INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('h1', 'c1', 'chat', '{}', 'manual', 'fake', 'fake', 3, 4)`,
	} {
		_, err := db.ExecContext(ctx, seed)
		require.NoError(t, err, seed)
	}

	// count is how many rows of from there are.
	count := func(from string) int {
		t.Helper()
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM `+from).Scan(&n))
		return n
	}
	exec := func(q string, args ...any) error {
		_, err := db.ExecContext(ctx, q, args...)
		return err
	}

	setting := func(key string, cluster, value any) error {
		return exec(`INSERT INTO settings (key, cluster_id, value, created_at, updated_at) VALUES (?, ?, ?, 0, 0)`, key, cluster, value)
	}
	require.NoError(t, setting("tools.Bash.enabled", nil, 0), "a setting for every cluster")
	assert.Error(t, setting("tools.Bash.enabled", nil, 1), "a second row of one key for every cluster")
	require.NoError(t, setting("tools.Bash.enabled", "c1", 1), "the key again, in a cluster")
	assert.Error(t, setting("tools.Bash.enabled", "c1", 0), "a second row of one key in a cluster")
	assert.Error(t, setting("x.y", "c2", 1), "a cluster that does not exist")
	assert.Error(t, setting("", nil, 1), "an empty key")
	assert.Error(t, setting("x.real", nil, 1.5), "a real")
	assert.Error(t, setting("x.blob", nil, []byte{1}), "a blob")
	require.NoError(t, setting("x.null", nil, nil), "a NULL is the default, chosen")
	require.NoError(t, setting("x.int", nil, int64(7)))
	var kind string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT typeof(value) FROM settings WHERE key = 'x.int'`).Scan(&kind))
	assert.Equal(t, "integer", kind, "an integer stays an integer")

	rule := func(id string, chat any, target, scope string) error {
		return exec(`INSERT INTO permission_rules (id, chat_id, effect, access_level, principal, target, scope, service, operation, resource, created_at, updated_at)
			VALUES (?, ?, 'allow', 'write', '*', ?, ?, '*', '*', '*', 0, 0)`, id, chat, target, scope)
	}
	require.NoError(t, rule("r1", nil, "kubernetes", "c1"), "a cluster's cluster-scoped rule")
	require.NoError(t, rule("r2", nil, "kubernetes", "c1/web"), "a cluster's namespace rule")
	require.NoError(t, rule("r3", "h1", "kubernetes", "c1/**"), "a chat's rule")
	require.NoError(t, rule("r4", nil, "kubernetes", "c10/web"), "another cluster whose id starts the same")
	require.NoError(t, rule("r5", nil, "aws", "c1"), "another target's account of the same name")
	require.NoError(t, rule("r6", nil, "kubernetes", "*/web"), "a rule for every cluster")
	require.NoError(t, rule("r7", nil, "kubernetes", "c_/web"), "a scope LIKE would take for the cluster's")
	for name, err := range map[string]error{
		"the empty id":        rule("", nil, "kubernetes", "c1"),
		"a second id":         rule("r1", nil, "kubernetes", "c1"),
		"a chat that is gone": rule("x1", "h2", "kubernetes", "c1"),
		"a NULL scope": exec(`INSERT INTO permission_rules (id, effect, access_level, principal, target, scope, service, operation, resource, created_at, updated_at)
			VALUES ('x2', 'allow', 'write', '*', 'kubernetes', NULL, '*', '*', '*', 0, 0)`),
	} {
		assert.Error(t, err, name)
	}

	mode := func(target, account, mode string) error {
		return exec(`INSERT INTO permission_modes (target, account, mode, created_at, updated_at) VALUES (?, ?, ?, 0, 0)`, target, account, mode)
	}
	require.NoError(t, mode("kubernetes", "*", "manual"), "the target's default")
	require.NoError(t, mode("kubernetes", "c1", "auto"), "a cluster's")
	require.NoError(t, mode("kubernetes", "c10", "auto"), "another cluster's")
	require.NoError(t, mode("aws", "c1", "read-only"), "another target's account of the same name")
	assert.Error(t, mode("kubernetes", "c1", "manual"), "a second row of one account")
	assert.Zero(t, count(`sqlite_schema WHERE name = 'kube_rules'`), "kube_rules is not created")

	grant := func(id string, chat, cluster any, folder, access string) error {
		return exec(`INSERT INTO folder_grants (id, chat_id, cluster_id, folder, access, created_at) VALUES (?, ?, ?, ?, ?, 0)`, id, chat, cluster, folder, access)
	}
	require.NoError(t, grant("f1", nil, nil, "/srv/code", "read"), "an always grant")
	require.NoError(t, grant("f2", "h1", nil, "/srv/code", "write"), "the folder again, in a chat")
	require.NoError(t, grant("f3", nil, "c1", "/srv/code", "write"), "the folder again, on a cluster")
	assert.Error(t, grant("f4", nil, nil, "/srv/code", "write"), "a second always grant of one folder")
	assert.Error(t, grant("f5", "h1", nil, "/srv/code", "read"), "a second grant of one folder in a chat")
	assert.Error(t, grant("f6", nil, "c1", "/srv/code", "read"), "a second grant of one folder on a cluster")
	assert.Error(t, grant("f7", nil, nil, "", "read"), "no folder")
	assert.Error(t, grant("f8", nil, nil, "/srv/other", "execute"), "an access outside the two")
	assert.Error(t, grant("f9", "h2", nil, "/srv/other", "read"), "a chat that is gone")
	assert.Error(t, grant("f10", nil, "c2", "/srv/other", "read"), "a cluster that is gone")
	assert.Error(t, grant("f11", "h1", "c1", "/srv/other", "read"), "a chat's grant that names a cluster")
	require.NoError(t, exec(`INSERT INTO folder_grants (id, chat_id, cluster_id, folder, access, created_at) VALUES ('f12', NULL, NULL, '/srv/code', 'write', 1)
		ON CONFLICT (ifnull(chat_id, ''), ifnull(cluster_id, ''), folder) DO UPDATE SET access = excluded.access`))
	var id, access string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT id, access FROM folder_grants WHERE chat_id IS NULL AND cluster_id IS NULL`).Scan(&id, &access))
	assert.Equal(t, []string{"f1", "write"}, []string{id, access}, "a grant again keeps its row")

	require.NoError(t, exec(`INSERT INTO executables (name, invocation, created_at) VALUES ('k9s', 'k9s version', 22)`))
	assert.Error(t, exec(`INSERT INTO executables (name, invocation, created_at) VALUES ('k9s', 'k9s info', 23)`), "a second row of one name")
	assert.Error(t, exec(`INSERT INTO executables (name, invocation, created_at) VALUES ('stern', NULL, 24)`), "an invocation is NOT NULL")
	assert.Error(t, exec(`INSERT INTO executables (name, invocation, created_at) VALUES ('stern', 'stern', 'now')`), "created_at is an INTEGER")

	require.NoError(t, exec(`INSERT INTO shell_path (id, path) VALUES (1, '/usr/bin:/bin')`))
	assert.Error(t, exec(`INSERT INTO shell_path (id, path) VALUES (2, '/bin')`), "one row at most")
	assert.Error(t, exec(`INSERT OR REPLACE INTO shell_path (id, path) VALUES (1, NULL)`), "a path is NOT NULL")

	require.NoError(t, exec(`DELETE FROM chats WHERE id = 'h1'`))
	assert.Zero(t, count(`permission_rules WHERE chat_id IS NOT NULL`), "a chat's rules go with it")
	assert.Zero(t, count(`folder_grants WHERE chat_id IS NOT NULL`), "a chat's folder grants go with it")
	require.NoError(t, exec(`DELETE FROM clusters WHERE id = 'c1'`))
	assert.Zero(t, count(`settings WHERE cluster_id IS NOT NULL`), "a cluster's settings go with it")
	assert.Zero(t, count(`folder_grants WHERE cluster_id IS NOT NULL`), "a cluster's folder grants go with it")
	assert.Equal(t, 1, count(`folder_grants`), "every cluster's folder grant stays")
	// ids is the ids of from's rows, in order.
	ids := func(q string) string {
		t.Helper()
		var s string
		require.NoError(t, db.QueryRowContext(ctx, q).Scan(&s))
		return s
	}
	assert.Equal(t, "r4,r5,r6,r7", ids(`SELECT group_concat(id) FROM (SELECT id FROM permission_rules ORDER BY id)`), "a cluster's rules go with it, and no other")
	assert.Equal(t, "aws:c1,kubernetes:*,kubernetes:c10", ids(`SELECT group_concat(target || ':' || account) FROM (SELECT * FROM permission_modes ORDER BY 1, 2)`), "a cluster's mode goes with it, and no other")
}

// A cluster is not the default until marked, at most one row is marked, and the
// mark is 0 or 1.
func TestAtMostOneClusterIsTheDefault(t *testing.T) {
	ctx := context.Background()
	h, _ := openTestDB(t)
	db := h.Write
	for _, seed := range []string{
		`INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES ('c1', 'kubeconfig', 'a', 1, 2)`,
		`INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES ('c2', 'kubeconfig', 'b', 3, 4)`,
	} {
		_, err := db.ExecContext(ctx, seed)
		require.NoError(t, err, seed)
	}

	var marked int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM clusters WHERE is_default <> 0`).Scan(&marked))
	assert.Zero(t, marked, "a new row is not the default")

	mark := func(id string, value int) error {
		_, err := db.ExecContext(ctx, `UPDATE clusters SET is_default = ? WHERE id = ?`, value, id)
		return err
	}
	require.NoError(t, mark("c1", 1))
	assert.Error(t, mark("c2", 1), "a second default")
	assert.Error(t, mark("c2", 2), "is_default is 0 or 1")
	require.NoError(t, mark("c1", 0))
	require.NoError(t, mark("c2", 1), "the default moves once the first is cleared")
}
