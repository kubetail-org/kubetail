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
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"runtime"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/atomicjson"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/safe"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/schemaversion"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/internal/kubestore"
)

// The fingerprint key file's version stamp, the key's length in bytes, and the most of the file
// that is read: far more than the entry needs.
const (
	fingerprintKeyVersion = 1
	fingerprintKeySize    = 32
	maxFingerprintKeyFile = 4 << 10
)

// fingerprintKeyEntry is the fingerprint key file's content.
type fingerprintKeyEntry struct {
	SchemaVersion int    `json:"schemaVersion"`
	Key           string `json:"key"`
}

// fingerprintKey is the install's key as the service holds it: its fingerprinter, nil when there
// is no key, and the values it registered with safe, which Close forgets.
type fingerprintKey struct {
	fingerprinter *kubestore.Fingerprinter
	registered    []string
}

// Close forgets the key's registrations with safe.
func (k *fingerprintKey) Close() error {
	for _, v := range k.registered {
		safe.ForgetSecret(v)
	}
	return nil
}

// loadFingerprintKey is the install's key, which the file at path holds: one key fingerprints
// every cluster, so a credential reused across clusters has one fingerprint. It makes and saves a
// key when there is no file, or one that does not parse. It has no fingerprinter, and the caches
// store [redacted], for a file it leaves in place: a newer build's, one that is not a regular file
// or is past maxFingerprintKeyFile, and one it cannot read or write.
func loadFingerprintKey(path string) *fingerprintKey {
	data, mode, err := readFingerprintKeyFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("cluster: could not read the fingerprint key; caches store [redacted]", "err", err)
		return &fingerprintKey{}
	}
	key, newer := parseFingerprintKey(data)
	if newer {
		slog.Warn("cluster: the fingerprint key file is a newer Kubetail's; caches store [redacted]")
		return &fingerprintKey{}
	}
	if key == nil {
		if key = saveNewFingerprintKey(path); key == nil {
			return &fingerprintKey{}
		}
	} else if err := makeOwnerOnly(path, mode); err != nil { // coverage:ignore a file the user can read but not chmod is another user's, which no test can make
		slog.Warn("cluster: could not make the fingerprint key file owner-only; caches store [redacted]", "err", err)
		return &fingerprintKey{}
	}
	registered := []string{base64.StdEncoding.EncodeToString(key), string(key)}
	for _, v := range registered {
		safe.AddSecret(v)
	}
	return &fingerprintKey{fingerprinter: kubestore.NewFingerprinter(key), registered: registered}
}

// readFingerprintKeyFile is the file at path and its mode. The path is checked before it is
// opened, so a link, a FIFO or a file past maxFingerprintKeyFile is never followed, waited on or
// read.
func readFingerprintKeyFile(path string) ([]byte, fs.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("the fingerprint key file is not a regular file")
	}
	if info.Size() > maxFingerprintKeyFile {
		return nil, 0, errors.New("the fingerprint key file is too large")
	}
	data, err := os.ReadFile(path)
	return data, info.Mode(), err
}

// makeOwnerOnly makes the key file at path owner-only, since a key restored from a backup may keep
// a mode others can read. On Windows Chmod sets only the read-only bit, so the file keeps its
// folder's ACL.
func makeOwnerOnly(path string, mode fs.FileMode) error {
	if runtime.GOOS == "windows" || mode.Perm()&0o077 == 0 {
		return nil
	}
	return os.Chmod(path, 0o600)
}

// parseFingerprintKey is the key data holds, nil for none or one that does not parse; newer says
// the file is a newer build's.
func parseFingerprintKey(data []byte) (key []byte, newer bool) {
	// The stamp is read alone, so a newer shape is recognised before it fails to decode as
	// this one.
	version := schemaversion.Of(data)
	if version > fingerprintKeyVersion {
		return nil, true
	}
	var e fingerprintKeyEntry
	if json.Unmarshal(data, &e) != nil || version != fingerprintKeyVersion {
		return nil, false
	}
	key, err := base64.StdEncoding.DecodeString(e.Key)
	if err != nil || len(key) != fingerprintKeySize {
		return nil, false
	}
	return key, false
}

// saveNewFingerprintKey makes a key and saves it at path, nil when the save fails: a key the next
// start cannot read would change every fingerprint.
func saveNewFingerprintKey(path string) []byte {
	key := make([]byte, fingerprintKeySize)
	rand.Read(key) // never fails: crypto/rand ends the process instead
	entry := fingerprintKeyEntry{SchemaVersion: fingerprintKeyVersion, Key: base64.StdEncoding.EncodeToString(key)}
	if err := atomicjson.Save(path, entry); err != nil {
		slog.Warn("cluster: could not save a new fingerprint key; caches store [redacted]", "err", err)
		return nil
	}
	return key
}
