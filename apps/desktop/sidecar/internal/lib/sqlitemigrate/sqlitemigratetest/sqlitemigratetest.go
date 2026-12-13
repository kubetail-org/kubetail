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

// Package sqlitemigratetest is what a store's tests use to pin its shipped formats: it
// makes a database look written by a newer build, checksums a migration set, and lists
// the tables that are not STRICT and the flags not held to 0 or 1.
// Test-only, imported by no production code.
package sqlitemigratetest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io/fs"
	"path"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlitepool"
)

// NewerVersion is the schema version StampNewer records, above any this build carries.
const NewerVersion = 999

// StampNewer records NewerVersion in the schema_migrations table of the closed database at
// path, as a newer build's migration would. The database must have been migrated once.
func StampNewer(t testing.TB, path string) {
	t.Helper()
	db, err := sqlitepool.OpenWriter(path)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	_, err = db.Exec(
		`INSERT INTO schema_migrations(version, name, applied_at) VALUES (?, '0999_test.sql', 0)`,
		NewerVersion,
	)
	require.NoError(t, err)
}

// Checksums answers each *.sql file in fsys's dir by its SHA-256, in hex, keyed by file
// name. A store's test compares it with the migrations its releases shipped.
func Checksums(t testing.TB, fsys fs.FS, dir string) map[string]string {
	t.Helper()
	names, err := fs.Glob(fsys, dir+"/*.sql")
	require.NoError(t, err)
	sums := make(map[string]string, len(names))
	for _, name := range names {
		b, err := fs.ReadFile(fsys, name)
		require.NoError(t, err)
		sum := sha256.Sum256(b)
		sums[path.Base(name)] = hex.EncodeToString(sum[:])
	}
	return sums
}

// TablesNotStrict answers the name of each table in db's main schema that is not STRICT,
// SQLite's own tables aside.
func TablesNotStrict(t testing.TB, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM pragma_table_list
		WHERE schema = 'main' AND type = 'table' AND name NOT LIKE 'sqlite_%' AND strict = 0
		ORDER BY name`)
	require.NoError(t, err)
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, rows.Err())
	return names
}

// FlagsNotZeroOrOne answers, as table.column, each flag in db's main schema (a column
// named is_…, has_… or at_…) whose table does not hold it to 0 or 1 with
// CHECK (<column> IN (0, 1)). SQLite has no boolean type: the CHECK is what makes one.
func FlagsNotZeroOrOne(t testing.TB, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT m.name || '.' || c.name
		FROM sqlite_master m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND (c.name LIKE 'is\_%' ESCAPE '\' OR c.name LIKE 'has\_%' ESCAPE '\' OR c.name LIKE 'at\_%' ESCAPE '\')
		  AND instr(m.sql, 'CHECK (' || c.name || ' IN (0, 1))') = 0
		ORDER BY 1`)
	require.NoError(t, err)
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var column string
		require.NoError(t, rows.Scan(&column))
		columns = append(columns, column)
	}
	require.NoError(t, rows.Err())
	return columns
}
