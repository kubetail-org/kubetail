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
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCollectionWatchFrameIDIsItsItems(t *testing.T) {
	t.Parallel()

	t.Run("chat", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, ChatCollectionWatchFrame{Type: CollectionWatchFrameBookmark}.ID())
		frame := ChatCollectionWatchFrame{Type: CollectionWatchFrameAdded, Chat: &Chat{ID: "c1"}}
		assert.Equal(t, new(ChatID("c1")), frame.ID())
	})
	t.Run("message", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, ChatMessageCollectionWatchFrame{Type: CollectionWatchFrameBookmark}.ID())
		frame := ChatMessageCollectionWatchFrame{Type: CollectionWatchFrameAdded, Message: &ChatMessage{ID: "m1"}}
		assert.Equal(t, new(MessageID("m1")), frame.ID())
	})
	t.Run("run", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, ChatRunCollectionWatchFrame{Type: CollectionWatchFrameBookmark}.ID())
		frame := ChatRunCollectionWatchFrame{Type: CollectionWatchFrameAdded, Run: &ChatRun{ID: "r1"}}
		assert.Equal(t, new(RunID("r1")), frame.ID())
	})
}
