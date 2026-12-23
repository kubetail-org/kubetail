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

package cluster

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/safe"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/internal/kubestore"
)

// fingerprintKeyPath is a key file's path in a directory of the test's.
func fingerprintKeyPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "fingerprint-key.json")
}

// savedKey is the key the file at path holds.
func savedKey(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var e fingerprintKeyEntry
	require.NoError(t, json.Unmarshal(data, &e))
	assert.Equal(t, fingerprintKeyVersion, e.SchemaVersion)
	key, err := base64.StdEncoding.DecodeString(e.Key)
	require.NoError(t, err)
	return key
}

// loadedKey is loadedKey(t, path)'s fingerprinter, its registrations with safe forgotten
// when the test ends.
func loadedKey(t *testing.T, path string) *kubestore.Fingerprinter {
	t.Helper()
	k := loadFingerprintKey(path)
	t.Cleanup(func() { _ = k.Close() })
	return k.fingerprinter
}

// unreadablePath is a path no file can be read or made at: its parent is a file.
func unreadablePath(t *testing.T) string {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "a-file")
	require.NoError(t, os.WriteFile(parent, nil, 0o600))
	return filepath.Join(parent, "fingerprint-key.json")
}

func TestAStartWithNoFingerprintKeyFileMakesAndSavesOne(t *testing.T) {
	t.Parallel()

	path := fingerprintKeyPath(t)

	assert.NotNil(t, loadedKey(t, path))
	key := savedKey(t, path)
	assert.Len(t, key, fingerprintKeySize)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.JSONEq(t, `{"schemaVersion":1,"key":"`+base64.StdEncoding.EncodeToString(key)+`"}`, string(data))
}

// The next start reads the same key, so a value keeps its fingerprint across starts.
func TestTheNextStartReadsTheSameFingerprintKey(t *testing.T) {
	t.Parallel()

	path := fingerprintKeyPath(t)
	first := loadedKey(t, path)
	saved, err := os.ReadFile(path)
	require.NoError(t, err)

	second := loadedKey(t, path)

	assert.Equal(t, first, second)
	again, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, saved, again, "the second start writes nothing")
}

// desktop/v0.1.2 stamped the file `v`: an upgrade keeps every fingerprint.
func TestAFingerprintKeyFileStampedVIsRead(t *testing.T) {
	t.Parallel()

	path := fingerprintKeyPath(t)
	key := bytes.Repeat([]byte{8}, fingerprintKeySize)
	entry := `{"v":1,"key":"` + base64.StdEncoding.EncodeToString(key) + `"}`
	require.NoError(t, os.WriteFile(path, []byte(entry), 0o600))

	assert.Equal(t, kubestore.NewFingerprinter(key), loadedKey(t, path))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, entry, string(data), "the file is left as it was")
}

func TestAFingerprintKeyFileThatDoesNotParseIsReplaced(t *testing.T) {
	t.Parallel()

	for _, v := range []string{"garbage", `{"schemaVersion":1,"key":"not base64!"}`, `{"schemaVersion":1,"key":"c2hvcnQ="}`} {
		path := fingerprintKeyPath(t)
		require.NoError(t, os.WriteFile(path, []byte(v), 0o600))

		assert.NotNil(t, loadedKey(t, path), v)
		assert.Len(t, savedKey(t, path), fingerprintKeySize, v)
	}
}

// The path is checked before the file is read, so an oversized file cannot exhaust memory at
// start. It is left in place, though its start is a valid key, so the key can be recovered.
func TestAFingerprintKeyFilePastTheLimitIsLeft(t *testing.T) {
	t.Parallel()

	path := fingerprintKeyPath(t)
	key := bytes.Repeat([]byte{7}, fingerprintKeySize)
	entry := `{"schemaVersion":1,"key":"` + base64.StdEncoding.EncodeToString(key) + `"}`
	padded := entry + strings.Repeat(" ", maxFingerprintKeyFile)
	require.NoError(t, os.WriteFile(path, []byte(padded), 0o600))

	assert.Nil(t, loadedKey(t, path))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, padded, string(data))
}

// A newer Kubetail's file is left for it, and this build fingerprints nothing.
func TestAFingerprintKeyFileOfANewerVersionIsLeft(t *testing.T) {
	t.Parallel()

	path := fingerprintKeyPath(t)
	newer := `{"schemaVersion":2,"key":"anything"}`
	require.NoError(t, os.WriteFile(path, []byte(newer), 0o600))

	assert.Nil(t, loadedKey(t, path))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, newer, string(data))
}

// A file that cannot be read is no proof there is no key, so nothing is written over it.
func TestAFingerprintKeyFileThatCannotBeReadLeavesNoKey(t *testing.T) {
	t.Parallel()

	path := fingerprintKeyPath(t)
	require.NoError(t, os.Mkdir(path, 0o700))

	assert.Nil(t, loadedKey(t, path))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, info.IsDir(), "nothing was written in its place")
}

func TestTheFingerprintKeyNeverReachesALog(t *testing.T) {
	t.Parallel()

	path := fingerprintKeyPath(t)
	loadedKey(t, path)
	key := savedKey(t, path)
	encoded := base64.StdEncoding.EncodeToString(key)

	line := safe.String("key " + encoded + " raw " + string(key))

	assert.NotContains(t, line, encoded)
	assert.NotContains(t, line, string(key))
	assert.Contains(t, line, safe.Redacted)
}

// The registrations last as long as the key's holder: once it closes, the key is no longer
// blanked, so a service made and closed again and again does not grow safe's list.
func TestAClosedFingerprintKeyIsForgotten(t *testing.T) {
	t.Parallel()

	path := fingerprintKeyPath(t)
	k := loadFingerprintKey(path)
	encoded := base64.StdEncoding.EncodeToString(savedKey(t, path))
	require.NotContains(t, safe.String(encoded), encoded)

	require.NoError(t, k.Close())

	assert.Contains(t, safe.String(encoded), encoded)
}

// storedPassword writes a Secret into cache 1 of svc's store and answers its stored
// password, as KubeQuery reads it.
func storedPassword(t *testing.T, svc Service) any {
	t.Helper()
	store, err := svc.(*service).kubestoreMgr.(*kubestore.Manager).OpenOrCreate(1)
	require.NoError(t, err)
	defer store.Release()
	secretKind := kubestore.Kind{APIVersion: "v1", Kind: "Secret", Resource: "secrets"}
	require.NoError(t, store.ApplyChange(t.Context(), secretKind, watch.Added, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"uid": "uid-1", "name": "creds", "namespace": "shop", "resourceVersion": "1"},
		"data":     map[string]any{"password": "aHVudGVyMg=="},
	}}))
	res, err := store.Query(t.Context(), `SELECT body ->> '$.data.password' FROM objects`, 10, 1<<20)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	return res.Rows[0][0]
}

// The key is loaded as the service is built, so the first write is fingerprinted, with nothing
// started.
func TestTheServiceFingerprintsItsFirstWriteUnderItsKeyFile(t *testing.T) {
	t.Parallel()

	svc := newTestService(t)

	assert.Regexp(t, `^\[redacted-[0-9a-f]{12}\]$`, storedPassword(t, svc))
}

// A service that cannot keep a key stores the bare mark.
func TestAServiceWithNoKeyStoresTheBareMark(t *testing.T) {
	t.Parallel()

	paths := testPaths(t)
	paths.FingerprintKeyFile = unreadablePath(t)
	svc, err := New(openTestDB(t), paths, newTestKubeconfig(t), nil)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })

	assert.Equal(t, "[redacted]", storedPassword(t, svc))
}
