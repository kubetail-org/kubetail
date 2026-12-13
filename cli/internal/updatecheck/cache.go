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
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"time"
)

// cacheSchemaVersion is the version of the cache's layout. A cache of
// another is read as none.
const cacheSchemaVersion = 1

// cacheRecord is what the cache holds: what the channel last said and when,
// never a decision. Binaries of different versions and keys can share one,
// so each reader verifies Envelope against its own pairs.
type cacheRecord struct {
	SchemaVersion int `json:"schemaVersion"`

	// Envelope is the envelope the last completed fetch verified, or nil
	// when that fetch found none published. It is kept as a JSON value,
	// compacted: the signatures cover the payload, not the envelope's text.
	Envelope jsontext.Value `json:"envelope,omitzero"`

	// ETag is the entity tag the endpoint served with Envelope, which the
	// next fetch sends back to ask whether the envelope has changed.
	ETag string `json:"etag,omitzero"`

	// Completed is when a fetch last completed, and Tried when one was last
	// tried.
	Completed time.Time `json:"completed,omitzero"`
	Tried     time.Time `json:"tried,omitzero"`

	// Announced holds when each version was last announced.
	Announced map[string]time.Time `json:"announced,omitempty"`
}

// readCache reads the cache at path. A cache that is missing, corrupt or of
// another schema reads as none.
func readCache(path string) cacheRecord {
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheRecord{}
	}
	var record cacheRecord
	if err := unmarshal(data, &record); err != nil || record.SchemaVersion != cacheSchemaVersion {
		return cacheRecord{}
	}
	return record
}

// marshalCache encodes record. It allows a name repeated in the envelope,
// as Verify does.
func marshalCache(record cacheRecord) ([]byte, error) {
	return json.Marshal(record, jsontext.AllowDuplicateNames(true))
}

// writeFileAtomic replaces the file at path with data, creating its
// directory. A reader sees the old file or the new one, never part of one.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil { // coverage:ignore needs a directory this user cannot write, which Windows has no mode for
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil { // coverage:ignore needs a full disk
		f.Close()
		return err
	}
	if err := f.Close(); err != nil { // coverage:ignore needs a full disk
		return err
	}
	return os.Rename(f.Name(), path)
}
