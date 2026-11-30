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

package chat

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools"
)

// noteTool puts its note in front of its result while its run has not been sent it, and
// records each time whether it did.
type noteTool struct {
	testTool
	mu   *sync.Mutex
	sent *[]bool
}

func (n noteTool) Run(_ context.Context, rt tools.Runtime, _ json.RawMessage) (string, bool) {
	first := rt.Notes.MarkSent(n.name, "rules")
	n.mu.Lock()
	*n.sent = append(*n.sent, first)
	n.mu.Unlock()
	if first {
		return tools.WithNote("rules", "Read it.", "ok"), false
	}
	return "ok", false
}

// A chat is sent a note once: its next turn finds the note in its history. Another chat
// is sent it again.
func TestAChatIsSentANoteOnce(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var sent []bool
	s := startServiceWithTool(t, noteTool{testTool: testTool{name: "note"}, mu: &mu, sent: &sent})
	fakeOf(s).SetToolCalls(llm.StagedCall("note", `{}`))
	a := send(t, s, nil, "1", "hi")
	awaitSettled(t, s, a.ChatID, a.ID)
	fakeOf(s).SetToolCalls(llm.StagedCall("note", `{}`))
	again := send(t, s, &a.ChatID, "2", "again")
	awaitSettled(t, s, a.ChatID, again.ID)
	fakeOf(s).SetToolCalls(llm.StagedCall("note", `{}`))
	b := send(t, s, nil, "3", "hi")
	awaitSettled(t, s, b.ChatID, b.ID)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []bool{true, false, true}, sent)
}
