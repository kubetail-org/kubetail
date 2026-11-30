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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/atomicjson"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/safe"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster/internal/kubestore"
)

// The fingerprint key file's version stamp, and the key's length in bytes.
const (
	fingerprintKeyVersion = 1
	fingerprintKeySize    = 32
)

// fingerprintKeyEntry is the fingerprint key file's content.
type fingerprintKeyEntry struct {
	V   int    `json:"v"`
	Key string `json:"key"`
}

// loadFingerprintKey is the fingerprinter of the install's key, which the file at path holds:
// one key fingerprints every cluster, so a credential reused across clusters has one
// fingerprint. It makes and saves a key when there is no file, or one that does not parse. It
// is nil for a newer build's file, which is left, and for a file it cannot read or write; the
// caches then store [redacted].
func loadFingerprintKey(path string) *kubestore.Fingerprinter {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("cluster: could not read the fingerprint key; caches store [redacted]", "err", err)
		return nil
	}
	key, newer := parseFingerprintKey(data)
	if newer {
		slog.Warn("cluster: the fingerprint key file is a newer Kubetail's; caches store [redacted]")
		return nil
	}
	if key == nil {
		if key = saveNewFingerprintKey(path); key == nil {
			return nil
		}
	}
	safe.AddSecret(base64.StdEncoding.EncodeToString(key))
	safe.AddSecret(string(key))
	return kubestore.NewFingerprinter(key)
}

// parseFingerprintKey is the key data holds, nil for none or one that does not parse; newer says
// the file is a newer build's.
func parseFingerprintKey(data []byte) (key []byte, newer bool) {
	// The stamp is read alone, so a newer shape is recognised before it fails to decode as
	// this one.
	var stamp struct {
		V int `json:"v"`
	}
	if json.Unmarshal(data, &stamp) == nil && stamp.V > fingerprintKeyVersion {
		return nil, true
	}
	var e fingerprintKeyEntry
	if json.Unmarshal(data, &e) != nil || e.V != fingerprintKeyVersion {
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
	entry := fingerprintKeyEntry{V: fingerprintKeyVersion, Key: base64.StdEncoding.EncodeToString(key)}
	if err := atomicjson.Save(path, entry); err != nil {
		slog.Warn("cluster: could not save a new fingerprint key; caches store [redacted]", "err", err)
		return nil
	}
	return key
}
