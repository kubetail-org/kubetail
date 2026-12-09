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

// Package kubequery is KubeQuery: read-only SQL over the chat's cluster's cache,
// run without asking.
package kubequery

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every note is for a view or a column the section lists, or for Secrets, so
// none waits on a word no statement names.
func TestEveryNoteIsForSomethingTheSectionLists(t *testing.T) {
	require.NotEmpty(t, notes)
	for _, n := range notes {
		require.NotEmpty(t, n.text)
		for _, word := range n.words {
			if word != "secret" {
				assert.Contains(t, prompt, word)
			}
		}
	}
}

// A statement gets the note of each view or column it names, once, in the
// file's order, and of a kind it filters on.
func TestAStatementGetsTheNotesOfWhatItNames(t *testing.T) {
	assert.Empty(t, notesFor("SELECT name FROM objects"))
	assert.Empty(t, notesFor("SELECT involved_events FROM objects"), "a word, never a part of one")

	got := notesFor("SELECT * FROM Events e JOIN refs r ON r.object_uid = e.involved_uid JOIN related x ON 1")
	require.Len(t, got, 2)
	assert.True(t, strings.HasPrefix(got[0], "`events` holds the events in the cache now and the ones that have left it."))
	assert.True(t, strings.HasPrefix(got[1], "`refs` holds the references by name"))

	got = notesFor("SELECT name FROM objects WHERE kind = 'Secret'")
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "read fingerprints as cells")
}

// The notes carry what keeps the model from reading the cache as the cluster.
func TestTheNotesSayHowToReadEachView(t *testing.T) {
	for sql, rules := range map[string][]string{
		// A null to_uid is a missing target only where the kind is listed, and refs is not every
		// reference: both are what keeps the model from calling a used Secret unused.
		"refs": {"`is_to_kind_listed` is 1", "It is not every reference", "`is_optional` 1"},
		// A relist removes an event the cluster may still have. A body is inflated for every row
		// a query reads before its LIMIT; the example is kubestore's latestBodies. The search is
		// a LIKE, which folds only ASCII case.
		"events": {
			"`deleted_at` says only when it left the cache",
			"an order by anything but a selected `last_seen_at` reads every event",
			"WITH latest AS MATERIALIZED (SELECT uid, last_seen_at FROM events ORDER BY last_seen_at DESC LIMIT 5) SELECT uid, last_seen_at, body FROM events WHERE uid IN (SELECT uid FROM latest) ORDER BY last_seen_at DESC",
			"`message LIKE '%PullBackOff%'`",
			"ignores the case of ASCII letters only",
			"try another spelling before concluding no such event occurred",
			"a join from many objects",
		},
		"deleted_objects": {"say it left the cache, not that it was deleted"},
	} {
		got := notesFor(sql)
		require.Len(t, got, 1, sql)
		for _, rule := range rules {
			assert.Contains(t, got[0], rule)
		}
	}
}

// The notes ride the answer ahead of its columns, and an answer that names
// nothing with a note has no key.
func TestAnAnswerCarriesItsStatementsNotes(t *testing.T) {
	text, isError := run(t, watching([]string{"n"}, []any{int64(1)}), `{"sql":"SELECT count(*) AS n FROM deleted_objects"}`)
	require.False(t, isError)
	var got struct {
		Notes   []string `json:"notes"`
		Columns []string `json:"columns"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, notesFor("deleted_objects"), got.Notes)
	assert.Equal(t, []string{"n"}, got.Columns)
	assert.Less(t, strings.Index(text, `"notes"`), strings.Index(text, `"columns"`))

	text, isError = run(t, watching([]string{"n"}, []any{int64(1)}), `{"sql":"SELECT 1 AS n"}`)
	require.False(t, isError)
	assert.NotContains(t, text, `"notes"`)
}
