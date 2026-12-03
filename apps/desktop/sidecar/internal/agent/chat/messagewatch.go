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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/deltafold"
)

// transcriptRead is one read of a chat's transcript: its messages and the chat's
// revision, from one read transaction, so every row committed at or before the
// revision is among the messages.
type transcriptRead struct {
	messages []ChatMessage
	revision int64
}

// pumpMessages is the messages watch: a read, then a read on every change, each
// sent as a diff against the last. After a read's frames it sends a Bookmark at
// the read's revision when that is past the last one sent, so a Bookmark means
// every frame of a read at its revision has been sent. The first read's Bookmark
// ends the snapshot, a gone chat's at 0. A revision never goes down: a chat deleted
// later reads as 0 and sends no further Bookmark.
func pumpMessages(
	ctx context.Context,
	out chan<- ChatMessageCollectionWatchFrame,
	changed func(context.Context) error,
	read func(context.Context) (transcriptRead, error),
) error {
	f := newMessageFold()
	sent := int64(-1)
	for {
		r, err := read(ctx)
		if err != nil {
			return err
		}
		// A diff against an empty fold is the snapshot's Added frames.
		if !f.Diff(ctx, out, r.messages) {
			return nil
		}
		if r.revision > sent {
			sent = r.revision
			if !deltafold.Send(ctx, out, ChatMessageCollectionWatchFrame{Type: CollectionWatchFrameBookmark, Revision: new(r.revision)}) {
				return nil
			}
		}
		if changed(ctx) != nil {
			return nil
		}
	}
}
