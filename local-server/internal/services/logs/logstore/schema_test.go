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

package logstore

import (
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate/sqlitemigratetest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitepool"
)

// shippedMigrations is every file in migrations/ by SHA-256. A new migration adds its
// line in the PR that writes it. Once a desktop release carries a migration, every
// installed log cache has run it, so its line never changes again.
var shippedMigrations = map[string]string{
	"0001_init.sql":               "0d35a6e40270de95b4d24bdac033bc0dde44955f311129042b69804be04dd8f7",
	"0002_chunks_is_replaced.sql": "151aa0856f9d3881f2bf56be96aa59a8181949ea8a7f858d488b29c55b6868b1",
}

func TestAShippedMigrationIsNeverEdited(t *testing.T) {
	t.Parallel()
	assert.Equal(t, shippedMigrations, sqlitemigratetest.Checksums(t, migrationsFS, "migrations"))
}

func TestEveryTableIsStrict(t *testing.T) {
	t.Parallel()
	assert.Empty(t, sqlitemigratetest.TablesNotStrict(t, openTestFile(t).db.DB))
}

// SQLite has no boolean type: a flag's CHECK is what holds it to 0 or 1.
func TestEveryFlagIsZeroOrOne(t *testing.T) {
	t.Parallel()
	assert.Empty(t, sqlitemigratetest.FlagsNotZeroOrOne(t, openTestFile(t).db.DB))
}

// A file of the first schema keeps its chunks when 0002 adds is_replaced, each one
// not replaced.
func TestTheReplacedMarkMigratesAFileOfTheFirstSchema(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "1.db")
	first, err := fs.ReadFile(migrationsFS, "migrations/0001_init.sql")
	require.NoError(t, err)
	db, err := sqlitepool.OpenWriter(path)
	require.NoError(t, err)
	_, err = sqlitemigrate.Apply(t.Context(), db.DB, fstest.MapFS{"migrations/0001_init.sql": {Data: first}}, "migrations")
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO streams (namespace, pod_name, pod_uid, container_name, is_default, container_id,
		node_name, region, zone, os, arch, labels_json) VALUES ('web', 'api', '', 'app', 1, 'c1', '', '', '', '', '', '{}')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO chunks (stream_id, pattern, from_ns, from_ord, to_ns, to_ord, backend,
		at_beginning, at_end, is_open, byte_count) VALUES (1, '', 1, 0, 2, 0, 'kubelet', 1, 0, 0, 3)`)
	require.NoError(t, err)
	require.NoError(t, sqlitepool.CloseAll(sqlitepool.CloseBudget, db))

	f, err := openFile(path, sqlitepool.CloseBudget)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, f.close()) })
	chunks, err := queryChunks(t.Context(), f.set.Stmts(), stmtSelectChunks, 1)
	require.NoError(t, err)

	require.Len(t, chunks, 1)
	assert.Equal(t, Chunk{ID: chunks[0].ID, From: Pos{TS: 1}, To: Pos{TS: 2}, AtBeginning: true, Bytes: 3}, chunks[0])
}
