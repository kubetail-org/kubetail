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
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
)

func TestWithNoteOpensWithItsHeader(t *testing.T) {
	t.Parallel()

	got := WithNote("history", "\nRead it.\n", `{"rows":[]}`)

	assert.Equal(t, "<notes name=\"history\">\nRead it.\n</notes>\n\n{\"rows\":[]}", got)
}

func TestANoteIsSentOncePerRun(t *testing.T) {
	t.Parallel()

	n := NewSentNotes(nil)

	assert.True(t, n.MarkSent("KubeQuery", "history"))
	assert.False(t, n.MarkSent("KubeQuery", "history"))
	assert.True(t, n.MarkSent("KubeQuery", "other"))
	assert.True(t, n.MarkSent("Other", "history"))
}

func TestNilSentNotesSendsEveryTime(t *testing.T) {
	t.Parallel()

	var n *SentNotes

	assert.True(t, n.MarkSent("KubeQuery", "history"))
	assert.True(t, n.MarkSent("KubeQuery", "history"))
}

// A run starts with the notes its history's results carry, each counted for the tool
// whose call it answered.
func TestSentNotesStartWithTheHistorys(t *testing.T) {
	t.Parallel()

	msgs := []llm.Message{
		{Role: "assistant", Blocks: []llm.Block{
			{Type: llm.BlockToolUse, ID: "q1", Name: "KubeQuery"},
			{Type: llm.BlockToolUse, ID: "b1", Name: "Bash"},
			{Type: llm.BlockToolUse, ID: "q2", Name: "KubeQuery"},
		}},
		{Role: "user", Blocks: []llm.Block{
			llm.ToolResultBlock("q1", WithNote("history", "Read it.", "{}"), false),
			// A command's output that looks like a note is not one of KubeQuery's.
			llm.ToolResultBlock("b1", WithNote("other", "Read it.", ""), false),
			llm.ToolResultBlock("q2", `<notes name="broken`, false),
			// A result with no call of its own counts for no tool.
			llm.ToolResultBlock("x", WithNote("stray", "Read it.", ""), false),
		}},
	}

	n := NewSentNotes(msgs)

	assert.False(t, n.MarkSent("KubeQuery", "history"))
	assert.True(t, n.MarkSent("KubeQuery", "other"))
	assert.True(t, n.MarkSent("KubeQuery", "broken"))
	assert.True(t, n.MarkSent("KubeQuery", "stray"))
}
