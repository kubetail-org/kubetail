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
	"encoding/json"
	"errors"
	"io"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/safe"
)

// The limits that keep a spec_changes row small, each in bytes of JSON as stored, after masking.
const (
	// specValueMaxBytes is the longest value an entry keeps; a longer one leaves its length.
	specValueMaxBytes = 1024
	// specEntriesMax is the most entries a row holds.
	specEntriesMax = 64
	// specChangesMaxBytes is the longest a row's changes can be, paths included.
	specChangesMaxBytes = 16 << 10
)

// specChange is one entry of a row's diff: a field that changed, by its path. An added field
// has no Old and a removed one no New; a value too long to keep leaves its length in its place.
// A named list whose items changed order has OldOrder and NewOrder, each the list's names.
type specChange struct {
	Path          string          `json:"path"`
	Old           json.RawMessage `json:"old,omitempty"`
	New           json.RawMessage `json:"new,omitempty"`
	OldBytes      int             `json:"old_bytes,omitempty"`
	NewBytes      int             `json:"new_bytes,omitempty"`
	OldOrder      json.RawMessage `json:"old_order,omitempty"`
	NewOrder      json.RawMessage `json:"new_order,omitempty"`
	OldOrderBytes int             `json:"old_order_bytes,omitempty"`
	NewOrderBytes int             `json:"new_order_bytes,omitempty"`
	// Redacted marks a Secret's change to values the cache does not store.
	Redacted bool `json:"redacted,omitempty"`
}

// redactedJSON is a credential's value in an entry.
var redactedJSON = marshalJSON(safe.Redacted)

// specDiff is what diffSpecs found: the entries a row keeps, each as its JSON.
type specDiff struct {
	entries [][]byte
	// size is the length of entries as one JSON array.
	size int
	// found says the two differ, though the limits may have kept no entry.
	found bool
	// truncated says entries past the limits were dropped.
	truncated bool
}

// diffSpecs compares two tracked parts, each decoded by decodeBody, and masks every value it
// keeps as KubeQuery's renderer masks the body it sat in. The walk is fixed — a map's keys in
// sorted order; for a named list its reorder entry, the items removed in the old list's order,
// then the new list's items in its order — so the same two bodies always give the same row.
func diffSpecs(old, new map[string]any) specDiff {
	d := specDiff{size: len("[]")}
	d.walkMap(nil, old, new)
	return d
}

// changesJSON is the row's changes column.
func (d specDiff) changesJSON() string {
	return "[" + string(bytes.Join(d.entries, []byte(","))) + "]"
}

// emit keeps c at path if it fits under the row's limits, and otherwise marks the diff
// truncated. The walk stops at the first entry that does not fit, so which are kept does not
// depend on their sizes past it: each walker checks truncated before it emits. A path is
// written only up to what the row has left, so a long key is not copied once it cannot fit.
func (d *specDiff) emit(path *fieldPath, c specChange) {
	d.found = true
	var ok bool
	if c.Path, ok = path.write(specChangesMaxBytes - d.size); !ok {
		d.truncated = true
		return
	}
	b := marshalJSON(c)
	size := d.size + len(b)
	if len(d.entries) > 0 {
		size++ // the comma
	}
	if len(d.entries) == specEntriesMax || size > specChangesMaxBytes {
		d.truncated = true
		return
	}
	d.entries = append(d.entries, b)
	d.size = size
}

// walk compares the values at path.
func (d *specDiff) walk(path *fieldPath, old, new any) {
	switch o := old.(type) {
	case map[string]any:
		if n, ok := new.(map[string]any); ok {
			d.walkMap(path, o, n)
			return
		}
	case []any:
		if n, ok := new.([]any); ok {
			d.walkList(path, o, n)
			return
		}
	}
	if !reflect.DeepEqual(old, new) {
		d.emit(path, changeOf(old, new))
	}
}

// walkMap compares two objects key by key. A member that holds a credential is compared whole
// and never walked into, so nothing under it is copied out, not even into a path.
func (d *specDiff) walkMap(path *fieldPath, old, new map[string]any) {
	oldNamed, newNamed := safe.NamedCredential(old), safe.NamedCredential(new)
	for _, key := range unionKeys(old, new) {
		if d.truncated {
			return
		}
		at := path.member(key)
		o, inOld := old[key]
		n, inNew := new[key]
		switch {
		case safe.HoldsCredential(key, oldNamed) || safe.HoldsCredential(key, newNamed):
			if inOld == inNew && reflect.DeepEqual(o, n) {
				continue
			}
			var c specChange
			if inOld {
				c.Old = redactedJSON
			}
			if inNew {
				c.New = redactedJSON
			}
			d.emit(at, c)
		case inOld && inNew:
			d.walk(at, o, n)
		case inOld:
			d.emit(at, removalOf(o))
		default:
			d.emit(at, additionOf(n))
		}
	}
}

// unionKeys is the keys of a and b, sorted, each once.
func unionKeys(a, b map[string]any) []string {
	keys := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(keys)
	return slices.Compact(keys)
}

// walkList compares two lists: by name when both are named, by index when they have the same
// length, and whole otherwise.
func (d *specDiff) walkList(path *fieldPath, old, new []any) {
	oldNames, oldNamed := namesOf(old)
	newNames, newNamed := namesOf(new)
	switch {
	case oldNamed && newNamed:
		d.walkNamed(path, old, new, oldNames, newNames)
	case len(old) != len(new):
		d.emit(path, changeOf(old, new))
	default:
		for i := range old {
			if d.truncated {
				return
			}
			d.walk(path.index(i), old[i], new[i])
		}
	}
}

// walkNamed compares two named lists item by item. An item added or removed does not move the
// rest, so the order is compared over the names both lists hold.
func (d *specDiff) walkNamed(path *fieldPath, old, new []any, oldNames, newNames []string) {
	oldAt, newAt := byName(old, oldNames), byName(new, newNames)
	if !slices.Equal(namesIn(oldNames, newAt), namesIn(newNames, oldAt)) {
		var c specChange
		c.OldOrder, c.OldOrderBytes = keptValue(oldNames)
		c.NewOrder, c.NewOrderBytes = keptValue(newNames)
		d.emit(path, c)
	}
	for _, name := range oldNames {
		if d.truncated {
			return
		}
		if _, ok := newAt[name]; !ok {
			d.emit(path.item(name), removalOf(oldAt[name]))
		}
	}
	for i, name := range newNames {
		if d.truncated {
			return
		}
		at := path.item(name)
		if o, ok := oldAt[name]; ok {
			d.walk(at, o, new[i])
		} else {
			d.emit(at, additionOf(new[i]))
		}
	}
}

// byName is a named list's items by their names.
func byName(list []any, names []string) map[string]any {
	out := make(map[string]any, len(list))
	for i, name := range names {
		out[name] = list[i]
	}
	return out
}

// namesIn is the names that are in other, in their order.
func namesIn(names []string, other map[string]any) []string {
	var out []string
	for _, name := range names {
		if _, ok := other[name]; ok {
			out = append(out, name)
		}
	}
	return out
}

// namesOf is the list's names when every item is an object with a string name unique in it.
func namesOf(list []any) ([]string, bool) {
	names := make([]string, len(list))
	seen := make(map[string]bool, len(list))
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		name, ok := m["name"].(string)
		if !ok || seen[name] {
			return nil, false
		}
		seen[name] = true
		names[i] = name
	}
	return names, true
}

// changeOf is the entry for a field whose value went from old to new.
func changeOf(old, new any) specChange {
	var c specChange
	c.Old, c.OldBytes = maskedValue(old)
	c.New, c.NewBytes = maskedValue(new)
	return c
}

// additionOf is the entry for a field added with the value new.
func additionOf(new any) specChange {
	var c specChange
	c.New, c.NewBytes = maskedValue(new)
	return c
}

// removalOf is the entry for a field removed with the value old.
func removalOf(old any) specChange {
	var c specChange
	c.Old, c.OldBytes = maskedValue(old)
	return c
}

// maskedValue is keptValue of v with its credentials masked.
func maskedValue(v any) (json.RawMessage, int) {
	return keptValue(safe.MaskCredentials(v))
}

// keptValue is v's JSON, or its length in its place when it passes specValueMaxBytes.
func keptValue(v any) (json.RawMessage, int) {
	b := marshalJSON(v)
	if len(b) > specValueMaxBytes {
		return nil, len(b)
	}
	return b, 0
}

// fieldPath is a field's path, a step per member or list item down from the root, which is
// nil. It is written out only for an entry the diff keeps: each key and item name is redacted
// as it is written, and redacting every field the walk visits would slow every write.
type fieldPath struct {
	parent *fieldPath
	kind   stepKind
	// text is the member's key, the item's name, or the item's index.
	text string
}

type stepKind int

const (
	memberStep stepKind = iota
	namedItemStep
	indexStep
)

func (p *fieldPath) member(key string) *fieldPath {
	return &fieldPath{parent: p, kind: memberStep, text: key}
}

func (p *fieldPath) item(name string) *fieldPath {
	return &fieldPath{parent: p, kind: namedItemStep, text: name}
}

func (p *fieldPath) index(i int) *fieldPath {
	return &fieldPath{parent: p, kind: indexStep, text: strconv.Itoa(i)}
}

// write is the path as SQLite writes a JSON path, from $, and false once it passes max bytes.
// Its steps are written root first into one buffer, and a step stops the write as soon as it
// cannot fit. A named item's name is redacted as pathKey redacts a key, and a \ or ] in it is
// escaped with a \, so its segment ends at the first ] that is not.
func (p *fieldPath) write(max int) (string, bool) {
	var steps []*fieldPath
	for q := p; q != nil; q = q.parent {
		steps = append(steps, q)
	}
	var b strings.Builder
	b.WriteString("$")
	for _, q := range slices.Backward(steps) {
		if b.Len() > max {
			return "", false
		}
		switch q.kind {
		case memberStep:
			b.WriteString(pathKey(q.text))
		case namedItemStep:
			b.WriteString("[name=" + itemNameEscaper.Replace(safe.Redact(q.text)) + "]")
		default:
			b.WriteString("[" + q.text + "]")
		}
	}
	if b.Len() > max {
		return "", false
	}
	return b.String(), true
}

// pathKey is the path segment of an object member: a key that is not a plain name is quoted,
// so a path with no [name=…] segment reads its value back with ->>. The key is redacted first:
// a rule that reads a credential at the start of a line finds it in the key alone, never once
// the path is in front of it.
func pathKey(key string) string {
	key = safe.Redact(key)
	if isPlainName(key) {
		return "." + key
	}
	// A quoted label takes JSON's escapes, which SQLite reads back.
	return "." + string(marshalJSON(key))
}

// isPlainName reports a key of ASCII letters, digits and _ that does not start with a digit.
func isPlainName(key string) bool {
	for i, r := range key {
		plain := r == '_' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || i > 0 && '0' <= r && r <= '9'
		if !plain {
			return false
		}
	}
	return key != ""
}

var itemNameEscaper = strings.NewReplacer(`\`, `\\`, `]`, `\]`)

// marshalJSON is v as compact JSON, with <, > and & as they are: a decoded body's values
// always marshal.
func marshalJSON(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// errNotABody is a body that is not one JSON object: null, another value, or an object with
// more after it.
var errNotABody = errors.New("not one JSON object")

// decodeBody decodes a body as the diff compares it, its numbers as written.
func decodeBody(b []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); out == nil || !errors.Is(err, io.EOF) {
		return nil, errNotABody
	}
	return out, nil
}
