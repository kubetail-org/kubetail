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

package updatecheck

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadRecord_ReadsAMissingCorruptOrOtherSchemaFileAsNone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "update-check.json")
	assert.Equal(t, stateRecord{}, readRecord[stateRecord](path))

	for _, data := range []string{
		`not json`,
		`{"schemaVersion": 2, "tried": "2026-12-13T00:00:00Z"}`,
		`{"tried": "2026-12-13T00:00:00Z"}`,
		`{"schemaVersion": 1, "tried": }`,
	} {
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
		assert.Equal(t, stateRecord{}, readRecord[stateRecord](path), data)
	}
}

func TestReadRecord_ReadsWhatWasWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update-check.json")
	tried := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	require.NoError(t, os.WriteFile(path, []byte(`{"schemaVersion": 1, "tried": "2026-12-13T00:00:00Z", "unknown": 1}`), 0o600))
	assert.Equal(t, stateRecord{SchemaVersion: 1, Tried: tried}, readRecord[stateRecord](path))
}

func TestRemoveLegacyCache_DeletesItsFilesAndTheEmptyDirectory(t *testing.T) {
	for _, keep := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "cache")
		require.NoError(t, os.Mkdir(dir, 0o700))
		for _, name := range legacyCacheFiles {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
		}
		if keep {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "other"), nil, 0o600))
		}
		RemoveLegacyCache(dir)
		for _, name := range legacyCacheFiles {
			assert.NoFileExists(t, filepath.Join(dir, name))
		}
		if keep {
			assert.FileExists(t, filepath.Join(dir, "other"))
		} else {
			assert.NoDirExists(t, dir)
		}
	}
}

func TestWriteFileAtomic_CreatesTheDirectoryAndReplacesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", "update-check.json")
	require.NoError(t, writeFileAtomic(path, []byte("one")))
	require.NoError(t, writeFileAtomic(path, []byte("two")))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "two", string(data))
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "a temporary file was left behind")
}

func TestWriteFileAtomic_FailsWhereItCannotWrite(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	assert.Error(t, writeFileAtomic(filepath.Join(file, "update-check.json"), []byte("{}")))

	// A directory stands where the file goes, so the rename fails.
	target := filepath.Join(dir, "update-check.json")
	require.NoError(t, os.Mkdir(target, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(target, "inside"), nil, 0o600))
	assert.Error(t, writeFileAtomic(target, []byte("{}")))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "a temporary file was left behind")
}
