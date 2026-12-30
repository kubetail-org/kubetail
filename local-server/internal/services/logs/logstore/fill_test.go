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

package logstore

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// lines is one line at each position, saying "m".
func lines(at ...Pos) []Line {
	out := make([]Line, len(at))
	for i, p := range at {
		out[i] = Line{Pos: p, Message: "m"}
	}
	return out
}

// streamOf files app in s and answers its id.
func streamOf(t *testing.T, s *Store) int64 {
	t.Helper()
	ids, err := s.PutStreams(t.Context(), []Stream{app()})
	require.NoError(t, err)
	return ids[0]
}

// write writes fills stamped, as a page does, failing the test on an error.
func write(t *testing.T, s *Store, fills ...Fill) {
	t.Helper()
	_, err := s.Write(t.Context(), fills, true)
	require.NoError(t, err)
}

// positions is every line the stream id holds, oldest first.
func positions(t *testing.T, s *Store, id int64) []Pos {
	t.Helper()
	var out []Pos
	using(t, s, func(f *file) {
		rows, err := f.readDB.Query(`SELECT ts_ns, ord FROM lines WHERE stream_id = ? ORDER BY ts_ns, ord`, id)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var p Pos
			require.NoError(t, rows.Scan(&p.TS, &p.Ord))
			out = append(out, p)
		}
		require.NoError(t, rows.Err())
	})
	return out
}

// chunksOfStream is the stream id's chunks.
func chunksOfStream(t *testing.T, s *Store, id int64) []Chunk {
	t.Helper()
	chunks, err := s.Chunks(t.Context(), id)
	require.NoError(t, err)
	for i := range chunks {
		chunks[i].ID, chunks[i].Bytes, chunks[i].ReadAt = 0, 0, 0
	}
	return chunks
}

// A fill claims from the first line it returned, whatever it was asked for.
func TestAFillClaimsFromItsFirstLine(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)

	write(t, s, Fill{Stream: id, Lines: lines(at(3, 0), at(4, 0), at(5, 1))})

	assert.Equal(t, []Chunk{chunk(at(3, 0), at(5, 1))}, chunksOfStream(t, s, id))
	assert.Equal(t, []Pos{at(3, 0), at(4, 0), at(5, 1)}, positions(t, s, id))
}

// A line two fills found is stored once: its position is its key.
func TestALineFoundTwiceIsStoredOnce(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)

	write(t, s, Fill{Stream: id, Lines: lines(at(3, 0), at(4, 0))},
		Fill{Stream: id, Lines: lines(at(4, 0), at(5, 0))})

	assert.Equal(t, []Pos{at(3, 0), at(4, 0), at(5, 0)}, positions(t, s, id))
}

// A read that began in a chunk's last moment and returned it whole extends that
// chunk; one whose first moment came back cut is a chunk of its own, linked across
// the hole the backend has rotated away, so the two are still one span.
func TestAWholeFillMergesIntoTheChunkItContinues(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), at(2, 0))})

	write(t, s, Fill{Stream: id, Lines: lines(at(2, 1), at(3, 0)), Prev: new(at(2, 0)), Merge: true})
	assert.Equal(t, []Chunk{chunk(at(1, 0), at(3, 0))}, chunksOfStream(t, s, id))

	write(t, s, Fill{Stream: id, Lines: lines(at(9, 0)), Prev: new(at(3, 0))})
	chunks := chunksOfStream(t, s, id)
	assert.Equal(t, []Chunk{chunk(at(1, 0), at(3, 0)), linked(chunk(at(9, 0), at(9, 0)), at(3, 0))}, chunks)
	assert.Len(t, CoverageOf(chunks, true, nil).Spans, 1)
}

// A page's fill was made for a reader that has not read it yet, so a stamped Write
// stamps every chunk it writes or extends with the manager's clock: a sweep before the
// walk would otherwise take exactly what the page just fetched. An unstamped Write, a
// follow's, leaves the stamps as they were. Either answers the chunks it wrote.
func TestAStampedFillStampsWhatItWrites(t *testing.T) {
	t.Parallel()
	c := newClock(5_000)
	s := newClockedStore(t, testRetention, c)
	id := streamOf(t, s)

	w, err := s.Write(t.Context(), []Fill{{Stream: id, Lines: lines(at(1, 0), at(2, 0))}}, false)
	require.NoError(t, err)
	assert.Equal(t, []*int64{nil}, stamps(t, s, id), "unstamped")
	chunks, err := s.Chunks(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, []int64{chunks[0].ID}, w.Chunks)

	c.set(9_000)
	write(t, s, Fill{Stream: id, Lines: lines(at(2, 1)), Prev: new(at(2, 0)), Merge: true})
	assert.Equal(t, []*int64{new(int64(9_000))}, stamps(t, s, id), "the chunk a stamped fill extended")

	c.set(12_000)
	_, err = s.Write(t.Context(), []Fill{{Stream: id, Lines: lines(at(2, 2)), Prev: new(at(2, 1)), Merge: true}}, false)
	require.NoError(t, err)
	assert.Equal(t, []*int64{new(int64(9_000))}, stamps(t, s, id), "an unstamped fill keeps the row's stamp")
}

// A fill whose stream row is gone is skipped, not failed: the janitor can remove a row
// between a page's lookup and its hold, and that must not take the other streams'
// fills down with it.
func TestAWriteSkipsAFillWhoseRowIsGone(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	kept, gone := twoStreams(t, s)
	using(t, s, func(f *file) {
		_, err := f.db.Exec(`DELETE FROM streams WHERE id = ?`, gone)
		require.NoError(t, err)
	})

	w, err := s.Write(t.Context(), []Fill{
		{Stream: gone, Lines: lines(at(1, 0))},
		{Stream: kept, Lines: lines(at(2, 0))},
	}, true)

	require.NoError(t, err)
	assert.Equal(t, []int64{gone}, w.Skipped)
	assert.Equal(t, []Pos{at(2, 0)}, positions(t, s, kept))
	assert.Empty(t, positions(t, s, gone))
}

// A held write holds its chunks from their commit: a sweep its commit's ping starts
// takes an unheld chunk in their place, so a follow's walk reads what its fill
// fetched, and they go once released.
func TestAHeldWriteHoldsFromItsCommit(t *testing.T) {
	t.Parallel()
	ret := sweepRetention()
	ret.Bytes, ret.ReadTTL = 100, 0
	s := newClockedStore(t, ret, newClock(100_000))
	id := streamOf(t, s)
	put(t, s, id, 5, 100, 0, false)
	pings := subscribe(t, s, id)
	swept := make(chan error, 1)
	go func() {
		<-pings
		swept <- s.Sweep(t.Context())
	}()

	w, release, err := s.WriteHeld(t.Context(), []Fill{{Stream: id, Lines: lines(at(1, 0))}})
	require.NoError(t, err)
	require.NoError(t, testutil.Recv(t, swept, "the sweep the commit started"))
	assert.Equal(t, w.Chunks, idsIn(t, s, "chunks"))

	release()
	newer := put(t, s, id, 6, 100, 0, false)
	sweep(t, s)
	assert.Equal(t, []int64{newer}, idsIn(t, s, "chunks"))
}

// A held write waits for an eviction that holds the chunks' lock, whatever its context
// says, and returns once the eviction lets go: the lock takes a write and its hold
// together, so a write behind a sweep waits for that eviction.
func TestAHeldWriteWaitsForAnEvictionWhateverItsContext(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	evicting, release := make(chan struct{}), make(chan struct{})
	evicted := make(chan error, 1)
	using(t, s, func(f *file) {
		go func() {
			evicted <- f.heldChunks.unlessHeld(0, func() error {
				close(evicting)
				<-release
				return nil
			})
		}()
		testutil.RecvClosed(t, evicting, "the eviction")
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	wrote := make(chan error, 1)
	go func() {
		_, _, err := s.WriteHeld(ctx, []Fill{{Stream: id, Lines: lines(at(1, 0))}})
		wrote <- err
	}()

	// A negative assertion: the write must stay behind the eviction.
	testutil.NoRecv(t, wrote, 50*time.Millisecond, "a write past the eviction's lock")
	close(release)

	require.NoError(t, testutil.Recv(t, evicted, "the eviction's end"))
	assert.ErrorIs(t, testutil.Recv(t, wrote, "the write's end"), context.Canceled)
}

// A held write that fails holds nothing, and its release is still safe to call.
func TestAFailedHeldWriteHoldsNothing(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	refuse(t, s, "INSERT", "lines")

	_, release, err := s.WriteHeld(t.Context(), []Fill{{Stream: id, Lines: lines(at(1, 0))}})

	assert.ErrorContains(t, err, "refused")
	release()
	using(t, s, func(f *file) { assert.Empty(t, f.heldChunks.n) })
}

// A tailer is the one writer of the chunk it holds open, so a fill that continues it
// is a chunk of its own, linked to it: the two are still one span.
func TestNoFillExtendsAnOpenChunk(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	openChunk(t, s, insertChunk(t, s, id, chunk(at(1, 0), at(2, 0))))

	write(t, s, Fill{Stream: id, Lines: lines(at(2, 1)), Prev: new(at(2, 0)), Merge: true})

	tail := chunk(at(1, 0), at(2, 0))
	tail.Open = true
	assert.Equal(t, []Chunk{tail, linked(chunk(at(2, 1), at(2, 1)), at(2, 0))}, chunksOfStream(t, s, id))
}

// A fill closes its chunk at ChunkBytes or ChunkSpan and opens the next at the line
// after, linked to it, so the seam is one span and a page over it reads nothing.
func TestAFillClosesItsChunkAtChunkBytesOrChunkSpan(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	big := lines(at(1, 0), at(1, 1), at(2, 0))
	for i := range big {
		big[i].Message = string(make([]byte, testRetention.ChunkBytes/2))
	}

	write(t, s, Fill{Stream: id, Lines: big})
	write(t, s, Fill{Stream: id, Lines: lines(at(1000, 0), at(1000+300, 0), at(1000+301, 0))})

	chunks := chunksOfStream(t, s, id)
	assert.Equal(t, []Chunk{
		chunk(at(1, 0), at(1, 1)),
		linked(chunk(at(2, 0), at(2, 0)), at(1, 1)),
		chunk(at(1000, 0), at(1000, 0)),
		linked(chunk(at(1300, 0), at(1301, 0)), at(1000, 0)),
	}, chunks)
	assert.Len(t, CoverageOf(chunks, true, nil).Spans, 2)
}

// A fill that read its whole range up to the next chunk links that chunk to its last
// line, and one that read nothing in its range links the next chunk to the one before:
// either way the seam is not read again.
func TestAFillLinksTheChunkItRanInto(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0))},
		Fill{Stream: id, Lines: lines(at(5, 0))},
		Fill{Stream: id, Lines: lines(at(9, 0))})

	write(t, s, Fill{Stream: id, Lines: lines(at(3, 0)), Next: new(at(5, 0))},
		Fill{Stream: id, Prev: new(at(5, 0)), Next: new(at(9, 0))})

	chunks := chunksOfStream(t, s, id)
	assert.Equal(t, []Chunk{
		chunk(at(1, 0), at(1, 0)),
		chunk(at(3, 0), at(3, 0)),
		linked(chunk(at(5, 0), at(5, 0)), at(3, 0)),
		linked(chunk(at(9, 0), at(9, 0)), at(5, 0)),
	}, chunks)
	assert.Equal(t, []Span{{at(1, 0), at(1, 0)}, {at(3, 0), at(9, 0)}}, CoverageOf(chunks, true, nil).Spans)
}

// A read that reached the backend's oldest line marks the oldest chunk it wrote
// at_beginning, or the chunk it ran into when it found nothing older; one that reached a
// finished instance's last line marks the newest it wrote at_end, or the chunk it
// started from when it found nothing newer.
func TestAtBeginningAndAtEndAreWritten(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), at(2, 0)), AtBeginning: true, AtEnd: true})
	end := chunk(at(1, 0), at(2, 0))
	end.AtBeginning, end.AtEnd = true, true
	assert.Equal(t, []Chunk{end}, chunksOfStream(t, s, id))

	other, err := s.PutStreams(t.Context(), []Stream{{Namespace: "web", PodName: "api-7f9c", ContainerName: "app", ContainerID: "containerd://2"}})
	require.NoError(t, err)
	write(t, s, Fill{Stream: other[0], Lines: lines(at(5, 0))})
	write(t, s, Fill{Stream: other[0], Next: new(at(5, 0)), AtBeginning: true},
		Fill{Stream: other[0], Prev: new(at(5, 0)), AtEnd: true})
	end = chunk(at(5, 0), at(5, 0))
	end.AtBeginning, end.AtEnd = true, true
	assert.Equal(t, []Chunk{end}, chunksOfStream(t, s, other[0]))
}

// Two fills of one gap that start at the same line, as two pages with different
// limits write them, leave one chunk claiming the longer extent, in either order.
func TestFillsFromOneLineKeepTheLongerExtent(t *testing.T) {
	t.Parallel()
	for _, longerFirst := range []bool{false, true} {
		s := newTestStore(t)
		id := streamOf(t, s)
		short := Fill{Stream: id, Lines: lines(at(1, 0), at(2, 0)), AtBeginning: true}
		long := Fill{Stream: id, Lines: lines(at(1, 0), at(2, 0), at(3, 0)), AtBeginning: true, AtEnd: true}
		if longerFirst {
			write(t, s, long)
			write(t, s, short)
		} else {
			write(t, s, short)
			write(t, s, long)
		}

		want := chunk(at(1, 0), at(3, 0))
		want.AtBeginning, want.AtEnd = true, true
		assert.Equal(t, []Chunk{want}, chunksOfStream(t, s, id), "longer first: %v", longerFirst)
	}
}

// A write the file refuses any part of fails whole, leaving no line behind: a line, a
// chunk, a beginning or an end mark, or the trim of a finished stream.
func TestAWriteTheFileRefusesFails(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		op, table string
		fill      func(id int64) Fill
	}{
		"a line": {"INSERT", "lines", func(id int64) Fill {
			return Fill{Stream: id, Lines: lines(at(3, 0))}
		}},
		"a chunk": {"INSERT", "chunks", func(id int64) Fill {
			return Fill{Stream: id, Lines: lines(at(3, 0))}
		}},
		"a beginning mark": {"UPDATE", "chunks", func(id int64) Fill {
			return Fill{Stream: id, Next: new(at(1, 0)), AtBeginning: true}
		}},
		"an end mark": {"UPDATE", "chunks", func(id int64) Fill {
			return Fill{Stream: id, Prev: new(at(2, 0)), AtEnd: true}
		}},
		"the trim": {"DELETE", "lines", func(id int64) Fill {
			return Fill{Stream: id, Lines: lines(at(7, 0))}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			done := app()
			done.FinishedAt = second(5)
			ids, err := s.PutStreams(t.Context(), []Stream{done})
			require.NoError(t, err)
			id := ids[0]
			write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), at(2, 0))})
			refuse(t, s, c.op, c.table)

			_, err = s.Write(t.Context(), []Fill{c.fill(id)}, true)
			assert.ErrorContains(t, err, "write: ")
			assert.ErrorContains(t, err, "refused")
			assert.Equal(t, []Pos{at(1, 0), at(2, 0)}, positions(t, s, id))
		})
	}
}

// A write that cannot read the file fails whole, leaving no line behind: the check
// that a fill's stream row is there, or the chunk a merging fill extends.
func TestAWriteThatCannotReadTheFileFails(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"streams", "chunks"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			id := streamOf(t, s)
			alter(t, s, `DROP TABLE `+table)

			_, err := s.Write(t.Context(), []Fill{{Stream: id, Lines: lines(at(3, 0)), Prev: new(at(2, 0)), Merge: true}}, true)

			assert.ErrorContains(t, err, "write: ")
			assert.ErrorContains(t, err, "no such table")
			assert.Empty(t, positions(t, s, id))
		})
	}
}

// replaced is c marked replaced.
func replaced(c Chunk) Chunk {
	c.Replaced = true
	return c
}

// A read that could not join at second 2 replaces what the file holds there: the
// lines go and its own take their place, in a chunk marked replaced and linked to
// nothing. The chunk that ended there ends before it, and the link to a line there
// goes (G47).
func TestAReplacementWritesOverItsTimestamp(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), at(2, 0), at(2, 1))},
		Fill{Stream: id, Prev: new(at(2, 1)), Lines: lines(at(3, 0))})

	write(t, s, Fill{Stream: id, Lines: []Line{{Pos: at(2, 0), Message: "y"}}, Replace: true})

	assert.Equal(t, []Pos{at(1, 0), at(2, 0), at(3, 0)}, positions(t, s, id))
	assert.Equal(t, []Chunk{chunk(at(1, 0), at(1, 0)), replaced(chunk(at(2, 0), at(2, 0))), chunk(at(3, 0), at(3, 0))}, chunksOfStream(t, s, id))
	assert.Equal(t, []Line{{Pos: at(2, 0), Message: "y"}}, linesOf(t, s, id, at(2, 0)))
}

// linesOf is the stream id's lines at p's timestamp.
func linesOf(t *testing.T, s *Store, id int64, p Pos) []Line {
	t.Helper()
	var out []Line
	err := s.Read(t.Context(), func(r Reader) error {
		return r.Lines(id, Pos{TS: p.TS - 1, Ord: math.MaxInt}, Pos{TS: p.TS, Ord: math.MaxInt}, func(l Line) bool {
			out = append(out, l)
			return true
		})
	})
	require.NoError(t, err)
	return out
}

// A chunk that starts at the replaced timestamp starts past it, no longer at the
// beginning nor linked; one that lies wholly in it goes; one that runs across it keeps
// its claim.
func TestAReplacementMovesTheChunksThatStartInIt(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	moved, gone, across := streamOf(t, s), otherStream(t, s, "containerd://2"), otherStream(t, s, "containerd://3")
	write(t, s, Fill{Stream: moved, Lines: lines(at(1, 0))},
		Fill{Stream: moved, Prev: new(at(1, 0)), Lines: lines(at(2, 0), at(3, 0)), AtBeginning: true},
		Fill{Stream: gone, Lines: lines(at(2, 0), at(2, 1))},
		Fill{Stream: across, Lines: lines(at(1, 0), at(2, 0), at(3, 0))})

	for _, id := range []int64{moved, gone, across} {
		write(t, s, Fill{Stream: id, Lines: lines(at(2, 0)), Replace: true})
	}

	assert.Equal(t, []Chunk{chunk(at(1, 0), at(1, 0)), replaced(chunk(at(2, 0), at(2, 0))), chunk(at(3, 0), at(3, 0))}, chunksOfStream(t, s, moved))
	assert.Equal(t, []Chunk{replaced(chunk(at(2, 0), at(2, 0)))}, chunksOfStream(t, s, gone))
	assert.Equal(t, []Pos{at(2, 0)}, positions(t, s, gone))
	assert.Equal(t, []Chunk{chunk(at(1, 0), at(3, 0)), replaced(chunk(at(2, 0), at(2, 0)))}, chunksOfStream(t, s, across))
}

// A chunk a replacement moves off its timestamp is no longer marked: the mark is its
// first timestamp's, and the lines there now are another chunk's.
func TestAChunkMovedOffAReplacedTimestampIsNotMarked(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(2, 0)), Replace: true},
		Fill{Stream: id, Lines: lines(at(2, 0), at(3, 0))})

	write(t, s, Fill{Stream: id, Lines: lines(at(2, 0)), Replace: true})

	assert.Equal(t, []Chunk{replaced(chunk(at(2, 0), at(2, 0))), chunk(at(3, 0), at(3, 0))}, chunksOfStream(t, s, id))
}

// otherStream files another instance of app, id, and answers its row.
func otherStream(t *testing.T, s *Store, id string) int64 {
	t.Helper()
	ids, err := s.PutStreams(t.Context(), []Stream{{Namespace: "web", PodName: "api-7f9c", ContainerName: "app", ContainerID: id}})
	require.NoError(t, err)
	return ids[0]
}

// A read of the current log whose chunk starts in the second the instance finished,
// where the next one started, is refused once the file holds the restart: it may be
// the next instance's (G25). One that joined a line from before that second, or read
// the previous log, is written.
func TestARestartRefusesACurrentReadThatStartsInItsSecond(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ids, err := s.PutStreams(t.Context(), restarted(5))
	require.NoError(t, err)
	write(t, s, Fill{Stream: ids[0], Lines: lines(at(1, 0))})

	_, err = s.Write(t.Context(), []Fill{{Stream: ids[0], Lines: lines(halfPast(5, 0)), Current: true}}, false)
	require.ErrorIs(t, err, ErrRestarted)
	assert.Equal(t, []Pos{at(1, 0)}, positions(t, s, ids[0]))

	write(t, s, Fill{Stream: ids[0], Prev: new(at(1, 0)), Lines: lines(halfPast(5, 0)), Current: true})
	write(t, s, Fill{Stream: ids[0], Lines: lines(halfPast(5, 1))})
	assert.Equal(t, []Pos{at(1, 0), halfPast(5, 0), halfPast(5, 1)}, positions(t, s, ids[0]))
}

// A write whose restart check or replacement the file fails fails whole.
func TestAWriteFailsWhenTheFileFailsItsCheckOrReplacement(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		breakFile func(t *testing.T, s *Store)
		fill      Fill
	}{
		"the check":       {func(t *testing.T, s *Store) { alter(t, s, `ALTER TABLE streams DROP COLUMN started_at`) }, Fill{Lines: lines(at(2, 0)), Current: true}},
		"the replacement": {func(t *testing.T, s *Store) { refuse(t, s, "DELETE", "lines") }, Fill{Lines: lines(at(1, 0)), Replace: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			tc.fill.Stream = streamOf(t, s)
			write(t, s, Fill{Stream: tc.fill.Stream, Lines: lines(at(1, 0))})
			tc.breakFile(t, s)

			_, err := s.Write(t.Context(), []Fill{tc.fill}, false)

			require.Error(t, err)
			assert.Equal(t, []Chunk{chunk(at(1, 0), at(1, 0))}, chunksOfStream(t, s, tc.fill.Stream))
		})
	}
}
