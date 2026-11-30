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

package tools

import (
	"strings"
	"sync"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
)

// A note is guidance a tool puts in front of a result the first time a run needs it, so
// the prompt carries only what every call needs. It opens with NoteHeader and closes
// with noteFooter, ahead of the result.

// noteFooter is the line that ends a note.
const noteFooter = "</notes>"

// NoteHeader is the line that opens the note named name.
func NoteHeader(name string) string { return `<notes name="` + name + `">` }

// WithNote is result with the note named name in front of it.
func WithNote(name, note, result string) string {
	return NoteHeader(name) + "\n" + strings.TrimSpace(note) + "\n" + noteFooter + "\n\n" + result
}

// SentNotes is the notes a run has sent, by tool and name. Nil holds none and keeps
// none, so every note is sent.
type SentNotes struct {
	mu   sync.Mutex
	sent map[noteKey]bool
}

type noteKey struct{ tool, name string }

// NewSentNotes is the notes msgs carry: a result carries one when its text opens with
// the note's header and its call is the tool's, so no other tool's output passes for one.
func NewSentNotes(msgs []llm.Message) *SentNotes {
	n := &SentNotes{sent: map[noteKey]bool{}}
	toolOf := map[string]string{}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			switch b.Type {
			case llm.BlockToolUse:
				toolOf[b.ID] = b.Name
			case llm.BlockToolResult:
				if name, ok := noteName(b.Text); ok && toolOf[b.ID] != "" {
					n.sent[noteKey{toolOf[b.ID], name}] = true
				}
			}
		}
	}
	return n
}

// noteName is the name in the header text opens with.
func noteName(text string) (string, bool) {
	rest, ok := strings.CutPrefix(text, `<notes name="`)
	if !ok {
		return "", false
	}
	name, _, ok := strings.Cut(rest, `">`+"\n")
	return name, ok && name != ""
}

// MarkSent records tool's note name as sent and reports whether it was not sent
// before.
func (n *SentNotes) MarkSent(tool, name string) bool {
	if n == nil {
		return true
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	k := noteKey{tool, name}
	if n.sent[k] {
		return false
	}
	n.sent[k] = true
	return true
}
