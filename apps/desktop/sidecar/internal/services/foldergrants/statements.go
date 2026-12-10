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

// Every statement over folder_grants, named once and prepared once on the
// app's DB (sqlstmt.Set). The text lives here and never at a call site. A
// place is keyed by its chat's id and its cluster's, each the empty string
// where it names none.
package foldergrants

import "github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlstmt"

// stmtID indexes statements.
type stmtID int

const (
	stmtSelect stmtID = iota
	stmtUpsert
	stmtDelete
	numStmts int = iota
)

// statements is the table. A read that runs inside a write transaction is OnBoth.
var statements = []sqlstmt.Statement{
	// OnBoth, since a notice turn reads the grants again in its transaction.
	stmtSelect: sqlstmt.OnBoth(`SELECT id, folder, access FROM folder_grants
	WHERE chat_id IS nullif(?, '') AND cluster_id IS nullif(?, '') ORDER BY created_at, id`),
	// Inserts nothing, and returns no row, for a chat that is gone or a cluster
	// that is gone or marked for deletion. A folder granted again keeps its
	// row's id and created_at, and changes its access.
	stmtUpsert: sqlstmt.OnWriter(`INSERT INTO folder_grants (id, chat_id, cluster_id, folder, access, created_at)
	SELECT ?1, nullif(?2, ''), nullif(?3, ''), ?4, ?5, ?6 WHERE CASE
		WHEN ?2 <> '' THEN EXISTS (SELECT 1 FROM chats WHERE id = ?2)
		WHEN ?3 <> '' THEN EXISTS (SELECT 1 FROM clusters WHERE id = ?3 AND delete_requested_at IS NULL)
		ELSE 1 END
	ON CONFLICT (ifnull(chat_id, ''), ifnull(cluster_id, ''), folder) DO UPDATE SET access = excluded.access RETURNING id`),
	stmtDelete: sqlstmt.OnWriter(`DELETE FROM folder_grants
	WHERE chat_id IS nullif(?, '') AND cluster_id IS nullif(?, '') AND id = ?`),
}

type stmts = sqlstmt.Stmts[stmtID]
