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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/rawjson"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// scriptedPump runs pumpMessages over the reads a test hands it, one per change,
// and answers its frames and its end. The reads are buffered so a test that hands
// over the next read while the pump blocks on an unexpected frame fails on that
// frame, not on the package timeout.
func scriptedPump(t *testing.T) (reads chan<- transcriptRead, frames <-chan ChatMessageCollectionWatchFrame, done <-chan error) {
	t.Helper()
	in := make(chan transcriptRead, 4)
	out := make(chan ChatMessageCollectionWatchFrame)
	end := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	changed := func(context.Context) error { return nil }
	read := func(ctx context.Context) (transcriptRead, error) {
		select {
		case r := <-in:
			return r, nil
		case <-ctx.Done():
			return transcriptRead{}, ctx.Err()
		}
	}
	go func() { end <- pumpMessages(ctx, out, changed, read) }()
	return in, out, end
}

// msg is a message with an id and a text, all a fold compares.
func msg(id, text string) ChatMessage {
	return ChatMessage{ID: MessageID(id), Content: rawjson.RawJSON(`[{"type":"text","text":"` + text + `"}]`)}
}

func recvFrame(t *testing.T, frames <-chan ChatMessageCollectionWatchFrame, what string) ChatMessageCollectionWatchFrame {
	t.Helper()
	return testutil.Recv(t, frames, what)
}

func assertBookmarkAt(t *testing.T, f ChatMessageCollectionWatchFrame, rev int64) {
	t.Helper()
	require.Equal(t, CollectionWatchFrameBookmark, f.Type)
	require.NotNil(t, f.Revision)
	assert.Equal(t, rev, *f.Revision)
	assert.Nil(t, f.Message)
}

func assertChange(t *testing.T, f ChatMessageCollectionWatchFrame, typ CollectionWatchFrameType, id string) {
	t.Helper()
	require.Equal(t, typ, f.Type)
	require.NotNil(t, f.Message)
	assert.Equal(t, MessageID(id), f.Message.ID)
	assert.Nil(t, f.Revision)
}

// The snapshot is every message as Added, then a Bookmark at the read's revision.
func TestTheSnapshotsBookmarkCarriesTheReadsRevision(t *testing.T) {
	t.Parallel()

	reads, frames, _ := scriptedPump(t)
	reads <- transcriptRead{messages: []ChatMessage{msg("q", "hi"), msg("a", "")}, revision: 3}

	assertChange(t, recvFrame(t, frames, "the question"), CollectionWatchFrameAdded, "q")
	assertChange(t, recvFrame(t, frames, "the answer"), CollectionWatchFrameAdded, "a")
	assertBookmarkAt(t, recvFrame(t, frames, "the bookmark"), 3)
}

// A read at a newer revision with nothing else changed sends its Bookmark alone.
func TestANewerRevisionAloneSendsABookmark(t *testing.T) {
	t.Parallel()

	reads, frames, _ := scriptedPump(t)
	same := []ChatMessage{msg("q", "hi")}
	reads <- transcriptRead{messages: same, revision: 1}
	recvFrame(t, frames, "the question")
	assertBookmarkAt(t, recvFrame(t, frames, "the snapshot's bookmark"), 1)

	reads <- transcriptRead{messages: []ChatMessage{msg("q", "hi")}, revision: 2}

	assertBookmarkAt(t, recvFrame(t, frames, "the later bookmark"), 2)
}

// A streamed chunk is a re-read at the same revision: its Modified, and no
// Bookmark, so the next frame is the next read's.
func TestAChunkSendsNoBookmark(t *testing.T) {
	t.Parallel()

	reads, frames, _ := scriptedPump(t)
	reads <- transcriptRead{messages: []ChatMessage{msg("a", "")}, revision: 1}
	recvFrame(t, frames, "the answer")
	recvFrame(t, frames, "the snapshot's bookmark")

	reads <- transcriptRead{messages: []ChatMessage{msg("a", "Twelve")}, revision: 1}
	assertChange(t, recvFrame(t, frames, "the chunk"), CollectionWatchFrameModified, "a")
	reads <- transcriptRead{messages: []ChatMessage{msg("a", "Twelve pods")}, revision: 1}

	assertChange(t, recvFrame(t, frames, "the next chunk"), CollectionWatchFrameModified, "a")
}

// A send and a resend past its answer land between two reads: the watch sends the
// rewind's Deleted and the replacement as Added, no frame naming the answer it
// never read, then the newer revision's Bookmark, last.
func TestARewindBetweenTwoReadsEndsOnTheNewerBookmark(t *testing.T) {
	t.Parallel()

	reads, frames, _ := scriptedPump(t)
	reads <- transcriptRead{messages: []ChatMessage{msg("q1", "hi"), msg("a1", "hello")}, revision: 1}
	recvFrame(t, frames, "q1")
	recvFrame(t, frames, "a1")
	recvFrame(t, frames, "the snapshot's bookmark")

	// q2 and a2 committed at 2, then a resend from q1 deleted them and filed q3, a3 at 3.
	reads <- transcriptRead{messages: []ChatMessage{msg("q3", "hey"), msg("a3", "")}, revision: 3}

	got := map[string]CollectionWatchFrameType{}
	for range 4 {
		f := recvFrame(t, frames, "the rewind's frames")
		require.NotEqual(t, CollectionWatchFrameBookmark, f.Type, "the Bookmark follows every frame of the read")
		got[string(f.Message.ID)] = f.Type
	}
	assert.Equal(t, map[string]CollectionWatchFrameType{
		"q3": CollectionWatchFrameAdded, "a3": CollectionWatchFrameAdded,
		"q1": CollectionWatchFrameDeleted, "a1": CollectionWatchFrameDeleted,
	}, got)
	assertBookmarkAt(t, recvFrame(t, frames, "the bookmark"), 3)
}

// A deleted chat reads as no messages at revision 0: its messages go, and no
// Bookmark takes the revision back down.
func TestADeletedChatSendsNoLowerRevision(t *testing.T) {
	t.Parallel()

	reads, frames, _ := scriptedPump(t)
	reads <- transcriptRead{messages: []ChatMessage{msg("q", "hi")}, revision: 2}
	recvFrame(t, frames, "the question")
	recvFrame(t, frames, "the snapshot's bookmark")

	reads <- transcriptRead{revision: 0}
	assertChange(t, recvFrame(t, frames, "the delete"), CollectionWatchFrameDeleted, "q")
	reads <- transcriptRead{messages: []ChatMessage{msg("x", "")}, revision: 0}

	assertChange(t, recvFrame(t, frames, "the next read's"), CollectionWatchFrameAdded, "x")
}

// A chat that is gone before the snapshot opens with a Bookmark at 0.
func TestASnapshotOfAGoneChatIsABookmarkAtZero(t *testing.T) {
	t.Parallel()

	reads, frames, _ := scriptedPump(t)
	reads <- transcriptRead{}

	assertBookmarkAt(t, recvFrame(t, frames, "the bookmark"), 0)
}

// A read that fails ends the watch with its error.
func TestAFailedReadEndsThePump(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	out := make(chan ChatMessageCollectionWatchFrame, 1)
	err := pumpMessages(t.Context(), out, func(context.Context) error { return nil },
		func(context.Context) (transcriptRead, error) { return transcriptRead{}, boom })

	assert.ErrorIs(t, err, boom)
}

// A transcript read returns the chat's revision with its messages, and a gone
// chat's as 0 with none.
func TestATranscriptReadCarriesTheChatsRevision(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	settledTurn(t, s, &first.ChatID, "2", "and?")

	msgs, rev, err := s.readMessages(t.Context(), first.ChatID)
	require.NoError(t, err)
	assert.Len(t, msgs, 4)
	assert.Equal(t, int64(2), rev)

	require.NoError(t, s.Delete(t.Context(), first.ChatID))
	msgs, rev, err = s.readMessages(t.Context(), first.ChatID)
	require.NoError(t, err)
	assert.Empty(t, msgs)
	assert.Equal(t, int64(0), rev)
}

// The watch's snapshot Bookmark carries the chat's revision.
func TestTheMessageWatchsSnapshotCarriesTheChatsRevision(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")

	w, err := s.WatchMessageCollection(t.Context(), first.ChatID)
	require.NoError(t, err)
	f := awaitFrame(t, w.Frames, func(f ChatMessageCollectionWatchFrame) bool {
		return f.Type == CollectionWatchFrameBookmark
	})
	assertBookmarkAt(t, f, 1)

	second := send(t, s, &first.ChatID, "2", "and?")
	f = awaitFrame(t, w.Frames, func(f ChatMessageCollectionWatchFrame) bool {
		return f.Type == CollectionWatchFrameBookmark
	})
	assertBookmarkAt(t, f, 2)
	awaitSettled(t, s, first.ChatID, second.ID)
}
