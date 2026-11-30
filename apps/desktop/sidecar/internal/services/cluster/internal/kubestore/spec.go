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

package kubestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// untrackedKinds names the kinds whose spec changes are not recorded, keyed by api group —
// empty for the core group — and Kind. An EndpointSlice's top-level endpoints is state its
// controller derives from Pod readiness, not a spec.
var untrackedKinds = map[[2]string]bool{
	{"discovery.k8s.io", "EndpointSlice"}: true,
}

// trackedMember is the tracked part of value, the body's top-level member key, and false when
// it has none. status, apiVersion and kind are not tracked, and metadata is cut to its labels
// and annotations, which other objects act on. The result shares value's values.
func trackedMember(key string, value any) (any, bool) {
	switch key {
	case "status", "apiVersion", "kind":
		return nil, false
	case "metadata":
		meta, _ := value.(map[string]any)
		kept := map[string]any{}
		for _, k := range []string{"labels", "annotations"} {
			if v, ok := meta[k]; ok {
				kept[k] = v
			}
		}
		return kept, len(kept) > 0
	}
	return value, true
}

// trackedPart is the part of a stored body whose change is a spec change, by trackedMember.
func trackedPart(body map[string]any) map[string]any {
	out := make(map[string]any, len(body))
	for key, value := range body {
		if v, ok := trackedMember(key, value); ok {
			out[key] = v
		}
	}
	return out
}

// marshalBody is json.Marshal of a sanitized body. With tracked, specHash is the SHA-256 of
// json.Marshal of its trackedPart; without, it is nil. The body is written member by member
// and each tracked member hashed as it is written, so the hash costs no second marshal of the
// spec. A map's keys are sorted, so the same part always hashes the same.
func marshalBody(body map[string]any, tracked bool) (raw, specHash []byte, err error) {
	var r bytes.Buffer
	h := sha256.New()
	r.WriteByte('{')
	h.Write([]byte{'{'})
	hashed := false
	for _, key := range slices.Sorted(maps.Keys(body)) {
		k, err := json.Marshal(key)
		if err != nil { // coverage:ignore a string always marshals
			return nil, nil, err
		}
		v, err := json.Marshal(body[key])
		if err != nil {
			return nil, nil, err
		}
		writeMember(&r, r.Len() > 1, k, v)
		if !tracked {
			continue
		}
		kept, ok := trackedMember(key, body[key])
		if !ok {
			continue
		}
		// metadata is the one member cut, so what it keeps is written on its own.
		if key == "metadata" {
			if v, err = json.Marshal(kept); err != nil { // coverage:ignore labels and annotations marshalled whole above
				return nil, nil, err
			}
		}
		writeMember(h, hashed, k, v)
		hashed = true
	}
	r.WriteByte('}')
	if !tracked {
		return r.Bytes(), nil, nil
	}
	h.Write([]byte{'}'})
	return r.Bytes(), h.Sum(nil), nil
}

// writeMember appends one object member to w, after a comma when the object has one already.
func writeMember(w io.Writer, more bool, key, value []byte) {
	if more {
		w.Write([]byte{','})
	}
	w.Write(key)
	w.Write([]byte{':'})
	w.Write(value)
}

// recordSpecChange adds a spec_changes row when the write changes the object's tracked part,
// diffing the stored body against row's. It reads the stored body only when the stored hash
// differs from row's, or for a core Secret: the hash is a shortcut, and a row is written when
// the diff found a change, never because the hash differs. It must run before the write that
// replaces the stored row.
func recordSpecChange(ctx context.Context, st stmts, k Kind, row objectRow, stamp writeStamp) error {
	var raw []byte
	var apiVersion, kind string
	var version int
	err := st.QueryRow(ctx, stmtStoredBodyOfChangedSpec, row.UID, row.specHash, row.secret).
		Scan(&raw, &apiVersion, &kind, &version)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// A new object, or a tracked part that did not move.
		return nil
	case err != nil: // coverage:ignore the touch read objects by the same key a statement before, in this transaction
		return err
	case apiVersion != k.APIVersion || kind != k.Kind:
		// The server converted the object: nobody changed it.
		return nil
	case version != writerVersion:
		// An older build derived the stored body, which can differ from this one's for the same
		// object.
		return nil
	}
	storedBody, err := storedBodyOf(raw)
	if err != nil {
		// A damaged row would fail every write of the object, and with it the kind's sync. The
		// write replaces it, and the next change is diffed against this one.
		slog.Warn("kubestore: stored body unreadable, spec change not recorded", "err", err)
		return nil
	}
	newBody, err := decodeBody(row.RawJSON)
	if err != nil { // coverage:ignore RawJSON is what projectObject marshalled
		return err
	}
	d := diffSpecs(trackedPart(storedBody), trackedPart(newBody))
	if !d.found {
		if !row.secret || sameResourceVersion(storedBody, newBody) {
			return nil
		}
		// The Secret was written with its tracked part unchanged, so what changed may be what
		// the cache does not store: a value, or a field sanitize strips. It may also be untracked
		// metadata such as finalizers or owners.
		d.emit(&fieldPath{kind: memberStep, text: "data"}, specChange{Redacted: true})
	}
	_, err = st.Exec(ctx, stmtRecordSpecChange, row.UID, stamp.seq, stamp.wall,
		nullableInt64(row.writtenAt), stamp.relisted, d.changesJSON(), d.truncated)
	return err
}

// storedBodyOf decodes a stored body as compressRaw wrote it.
func storedBodyOf(raw []byte) (map[string]any, error) {
	stored, err := decompressRaw(raw)
	if err != nil {
		return nil, err
	}
	return decodeBody(stored)
}

// sameResourceVersion reports whether a and b carry the same resourceVersion. One that is
// missing or not a string is unknown, and never the same.
func sameResourceVersion(a, b map[string]any) bool {
	av, bv := resourceVersionOf(a), resourceVersionOf(b)
	return av != "" && av == bv
}

func resourceVersionOf(body map[string]any) string {
	meta, _ := body["metadata"].(map[string]any)
	rv, _ := meta["resourceVersion"].(string)
	return rv
}

// specWrittenAt is the newest time in u's metadata.managedFields among the entries that are not
// status writes, in millis, and 0 when there is none. The server merges and drops entries, so
// it is a hint of when the spec was last written, not a bound on a change. It reads the two
// fields it needs, not GetManagedFields, which converts every entry's fieldsV1 tree.
func specWrittenAt(u *unstructured.Unstructured) int64 {
	fields, _, _ := unstructured.NestedFieldNoCopy(u.Object, "metadata", "managedFields")
	entries, _ := fields.([]any)
	var newest int64
	for _, e := range entries {
		entry, _ := e.(map[string]any)
		if subresource, _ := entry["subresource"].(string); subresource == "status" {
			continue
		}
		at, _ := entry["time"].(string)
		t, err := time.Parse(time.RFC3339, at)
		if err != nil {
			continue
		}
		newest = max(newest, t.UnixMilli())
	}
	return newest
}

// isCoreSecret reports a core Secret, whose values the cache does not store.
func isCoreSecret(u *unstructured.Unstructured) bool {
	return u.GetAPIVersion() == "v1" && u.GetKind() == "Secret"
}
