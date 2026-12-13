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
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// decoded is s decoded as a body is decoded for a diff.
func decoded(t *testing.T, s string) map[string]any {
	t.Helper()
	v, err := decodeBody([]byte(s))
	require.NoError(t, err)
	return v
}

// entriesOf is the row's changes of d as decoded entries.
func entriesOf(t *testing.T, d specDiff) []map[string]any {
	t.Helper()
	var entries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(d.changesJSON()), &entries))
	return entries
}

// diffJSON diffs two bodies written as JSON and returns the row's changes as decoded entries.
func diffJSON(t *testing.T, old, new string) ([]map[string]any, bool) {
	t.Helper()
	d := diffSpecs(decoded(t, old), decoded(t, new))
	require.True(t, d.found, "the bodies differ")
	return entriesOf(t, d), d.truncated
}

// fill is n keys that sort before every other, each a changed value, so a diff of their maps
// takes n entries before it reaches what follows.
func fill(old, new map[string]any, n int) {
	for i := range n {
		old[fmt.Sprintf("0%03d", i)] = "a"
		new[fmt.Sprintf("0%03d", i)] = "b"
	}
}

func TestTwoEqualBodiesHaveNoDiff(t *testing.T) {
	t.Parallel()

	body := `{"spec":{"replicas":2,"containers":[{"name":"app","image":"a"}]}}`
	d := diffSpecs(decoded(t, body), decoded(t, body))
	assert.False(t, d.found)
	assert.Equal(t, "[]", d.changesJSON())
}

func TestAMapIsComparedKeyByKey(t *testing.T) {
	t.Parallel()

	entries, truncated := diffJSON(t,
		`{"spec":{"replicas":2,"paused":false,"strategy":{"type":"Recreate"}}}`,
		`{"spec":{"replicas":3,"strategy":{"type":"Recreate"},"minReadySeconds":5,"selector":{"app":"api"}}}`)

	assert.False(t, truncated)
	assert.Equal(t, []map[string]any{
		{"path": "$.spec.minReadySeconds", "new": 5.0},
		{"path": "$.spec.paused", "old": false},
		{"path": "$.spec.replicas", "old": 2.0, "new": 3.0},
		{"path": "$.spec.selector", "new": map[string]any{"app": "api"}},
	}, entries)
}

func TestANamedListIsComparedByName(t *testing.T) {
	t.Parallel()

	entries, _ := diffJSON(t,
		`{"spec":{"containers":[{"name":"app","image":"shop/api:1.4.1"},{"name":"proxy","image":"envoy:1"}]}}`,
		`{"spec":{"containers":[{"name":"app","image":"shop/api:1.5.0"},{"name":"proxy","image":"envoy:1"}]}}`)

	assert.Equal(t, []map[string]any{
		{"path": "$.spec.containers[name=app].image", "old": "shop/api:1.4.1", "new": "shop/api:1.5.0"},
	}, entries)
}

func TestAnItemInsertedAtTheFrontIsOneAddition(t *testing.T) {
	t.Parallel()

	entries, _ := diffJSON(t,
		`{"spec":{"containers":[{"name":"app","image":"a"},{"name":"proxy","image":"p"}]}}`,
		`{"spec":{"containers":[{"name":"init","image":"i"},{"name":"app","image":"a"},{"name":"proxy","image":"p"}]}}`)

	assert.Equal(t, []map[string]any{
		{"path": "$.spec.containers[name=init]", "new": map[string]any{"name": "init", "image": "i"}},
	}, entries)
}

func TestAReorderIsAnEntryOfItsOwn(t *testing.T) {
	t.Parallel()

	entries, _ := diffJSON(t,
		`{"spec":{"initContainers":[{"name":"migrate","image":"m"},{"name":"seed","image":"s"}]}}`,
		`{"spec":{"initContainers":[{"name":"seed","image":"s"},{"name":"migrate","image":"m"}]}}`)

	assert.Equal(t, []map[string]any{{
		"path":      "$.spec.initContainers",
		"old_order": []any{"migrate", "seed"},
		"new_order": []any{"seed", "migrate"},
	}}, entries)
}

func TestAnUnnamedListIsComparedByIndexOrWhole(t *testing.T) {
	t.Parallel()

	byIndex, _ := diffJSON(t,
		`{"rules":[{"verbs":["get"],"resources":["pods"]},{"verbs":["list"]}]}`,
		`{"rules":[{"verbs":["get","watch"],"resources":["pods"]},{"verbs":["list"]}]}`)
	assert.Equal(t, []map[string]any{
		{"path": "$.rules[0].verbs", "old": []any{"get"}, "new": []any{"get", "watch"}},
	}, byIndex)

	whole, _ := diffJSON(t, `{"spec":{"args":["a","b"]}}`, `{"spec":{"args":["a","b","c"]}}`)
	assert.Equal(t, []map[string]any{
		{"path": "$.spec.args", "old": []any{"a", "b"}, "new": []any{"a", "b", "c"}},
	}, whole)

	// Two items of one name: the list is not named, so it is compared by index.
	repeated, _ := diffJSON(t,
		`{"spec":{"items":[{"name":"x","v":1},{"name":"x","v":2}]}}`,
		`{"spec":{"items":[{"name":"x","v":1},{"name":"x","v":3}]}}`)
	assert.Equal(t, []map[string]any{{"path": "$.spec.items[1].v", "old": 2.0, "new": 3.0}}, repeated)
}

func TestAPathQuotesAKeyThatIsNotAPlainName(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	for _, tc := range []struct{ key, path string }{
		{"kubectl.kubernetes.io/restartedAt", `$.metadata.annotations."kubectl.kubernetes.io/restartedAt"`},
		{`say "hi"`, `$.metadata.annotations."say \"hi\""`},
		{`C:\path`, `$.metadata.annotations."C:\\path"`},
	} {
		newBody := string(marshalJSON(map[string]any{"metadata": map[string]any{"annotations": map[string]any{tc.key: "v"}}}))
		entries, _ := diffJSON(t, `{"metadata":{"annotations":{}}}`, newBody)
		require.Len(t, entries, 1)
		path := entries[0]["path"].(string)
		assert.Equal(t, tc.path, path)

		var got string
		require.NoError(t, db(t, s).QueryRowContext(context.Background(),
			`SELECT ? ->> ?`, newBody, path).Scan(&got), tc.key)
		assert.Equal(t, "v", got, tc.key)
	}
}

func TestAnItemsNameEscapesTheCharactersThatEndIt(t *testing.T) {
	t.Parallel()

	entries, _ := diffJSON(t,
		`{"spec":{"env":[{"name":"A]B","value":"1"},{"name":"C\\D","value":"1"}]}}`,
		`{"spec":{"env":[{"name":"A]B","value":"2"},{"name":"C\\D","value":"2"}]}}`)
	assert.Equal(t, []string{`$.spec.env[name=A\]B].value`, `$.spec.env[name=C\\D].value`},
		[]string{entries[0]["path"].(string), entries[1]["path"].(string)})
}

// A key or an item's name is redacted before it joins a path, where a rule that reads a
// credential at the start of a line would no longer find it.
func TestAPathRedactsAKeyAndAnItemsName(t *testing.T) {
	t.Parallel()

	entries, _ := diffJSON(t,
		`{"spec":{"vars":{},"params":[]}}`,
		`{"spec":{"vars":{"password: alpha":"v"},"params":[{"name":"password: bravo","v":"1"}]}}`)
	require.Len(t, entries, 2)
	for _, e := range entries {
		path := e["path"].(string)
		assert.NotContains(t, path, "alpha")
		assert.NotContains(t, path, "bravo")
		assert.Contains(t, path, "password: [redacted")
	}
}

// A path is written only while it fits what the row has left: a long key near the root fails
// the write at its own step, and a diff of a field under it keeps no entry.
func TestAPathPastTheRowsBudgetIsNotWritten(t *testing.T) {
	t.Parallel()

	var root *fieldPath
	long := strings.Repeat("k", specChangesMaxBytes)
	deep := root.member(long).member("spec").index(0).item("app").member("image")
	_, ok := deep.write(specChangesMaxBytes - 2)
	assert.False(t, ok)
	path, ok := root.member("spec").index(0).item("app").member("image").write(64)
	assert.True(t, ok)
	assert.Equal(t, "$.spec[0][name=app].image", path)

	old := string(marshalJSON(map[string]any{long: map[string]any{"a": map[string]any{"b": "1"}}}))
	new := string(marshalJSON(map[string]any{long: map[string]any{"a": map[string]any{"b": "2"}}}))
	entries, truncated := diffJSON(t, old, new)
	assert.Empty(t, entries)
	assert.True(t, truncated)
}

func TestAValueOverTheLimitIsLeftOut(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", specValueMaxBytes)
	entries, _ := diffJSON(t, `{"data":{"script":"short"}}`, `{"data":{"script":"`+long+`"}}`)
	assert.Equal(t, []map[string]any{
		{"path": "$.data.script", "old": "short", "new_bytes": float64(len(long) + 2)},
	}, entries)

	// A reorder whose names pass the limit keeps their lengths in their place.
	var oldItems []string
	for i := range 60 {
		oldItems = append(oldItems, fmt.Sprintf(`{"name":"container-with-a-long-name-%02d"}`, i))
	}
	newItems := slices.Clone(oldItems)
	slices.Reverse(newItems)
	reordered, _ := diffJSON(t,
		`{"spec":{"containers":[`+strings.Join(oldItems, ",")+`]}}`,
		`{"spec":{"containers":[`+strings.Join(newItems, ",")+`]}}`)
	require.Len(t, reordered, 1)
	assert.Equal(t, "$.spec.containers", reordered[0]["path"])
	assert.NotContains(t, reordered[0], "old_order")
	assert.NotContains(t, reordered[0], "new_order")
	assert.Greater(t, reordered[0]["old_order_bytes"], float64(specValueMaxBytes))
	assert.Equal(t, reordered[0]["old_order_bytes"], reordered[0]["new_order_bytes"])
}

func TestTheEntryLimitTruncates(t *testing.T) {
	t.Parallel()

	oldData, newData := map[string]any{}, map[string]any{}
	for i := range specEntriesMax + 10 {
		oldData[fmt.Sprintf("k%03d", i)] = "a"
		newData[fmt.Sprintf("k%03d", i)] = "b"
	}
	d := diffSpecs(map[string]any{"data": oldData}, map[string]any{"data": newData})
	entries := entriesOf(t, d)
	assert.Len(t, entries, specEntriesMax)
	assert.True(t, d.truncated)
	assert.Equal(t, "$.data.k000", entries[0]["path"], "the map's keys in sorted order")

	// Three items go with one place left: the one kept is the first in the old list.
	oldSpec := map[string]any{"containers": []any{
		map[string]any{"name": "c", "image": "1"},
		map[string]any{"name": "a", "image": "1"},
		map[string]any{"name": "b", "image": "1"},
	}}
	newSpec := map[string]any{"containers": []any{}}
	fill(oldSpec, newSpec, specEntriesMax-1)
	d = diffSpecs(map[string]any{"spec": oldSpec}, map[string]any{"spec": newSpec})
	entries = entriesOf(t, d)
	assert.True(t, d.truncated)
	require.Len(t, entries, specEntriesMax)
	assert.Equal(t, "$.spec.containers[name=c]", entries[specEntriesMax-1]["path"])
}

func TestTheRowLimitCutsTheDiff(t *testing.T) {
	t.Parallel()

	// Paths alone, each entry well under the value limit, pass the row's limit.
	oldData, newData := map[string]any{}, map[string]any{}
	for i := range 40 {
		key := fmt.Sprintf("%02d-%s", i, strings.Repeat("k", 500))
		oldData[key] = "a"
		newData[key] = "b"
	}
	d := diffSpecs(map[string]any{"data": oldData}, map[string]any{"data": newData})
	assert.True(t, d.truncated)
	assert.LessOrEqual(t, len(d.changesJSON()), specChangesMaxBytes)
	entries := entriesOf(t, d)
	assert.NotEmpty(t, entries)
	assert.Less(t, len(entries), 40)

	// A first path alone past the limit keeps nothing, and the change is still found.
	key := strings.Repeat("k", specChangesMaxBytes)
	d = diffSpecs(map[string]any{"data": map[string]any{key: "a"}}, map[string]any{"data": map[string]any{key: "b"}})
	assert.True(t, d.found)
	assert.True(t, d.truncated)
	assert.Equal(t, "[]", d.changesJSON())
}

func TestTheSameBodiesGiveTheSameRow(t *testing.T) {
	t.Parallel()

	build := func(keys []int, value string) map[string]any {
		data := map[string]any{}
		for _, i := range keys {
			data[fmt.Sprintf("k%03d", i)] = value + strings.Repeat("v", 300)
		}
		return map[string]any{"data": data}
	}
	var up, down []int
	for i := range 200 {
		up = append(up, i)
		down = append(down, 199-i)
	}
	first := diffSpecs(build(up, "a"), build(up, "b"))
	second := diffSpecs(build(down, "a"), build(down, "b"))
	assert.True(t, first.truncated)
	assert.Equal(t, first.changesJSON(), second.changesJSON())
}

// Each case's two secrets are words no pattern of safe.Redact catches, so only the structural
// rules can mask them.
func TestADiffMasksCredentials(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		old, new string
		want     []map[string]any
	}{
		"an env var named like a credential": {
			old:  `{"spec":{"containers":[{"name":"app","env":[{"name":"DB_PASSWORD","value":"alpha"}]}]}}`,
			new:  `{"spec":{"containers":[{"name":"app","env":[{"name":"DB_PASSWORD","value":"bravo"}]}]}}`,
			want: []map[string]any{{"path": "$.spec.containers[name=app].env[name=DB_PASSWORD].value", "old": "[redacted]", "new": "[redacted]"}},
		},
		"a ConfigMap's data.password": {
			old:  `{"data":{"password":"alpha","user":"bob"}}`,
			new:  `{"data":{"password":"bravo","user":"bob"}}`,
			want: []map[string]any{{"path": "$.data.password", "old": "[redacted]", "new": "[redacted]"}},
		},
		"a named object outside any list": {
			old:  `{"spec":{"setting":{"name":"DB_PASSWORD","value":"alpha"}}}`,
			new:  `{"spec":{"setting":{"name":"DB_PASSWORD","value":"bravo"}}}`,
			want: []map[string]any{{"path": "$.spec.setting.value", "old": "[redacted]", "new": "[redacted]"}},
		},
		"an item of a list compared by index": {
			old:  `{"spec":{"params":[{"name":"x","value":"1"},{"name":"x","value":"2"},{"name":"DB_PASSWORD","value":"alpha"}]}}`,
			new:  `{"spec":{"params":[{"name":"x","value":"1"},{"name":"x","value":"2"},{"name":"DB_PASSWORD","value":"bravo"}]}}`,
			want: []map[string]any{{"path": "$.spec.params[2].value", "old": "[redacted]", "new": "[redacted]"}},
		},
		"an added container": {
			old: `{"spec":{"containers":[]}}`,
			new: `{"spec":{"containers":[{"name":"app","env":[{"name":"DB_PASSWORD","value":"bravo"}]}]}}`,
			want: []map[string]any{{"path": "$.spec.containers[name=app]", "new": map[string]any{
				"name": "app", "env": []any{map[string]any{"name": "DB_PASSWORD", "value": "[redacted]"}},
			}}},
		},
		"an item under a credential edited": {
			old:  `{"spec":{"password":[{"name":"alpha","v":"1"},{"name":"bravo","v":"1"}]}}`,
			new:  `{"spec":{"password":[{"name":"alpha","v":"2"},{"name":"bravo","v":"1"}]}}`,
			want: []map[string]any{{"path": "$.spec.password", "old": "[redacted]", "new": "[redacted]"}},
		},
		"a list under a credential reordered": {
			old:  `{"spec":{"password":[{"name":"alpha"},{"name":"bravo"}]}}`,
			new:  `{"spec":{"password":[{"name":"bravo"},{"name":"alpha"}]}}`,
			want: []map[string]any{{"path": "$.spec.password", "old": "[redacted]", "new": "[redacted]"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := diffSpecs(decoded(t, c.old), decoded(t, c.new))
			assert.NotContains(t, d.changesJSON(), "alpha")
			assert.NotContains(t, d.changesJSON(), "bravo")
			assert.Equal(t, c.want, entriesOf(t, d))
		})
	}
}

// The value limit reads the value as stored: a masked subtree is short, though its secret was
// long.
func TestAValueIsLeftOutByItsMaskedLength(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("s", 2*specValueMaxBytes)
	entries, _ := diffJSON(t, `{"spec":{}}`, `{"spec":{"auth":{"token":"`+long+`","user":"bob"}}}`)
	assert.Equal(t, []map[string]any{
		{"path": "$.spec.auth", "new": map[string]any{"token": "[redacted]", "user": "bob"}},
	}, entries)
}

func TestAPlainEnvVarKeepsItsValues(t *testing.T) {
	t.Parallel()

	entries, _ := diffJSON(t,
		`{"spec":{"containers":[{"name":"app","env":[{"name":"LOG_LEVEL","value":"info"}]}]}}`,
		`{"spec":{"containers":[{"name":"app","env":[{"name":"LOG_LEVEL","value":"debug"}]}]}}`)
	assert.Equal(t, []map[string]any{
		{"path": "$.spec.containers[name=app].env[name=LOG_LEVEL].value", "old": "info", "new": "debug"},
	}, entries)
}

// The walk stops at the entry that does not fit wherever it is: in a list compared by index, at
// a reorder, at an added or a removed item and inside a named item.
func TestTheLimitStopsTheWalkWhereverItIs(t *testing.T) {
	t.Parallel()

	item := func(name string, fields int, value string) map[string]any {
		m := map[string]any{"name": name}
		for i := range fields {
			m[fmt.Sprintf("f%03d", i)] = value
		}
		return m
	}
	for name, c := range map[string]struct {
		filled   int
		old, new any
	}{
		"by index":                         {0, []any{item("x", specEntriesMax+1, "a"), item("x", 0, "a")}, []any{item("x", specEntriesMax+1, "b"), item("x", 0, "a")}},
		"a reorder":                        {specEntriesMax, []any{item("a", 0, ""), item("b", 0, "")}, []any{item("b", 0, ""), item("a", 0, "")}},
		"an added item":                    {specEntriesMax, []any{}, []any{item("a", 0, "")}},
		"a removed item":                   {specEntriesMax, []any{item("a", 0, "")}, []any{}},
		"a removed item before a kept one": {specEntriesMax, []any{item("b", 0, ""), item("a", 0, "")}, []any{item("b", 0, "")}},
		"a named item":                     {0, []any{item("a", specEntriesMax+1, "a")}, []any{item("a", specEntriesMax+1, "b")}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			old, new := map[string]any{"list": c.old}, map[string]any{"list": c.new}
			fill(old, new, c.filled)
			d := diffSpecs(old, new)
			assert.True(t, d.truncated)
			assert.Len(t, d.entries, specEntriesMax)
		})
	}
}

func TestAnEmptyKeyIsQuoted(t *testing.T) {
	t.Parallel()

	entries, _ := diffJSON(t, `{"data":{"":"a"}}`, `{"data":{"":"b"}}`)
	assert.Equal(t, `$.data.""`, entries[0]["path"])
}

func TestDecodeBodyRefusesWhatIsNotOneObject(t *testing.T) {
	t.Parallel()

	for _, body := range []string{`[1]`, `null`, `{"spec":{}} x`, `{"spec":{}} {}`} {
		_, err := decodeBody([]byte(body))
		assert.Error(t, err, body)
	}
	got, err := decodeBody([]byte("{\"spec\":{}}\n"))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"spec": map[string]any{}}, got)
}
