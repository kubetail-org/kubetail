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
	_ "embed"
	"strings"
)

// notesText is how to read the views and columns the section only lists: a
// "## " heading of the words a note is for, then the note.
//
//go:embed prompts/notes.md
var notesText string

// note is given with an answer whose statement names one of words.
type note struct {
	words []string
	text  string
}

var notes = parseNotes(notesText)

func parseNotes(text string) []note {
	var out []note
	for section := range strings.SplitSeq(strings.TrimPrefix(text, "## "), "\n## ") {
		heading, body, _ := strings.Cut(section, "\n")
		out = append(out, note{words: strings.Split(heading, ", "), text: strings.TrimSpace(body)})
	}
	return out
}

// notesFor is the notes for the words sql names, in the file's order. A word
// in a string literal counts, so a statement that filters on a kind gets the
// kind's note.
func notesFor(sql string) []string {
	named := map[string]bool{}
	for word := range strings.FieldsFuncSeq(strings.ToLower(sql), func(r rune) bool {
		return r != '_' && (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		named[word] = true
	}
	var out []string
	for _, n := range notes {
		for _, word := range n.words {
			if named[word] {
				out = append(out, n.text)
				break
			}
		}
	}
	return out
}
