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
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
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

	assert.Equal(t, Page{}, c.nextCursors(results, webLines(0, 9), nil, false, false, c.excluded, at(time.Minute)))
}

// liveFrom is a cursor over an open window, which is live, going dir with positions.
func liveFrom(dir logline.Direction, positions map[InstanceKey]position) pageCursor {
	c := newerFrom(positions)
	c.window.Until, c.window.resolvedAt = nil, at(time.Minute)
	c.dir, c.start = dir, c.window.edgeBehind(dir)
	return c
}

// decoded is the page cursor token holds.
func decoded(t *testing.T, token *string) pageCursor {
	t.Helper()
	require.NotNil(t, token)
	c, err := decodeCursor(*token)
	require.NoError(t, err)
	return c
}

// A page going newer that reads to a live window's end sets Follow in place of Next.
// Each instance goes on from its own last line, and a poll that passed no line hands
// back the cursor it was given (G5, G12, G19).
func TestALiveWindowsEndSetsFollow(t *testing.T) {
	t.Parallel()
	c := liveFrom(logline.Newer, nil)
	results := []readerResult{readerRead(webStream, stopEnd, 0, 5), readerRead(web2Stream, stopEnd, 12)}
	records := []logline.Record{results[0].records[0], results[0].records[1], results[1].records[0]}

	page := c.nextCursors(results, records, nil, true, false, c.excluded, closed)

	assert.Nil(t, page.Next)
	assert.Nil(t, page.Prev)
	follow := decoded(t, page.Follow)
	assert.True(t, follow.follow)
	assert.Equal(t, map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5), keyOf(web2Stream): positionAt(web2Stream, 12)}, follow.positions)

	quiet := []readerResult{readerRead(webStream, stopEnd), readerRead(web2Stream, stopEnd)}
	again := follow.nextCursors(quiet, nil, nil, false, false, follow.excluded, closed)
	assert.Equal(t, page.Follow, again.Follow, "a poll with nothing new")
	assert.Nil(t, again.Next)
}

// A reader that stops Live at a follow's commit has reached the window's end: the
// page sets Follow (step 12, case 7).
func TestAPageWhoseReaderStopsLiveSetsFollow(t *testing.T) {
	t.Parallel()
	c := liveFrom(logline.Newer, nil)
	results := []readerResult{readerRead(webStream, stopLive, 0, 5), readerRead(web2Stream, stopEnd, 12)}
	records := []logline.Record{results[0].records[0], results[0].records[1], results[1].records[0]}

	page := c.nextCursors(results, records, nil, true, false, c.excluded, closed)

	assert.Nil(t, page.Next)
	follow := decoded(t, page.Follow)
	assert.Equal(t, positionAt(webStream, 5), follow.positions[keyOf(webStream)])
}

// A page at a live window's end that the view moved under, or that a cut ends short of
// it, hands on Next: there is more to read (G19).
func TestALiveWindowsPageWithMoreSetsNext(t *testing.T) {
	t.Parallel()
	c := liveFrom(logline.Newer, nil)
	results := []readerResult{readerRead(webStream, stopEnd, 0, 5)}

	moved := c.nextCursors(results, results[0].records, nil, true, true, c.excluded, closed)
	assert.NotNil(t, moved.Next)
	assert.Nil(t, moved.Follow)

	cut := c.nextCursors(results, results[0].records[:1], cutAfter(results, results[0].records[0]), true, false, c.excluded, closed)
	assert.NotNil(t, cut.Next)
	assert.Nil(t, cut.Follow)
	assert.False(t, decoded(t, cut.Next).follow, "the pages have not reached the end")
}

// A live window's newest page read older sets Follow in place of Next: each instance
// reads on past the newest line the page read of it, or past the line the caller holds
// (Seen), and one the page read no line of from the window's start (G5, G33).
func TestALiveWindowsNewestPageReadOlderSetsFollow(t *testing.T) {
	t.Parallel()
	seen := positionAt(web2Stream, 12)
	seen.sum, seen.hasSum = 0, false
	c := liveFrom(logline.Older, map[InstanceKey]position{keyOf(web2Stream): seen})
	webRead := readerRead(webStream, stopFull, 5, 0)
	webRead.first = &webRead.passed[0]
	web2Read := readerRead(web2Stream, stopEnd, 3)
	web2Read.first = &web2Read.passed[0]
	silent := stream{key: logline.StreamKey{Namespace: "prod", PodName: "web-3", ContainerName: "app"}, gen: generation{uid: "uid-web-3", instance: containerID("uid-web-3", "app", 0)}}
	results := []readerResult{webRead, web2Read, readerRead(silent, stopEnd)}

	page := c.nextCursors(results, webRead.records[:1], cutAfter(results, webRead.records[0]), true, false, c.excluded, closed)

	assert.Nil(t, page.Next)
	assert.NotNil(t, page.Prev)
	follow := decoded(t, page.Follow)
	assert.Equal(t, logline.Newer, follow.dir)
	assert.True(t, follow.follow)
	assert.Equal(t, map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5), keyOf(web2Stream): seen}, follow.positions)
}

// The Follow of a newest page read older that read its counted After behind owes what
// the After still owes, or holds the edge the page found of it (G3, G5).
func TestANewestPagesFollowOwesItsCountedAfter(t *testing.T) {
	t.Parallel()
	c := liveFrom(logline.Older, nil)
	c.window.Until, c.window.After = timeAt(2*time.Minute), Padding{Lines: 3}
	c.start, c.fromLast = c.window.edgeBehind(logline.Older), true
	results := []readerResult{readerRead(webStream, stopFar, 5)}
	results[0].first = &results[0].passed[0]

	now := at(time.Minute)
	short := c
	short.passedAfter = 1
	owing := decoded(t, short.nextCursors(results, results[0].records, nil, true, false, c.excluded, now).Follow)
	assert.Equal(t, 2, owing.owedIn(logline.Newer))
	assert.Nil(t, owing.padEdge)

	full := c
	full.passedAfter, full.padEdge = 3, &paddingEdge{after: true}
	found := decoded(t, full.nextCursors(results, results[0].records, nil, true, false, c.excluded, now).Follow)
	assert.Equal(t, 0, found.owedIn(logline.Newer))
	assert.Equal(t, full.padEdge, found.padEdge, "the window is live till its Until")
}

// A counted After the newest page read older finds short still owes the rest on the
// way back: paged older through Prev and newer again, the pages show the one line it
// found and poll for the two it owes (G3, G5).
func TestACountedAfterFoundShortIsOwedBackThroughPrev(t *testing.T) {
	t.Parallel()
	c := liveFrom(logline.Older, nil)
	now := at(10 * time.Second)
	c.window.Until, c.window.After, c.window.resolvedAt = timeAt(4*time.Second), Padding{Lines: 3}, now
	c.start, c.fromLast = c.window.edgeBehind(logline.Older), true
	// The first page found one line of the After, which it stands behind.
	c.passedAfter = 1
	newest := []readerResult{readerRead(webStream, stopFull, 5, 3, 2)}
	newest[0].first = &newest[0].passed[0]
	shown := newest[0].records[:2]

	page := c.nextCursors(newest, shown, cutAfter(newest, shown[1]), true, false, c.excluded, now)
	assert.Equal(t, 2, decoded(t, page.Follow).owedIn(logline.Newer))
	prev := decoded(t, page.Prev)
	assert.Equal(t, 3, prev.owedIn(logline.Newer), "the page left the After, which owes its count from the range")

	older := []readerResult{readerRead(webStream, stopEnd, 2)}
	older[0].first = &older[0].passed[0]
	next := decoded(t, prev.nextCursors(older, older[0].records, nil, false, false, prev.excluded, now).Next)
	assert.Equal(t, 3, next.owedIn(logline.Newer))

	newer := []readerResult{readerRead(webStream, stopFar, 2, 3, 5)}
	newer[0].first = &newer[0].passed[0]
	last := next.nextCursors(newer, newer[0].records, nil, false, false, next.excluded, now)
	assert.Nil(t, last.Next)
	assert.Equal(t, 2, decoded(t, last.Follow).owedIn(logline.Newer), "the window stays live for the two lines it owes")
}

// An instance leaves the counted padding behind once the page shows every line its
// reader found there: its position inside the padding is dropped, and it reads on from
// the range's bound. One with a padding line the page left out keeps its position, so
// a late line among the padding's ends it no sooner (G3, G12).
func TestAnInstanceLeavesTheCountedPaddingBehindOnceItsLinesAreShown(t *testing.T) {
	t.Parallel()
	c := liveFrom(logline.Newer, map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 1), keyOf(web2Stream): positionAt(web2Stream, 2)})
	c.window.Since, c.window.Before = timeAt(10*time.Second), Padding{Lines: 3}
	c.start, c.padEdge = c.window.edgeBehind(logline.Newer), &paddingEdge{}
	// web-1 has read to its end, inside the Before. web-2 has two lines of it left.
	results := []readerResult{readerRead(webStream, stopEnd, 7), readerRead(web2Stream, stopFull, 8, 9)}
	page := []logline.Record{results[0].records[0], results[1].records[0]}

	next, ok, _ := c.cursorAhead(results, page, cutAfter(results, page[1]), false, false, closed)

	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{keyOf(web2Stream): positionAt(web2Stream, 8)}, next.positions)

	// A reader that read past the padding has left it too, whatever cut the page.
	results = []readerResult{readerRead(webStream, stopFull, 7, 12), readerRead(web2Stream, stopFull, 8, 9)}
	next, ok, _ = c.cursorAhead(results, page, cutAfter(results, page[1]), false, false, closed)
	require.True(t, ok)
	assert.NotContains(t, next.positions, keyOf(webStream))

	// With no counted Before behind it, an instance keeps its position.
	c.window.Before, c.padEdge = Padding{}, nil
	next, ok, _ = c.cursorAhead(results, page, cutAfter(results, page[1]), false, false, closed)
	require.True(t, ok)
	assert.Equal(t, positionAt(webStream, 7), next.positions[keyOf(webStream)])
}

// A page that reads away from a counted padding with no edge has passed the lines it
// shows of it less (G3).
func TestAPageReadingAwayFromACountedPaddingHasPassedLessOfIt(t *testing.T) {
	t.Parallel()
	c := liveFrom(logline.Newer, map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 1)})
	c.window.Since, c.window.Before = timeAt(10*time.Second), Padding{Lines: 3}
	c.start, c.passedBefore = c.window.edgeBehind(logline.Newer), 3
	results := []readerResult{readerRead(webStream, stopFull, 7, 8, 12)}

	for shown, want := range map[int]int{1: 2, 2: 1, 3: 1} {
		records := results[0].records[:shown]
		next, ok, _ := c.cursorAhead(results, records, cutAfter(results, records[shown-1]), false, false, closed)
		require.True(t, ok)
		assert.Equal(t, want, next.passedBefore, "showing %d lines", shown)
	}
}

// A cursor that reached a live window's end reads a counted After that owes lines past
// the first page's clock: polls fill it (G5).
func TestAPollReadsACountedAfterPastTheClock(t *testing.T) {
	t.Parallel()
	c := liveFrom(logline.Newer, nil)
	c.window.Until, c.window.After, c.passedAfter = timeAt(4*time.Second), Padding{Lines: 2}, 1
	require.NotNil(t, c.far())

	c.follow = true
	assert.Nil(t, c.far())
	c.passedAfter = 2
	assert.Equal(t, new(logline.StreamPos(momentBound(at(4*time.Second)), logline.Cursor{}, logline.Older)), c.far(), "a filled count ends at Until")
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
func newerFrom(positions map[InstanceKey]position) pageCursor {
	return pageCursor{window: resolvedWindow{Window: Window{Until: timeAt(time.Minute)}}, dir: logline.Newer, positions: positions}
}

// A reader with a position starts at its line and goes on from it, owing its hole.
// One with none starts where the first page started.
func TestAPositionedReaderGoesOnFromItsLine(t *testing.T) {
	t.Parallel()
	hole := &logline.Gap{}
	p := positionAt(webStream, 5)
	p.hole = hole
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): p})
	c.start = logline.Bound{At: logline.MomentAt(at(2 * time.Second)), Inclusive: true}

	line5 := passedAt(5)
	assert.Equal(t, readerStart{at: line5.Pos, from: &line5, hole: hole}, c.startOf(webStream))
	assert.Equal(t, readerStart{at: logline.StreamPos(c.start, web2Stream.instanceCursor(), logline.Newer)}, c.startOf(web2Stream))
}

// A reader going newer looks back from where it starts, the line it goes on from
// included, so a line a page gave stops the look. From a Seen line, which the caller
// holds with its hole, it looks for none (G21).
func TestAReaderGoingNewerLooksBackFromItsStart(t *testing.T) {
	t.Parallel()
	line5 := passedAt(5)
	cut := posAt(5 * time.Second)
	for _, tc := range []struct {
		name  string
		start readerStart
		want  *logstore.Pos
	}{
		{"with no position", readerStart{at: beforeLine(5)}, new(beforeLine(5))},
		{"from a cut", readerStart{at: cut}, new(cut)},
		{"from a line a page passed", readerStart{at: line5.Pos, from: &line5}, new(line5.Pos.Next())},
		{"from a Seen line", readerStart{at: line5.Pos, from: &logsync.PassedLine{Pos: line5.Pos}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.start.lookFrom())
		})
	}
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

	next, ok, _ := c.cursorAhead(results, page, cutAfter(results, page[1]), false, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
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
			next, ok, _ := newerFrom(nil).cursorAhead(results, page, tc.cut, false, false, closed)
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

	next, ok, _ := newerFrom(nil).cursorAhead(results, page, cutAfter(results, page[2]), false, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream): {Cursor: webStream.instanceCursor().At(results[0].passed[2].Pos)},
	}, next.positions)
}

// tiedAt is a line passed at ordinal ord of the moment every instance's tied lines share.
func tiedAt(ord int) logsync.PassedLine {
	return logsync.PassedLine{Pos: logstore.Pos{TS: at(0).UnixNano(), Ord: ord}}
}

// keptAt is st's reader having kept its tied line at ordinal ord, and read no further.
func keptAt(st stream, ord int) readerResult {
	rec := nth(st.key.PodName, st.key.ContainerName, 0, ord, "")
	rec.ContainerID = st.gen.instance
	return readerResult{st: st, records: []logline.Record{rec}, passed: []logsync.PassedLine{tiedAt(ord)}, last: new(tiedAt(ord)), stop: stop{kind: stopEnd}}
}

// rejectedAt is st's reader having kept nothing and rejected its tied line at ordinal
// ord.
func rejectedAt(st stream, ord int) readerResult {
	return readerResult{st: st, last: new(tiedAt(ord)), stop: stop{kind: stopEnd}}
}

// Two instances of one container share a timestamp. A line the test rejected lies
// before the cut or past it as the merge orders the two, by instance before ordinal
// (G11, G12).
func TestARejectedLineIsPlacedAgainstTheCutAsTheMergeOrders(t *testing.T) {
	t.Parallel()
	// The later instance's id sorts first, so only the readers' order puts it second.
	restarted := webStream
	restarted.gen.instance = "containerd://a-restarted"

	t.Run("the later instance's line is past the cut", func(t *testing.T) {
		t.Parallel()
		results := []readerResult{keptAt(webStream, 2), rejectedAt(restarted, 0)}
		page := results[0].records

		next, ok, _ := newerFrom(nil).cursorAhead(results, page, cutAfter(results, page[0]), false, false, closed)
		require.True(t, ok)
		assert.NotContains(t, next.positions, keyOf(restarted))
	})
	t.Run("the earlier instance's line is within the cut", func(t *testing.T) {
		t.Parallel()
		results := []readerResult{rejectedAt(webStream, 3), keptAt(restarted, 0)}
		page := results[1].records

		next, ok, _ := newerFrom(nil).cursorAhead(results, page, cutAfter(results, page[0]), false, false, closed)
		require.True(t, ok)
		assert.Equal(t, position{Cursor: webStream.instanceCursor().At(tiedAt(3).Pos)}, next.positions[keyOf(webStream)])
	})
}

// An instance that passed no line keeps the position it came with. One the view no
// longer reads has none.
func TestAnInstanceThatPassedNothingKeepsItsPosition(t *testing.T) {
	t.Parallel()
	gone := stream{key: logline.StreamKey{Namespace: "prod", PodName: "web-3", ContainerName: "app"}, gen: generation{instance: "gone"}}
	c := newerFrom(map[InstanceKey]position{
		keyOf(webStream): positionAt(webStream, 0),
		keyOf(gone):      positionAt(gone, 0),
	})
	results := []readerResult{
		readerRead(webStream, stopFar),
		readerRead(web2Stream, stopFull, 3, 4),
	}
	page := results[1].records[:1]

	next, ok, _ := c.cursorAhead(results, page, cutAfter(results, page[0]), false, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  positionAt(webStream, 0),
		keyOf(web2Stream): positionAt(web2Stream, 3),
	}, next.positions)
}

// A page read to the window's end hands on no Next. One whose reader has more does
// (G19).
func TestNextIsSetOnlyWhenALineLiesNewer(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 0)})
	done := []readerResult{readerRead(webStream, stopFar, 5)}

	_, ok, _ := c.cursorAhead(done, done[0].records, nil, false, false, closed)
	assert.False(t, ok)

	more := []readerResult{readerRead(webStream, stopFull, 5, 6)}
	next, ok, _ := c.cursorAhead(more, more[0].records[:1], cutAfter(more, more[0].records[0]), false, false, closed)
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
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 3), keyOf(web2Stream): positionAt(web2Stream, 2)})
	// A cursor decodes only with its clock.
	c.window.resolvedAt = closed

	page := c.nextCursors(results, results[0].records[:1], cutAfter(results, results[0].records[0]), false, false, c.excluded, closed)
	require.NotNil(t, page.Prev)
	require.NotNil(t, page.Next)
	prev, err := decodeCursor(*page.Prev)
	require.NoError(t, err)
	assert.Equal(t, logline.Older, prev.dir)
	assert.Equal(t, c.window.end(), prev.start)
	assert.Equal(t, map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 4)}, prev.positions)
}

// Every cursor a page hands out carries the exclusions it is handed, its Prev and its
// Next alike: those of the instances still in the view, not every one the page held.
// (G31)
func TestEveryCursorAPageHandsOutCarriesItsExclusions(t *testing.T) {
	t.Parallel()
	first := readerRead(web2Stream, stopFull, 5, 6)
	first.first = new(passedAt(4))
	results := []readerResult{first}
	c := newerFrom(map[InstanceKey]position{keyOf(web2Stream): positionAt(web2Stream, 3)})
	c.window.resolvedAt = closed
	gone := webStream
	gone.gen.instance = containerID("uid-web-1", "app", 1)
	handedOn := []Exclusion{exclusionOf(webStream)}
	c.excluded = mergeExclusions(handedOn, []Exclusion{exclusionOf(gone)})

	page := c.nextCursors(results, results[0].records[:1], cutAfter(results, results[0].records[0]), false, false, handedOn, closed)
	for name, s := range map[string]*string{"prev": page.Prev, "next": page.Next} {
		require.NotNil(t, s, name)
		got, err := decodeCursor(*s)
		require.NoError(t, err)
		assert.Equal(t, handedOn, got.excluded, name)
	}
}

// A first page read newer starts at the window's start, so it hands out no Prev (G19).
func TestAFirstPageReadNewerHasNoPrev(t *testing.T) {
	t.Parallel()
	results := []readerResult{readerRead(webStream, stopFull, 5, 6)}

	page := newerFrom(nil).nextCursors(results, results[0].records[:1], cutAfter(results, results[0].records[0]), false, false, nil, closed)
	assert.Nil(t, page.Prev)
	assert.NotNil(t, page.Next)
}

// A page the view moved under hands on a cursor at the window's end. Where it passed
// no line, the cursor counts the page, so it is never the one the page was given
// (G19).
func TestAPageTheViewMovedUnderHandsOnANewCursor(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5)})
	c.moves = 2
	still := []readerResult{readerRead(webStream, stopFar)}

	next, ok, _ := c.cursorAhead(still, nil, nil, false, true, closed)
	require.True(t, ok)
	assert.Equal(t, c.positions, next.positions)
	assert.Equal(t, 3, next.moves)

	moved := []readerResult{readerRead(webStream, stopFar, 6)}
	next, ok, _ = c.cursorAhead(moved, moved[0].records, nil, false, true, closed)
	require.True(t, ok)
	assert.Equal(t, positionAt(webStream, 6), next.positions[keyOf(webStream)])
	assert.Equal(t, 0, next.moves)
}

// A page that ends its window at its counted After while another reader was cut past
// the window's end has no cut. The view moved under it, so it hands on a cursor at the
// window's end, and each instance goes on from its last line on the page (G3, G19).
func TestAPageThatEndsItsWindowAtItsCountPlacesAReaderCutPastIt(t *testing.T) {
	t.Parallel()
	c := pageCursor{
		window: resolvedWindow{Window: Window{Until: timeAt(4 * time.Second), After: Padding{Lines: 1}}, resolvedAt: closed},
		dir:    logline.Newer,
	}
	results := []readerResult{readerRead(webStream, stopFar, 3, 5), cutPast(readerRead(web2Stream, stopCut, 3), 9)}
	pq := &pageQuery{req: FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap}, cursor: c, readerResults: results}

	records, cut, _ := pq.cut()
	assert.Equal(t, []int{3, 3, 5}, secondsOf(records))
	require.Nil(t, cut, "the page ends the window")
	next, ok, _ := c.cursorAhead(results, records, cut, false, true, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  positionAt(webStream, 5),
		keyOf(web2Stream): positionAt(web2Stream, 3),
	}, next.positions)
	assert.Zero(t, next.owedIn(logline.Newer))
}

// The count of pages that passed no line wraps at maxMoves, so it stays one a cursor
// holds and still differs from the count the page was given (G19).
func TestACountOfMovesWraps(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5)})
	c.moves = maxMoves - 1

	next, ok, _ := c.cursorAhead([]readerResult{readerRead(webStream, stopFar)}, nil, nil, false, true, closed)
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
	next, ok, _ := pq.cursor.cursorAhead(results, records, cut, false, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  positionAt(webStream, 2),
		keyOf(web2Stream): positionAt(web2Stream, 1),
	}, next.positions)
}

// olderFrom is an older cursor over a closed window, with positions.
func olderFrom(positions map[InstanceKey]position) pageCursor {
	c := newerFrom(positions)
	c.dir, c.start = logline.Older, c.window.end()
	return c
}

// A reader read older with a position starts at its line and goes on from it. One with
// none starts at the window's end (G18).
func TestAReaderReadOlderGoesOnFromItsLine(t *testing.T) {
	t.Parallel()
	c := olderFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5)})

	line5 := passedAt(5)
	assert.Equal(t, readerStart{at: line5.Pos, from: &line5}, c.startOf(webStream))
	assert.Equal(t, readerStart{at: logline.StreamPos(c.window.end(), web2Stream.instanceCursor(), logline.Older)}, c.startOf(web2Stream))
}

// podStream is pod's app as a page reads it.
func podStream(pod string) stream {
	return stream{
		key: logline.StreamKey{Namespace: "prod", PodName: pod, ContainerName: "app"},
		gen: generation{uid: "uid-" + pod, instance: containerID("uid-"+pod, "app", 0)},
	}
}

// Going older, each instance goes on from the page's cut: from its own oldest line on
// the page, or from the cut itself where its reader read past it. One that read no
// line, or came with a position past the cut, keeps that position (G18, G33).
func TestGoingOlderEachInstanceGoesOnFromTheCut(t *testing.T) {
	t.Parallel()
	gone, web3, web4 := podStream("gone"), podStream("web-3"), podStream("web-4")
	c := olderFrom(map[InstanceKey]position{
		keyOf(web2Stream): positionAt(web2Stream, 20),
		keyOf(web3):       positionAt(web3, 20),
		keyOf(web4):       positionAt(web4, 2),
		keyOf(gone):       positionAt(gone, 20),
	})
	results := []readerResult{
		readerRead(webStream, stopFull, 9, 5, 0),
		readerRead(web2Stream, stopFull, 3),
		readerRead(web3, stopFar),
		readerRead(web4, stopFull, 1),
	}
	page := results[0].records[:2]

	prev, ok, _ := c.cursorAhead(results, page, cutAfter(results, page[1]), false, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  positionAt(webStream, 5),
		keyOf(web2Stream): {Cursor: web2Stream.instanceCursor().At(logstore.Pos{TS: passedAt(5).Pos.TS, Ord: 0}), atCut: true},
		keyOf(web3):       positionAt(web3, 20),
		keyOf(web4):       positionAt(web4, 2),
	}, prev.positions)
	assert.Equal(t, 0, prev.moves)
}

// cutPast is rr stopped Cut at second s, past its last line: the start of an empty
// window its read proved, where a backward read cut at a limit leaves it.
func cutPast(rr readerResult, s int) readerResult {
	rr.stop = stop{kind: stopCut, edge: new(passedAt(s).Pos)}
	return rr
}

// Going older, a reader cut at 10:00:05, below its last line, cuts the page there and
// goes on from that edge, not from its last line: the next page starts below the
// stretch its read proved empty. Another instance goes on from the cut (G19, G24).
func TestGoingOlderAReaderCutPastItsLastLineGoesOnFromItsEdge(t *testing.T) {
	t.Parallel()
	results := []readerResult{readerRead(webStream, stopFull, 7, 6, 3), cutPast(readerRead(web2Stream, stopCut, 9, 8), 5)}
	pq := &pageQuery{req: FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap}, cursor: olderFrom(nil), readerResults: results}

	records, cut, _ := pq.cut()
	assert.Equal(t, []int{9, 8, 7, 6}, secondsOf(records))
	assert.Equal(t, &mergePlace{rank: 1, pos: passedAt(5).Pos}, cut)
	prev, ok, _ := pq.cursor.cursorAhead(results, records, cut, false, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  {Cursor: webStream.instanceCursor().At(logstore.Pos{TS: passedAt(5).Pos.TS, Ord: math.MaxInt}), atCut: true},
		keyOf(web2Stream): {Cursor: web2Stream.instanceCursor().At(passedAt(5).Pos), atCut: true},
	}, prev.positions)
}

// Going older, a reader cut past its last line whose edge lies past the page's cut,
// which another reader set nearer, goes on from that cut, as one that read past it
// through lines the grep rejected: its read proved the stretch across the cut empty,
// and the page never passes its edge (G11, G18).
func TestGoingOlderAReaderCutPastAnotherReadersCutGoesOnFromThatCut(t *testing.T) {
	t.Parallel()
	results := []readerResult{cutAt(readerRead(webStream, stopCut, 9, 6)), cutPast(readerRead(web2Stream, stopCut, 7), 5)}
	pq := &pageQuery{req: FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap}, cursor: olderFrom(nil), readerResults: results}

	records, cut, _ := pq.cut()
	assert.Equal(t, []int{9, 7, 6}, secondsOf(records))
	prev, ok, _ := pq.cursor.cursorAhead(results, records, cut, false, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  positionAt(webStream, 6),
		keyOf(web2Stream): {Cursor: web2Stream.instanceCursor().At(passedAt(6).Pos), atCut: true},
	}, prev.positions)
}

// A reader read older from a cut starts at no line: the cut names none of its
// instance's lines.
func TestAReaderReadOlderFromACutStartsAtNoLine(t *testing.T) {
	t.Parallel()
	at := logstore.Pos{TS: passedAt(5).Pos.TS, Ord: math.MaxInt}
	c := olderFrom(map[InstanceKey]position{keyOf(webStream): {Cursor: webStream.instanceCursor().At(at), atCut: true}})

	assert.Equal(t, readerStart{at: at}, c.startOf(webStream))
}

// Two instances of one container share a timestamp. Going older the merge gives the
// later instance's lines first, so a line the test rejected lies before the cut or
// past it as the merge orders the two, by instance before ordinal (G11, G18).
func TestGoingOlderARejectedLineIsPlacedAgainstTheCutAsTheMergeOrders(t *testing.T) {
	t.Parallel()
	// The later instance's id sorts first, so only the readers' order puts it second.
	restarted := webStream
	restarted.gen.instance = "containerd://a-restarted"

	t.Run("the earlier instance's line is past the cut", func(t *testing.T) {
		t.Parallel()
		results := []readerResult{rejectedAt(webStream, 3), keptAt(restarted, 0)}
		page := results[1].records

		prev, ok, _ := olderFrom(nil).cursorAhead(results, page, cutAfter(results, page[0]), false, false, closed)
		require.True(t, ok)
		// It goes on from the cut, every line of the timestamp still to read.
		assert.Equal(t, position{Cursor: webStream.instanceCursor().At(logstore.Pos{TS: at(0).UnixNano(), Ord: math.MaxInt}), atCut: true}, prev.positions[keyOf(webStream)])
	})
	t.Run("the later instance's line is within the cut", func(t *testing.T) {
		t.Parallel()
		results := []readerResult{keptAt(webStream, 2), rejectedAt(restarted, 0)}
		page := results[0].records

		prev, ok, _ := olderFrom(nil).cursorAhead(results, page, cutAfter(results, page[0]), false, false, closed)
		require.True(t, ok)
		assert.Equal(t, position{Cursor: restarted.instanceCursor().At(tiedAt(0).Pos)}, prev.positions[keyOf(restarted)])
	})
}

// A first page read older starts at the window's end, so it hands out no Next. It
// hands out a Prev until its readers reach the window's start (G19).
func TestAFirstPageReadOlderHandsOutAPrevUntilItReadsToTheStart(t *testing.T) {
	t.Parallel()
	c := olderFrom(nil)
	c.window.resolvedAt = closed

	more := []readerResult{readerRead(webStream, stopFull, 9, 8)}
	page := c.nextCursors(more, more[0].records[:1], cutAfter(more, more[0].records[0]), false, false, c.excluded, closed)
	assert.NotNil(t, page.Prev)
	assert.Nil(t, page.Next)

	done := []readerResult{readerRead(webStream, stopFar, 9, 8)}
	assert.Equal(t, Page{}, c.nextCursors(done, done[0].records, nil, false, false, c.excluded, closed))
}

// A continuation read older hands out a Next: read newer, each instance from strictly
// past the first line its reader read, and one whose reader read none from the
// window's start (G19).
func TestAContinuationReadOlderHandsOutANext(t *testing.T) {
	t.Parallel()
	first := readerRead(webStream, stopFull, 5, 4)
	first.first = new(passedAt(6))
	results := []readerResult{first, readerRead(web2Stream, stopFar)}
	c := olderFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 7), keyOf(web2Stream): positionAt(web2Stream, 8)})
	c.window.resolvedAt = closed

	page := c.nextCursors(results, results[0].records[:1], cutAfter(results, results[0].records[0]), false, false, c.excluded, closed)
	require.NotNil(t, page.Prev)
	require.NotNil(t, page.Next)
	next, err := decodeCursor(*page.Next)
	require.NoError(t, err)
	assert.Equal(t, logline.Newer, next.dir)
	assert.Equal(t, c.window.start(), next.start)
	assert.Equal(t, map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 6)}, next.positions)
}

// failedAt is rr stopped Failed at an edge past its last line, as a read that failed
// after a stretch it proved empty.
func failedAt(rr readerResult, s int) readerResult {
	rr.stop = stop{kind: stopFailed, edge: new(passedAt(s).Pos), cause: errors.New("the node sent nothing")}
	return rr
}

// An instance the cursor excludes gets no position either way, though its reader read
// lines and came with one: it is read no more (G29).
func TestAnExcludedInstanceGetsNoPosition(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 0), keyOf(web2Stream): positionAt(web2Stream, 1)})
	c.excluded = []Exclusion{exclusionOf(webStream)}
	results := []readerResult{failedAt(readerRead(webStream, stopFailed, 5), 7), readerRead(web2Stream, stopFull, 3, 12)}
	results[0].first, results[1].first = new(passedAt(5)), new(passedAt(3))
	page := []logline.Record{results[1].records[0], results[0].records[0]}

	next, ok, _ := c.cursorAhead(results, page, cutAfter(results, page[1]), false, false, closed)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{keyOf(web2Stream): positionAt(web2Stream, 3)}, next.positions)
	assert.Equal(t, []Exclusion{exclusionOf(webStream)}, next.excluded)

	back := c.cursorBack(results)
	assert.Equal(t, map[InstanceKey]position{keyOf(web2Stream): positionAt(web2Stream, 3)}, back.positions)
}

// A page whose other readers read to the end of a closed window hands on no Next for
// an excluded instance: it has nothing more to give (G19, G29).
func TestAnExcludedInstanceLeavesNothingAhead(t *testing.T) {
	t.Parallel()
	c, err := firstCursor(FetchRequest{Until: timeAt(time.Minute), PageFrom: PageFromFirst}, closed)
	require.NoError(t, err)
	c.excluded = []Exclusion{exclusionOf(webStream)}
	results := []readerResult{failedAt(readerRead(webStream, stopFailed, 0), 2), readerRead(web2Stream, stopFar, 3, 12)}
	page := []logline.Record{results[0].records[0], results[1].records[0], results[1].records[1]}

	assert.Equal(t, Page{}, c.nextCursors(results, page, nil, false, false, c.excluded, closed))
}

// An instance with no line on a first page that read its counted padding behind stands
// at the padding's edge as the merge orders it: at the edge's timestamp a reader ranked
// after the edge's reads every line going newer and none going older (G11).
func TestAnInstanceStandsAtTheCountedPaddingsEdge(t *testing.T) {
	t.Parallel()
	edge := mergePlace{rank: 1, pos: passedAt(3).Pos}
	ts := edge.pos.TS
	assert.Equal(t, logstore.Pos{TS: ts, Ord: math.MaxInt}, edgePlace(logline.Newer, 0, edge))
	assert.Equal(t, logstore.Pos{TS: ts - 1, Ord: math.MaxInt}, edgePlace(logline.Newer, 2, edge))
	assert.Equal(t, logstore.Pos{TS: ts, Ord: math.MaxInt}, edgePlace(logline.Older, 0, edge))
	assert.Equal(t, logstore.Pos{TS: ts, Ord: 0}, edgePlace(logline.Older, 2, edge))
}

// Back the way it came over a counted padding, a cursor stands where the page began,
// so it has passed what the page's cursor has. An instance that read no line reads back
// from its own position, every line of its timestamp included: the window's edge that
// way is the range's bound (G3, G19).
func TestACursorBackOverACountedPaddingStandsWhereThePageBegan(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5), keyOf(web2Stream): positionAt(web2Stream, 3)})
	c.window.Until, c.window.After = timeAt(4*time.Second), Padding{Lines: 3}
	c.passedAfter = 1
	results := []readerResult{readerRead(webStream, stopFar), readerRead(web2Stream, stopFull, 12)}
	results[1].first = results[1].last

	back := c.cursorBack(results)
	assert.Equal(t, 1, back.passedAfter)
	assert.Equal(t, position{Cursor: webStream.instanceCursor().At(logstore.Pos{TS: passedAt(5).Pos.TS, Ord: math.MaxInt}), atCut: true}, back.positions[keyOf(webStream)])
	assert.Equal(t, positionAt(web2Stream, 12), back.positions[keyOf(web2Stream)])

	c.dir, c.window.Since, c.window.Before = logline.Older, timeAt(6*time.Second), Padding{Lines: 3}
	assert.Equal(t, logstore.Pos{TS: passedAt(5).Pos.TS - 1, Ord: math.MaxInt}, c.cursorBack(results).positions[keyOf(webStream)].Pos(), "going newer from the moment before")
}

// A page toward the edge a first page found of a counted padding ends at the edge's
// line, not at its moment: a line another instance stamped with it, which the merge
// orders past it, is beyond the window. The page then has no cut and hands on no
// cursor. An edge whose instance no reader reads is ordered as the merge would order
// it, older than its container's other instances (G3, G11).
func TestAPageTowardAPaddingsEdgeEndsAtItsLine(t *testing.T) {
	t.Parallel()
	// Instances no reader reads: the view holds neither.
	gone1, gone2 := webStream, web2Stream
	gone1.gen.instance, gone2.gen.instance = "containerd://gone", "containerd://gone"
	for _, tc := range []struct {
		name    string
		of      stream
		shown   int
		pastEnd bool
	}{
		{"an instance it reads", web2Stream, 2, true},
		{"an older instance of web-2 it reads no more", gone2, 2, true},
		{"an older instance of web-1 it reads no more", gone1, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := olderFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5), keyOf(web2Stream): positionAt(web2Stream, 5)})
			c.window.Since, c.window.Before, c.window.resolvedAt = timeAt(4*time.Second), Padding{Lines: 2}, closed
			c.padEdge = &paddingEdge{line: new(tc.of.instanceCursor().At(passedAt(2).Pos))}
			require.Equal(t, 0, c.countedIn(logline.Older), "the edge stands in for the count")
			require.Equal(t, passedAt(2).Pos.TS, c.far().TS, "a reader reads to the edge's moment")
			results := []readerResult{readerRead(webStream, stopFar, 3, 2), readerRead(web2Stream, stopFar, 2)}
			pq := &pageQuery{req: FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap}, cursor: c, readerResults: results}

			records, at, notices := pq.cut()

			// Going older a tie goes to the later instance, so web-1's line at 10:00:02
			// comes after web-2's, the edge.
			assert.Equal(t, []int{3, 2, 2}[:tc.shown], secondsOf(records))
			assert.Nil(t, at)
			assert.Empty(t, notices)
			_, on, _ := c.cursorAhead(results, records, at, false, false, closed)
			assert.False(t, on, "the window ends at the edge")

			_, past := c.cutAtEdge(records, results, nil)
			assert.False(t, past)
			full, past := c.cutAtEdge([]logline.Record{results[0].records[0], results[1].records[0], results[0].records[1]}, results, nil)
			assert.Equal(t, tc.pastEnd, past)
			assert.Len(t, full, tc.shown)
		})
	}
}

// A page cut inside the counted padding behind it that shows more of its lines than
// the pages passed, one of them written late, has passed none, and its cursor still
// decodes (G3, G12).
func TestACursorHasPassedNoFewerThanNoneOfTheCountedPaddingBehind(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 0)})
	c.window.Since, c.window.Before, c.window.resolvedAt = timeAt(4*time.Second), Padding{Lines: 2}, closed
	// Its first page came from the end, so the Before lies ahead of it and has no edge.
	c.fromLast = true
	c.start = c.window.edgeBehind(logline.Newer)
	c.passedBefore = 1
	results := []readerResult{readerRead(webStream, stopFull, 1, 2, 3)}

	next, ok, _ := c.cursorAhead(results, results[0].records[:2], cutAfter(results, results[0].records[1]), false, false, closed)

	require.True(t, ok)
	assert.Zero(t, next.passedBefore)
	_, err := decodeCursor(next.encode())
	require.NoError(t, err)
}

// At the first moment a line can be stamped at, the place before its every line going
// newer is no wrap to the last moment: a reader from it gives the moment's first line,
// and a cursor carries it (G11).
func TestAPlaceBeforeTheFirstMomentDoesNotWrap(t *testing.T) {
	t.Parallel()
	first := logstore.Pos{TS: math.MinInt64, Ord: 0}
	before := edgePlace(logline.Newer, 2, mergePlace{rank: 1, pos: first})
	assert.Equal(t, before, wholeMoment(logstore.Pos{TS: math.MinInt64, Ord: 3}, logline.Newer))
	assert.Negative(t, before.Compare(first), "the place lies before the moment's first line")
	assert.Equal(t, first, stepIn(logline.Newer, before))

	c := newerFrom(map[InstanceKey]position{keyOf(webStream): {Cursor: webStream.instanceCursor().At(before), atCut: true}})
	c.window.Since, c.window.Before, c.window.resolvedAt = timeAt(4*time.Second), Padding{Lines: 1}, closed
	c.start, c.padEdge = c.window.edgeBehind(logline.Newer), beforeEdge(nil, 0)
	again, err := decodeCursor(c.encode())
	require.NoError(t, err)
	assert.Equal(t, c.positions, again.positions)
	assert.False(t, isCutPlace(webStream.instanceCursor().At(logstore.Pos{TS: first.TS + 1, Ord: -1})), "only the first moment has a place before ordinal 0")
}

// seenAt is st's Seen entry at its line at second s, decoded, and the position it
// gives, which carries no sum.
func seenAt(st stream, s int) (logline.Cursor, position) {
	p := positionAt(st, s)
	p.sum, p.hasSum = 0, false
	return p.Cursor, p
}

// Seen positions each instance it names at its line, the farther of two for one
// instance the way the cursor reads standing; each instance of one container has an
// entry of its own (G33).
func TestSeenPositionsEachInstanceAtItsLine(t *testing.T) {
	t.Parallel()
	restarted := webStream
	restarted.gen.instance = containerID("uid-web-1", "app", 1)
	web0, at0 := seenAt(webStream, 0)
	web5, at5 := seenAt(webStream, 5)
	web12, at12 := seenAt(web2Stream, 12)
	again3, again := seenAt(restarted, 3)
	for _, tc := range []struct {
		dir  logline.Direction
		want map[InstanceKey]position
	}{
		{logline.Newer, map[InstanceKey]position{keyOf(webStream): at5, keyOf(web2Stream): at12, keyOf(restarted): again}},
		{logline.Older, map[InstanceKey]position{keyOf(webStream): at0, keyOf(web2Stream): at12, keyOf(restarted): again}},
	} {
		c := newerFrom(nil)
		c.dir = tc.dir
		got := c.withSeen([]logline.Cursor{web0, web5, web12, again3, web0}, []stream{webStream, web2Stream, restarted})
		assert.Equal(t, tc.want, got.positions, tc.dir)
		assert.Nil(t, c.positions, "the cursor withSeen was given is left alone")
	}
}

// Beside a cursor's own positions, the newer line of an instance stands (G33).
func TestSeenBesideACursorKeepsTheNewerLine(t *testing.T) {
	t.Parallel()
	web0, _ := seenAt(webStream, 0)
	web12, at12 := seenAt(web2Stream, 12)
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5), keyOf(web2Stream): positionAt(web2Stream, 3)})

	got := c.withSeen([]logline.Cursor{web0, web12}, []stream{webStream, web2Stream})
	assert.Equal(t, map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5), keyOf(web2Stream): at12}, got.positions)
}

// An entry outside the window positions nothing: its instance reads from the window's
// edge, or goes on from the cursor's own position, which a cursor can hold (G33).
func TestSeenOutsideTheWindowPositionsNothing(t *testing.T) {
	t.Parallel()
	web0, _ := seenAt(webStream, 0)
	web12, _ := seenAt(web2Stream, 12)
	c := newerFrom(map[InstanceKey]position{keyOf(web2Stream): positionAt(web2Stream, 3)})
	c.window.Since, c.window.Until = timeAt(time.Second), timeAt(10*time.Second)

	got := c.withSeen([]logline.Cursor{web0, web12}, []stream{webStream, web2Stream})
	assert.Equal(t, map[InstanceKey]position{keyOf(web2Stream): positionAt(web2Stream, 3)}, got.positions)
}

// An entry for an instance the view does not read positions nothing (G33).
func TestSeenOfAnInstanceTheViewDoesNotReadPositionsNothing(t *testing.T) {
	t.Parallel()
	web0, at0 := seenAt(webStream, 0)
	web12, _ := seenAt(web2Stream, 12)

	got := newerFrom(nil).withSeen([]logline.Cursor{web0, web12}, []stream{webStream})
	assert.Equal(t, map[InstanceKey]position{keyOf(webStream): at0}, got.positions)
}

// An entry for an instance the cursor excludes positions nothing, and its instance is
// not held (G19, G33).
func TestSeenOfAnInstanceTheCursorExcludesPositionsNothing(t *testing.T) {
	t.Parallel()
	web0, _ := seenAt(webStream, 0)
	web12, at12 := seenAt(web2Stream, 12)
	c := newerFrom(nil)
	c.excluded = []Exclusion{exclusionOf(webStream)}

	got := c.withSeen([]logline.Cursor{web0, web12}, []stream{webStream, web2Stream})
	assert.Equal(t, map[InstanceKey]position{keyOf(web2Stream): at12}, got.positions)
	assert.Equal(t, map[InstanceKey]bool{keyOf(web2Stream): true}, got.held)
}

// A Seen entry that is not a line's cursor is cursor-invalid (G34).
func TestASeenEntryThatIsNoLineIsRefused(t *testing.T) {
	t.Parallel()
	containerMoment := logline.Cursor{ContainerKey: webStream.instanceCursor().ContainerKey, Timestamp: at(0)}
	for _, entry := range []string{"token", logline.Encode(logline.MomentAt(at(0))), logline.Encode(containerMoment)} {
		_, err := decodeSeen([]string{entry})
		r, ok := refusal.As(err)
		require.True(t, ok, "%q: %v", entry, err)
		assert.Equal(t, refusal.CodeCursorInvalid, r.Code, entry)
	}
}

// A first page with Seen hands on a cursor back the way it came: the caller's lines lie
// that way (G19, G33).
func TestAFirstPageWithSeenHasACursorBack(t *testing.T) {
	t.Parallel()
	_, at0 := seenAt(webStream, 0)
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): at0})
	// A cursor decodes only with its clock.
	c.window.resolvedAt = closed
	results := []readerResult{readerRead(webStream, stopFar, 5), readerRead(web2Stream, stopFar, 3, 12)}
	results[0].first, results[1].first = &results[0].passed[0], &results[1].passed[0]
	page := []logline.Record{results[1].records[0], results[0].records[0], results[1].records[1]}

	got := c.nextCursors(results, page, nil, true, false, nil, closed)
	require.NotNil(t, got.Prev)
	assert.Nil(t, got.Next)
	assert.Equal(t, map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 5), keyOf(web2Stream): positionAt(web2Stream, 3)}, cursorOf(t, *got.Prev).positions)
}

// A continuation whose positioned instance left the view, or is excluded, still hands
// on a cursor back: behind a counted Before, an instance with no position starts at the
// range's bound, and its lines in the padding lie behind the page (G3, G19).
func TestAContinuationWhosePositionedInstanceIsGoneKeepsItsCursorBack(t *testing.T) {
	t.Parallel()
	c := newerFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 8)})
	c.window.Since, c.window.Before = timeAt(10*time.Second), Padding{Lines: 2}
	c.padEdge = beforeEdge(&webStream, 8)
	c.window.resolvedAt = closed
	excluded := c
	excluded.excluded = []Exclusion{exclusionOf(webStream)}
	web2 := readerRead(web2Stream, stopFar, 13)
	web2.first = &web2.passed[0]

	left := c.nextCursors([]readerResult{web2}, web2.records, nil, false, false, nil, closed)
	assert.NotNil(t, left.Prev, "left the view")
	results := []readerResult{failedAt(readerRead(webStream, stopFailed, 9), 2), web2}
	gone := excluded.nextCursors(results, web2.records, nil, false, false, excluded.excluded, closed)
	assert.NotNil(t, gone.Prev, "excluded")
}

// Beside a cursor that holds the edge of its counted Before, Seen holds a line of that
// padding up to the edge's line. At the edge's moment, the view's streams order a line
// of another instance (G3, G11, G33).
func TestSeenInsideACountedBeforeIsHeldUpToItsEdge(t *testing.T) {
	t.Parallel()
	counted := newerFrom(nil)
	counted.window.Since, counted.window.Before = timeAt(12*time.Second), Padding{Lines: 3}
	edged := counted
	edged.padEdge = beforeEdge(&webStream, 0)
	edgedOnWeb2 := counted
	edgedOnWeb2.padEdge = beforeEdge(&web2Stream, 0)
	for _, tc := range []struct {
		name string
		c    pageCursor
		st   stream
		s    int
		want bool
	}{
		{"inside the edge", edged, web2Stream, 3, true},
		{"at the edge's line", edged, webStream, 0, true},
		{"at the edge's moment, of an instance ordered after it", edged, web2Stream, 0, true},
		{"at the edge's moment, of an instance ordered before it", edgedOnWeb2, webStream, 0, false},
		{"past the edge", edged, webStream, -1, false},
		{"with no edge found", counted, web2Stream, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			entry, p := seenAt(tc.st, tc.s)
			got := tc.c.withSeen([]logline.Cursor{entry}, []stream{webStream, web2Stream})
			if tc.want {
				assert.Equal(t, map[InstanceKey]position{keyOf(tc.st): p}, got.positions)
			} else {
				assert.Empty(t, got.positions)
			}
		})
	}
}

// Only a first page reads a counted padding behind it: one with a count on that side,
// whatever its cursor has passed of it (G3).
func TestAFirstPageReadsBothWaysFromACountedPaddingBehind(t *testing.T) {
	t.Parallel()
	c := newerFrom(nil)
	assert.False(t, c.readsBothWays())
	c.window.Since, c.window.Before = timeAt(4*time.Second), Padding{Lines: 2}
	assert.True(t, c.readsBothWays())
	c.dir = logline.Older
	assert.False(t, c.readsBothWays(), "the Before lies ahead")
}

// A page that leaves out a line carrying a hole keeps the hole in its cursor, the
// reader's own where it passed every line it read. Going older it keeps the reader's
// own first, which lies above every line left out: a hole found once, a replaced
// timestamp's or one no line above carries (G21, G47).
func TestAPositionKeepsTheHoleItsInstanceOwes(t *testing.T) {
	t.Parallel()
	owed := gapOf(time.Second, 3*time.Second)
	withHoles := func(rr readerResult, holes ...*logline.Gap) readerResult {
		for i, h := range holes {
			rr.records[i].Gap = h
		}
		return rr
	}
	owing := func(rr readerResult) readerResult {
		rr.hole = owed
		return rr
	}
	for _, tc := range []struct {
		name string
		c    pageCursor
		rr   readerResult
		// cut is whether the page is cut after the reader's first record.
		cut  bool
		want *logline.Gap
	}{
		{"a line left out", newerFrom(nil), withHoles(readerRead(webStream, stopFull, 0, 5), nil, owed), true, owed},
		{"a hole past every line", newerFrom(nil), owing(readerRead(webStream, stopFar, 0)), false, owed},
		{"a hole past a line the cut left out", newerFrom(nil), owing(thenRejected(readerRead(webStream, stopFar, 0), 5)), true, nil},
		{"going older, a line left out", olderFrom(nil), withHoles(readerRead(webStream, stopFull, 5, 0), nil, owed), true, owed},
		{"going older, a line left out with none", olderFrom(nil), readerRead(webStream, stopFull, 5, 0), true, nil},
		{"going older, owing", olderFrom(nil), owing(withHoles(readerRead(webStream, stopFull, 5, 0), nil, gapOf(0, time.Second))), true, owed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			results := []readerResult{tc.rr}
			page := tc.rr.records[:1]
			var cut *mergePlace
			if tc.cut {
				cut = cutAfter(results, page[0])
			}

			positions, _ := tc.c.positionsAhead(results, page, cut)

			assert.Equal(t, tc.want, positions[keyOf(webStream)].hole)
		})
	}
}

// A reader cut past its last line goes on from its stop's edge, owing the hole it
// crossed before it (G21).
func TestAReaderCutPastItsLastLineOwesItsHoleAtTheEdge(t *testing.T) {
	t.Parallel()
	rr := cutAt(readerRead(webStream, stopCut, 0))
	rr.stop.edge, rr.hole = new(passedAt(7).Pos), gapOf(time.Second, 3*time.Second)
	results := []readerResult{rr}

	positions, _ := newerFrom(nil).positionsAhead(results, rr.records, &mergePlace{rank: 0, pos: passedAt(7).Pos})

	assert.Equal(t, position{Cursor: webStream.instanceCursor().At(passedAt(7).Pos), atCut: true, hole: gapOf(time.Second, 3*time.Second)}, positions[keyOf(webStream)])
}
