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
// place is keyed by its chat's id, the always grants' by the empty string.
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
	WHERE chat_id IS nullif(?, '') ORDER BY created_at, id`),
	// Inserts nothing, and returns no row, for a chat that is gone. A folder
	// granted again keeps its row's id and created_at, and changes its access.
	stmtUpsert: sqlstmt.OnWriter(`INSERT INTO folder_grants (id, chat_id, folder, access, created_at)
	SELECT ?1, nullif(?2, ''), ?3, ?4, ?5 WHERE ?2 = '' OR EXISTS (SELECT 1 FROM chats WHERE id = ?2)
	ON CONFLICT (ifnull(chat_id, ''), folder) DO UPDATE SET access = excluded.access RETURNING id`),
	stmtDelete: sqlstmt.OnWriter(`DELETE FROM folder_grants WHERE chat_id IS nullif(?, '') AND id = ?`),
}

type stmts = sqlstmt.Stmts[stmtID]

// selectEveryGrant is the always grants and every chat's, the always ones in
// the order written. It is outside the table since StartupFolders reads
// before any Service has prepared one.
const selectEveryGrant = `SELECT chat_id IS NULL, folder, access FROM folder_grants ORDER BY created_at, id`
