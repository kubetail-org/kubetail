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

package logs

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// A first page's reader starts at the window's edge it reads from, every line of that
// moment included, and reads up to the far edge, every line of its moment included
// (G1).
func TestAFirstPagesReaderReadsItsWholeRange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		from       PageFrom
		start, far logstore.Pos
	}{
		{PageFromFirst, logstore.Pos{TS: at(3 * time.Second).UnixNano(), Ord: -1}, logstore.Pos{TS: at(5 * time.Second).UnixNano(), Ord: math.MaxInt}},
		{PageFromLast, logstore.Pos{TS: at(5 * time.Second).UnixNano(), Ord: math.MaxInt}, logstore.Pos{TS: at(3 * time.Second).UnixNano(), Ord: -1}},
	} {
		c, err := firstCursor(FetchRequest{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), PageFrom: tc.from}, at(time.Minute))
		require.NoError(t, err)

		assert.Equal(t, readerStart{at: tc.start}, c.startOf(webStream), tc.from)
		assert.Equal(t, &tc.far, c.far(), tc.from)
	}
}

// An open window's reader starts at its stream's oldest line, and has no far bound.
func TestAnOpenWindowsReaderHasNoFarBound(t *testing.T) {
	t.Parallel()
	c, err := firstCursor(FetchRequest{PageFrom: PageFromFirst}, at(time.Minute))
	require.NoError(t, err)

	assert.Equal(t, readerStart{at: logstore.Oldest}, c.startOf(webStream))
	assert.Nil(t, c.far())
}

// A first page whose reader read to the end of a closed window hands out no cursor
// (G19).
func TestAFirstPageReadToTheEndOfItsWindowHandsOutNoCursor(t *testing.T) {
	t.Parallel()
	c, err := firstCursor(FetchRequest{Until: timeAt(9 * time.Second), PageFrom: PageFromFirst}, at(time.Minute))
	require.NoError(t, err)
	results := []readerResult{{st: webStream, records: webLines(0, 9), stop: stop{kind: stopFar}}}

	assert.Equal(t, Page{}, c.nextCursors(results, webLines(0, 9), nil, false, at(time.Minute)))
}

// web2Stream is web-2's app as a page reads it.
var web2Stream = stream{
	key: logline.StreamKey{Namespace: "prod", PodName: "web-2", ContainerName: "app"},
	gen: generation{uid: "uid-web-2", instance: containerID("uid-web-2", "app", 0)},
}

// closed is a clock past the end of newerFrom's window, which is then not live.
var closed = at(time.Hour)

// passedAt is a line passed at second s, with sum s.
func passedAt(s int) logsync.PassedLine {
	return logsync.PassedLine{Pos: logstore.Pos{TS: at(time.Duration(s) * time.Second).UnixNano()}, Sum: uint32(s), HasSum: true}
}

// readerRead is how st's reader went: it stopped kind having kept the lines at
// seconds, the last of them the last it read.
func readerRead(st stream, kind stopKind, seconds ...int) readerResult {
	rr := readerResult{st: st, stop: stop{kind: kind}}
	for _, s := range seconds {
		rr.records = append(rr.records, line(st.key.PodName, st.key.ContainerName, time.Duration(s)*time.Second, fmt.Sprint(s)))
		rr.passed = append(rr.passed, passedAt(s))
	}
	if len(rr.passed) > 0 {
		rr.last = &rr.passed[len(rr.passed)-1]
	}
	return rr
}

// cutAfter is a page of results cut after rec.
func cutAfter(results []readerResult, rec logline.Record) *mergePlace {
	return new(mergePlaceOf(ranksOf(results), rec))
}

// thenRejected is rr having read on to a line at second s, which the test rejected.
func thenRejected(rr readerResult, s int) readerResult {
	rr.last = new(passedAt(s))
	return rr
}

// positionAt is st's position at its line at second s, with sum s.
func positionAt(st stream, s int) position {
	return position{Cursor: st.instanceCursor().At(passedAt(s).Pos), sum: uint32(s), hasSum: true}
}

// newerFrom is a newer cursor over a closed window, with positions.
func newerFrom(positions map[instanceKey]position) pageCursor {
	return pageCursor{window: resolvedWindow{Window: Window{Until: timeAt(time.Minute)}}, dir: logline.Newer, positions: positions}
}

// A reader with a position starts at its line and goes on from it, owing its hole.
// One with none starts where the first page started.
func TestAPositionedReaderGoesOnFromItsLine(t *testing.T) {
	t.Parallel()
	hole := &logline.Gap{}
	p := positionAt(webStream, 5)
	p.hole = hole
	c := newerFrom(map[instanceKey]position{keyOf(webStream): p})
	c.start = logline.Bound{At: logline.MomentAt(at(2 * time.Second)), Inclusive: true}

	line5 := passedAt(5)
	assert.Equal(t, readerStart{at: line5.Pos, from: &line5, hole: hole}, c.startOf(webStream))
	assert.Equal(t, readerStart{at: logline.StreamPos(c.start, web2Stream.instanceCursor(), logline.Newer)}, c.startOf(web2Stream))
}

// Going newer, each instance goes on from its own last line on the page (G18).
func TestEachInstanceGoesOnFromItsOwnLastLine(t *testing.T) {
	t.Parallel()
	c := newerFrom(nil)
	results := []readerResult{
		readerRead(webStream, stopEnd, 0, 5),
		readerRead(web2Stream, stopEnd, 3, 12),
	}
	page := []logline.Record{results[0].records[0], results[1].records[0]}

	next, ok := c.cursorAfter(results, page, cutAfter(results, page[1]), false, closed)
	require.True(t, ok)
	assert.Equal(t, map[instanceKey]position{
		keyOf(webStream):  positionAt(webStream, 0),
		keyOf(web2Stream): positionAt(web2Stream, 3),
	}, next.positions)
	assert.Equal(t, 0, next.moves)
}

// A line the grep rejects is passed, and moves its instance's position. A line past
// the page's cut is not passed (G12).
func TestALineTheGrepRejectsMovesItsInstance(t *testing.T) {
	t.Parallel()
	// web-1 kept 0, then read 5 and rejected it. web-2 kept 3 and 12, and the page
	// shows 0 and 3.
	results := []readerResult{
		thenRejected(readerRead(webStream, stopFull, 0), 5),
		readerRead(web2Stream, stopFull, 3, 12),
	}
	page := []logline.Record{results[0].records[0], results[1].records[0]}

	for _, tc := range []struct {
		name string
		cut  *mergePlace
		want int
	}{
		{"past the cut", cutAfter(results, page[1]), 0},
		{"within the cut", cutAfter(results, line("web-2", "app", 6*time.Second, "")), 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			next, ok := newerFrom(nil).cursorAfter(results, page, tc.cut, false, closed)
			require.True(t, ok)
			assert.Equal(t, positionAt(webStream, tc.want), next.positions[keyOf(webStream)])
			assert.Equal(t, positionAt(web2Stream, 3), next.positions[keyOf(web2Stream)])
		})
	}
}

// Two instances of one container share a timestamp. The merge gives the earlier
// instance's lines first, so the later one, with none of its lines on the page, has
// passed none, whatever their ordinals (G11, G18).
func TestAnInstanceWithNoLineOnThePagePassedNone(t *testing.T) {
	t.Parallel()
	// The later instance's id sorts first, so only the readers' order puts it second.
	restarted := webStream
	restarted.gen.instance = "containerd://a-restarted"
	// linesAt is st's reader having kept n lines at one timestamp.
	linesAt := func(st stream, n int) readerResult {
		rr := readerResult{st: st, stop: stop{kind: stopEnd}}
		for ord := range n {
			rec := nth(st.key.PodName, st.key.ContainerName, 0, ord, "")
			rec.ContainerID = st.gen.instance
			rr.records = append(rr.records, rec)
			rr.passed = append(rr.passed, logsync.PassedLine{Pos: logstore.Pos{TS: at(0).UnixNano(), Ord: ord}})
		}
		rr.last = &rr.passed[n-1]
		return rr
	}
	results := []readerResult{linesAt(webStream, 3), linesAt(restarted, 2)}
	page := results[0].records

	next, ok := newerFrom(nil).cursorAfter(results, page, cutAfter(results, page[2]), false, closed)
	require.True(t, ok)
	assert.Equal(t, map[instanceKey]position{
		keyOf(webStream): {Cursor: webStream.instanceCursor().At(results[0].passed[2].Pos)},
	}, next.positions)
}

// Two instances of one container share a timestamp. A line the test rejected lies
// before the cut or past it as the merge orders the two, by instance before ordinal
// (G11, G12).
func TestARejectedLineIsPlacedAgainstTheCutAsTheMergeOrders(t *testing.T) {
	t.Parallel()
	// The later instance's id sorts first, so only the readers' order puts it second.
	restarted := webStream
	restarted.gen.instance = "containerd://a-restarted"
	pos := func(ord int) logsync.PassedLine {
		return logsync.PassedLine{Pos: logstore.Pos{TS: at(0).UnixNano(), Ord: ord}}
	}
	// keptAt is st's reader having kept its line at ordinal ord, and read no further.
	keptAt := func(st stream, ord int) readerResult {
		rec := nth(st.key.PodName, st.key.ContainerName, 0, ord, "")
		rec.ContainerID = st.gen.instance
		return readerResult{st: st, records: []logline.Record{rec}, passed: []logsync.PassedLine{pos(ord)}, last: new(pos(ord)), stop: stop{kind: stopEnd}}
	}
	// rejectedAt is st's reader having kept nothing and rejected its line at ordinal ord.
	rejectedAt := func(st stream, ord int) readerResult {
		return readerResult{st: st, last: new(pos(ord)), stop: stop{kind: stopEnd}}
	}

	t.Run("the later instance's line is past the cut", func(t *testing.T) {
		t.Parallel()
		results := []readerResult{keptAt(webStream, 2), rejectedAt(restarted, 0)}
		page := results[0].records

		next, ok := newerFrom(nil).cursorAfter(results, page, cutAfter(results, page[0]), false, closed)
		require.True(t, ok)
		assert.NotContains(t, next.positions, keyOf(restarted))
	})
	t.Run("the earlier instance's line is within the cut", func(t *testing.T) {
		t.Parallel()
		results := []readerResult{rejectedAt(webStream, 3), keptAt(restarted, 0)}
		page := results[1].records

		next, ok := newerFrom(nil).cursorAfter(results, page, cutAfter(results, page[0]), false, closed)
		require.True(t, ok)
		assert.Equal(t, position{Cursor: webStream.instanceCursor().At(pos(3).Pos)}, next.positions[keyOf(webStream)])
	})
}

// An instance that passed no line keeps the position it came with. One the view no
// longer reads has none.
func TestAnInstanceThatPassedNothingKeepsItsPosition(t *testing.T) {
	t.Parallel()
	gone := stream{key: logline.StreamKey{Namespace: "prod", PodName: "web-3", ContainerName: "app"}, gen: generation{instance: "gone"}}
	c := newerFrom(map[instanceKey]position{
		keyOf(webStream): positionAt(webStream, 0),
		keyOf(gone):      positionAt(gone, 0),
	})
	results := []readerResult{
		readerRead(webStream, stopFar),
		readerRead(web2Stream, stopFull, 3, 4),
	}
	page := results[1].records[:1]

	next, ok := c.cursorAfter(results, page, cutAfter(results, page[0]), false, closed)
	require.True(t, ok)
	assert.Equal(t, map[instanceKey]position{
		keyOf(webStream):  positionAt(webStream, 0),
		keyOf(web2Stream): positionAt(web2Stream, 3),
	}, next.positions)
}

// A page read to the window's end hands on no Next. One whose reader has more does
// (G19).
func TestNextIsSetOnlyWhenALineLiesNewer(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[instanceKey]position{keyOf(webStream): positionAt(webStream, 0)})
	done := []readerResult{readerRead(webStream, stopFar, 5)}

	_, ok := c.cursorAfter(done, done[0].records, nil, false, closed)
	assert.False(t, ok)

	more := []readerResult{readerRead(webStream, stopFull, 5, 6)}
	next, ok := c.cursorAfter(more, more[0].records[:1], cutAfter(more, more[0].records[0]), false, closed)
	require.True(t, ok)
	assert.Equal(t, positionAt(webStream, 5), next.positions[keyOf(webStream)])
}

// A continuation read newer hands out a Prev: read older, each instance from strictly
// before the first line its reader read, and one whose reader read none from the
// window's end (G19).
func TestAContinuationHandsOutAPrev(t *testing.T) {
	t.Parallel()
	first := readerRead(webStream, stopFull, 5, 6)
	first.first = new(passedAt(4))
	results := []readerResult{first, readerRead(web2Stream, stopFar)}
	c := newerFrom(map[instanceKey]position{keyOf(webStream): positionAt(webStream, 3), keyOf(web2Stream): positionAt(web2Stream, 2)})
	// A cursor decodes only with its clock.
	c.window.resolvedAt = closed

	page := c.nextCursors(results, results[0].records[:1], cutAfter(results, results[0].records[0]), false, closed)
	require.NotNil(t, page.Prev)
	require.NotNil(t, page.Next)
	prev, err := decodeCursor(*page.Prev)
	require.NoError(t, err)
	assert.Equal(t, logline.Older, prev.dir)
	assert.Equal(t, c.window.end(), prev.start)
	assert.Equal(t, map[instanceKey]position{keyOf(webStream): positionAt(webStream, 4)}, prev.positions)
}

// A first page read newer starts at the window's start, so it hands out no Prev (G19).
func TestAFirstPageReadNewerHasNoPrev(t *testing.T) {
	t.Parallel()
	results := []readerResult{readerRead(webStream, stopFull, 5, 6)}

	page := newerFrom(nil).nextCursors(results, results[0].records[:1], cutAfter(results, results[0].records[0]), false, closed)
	assert.Nil(t, page.Prev)
	assert.NotNil(t, page.Next)
}

// A page the view moved under hands on a cursor at the window's end. Where it passed
// no line, the cursor counts the page, so it is never the one the page was given
// (G19).
func TestAPageTheViewMovedUnderHandsOnANewCursor(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[instanceKey]position{keyOf(webStream): positionAt(webStream, 5)})
	c.moves = 2
	still := []readerResult{readerRead(webStream, stopFar)}

	next, ok := c.cursorAfter(still, nil, nil, true, closed)
	require.True(t, ok)
	assert.Equal(t, c.positions, next.positions)
	assert.Equal(t, 3, next.moves)

	moved := []readerResult{readerRead(webStream, stopFar, 6)}
	next, ok = c.cursorAfter(moved, moved[0].records, nil, true, closed)
	require.True(t, ok)
	assert.Equal(t, positionAt(webStream, 6), next.positions[keyOf(webStream)])
	assert.Equal(t, 0, next.moves)
}

// The count of pages that passed no line wraps at maxMoves, so it stays one a cursor
// holds and still differs from the count the page was given (G19).
func TestACountOfMovesWraps(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[instanceKey]position{keyOf(webStream): positionAt(webStream, 5)})
	c.moves = maxMoves - 1

	next, ok := c.cursorAfter([]readerResult{readerRead(webStream, stopFar)}, nil, nil, true, closed)
	require.True(t, ok)
	assert.Equal(t, 0, next.moves)
}

// A reader that spent the page's budget goes on from its stop's edge, a line the grep
// rejected included, and the page hands on a Next though its window is read (G18).
func TestAReaderCutByTheBudgetGoesOnFromItsEdge(t *testing.T) {
	t.Parallel()
	results := []readerResult{cutAt(thenRejected(readerRead(webStream, stopCut, 0), 2)), readerRead(web2Stream, stopFar, 1, 3)}
	pq := &pageQuery{req: FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap}, cursor: newerFrom(nil), readerResults: results}

	records, cut, _ := pq.cut()
	assert.Equal(t, []int{0, 1}, secondsOf(records))
	next, ok := pq.cursor.cursorAfter(results, records, cut, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[instanceKey]position{
		keyOf(webStream):  positionAt(webStream, 2),
		keyOf(web2Stream): positionAt(web2Stream, 1),
	}, next.positions)
}
