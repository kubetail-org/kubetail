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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitemigrate/sqlitemigratetest"
)

// shippedMigrations is every file in migrations/ by SHA-256. A new migration adds its
// line in the PR that writes it. Once a desktop release reads the file (schema.go),
// every installed log cache has run its migrations, so a line never changes again.
var shippedMigrations = map[string]string{
	"0001_init.sql": "0dfca4dc1794a3946802d45594bfd313ef3ecabfe1287c8368f7f77408842b9b",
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

// A chunk is not a replacement unless its insert says so.
func TestAChunkIsNotReplacedByDefault(t *testing.T) {
	t.Parallel()
	f := openTestFile(t)
	_, err := f.db.Exec(`INSERT INTO chunks (stream_id, pattern, from_ns, from_ord, to_ns, to_ord, backend,
		at_beginning, at_end, is_open, byte_count) VALUES (?, '', 1, 0, 2, 0, 'kubelet', 1, 0, 0, 3)`, insertStream(t, f))
	require.NoError(t, err)

	var replaced int
	require.NoError(t, f.readDB.QueryRow(`SELECT is_replaced FROM chunks`).Scan(&replaced))
	assert.Zero(t, replaced)
}
