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
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// halfPast is the ord-th line half a second past s seconds after 10:00.
func halfPast(s int64, ord int) Pos { return Pos{TS: second(s) + 500_000_000, Ord: ord} }

// When a resolve first sets finished_at, the stream loses its lines past the end of
// that whole second, which another instance wrote, keeps its own inside it, has its
// chunks cut there and is no longer at_end, since the end that read reached was the
// next instance's.
func TestATrimCutsAtTheEndOfFinishedAtsSecond(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), halfPast(5, 0), at(6, 0)), AtEnd: true},
		Fill{Stream: id, Lines: lines(at(8, 0), at(9, 0))})

	done := app()
	done.FinishedAt = second(5)
	_, err := s.PutStreams(t.Context(), []Stream{done})
	require.NoError(t, err)

	assert.Equal(t, []Pos{at(1, 0), halfPast(5, 0)}, positions(t, s, id))
	assert.Equal(t, []Chunk{chunk(at(1, 0), halfPast(5, 0))}, chunksOfStream(t, s, id))
}

// ended is c with its last line the last of the log.
func ended(c Chunk) Chunk {
	c.AtEnd = true
	return c
}

// A trim that removes nothing leaves at_end alone.
func TestATrimThatRemovesNothingKeepsAtEnd(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), halfPast(5, 0)), AtEnd: true})

	done := app()
	done.FinishedAt = second(5)
	_, err := s.PutStreams(t.Context(), []Stream{done})
	require.NoError(t, err)

	assert.Equal(t, []Chunk{ended(chunk(at(1, 0), halfPast(5, 0)))}, chunksOfStream(t, s, id))
}

// A write to a finished stream is trimmed after it, since a read the instance check
// passed on a lagging mirror can still have been served the next instance's log.
func TestAWriteToAFinishedStreamIsTrimmed(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	done := app()
	done.FinishedAt = second(5)
	ids, err := s.PutStreams(t.Context(), []Stream{done})
	require.NoError(t, err)

	write(t, s, Fill{Stream: ids[0], Lines: lines(at(4, 0), at(7, 0)), AtEnd: true})

	assert.Equal(t, []Pos{at(4, 0)}, positions(t, s, ids[0]))
	assert.Equal(t, []Chunk{chunk(at(4, 0), at(4, 0))}, chunksOfStream(t, s, ids[0]))
}

// A filing that says when a stream the file holds finished sets its finished_at and
// trims it; one already finished keeps its time.
func TestAFilingThatFinishesAStreamTrimsWhatTheFileHolds(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), at(6, 0))})
	for _, finished := range []int64{second(5), second(9)} {
		done := app()
		done.FinishedAt = finished

		_, err := s.PutStreams(t.Context(), []Stream{done})

		require.NoError(t, err)
		assert.Equal(t, []Pos{at(1, 0)}, positions(t, s, id))
		_, finishedAt := timesOf(t, s, id)
		assert.Equal(t, second(5), finishedAt)
	}
}

// restarted is the app instance finished at second 5 and the one after it, started at
// second s, as a pod's status names the two.
func restarted(s int64) []Stream {
	done, next := app(), app()
	done.FinishedAt = second(5)
	next.ContainerID, next.StartedAt = "containerd://2", second(s)
	return inOrder(done, next)
}

// inOrder is last and current as the status of a pod that restarted from one to the other
// has them filed.
func inOrder(last, current Stream) []Stream {
	rows := []Stream{last, current}
	for i := range rows {
		rows[i].LastID, rows[i].CurrentID = last.ContainerID, current.ContainerID
	}
	return rows
}

// unfiled is an instance of another container, which the file lacks: filed beside rows
// it holds, it has the whole filing take the write path.
func unfiled() Stream {
	proxy := app()
	proxy.ContainerName, proxy.ContainerID = "proxy", "containerd://9"
	return proxy
}

// Filing the instance after one, started in the second that one finished in, drops
// every chunk that starts in that second, which may be the next instance's, and at_end
// with it. A chunk from before the second keeps the lines it has there: one read is of
// one instance.
func TestARestartInsideTheFinishSecondDropsWhatItCannotProve(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	early, late := Pos{TS: second(5) + 100_000_000}, Pos{TS: second(5) + 800_000_000}
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), at(5, 0), early)},
		Fill{Stream: id, Lines: lines(halfPast(5, 0), late), AtBeginning: true, AtEnd: true})

	_, err := s.PutStreams(t.Context(), restarted(5))
	require.NoError(t, err)

	assert.Equal(t, []Pos{at(1, 0), at(5, 0), early}, positions(t, s, id))
	assert.Equal(t, []Chunk{chunk(at(1, 0), early)}, chunksOfStream(t, s, id))
}

// The two are filed in one call in either order.
func TestARestartIsFoundWhicheverInstanceIsFiledFirst(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(halfPast(5, 0))})

	rows := restarted(5)
	slices.Reverse(rows)
	_, err := s.PutStreams(t.Context(), rows)
	require.NoError(t, err)

	assert.Empty(t, positions(t, s, id))
}

// A second restart in the same second costs the first instance nothing: what the file
// holds of it was read from its own log, which is gone by now.
func TestASecondRestartInsideTheSecondDropsFromTheOneBeforeItAlone(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	rows := restarted(5)
	ids, err := s.PutStreams(t.Context(), rows)
	require.NoError(t, err)
	write(t, s, Fill{Stream: ids[0], Lines: lines(halfPast(5, 0)), AtEnd: true},
		Fill{Stream: ids[1], Lines: lines(halfPast(5, 0))})

	middle, third := rows[1], rows[1]
	middle.FinishedAt, third.ContainerID = second(5), "containerd://3"
	_, err = s.PutStreams(t.Context(), inOrder(middle, third))
	require.NoError(t, err)

	assert.Equal(t, []Chunk{ended(chunk(halfPast(5, 0), halfPast(5, 0)))}, chunksOfStream(t, s, ids[0]))
	assert.Empty(t, chunksOfStream(t, s, ids[1]))
}

// The pod's status says which instance came before, so one whose start is unknown is still
// the one dropped from, and an older one keeps what the file holds of it.
func TestAnUnknownStartHidesNoRestart(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	rows := restarted(5)
	rows[1].StartedAt = 0
	ids, err := s.PutStreams(t.Context(), rows)
	require.NoError(t, err)
	write(t, s, Fill{Stream: ids[0], Lines: lines(halfPast(5, 0))},
		Fill{Stream: ids[1], Lines: lines(halfPast(5, 0))})

	middle, third := rows[1], rows[1]
	middle.FinishedAt = second(5)
	third.ContainerID, third.StartedAt = "containerd://3", second(5)
	_, err = s.PutStreams(t.Context(), inOrder(middle, third))
	require.NoError(t, err)

	assert.Equal(t, []Pos{halfPast(5, 0)}, positions(t, s, ids[0]))
	assert.Empty(t, positions(t, s, ids[1]))

	// The start that comes late settles nothing again.
	write(t, s, Fill{Stream: ids[1], Lines: lines(halfPast(5, 0))})
	middle.StartedAt = second(5)
	_, err = s.PutStreams(t.Context(), inOrder(middle, third))
	require.NoError(t, err)
	assert.Equal(t, []Pos{halfPast(5, 0)}, positions(t, s, ids[1]))
}

// Nor does an older instance the file still holds hide one whose start is unknown.
func TestAnOlderInstanceHidesNoRestart(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	older, rows := app(), restarted(5)
	older.ContainerID, older.FinishedAt = "containerd://0", second(3)
	rows[0].StartedAt = 0
	ids, err := s.PutStreams(t.Context(), inOrder(older, rows[0]))
	require.NoError(t, err)
	write(t, s, Fill{Stream: ids[1], Lines: lines(halfPast(5, 0))})

	_, err = s.PutStreams(t.Context(), rows)
	require.NoError(t, err)

	assert.Empty(t, positions(t, s, ids[1]))
}

// A finish a view of the previous instance alone brings settles the restart too.
func TestAFinishFiledAloneSettlesTheRestart(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	rows := restarted(5)
	rows[0].FinishedAt = 0
	ids, err := s.PutStreams(t.Context(), rows)
	require.NoError(t, err)
	write(t, s, Fill{Stream: ids[0], Lines: lines(halfPast(5, 0))})

	_, err = s.PutStreams(t.Context(), restarted(5)[:1])
	require.NoError(t, err)

	assert.Empty(t, positions(t, s, ids[0]))
}

// A time the first filing lacked settles the restart once a later one brings it, and
// what a read brings back after that stays.
func TestARestartIsSettledOnceItsTimesAreKnown(t *testing.T) {
	t.Parallel()
	for name, forget := range map[string]func(rows []Stream){
		"the next one's start": func(rows []Stream) { rows[1].StartedAt = 0 },
		"the last one's end":   func(rows []Stream) { rows[0].FinishedAt = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			rows := restarted(5)
			forget(rows)
			ids, err := s.PutStreams(t.Context(), rows)
			require.NoError(t, err)
			fill := Fill{Stream: ids[0], Lines: lines(halfPast(5, 0))}
			write(t, s, fill)

			rows = restarted(5)
			_, err = s.PutStreams(t.Context(), rows)
			require.NoError(t, err)
			assert.Empty(t, positions(t, s, ids[0]))

			write(t, s, fill)
			_, err = s.PutStreams(t.Context(), append(rows, unfiled()))
			require.NoError(t, err)
			assert.Equal(t, []Pos{halfPast(5, 0)}, positions(t, s, ids[0]))
		})
	}
}

// The end of a stream's log is unproven too, when a read of the next instance's log
// found no line past it.
func TestARestartInsideTheFinishSecondClearsAtEnd(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0)), AtEnd: true})

	_, err := s.PutStreams(t.Context(), restarted(5))
	require.NoError(t, err)

	assert.Equal(t, []Chunk{chunk(at(1, 0), at(1, 0))}, chunksOfStream(t, s, id))
}

// An instance that starts and finishes in the second the one before it finished in is
// not that one's restart: what it wrote stays.
func TestAnInstanceInsideOneSecondIsNotRestartedByTheOneBeforeIt(t *testing.T) {
	t.Parallel()
	for name, startedAt := range map[string]int64{"its start known": second(5), "its start unknown": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			rows := restarted(5)
			rows[0].StartedAt, rows[1].StartedAt, rows[1].FinishedAt = second(5), startedAt, second(5)
			ids, err := s.PutStreams(t.Context(), rows)
			require.NoError(t, err)
			tail := openTail(t, s, ids[1], nil, true)

			require.NoError(t, tail.Close(t.Context(), lines(halfPast(5, 0))))

			assert.Equal(t, []Pos{halfPast(5, 0)}, positions(t, s, ids[1]))
		})
	}
}

// The node's clock was set back, and the next instance started in a second before the
// one the last finished in, so the last instance's lines from there on may be the next
// one's. A read of the plain log under a lagging mirror filed the next one's lines under
// the last, and the filing of the restart drops every chunk that starts in or past the
// second the next one started in. A chunk from before it keeps its lines there.
func TestARestartOnAClockSetBackDropsFromTheNextStart(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(at(1, 0), at(3, 0))},
		Fill{Stream: id, Lines: lines(halfPast(3, 0), halfPast(4, 0)), AtBeginning: true, AtEnd: true})

	_, err := s.PutStreams(t.Context(), restarted(3))
	require.NoError(t, err)

	assert.Equal(t, []Pos{at(1, 0), at(3, 0)}, positions(t, s, id))
	assert.Equal(t, []Chunk{chunk(at(1, 0), at(3, 0))}, chunksOfStream(t, s, id))
}

// An instance started in a later second wrote nothing in the finish second, so every
// line there is the stream's own.
func TestARestartPastTheFinishSecondDropsNothing(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	id := streamOf(t, s)
	write(t, s, Fill{Stream: id, Lines: lines(halfPast(5, 0)), AtEnd: true})

	_, err := s.PutStreams(t.Context(), restarted(6))
	require.NoError(t, err)

	assert.Equal(t, []Chunk{ended(chunk(halfPast(5, 0), halfPast(5, 0)))}, chunksOfStream(t, s, id))
}

// Once the file holds the next instance, a fill reads the stream's own log, so what it
// writes in the finish second stays, however often the two are filed again.
func TestALineReadOnceTheRestartIsKnownStays(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ids, err := s.PutStreams(t.Context(), restarted(5))
	require.NoError(t, err)

	write(t, s, Fill{Stream: ids[0], Lines: lines(halfPast(5, 0)), AtEnd: true})
	_, err = s.PutStreams(t.Context(), append(restarted(5), unfiled()))
	require.NoError(t, err)

	assert.Equal(t, []Chunk{ended(chunk(halfPast(5, 0), halfPast(5, 0)))}, chunksOfStream(t, s, ids[0]))
}

// A filing whose drop the file refuses fails whole.
func TestADropTheFileRefusesFailsTheFiling(t *testing.T) {
	t.Parallel()
	for name, breakFile := range map[string]func(t *testing.T, s *Store){
		"the lines":  func(t *testing.T, s *Store) { refuse(t, s, "DELETE", "lines") },
		"the at_end": func(t *testing.T, s *Store) { refuse(t, s, "UPDATE", "chunks") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			rows := restarted(5)
			ids, err := s.PutStreams(t.Context(), rows[:1])
			require.NoError(t, err)
			write(t, s, Fill{Stream: ids[0], Lines: lines(at(1, 0))},
				Fill{Stream: ids[0], Lines: lines(halfPast(5, 0))})
			breakFile(t, s)

			_, err = s.PutStreams(t.Context(), rows)

			assert.ErrorContains(t, err, "refused")
			assert.Equal(t, []Pos{at(1, 0), halfPast(5, 0)}, positions(t, s, ids[0]))
		})
	}
}

// So does one that learns only then when the instance finished.
func TestADropTheFileRefusesFailsTheFilingOfALateFinish(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	rows := restarted(5)
	rows[0].FinishedAt = 0
	ids, err := s.PutStreams(t.Context(), rows)
	require.NoError(t, err)
	write(t, s, Fill{Stream: ids[0], Lines: lines(halfPast(5, 0))})
	refuse(t, s, "DELETE", "lines")

	_, err = s.PutStreams(t.Context(), restarted(5))

	assert.ErrorContains(t, err, "refused")
	assert.Equal(t, []Pos{halfPast(5, 0)}, positions(t, s, ids[0]))
}
