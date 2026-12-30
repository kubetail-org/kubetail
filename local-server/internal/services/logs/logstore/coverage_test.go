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
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// at is the position of the ord-th line at s seconds past 10:00.
func at(s int64, ord int) Pos { return Pos{TS: second(s), Ord: ord} }

// chunk is a chunk from from to to.
func chunk(from, to Pos) Chunk { return Chunk{From: from, To: to} }

// linked is c continuing from prev.
func linked(c Chunk, prev Pos) Chunk {
	c.Prev = &prev
	return c
}

// Chunks that overlap are one span, and so are two the later one's link joins; a
// chunk with no link opens on a gap.
// Next and Prev step to the places a line can sit at, and stay inside the position
// space at its ends.
func TestNextAndPrevStepBetweenPlacesALineCanSitAt(t *testing.T) {
	t.Parallel()
	first := Pos{math.MinInt64, 0}
	for name, c := range map[string]struct{ p, next, prev Pos }{
		"an ordinary line":        {at(5, 3), at(5, 4), at(5, 2)},
		"a moment's first line":   {at(5, 0), at(5, 1), Pos{second(5) - 1, math.MaxInt}},
		"a moment's bound":        {at(5, math.MaxInt), Pos{second(5) + 1, 0}, at(5, math.MaxInt-1)},
		"a place before a moment": {Pos{second(5), -1}, at(5, 0), Pos{second(5) - 1, math.MaxInt}},
		"the first place":         {first, Pos{math.MinInt64, 1}, Oldest},
		"before every line":       {Oldest, first, Oldest},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.next, c.p.Next())
			assert.Equal(t, c.prev, c.p.Prev())
		})
	}
}

// EndOf and StartOf are the places past and before every line of a moment, and
// stay inside the position space at its ends.
func TestEndOfAndStartOfBoundAMoment(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ts         int64
		end, start Pos
	}{
		"an ordinary moment": {second(5), Pos{second(5), math.MaxInt}, Pos{second(5) - 1, math.MaxInt}},
		"the first moment":   {math.MinInt64, Pos{math.MinInt64, math.MaxInt}, Pos{math.MinInt64, -1}},
		"the last moment":    {math.MaxInt64, Newest, Pos{math.MaxInt64 - 1, math.MaxInt}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.end, EndOf(c.ts))
			assert.Equal(t, c.start, StartOf(c.ts))
			line := Pos{c.ts, 0}
			assert.Negative(t, StartOf(c.ts).Compare(line))
			assert.Positive(t, EndOf(c.ts).Compare(line))
		})
	}
}

// A line sits at a place whose ordinal is neither negative nor a moment's bound.
func TestIsLineIsWhetherALineCanSitAtAPlace(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		p    Pos
		line bool
	}{
		"an ordinary line":        {at(5, 3), true},
		"a moment's first line":   {at(5, 0), true},
		"a moment's last ordinal": {at(5, math.MaxInt-1), true},
		"past a moment":           {EndOf(second(5)), false},
		"before the first moment": {StartOf(math.MinInt64), false},
		"the first line":          {Pos{math.MinInt64, 0}, true},
		"the last line":           {Pos{math.MaxInt64, 0}, true},
		"before every line":       {Oldest, false},
		"past every line":         {Newest, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.line, c.p.IsLine())
		})
	}
}

func TestCoverageJoinsOverlappingAndLinkedChunks(t *testing.T) {
	t.Parallel()
	cov := CoverageOf([]Chunk{
		chunk(at(1, 0), at(3, 0)),
		chunk(at(2, 0), at(5, 0)),
		linked(chunk(at(7, 0), at(8, 1)), at(5, 0)),
		chunk(at(10, 0), at(11, 0)),
	}, true, nil)

	assert.Equal(t, []Span{{at(1, 0), at(8, 1)}, {at(10, 0), at(11, 0)}}, cov.Spans)
	assert.Equal(t, []Gap{
		{Before: new(at(1, 0))},
		{After: new(at(8, 1)), Before: new(at(10, 0))},
		{After: new(at(11, 0))},
	}, cov.Gaps)
}

// A link that names no chunk the file holds starts a span: the chunk it named is
// gone, and its lines with it.
func TestAChunkWhoseLinkNamesAGoneChunkStartsASpan(t *testing.T) {
	t.Parallel()
	cov := CoverageOf([]Chunk{
		chunk(at(1, 0), at(3, 0)),
		linked(chunk(at(7, 0), at(8, 0)), at(5, 0)),
	}, true, nil)

	assert.Equal(t, []Span{{at(1, 0), at(3, 0)}, {at(7, 0), at(8, 0)}}, cov.Spans)
}

// A stream with no chunk is one gap, the whole log.
func TestAStreamWithNoChunkIsOneGap(t *testing.T) {
	t.Parallel()
	cov := CoverageOf(nil, true, nil)

	assert.Empty(t, cov.Spans)
	assert.Equal(t, []Gap{{}}, cov.Gaps)
}

// A place between two chunks is in the gap between them, and a place a chunk covers is
// in none.
func TestGapAtFindsTheGapThatHoldsAPlace(t *testing.T) {
	t.Parallel()
	cov := CoverageOf([]Chunk{chunk(at(0, 0), at(10, 0)), chunk(at(20, 0), at(30, 0))}, true, nil)

	g, ok := cov.GapAt(at(15, 0))
	require.True(t, ok)
	assert.Equal(t, cov.Gaps[1], g)

	_, ok = cov.GapAt(at(5, 0))
	assert.False(t, ok)
}

// atBeginning is c marked at the beginning.
func atBeginning(c Chunk) Chunk {
	c.AtBeginning = true
	return c
}

// A gap older than an at-beginning chunk is lost, the range before the
// oldest chunk included, and the gaps newer than it are live: a Tail page that
// reached the kubelet's oldest line at 10:30 over an older chunk from 9:55 crosses
// to it.
func TestAGapOlderThanAnAtBeginningChunkIsLost(t *testing.T) {
	t.Parallel()
	cov := CoverageOf([]Chunk{
		chunk(at(-300, 0), at(300, 0)),
		atBeginning(chunk(at(1800, 0), at(1900, 0))),
		chunk(at(2000, 0), at(2100, 0)),
	}, true, nil)

	var lost []bool
	for _, g := range cov.Gaps {
		lost = append(lost, g.Lost)
	}
	assert.Equal(t, []bool{true, true, false, false}, lost)
}

// Only the lost gap older than every span lies before the log's beginning, and only
// in a stream the kubelet serves. A tailer that starts inside it takes the part past
// its start.
func TestTheGapOlderThanEverySpanIsBeforeTheLogsBeginning(t *testing.T) {
	t.Parallel()
	chunks := []Chunk{chunk(at(0, 0), at(10, 0)), atBeginning(chunk(at(20, 0), at(30, 0)))}
	before := func(cov Coverage) []bool {
		var out []bool
		for _, g := range cov.Gaps {
			out = append(out, g.BeforeBeginning)
		}
		return out
	}

	assert.Equal(t, []bool{true, false, false}, before(CoverageOf(chunks, true, nil)))
	assert.Equal(t, []bool{false, false, false}, before(CoverageOf(chunks, false, nil)))
	assert.Equal(t, []bool{true, false, false, false}, before(CoverageOf(chunks, true, new(at(-5, 0)))))
}

// The range newer than an at_end chunk is lost, since a finished instance writes no
// more, and every gap is lost in a stream the kubelet does not serve.
func TestTheNewestGapIsLostPastAtEnd(t *testing.T) {
	t.Parallel()
	end := chunk(at(0, 0), at(10, 0))
	end.AtEnd = true

	assert.True(t, CoverageOf([]Chunk{end}, true, nil).Gaps[1].Lost)
	assert.False(t, CoverageOf([]Chunk{chunk(at(0, 0), at(10, 0))}, true, nil).Gaps[1].Lost)
	for _, g := range CoverageOf([]Chunk{chunk(at(0, 0), at(10, 0)), chunk(at(20, 0), at(30, 0))}, false, nil).Gaps {
		assert.True(t, g.Lost)
	}
}

// insertChunk adds c to the stream id in the file behind s, open as c says and stamped
// at its ReadAt (0 for none), and answers it with its row's id.
func insertChunk(t *testing.T, s *Store, id int64, c Chunk) Chunk {
	t.Helper()
	using(t, s, func(f *file) {
		var prevNS, prevOrd any
		if c.Prev != nil {
			prevNS, prevOrd = c.Prev.TS, c.Prev.Ord
		}
		var stamp any
		if c.ReadAt != 0 {
			stamp = c.ReadAt
		}
		res, err := f.db.Exec(`INSERT INTO chunks (stream_id, pattern, from_ns, from_ord, to_ns, to_ord, prev_ns, prev_ord, backend, at_beginning, at_end, is_open, byte_count, read_at)
VALUES (?, '', ?, ?, ?, ?, ?, ?, 'kubelet', ?, ?, ?, ?, ?)`, id, c.From.TS, c.From.Ord, c.To.TS, c.To.Ord, prevNS, prevOrd, c.AtBeginning, c.AtEnd, c.Open, c.Bytes, stamp)
		require.NoError(t, err)
		c.ID, err = res.LastInsertId()
		require.NoError(t, err)
	})
	return c
}

// A running tailer reads on from its start, so every gap past it is the tailer's,
// crossed and never filled, and a gap the start falls inside is cut there: the range
// up to the start is still live.
func TestAGapPastATailersStartIsTheTailers(t *testing.T) {
	t.Parallel()
	start := at(10, 0)
	chunks := []Chunk{chunk(at(0, 0), at(5, 0)), chunk(at(12, 0), at(15, 0)), chunk(at(18, 0), at(20, 0))}

	gaps := CoverageOf(chunks, true, &start).Gaps
	var tailed, newest, atTail []bool
	var edges [][2]*Pos
	for _, g := range gaps {
		tailed, newest, atTail = append(tailed, g.Tailed), append(newest, g.Newest()), append(atTail, g.Tail != nil)
		edges = append(edges, [2]*Pos{g.After, g.Before})
	}
	assert.Equal(t, []bool{false, false, true, true, true}, tailed)
	assert.Equal(t, []bool{false, true, false, false, false}, atTail, "the gap up to the start ends at it")
	assert.Equal(t, []bool{false, true, false, false, true}, newest, "the newest a fill may read, and the newest")
	cut := at(10, 1)
	assert.Equal(t, [2]*Pos{new(at(5, 0)), &cut}, edges[1], "the range up to the start")
	assert.Equal(t, [2]*Pos{&start, new(at(12, 0))}, edges[2], "the range past it")

	for _, g := range CoverageOf(chunks, true, nil).Gaps {
		assert.False(t, g.Tailed, "with no tailer")
		assert.Nil(t, g.Tail)
	}
}

// A tailer that has not committed yet leaves the range up to its start live, past the
// newest chunk or in a stream with none.
func TestTheNewestGapIsTheTailersPastItsStartAlone(t *testing.T) {
	t.Parallel()
	start := at(10, 0)
	for _, chunks := range [][]Chunk{{chunk(at(0, 0), at(5, 0))}, nil} {
		gaps := CoverageOf(chunks, true, &start).Gaps
		below, past := gaps[len(gaps)-2], gaps[len(gaps)-1]
		assert.True(t, below.Live(), "up to the start")
		assert.Equal(t, new(at(10, 1)), below.Before)
		assert.True(t, past.Tailed, "past the start")
		assert.Nil(t, past.Before)
	}

	newest := at(5, 0)
	gaps := CoverageOf([]Chunk{chunk(at(0, 0), newest)}, true, &newest).Gaps
	assert.True(t, gaps[1].Tailed, "a tailer starting at the newest line holds the rest")
}

// A Head bound that reads none of its moment sits at the moment's last ordinal, so
// a tailer starting there leaves every line of the moment below its start, and the
// range up to the start takes them in.
func TestATailerStartingAtAMomentsEndLeavesTheMomentBelow(t *testing.T) {
	t.Parallel()
	start := at(10, math.MaxInt)
	gaps := CoverageOf([]Chunk{chunk(at(0, 0), at(5, 0))}, true, &start).Gaps
	require.Len(t, gaps, 3)
	assert.Positive(t, gaps[1].Before.Compare(at(10, 7)), "a line of the start's moment is below the range's end")
	assert.Equal(t, Pos{second(10) + 1, 0}, *gaps[1].Before)
	assert.Equal(t, start, gaps[1].Before.Prev(), "the step back from the moment after lands at the start")
}
