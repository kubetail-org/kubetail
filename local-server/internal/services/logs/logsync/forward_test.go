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

package logsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// On an empty file, a demand going newer from 10:00:10 that wants ten lines leaves one
// chunk holding 10:00:10 to 10:00:19, from one request, and the rest a live gap.
func TestADemandReadsItsGapIntoOneChunk(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered}, o, "a read cut short proves nothing past it")
	chunks, lines := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.Equal(t, posAt(10), chunks[0].From)
	assert.Equal(t, posAt(19), chunks[0].To)
	assert.Nil(t, chunks[0].Prev)
	assert.Equal(t, web1Lines(10, 19), lines)
	require.Len(t, b.Requests(), 1)
	assert.Equal(t, "2026-10-18T10:00:10Z", b.Requests()[0].Get("sinceTime"))
}

// A read is written a batch at a time, each continuing the chunk the one before
// ended.
func TestADemandsBatchesMakeOneChunk(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.WriteBatch = 3
	reg, row := testRegistry(t, ret, servesWeb1)

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
	require.NoError(t, err)

	chunks, lines := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.Equal(t, posAt(10), chunks[0].From)
	assert.Equal(t, posAt(19), chunks[0].To)
	assert.Equal(t, web1Lines(10, 19), lines)
}

// A read whose batch passes the batch's bytes writes it before the next line.
func TestADemandWritesABatchPastItsBytes(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.WriteBatchBytes = 1
	reg, row := testRegistry(t, ret, servesWeb1)

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Want: 3, Keep: keepAll})
	require.NoError(t, err)

	chunks, lines := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.Equal(t, web1Lines(10, 12), lines)
}

// A read stops once it has written the lines the demand's test keeps that it wants.
func TestADemandStopsAtTheLinesItKeeps(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	even := func(ts int64, _ string) bool { return (ts/int64(1e9))%2 == 0 }

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Want: 3, Keep: even})
	require.NoError(t, err)

	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 14), lines)
}

// A demand with a far bound of 10:00:19 saves no line past it, and proves the rest of
// its range holds none.
func TestADemandStopsAtItsFarBound(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 19), lines)
	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(19).Next(), To: *upTo(19)}}}, o)
}

// A demand from 10:00:03.5 to 10:00:05 saves 10:00:04 and 10:00:05, and proves the
// range before the first and the range past the last.
func TestADemandBetweenTwoLinesProvesTheRangesAroundItsLines(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	start := logstore.Pos{TS: posAt(3).TS + int64(500*time.Millisecond), Ord: -1}

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: start, Far: upTo(5), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(4, 5), lines)
	want := []Proved{{From: start.Next(), To: posAt(4).Prev()}, {From: posAt(5).Next(), To: *upTo(5)}}
	assert.Equal(t, Outcome{Ending: Covered, Proved: want}, o)
}

// A demand from 10:00:03.5 that stops at the two lines it wants proves the range
// before its first line alone.
func TestADemandThatStopsAtItsLinesProvesTheRangeBeforeThem(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	start := logstore.Pos{TS: posAt(3).TS + int64(500*time.Millisecond), Ord: -1}

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: start, Far: upTo(10), Want: 2, Keep: keepAll})
	require.NoError(t, err)

	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(4, 5), lines)
	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: start.Next(), To: posAt(4).Prev()}}}, o)
}

// A read whose first line is the first place past where it stood proves no range
// before it; one a place further on proves that one place.
func TestADemandProvesTheRangeBeforeItsFirstLineDownToOnePlace(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		at   logstore.Pos
		want []Proved
	}{
		"no place between": {from(10), []Proved{{From: posAt(10).Next(), To: *upTo(10)}}},
		"one place between": {
			logstore.Pos{TS: posAt(10).TS - 1, Ord: math.MaxInt - 1},
			[]Proved{{From: posAt(10).Prev(), To: posAt(10).Prev()}, {From: posAt(10).Next(), To: *upTo(10)}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := testRegistry(t, noJanitor, servesWeb1)

			o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: c.at, Far: upTo(10), Want: 100, Keep: keepAll})
			require.NoError(t, err)

			_, lines := saved(t, reg, row)
			assert.Equal(t, web1Lines(10, 10), lines)
			assert.Equal(t, Outcome{Ending: Covered, Proved: c.want}, o)
		})
	}
}

// A far bound at the read's last line leaves nothing past it to prove.
func TestADemandThatEndsAtItsLastLineProvesNothing(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	far := posAt(19)

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Far: &far, Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered}, o)
}

// A demand over a range with no line in it saves nothing, and proves that range.
func TestADemandOverNoLineProvesItsRange(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(70), Far: upTo(80), Want: 10, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: from(70).Next(), To: *upTo(80)}}}, o)
	chunks, lines := saved(t, reg, row)
	assert.Empty(t, chunks)
	assert.Empty(t, lines)
	assert.Len(t, b.Requests(), 1)
}

// A demand with no far bound reads a running log to its live end, a poll's read of the
// newest gap, and proves the range past its last line, whether the read saved lines
// or none: the next demand reads on from the last line (G5).
func TestADemandAtTheLiveEndProvesTheRangePastItsLastLine(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		saved  int
		proved []Proved
	}{
		"with new lines": {49, []Proved{between(49, 50), {From: posAt(59).Next(), To: logstore.Newest}}},
		"with none":      {59, []Proved{{From: posAt(59).Next(), To: logstore.Newest}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(40, c.saved)})

			o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: posAt(c.saved), From: passed(web1Line(c.saved)), Want: 100, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Covered, Proved: c.proved}, o)
			chunks, lines := saved(t, reg, row)
			assert.Equal(t, web1Lines(40, 59), lines)
			require.Len(t, chunks, 1)
			assert.False(t, chunks[0].AtEnd, "a running log has no end")
		})
	}
}

// A demand from the log's beginning sends no sinceTime, and marks its chunk
// at-beginning, and proves the range before its first line. A finished instance read to
// its last line marks its chunk at-end.
func TestADemandFromTheBeginningOfAFinishedLogMarksBothEnds(t *testing.T) {
	t.Parallel()
	finished := web1Log
	finished.Finished = true
	reg, row := testRegistry(t, noJanitor, func(context.Context, Instance) (kubelet.Log, bool, error) { return finished, true, nil })
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: logstore.Oldest, Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: logstore.Oldest.Next(), To: posAt(0).Prev()}, {From: posAt(59).Next(), To: logstore.Newest}}}, o)
	chunks, _ := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.True(t, chunks[0].AtBeginning)
	assert.True(t, chunks[0].AtEnd)
	assert.Equal(t, posAt(59), chunks[0].To)
	assert.False(t, b.Requests()[0].Has("sinceTime"))
}

// A fatal answer is the demand's error.
func TestAFatalAnswerFailsADemand(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	b.Script(logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})

	_, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Unauthorized")
}

// A demand cancelled once its GET is answered 401 still fails with the 401, newer and
// older: a cancel erases no fatal failure the read met first.
func TestADemandCancelledAfterAFatalAnswerFailsWithIt(t *testing.T) {
	t.Parallel()
	for name, d := range map[string]Demand{"newer": {At: from(10), Want: 10, Keep: keepAll}, "older": older(logstore.Newest, 10)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reg, row := testRegistry(t, noJanitor, servesWeb1)
			b := web1Backend()
			b.Script(logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})
			h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(cancelAfter(b.Get, 1, cancel))})
			require.NoError(t, err)
			defer h.Release()

			_, err = h.Cover(ctx, d)

			require.Error(t, err)
			assert.NotErrorIs(t, err, context.Canceled)
			assert.Contains(t, err.Error(), "Unauthorized")
		})
	}
}

// A mirror that cannot be read, before the GET or before a write, fails the demand.
func TestADemandFailsWhenItCannotLocateItsInstance(t *testing.T) {
	t.Parallel()
	for name, failAt := range map[string]int{"before the get": 1, "before a write": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
				if calls++; calls == failAt {
					return kubelet.Log{}, false, errors.New("mirror closed")
				}
				return web1Log, true, nil
			}
			reg, row := testRegistry(t, noJanitor, locate)

			_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})

			require.EqualError(t, err, "mirror closed")
			chunks, _ := saved(t, reg, row)
			assert.Empty(t, chunks)
		})
	}
}

// A write the file fails fails the demand, whether it is a batch the read goes on
// past or its last.
func TestADemandFailsWhenTheFileFailsAWrite(t *testing.T) {
	t.Parallel()
	for name, batch := range map[string]int{"a batch part way": 3, "the last batch": 1000} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ret := noJanitor
			ret.WriteBatch = batch
			file, row := testFile(t, ret)
			calls := 0
			locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
				// The GET has gone out: the file goes before the first write.
				if calls++; calls == 2 {
					assert.NoError(t, file.Close())
				}
				return web1Log, true, nil
			}
			reg := NewRegistry(file, locate, nil, DefaultTiming)
			t.Cleanup(func() { _ = reg.Close() })

			_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})

			require.ErrorIs(t, err, logstore.ErrClosed)
		})
	}
}

// savedRegistry is a registry over a fresh file kept to ret that holds fills, written
// one at a time, which finds instances by locate, and web1's row. Each fill names no
// stream: it is web1's.
func savedRegistry(t *testing.T, ret logstore.Retention, locate Locate, fills ...logstore.Fill) (*Registry, int64) {
	t.Helper()
	reg, row := testRegistry(t, ret, locate)
	for _, f := range fills {
		f.Stream = row
		_, err := reg.file.Write(t.Context(), []logstore.Fill{f})
		require.NoError(t, err)
	}
	return reg, row
}

// passed is l as a reader that passed it goes on from it.
func passed(l logstore.Line) *PassedLine { return new(PassedLineOf(l)) }

// stamped is a line of the kubelet's log at d past 10:00 saying msg.
func stamped(d time.Duration, msg string) string {
	return at(d).Format(logline.KubeletTimeFormat) + " " + msg
}

// between is the range between web-1's lines at seconds a and b, which holds no line.
func between(a, b int) Proved { return Proved{From: posAt(a).Next(), To: posAt(b).Prev()} }

// spansOf is the spans row's chunks make in reg's file.
func spansOf(t *testing.T, reg *Registry, row int64) []logstore.Span {
	t.Helper()
	chunks, _ := saved(t, reg, row)
	return logstore.CoverageOf(chunks, true, nil).Spans
}

// With 10:00:00 to 10:00:09 and 10:00:30 to 10:00:39 saved, a demand going newer from
// 10:00:09 reads the gap in one request and leaves one span from 10:00:00 to 10:00:39:
// its first batch links down to the line it went on from, its last up to the chunk
// past the gap. The links record the ranges around its lines, so it proves none.
func TestADemandBetweenTwoSpansLinksThemIntoOne(t *testing.T) {
	t.Parallel()
	for name, batch := range map[string]int{"one batch": 1000, "several batches": 3} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ret := noJanitor
			ret.WriteBatch = batch
			reg, row := savedRegistry(t, ret, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)}, logstore.Fill{Lines: web1Lines(30, 39)})
			b := web1Backend()

			o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(9, 10), between(29, 30)}}, o)
			assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(39)}}, spansOf(t, reg, row))
			_, lines := saved(t, reg, row)
			assert.Equal(t, web1Lines(0, 39), lines)
			require.Len(t, b.Requests(), 1)
			assert.Equal(t, "2026-10-18T10:00:09Z", b.Requests()[0].Get("sinceTime"))
		})
	}
}

// A demand that stops at the lines it wants links down and not up: the rest of the
// gap stays a live gap.
func TestADemandCutShortLinksDownAlone(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)}, logstore.Fill{Lines: web1Lines(30, 39)})

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 5, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(9, 10)}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(14)}, {From: posAt(30), To: posAt(39)}}, spansOf(t, reg, row))
}

// A demand from a moment between two spans, at no line, links up alone, and proves
// the range before its first line.
func TestADemandFromAMomentLinksUpAlone(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)}, logstore.Fill{Lines: web1Lines(30, 39)})
	start := fromHalfPast(19)

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: start, Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: start.Next(), To: posAt(20).Prev()}, between(29, 30)}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(9)}, {From: posAt(20), To: posAt(39)}}, spansOf(t, reg, row))
}

// Two spans with no line between them in the kubelet's log: the read returns the
// line it went on from and then the chunk past the gap, and links the two.
func TestADemandOverAGapWithNoLineLinksTheSpans(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)}, logstore.Fill{Lines: web1Lines(10, 19)})
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(9, 10)}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(19)}}, spansOf(t, reg, row))
	assert.Len(t, b.Requests(), 1)
}

// A demand from a moment over a gap with no line proves the gap, since no line lies
// below to link from.
func TestADemandFromAMomentOverAGapWithNoLineProvesIt(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(20, 29)})
	start := fromHalfPast(19)

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: start, Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: start.Next(), To: posAt(20).Prev()}}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(20), To: posAt(29)}}, spansOf(t, reg, row))
}

// The file no longer holds the line a demand goes on from: the read joins it by the
// reader's sum, and with no sum by its position alone. Nothing is linked down, so
// the read proves the range between that line and its first.
func TestADemandJoinsALineTheFileNoLongerHolds(t *testing.T) {
	t.Parallel()
	for name, from := range map[string]*PassedLine{
		"by its sum":      passed(web1Line(9)),
		"by its position": {Pos: posAt(9)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(30, 39)})

			o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: posAt(9), From: from, Want: 100, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(9, 10), between(29, 30)}}, o)
			assert.Equal(t, []logstore.Span{{From: posAt(10), To: posAt(39)}}, spansOf(t, reg, row))
		})
	}
}

// A demand that stands past the line it goes on from, across a range a demand
// proved empty, reads from where it stands and links nothing down.
func TestADemandPastItsLineLinksNothingDown(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
	start := fromHalfPast(14)

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: start, From: passed(web1Line(9)), Want: 5, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: start.Next(), To: posAt(15).Prev()}}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(9)}, {From: posAt(15), To: posAt(19)}}, spansOf(t, reg, row))
}

// A demand from the log's first line that reaches the chunk past its gap with no line
// before it marks that chunk at-beginning: the next such demand sends no request.
func TestAFirstReadThatReachesASavedChunkMarksItAtBeginning(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
	b := web1Backend()
	h := handleOn(t, reg, row, b)

	for range 2 {
		o, err := h.Cover(t.Context(), Demand{At: logstore.Oldest, Want: 100, Keep: keepAll})
		require.NoError(t, err)
		assert.Equal(t, Covered, o.Ending)
		h.Walked()
	}

	chunks, lines := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.True(t, chunks[0].AtBeginning)
	assert.Equal(t, web1Lines(0, 9), lines)
	assert.Len(t, b.Requests(), 1)
}

// The janitor evicts the chunk past the gap after the demand found its gap: the read
// still stops where that chunk began, its link up writes nothing, and the rest stays a
// live gap.
func TestADemandWhoseNextChunkIsEvictedStopsWhereItBegan(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.Bytes = 0
	var reg *Registry
	// A syncer locates after it has read the file, and before its GET.
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
		assert.NoError(t, reg.file.Sweep(t.Context()))
		return web1Log, true, nil
	}
	reg, row := savedRegistry(t, ret, locate, logstore.Fill{Lines: web1Lines(30, 39)})

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(29, 30)}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(10), To: posAt(29)}}, spansOf(t, reg, row))
}

// The janitor evicts the chunk of the line a demand goes on from after the demand
// found its gap: the read's link down writes nothing, and the outcome proves the range
// the link would have recorded, so the caller's walk crosses it. So does a read that
// wrote no line and links the line to the chunk past the gap.
func TestADemandWhoseLowerChunkIsEvictedProvesWhatItsLinkWouldHold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		fills []logstore.Fill
		want  []Proved
		spans []logstore.Span
	}{
		{"with lines", []logstore.Fill{{Lines: web1Lines(0, 9)}}, []Proved{between(9, 10)}, []logstore.Span{{From: posAt(10), To: posAt(14)}}},
		{"with no line", []logstore.Fill{{Lines: web1Lines(0, 9)}, {Lines: web1Lines(10, 19)}}, []Proved{between(9, 10)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ret := noJanitor
			ret.Bytes = 0
			var reg *Registry
			// A syncer locates after it has read the file, and before its GET.
			locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
				assert.NoError(t, reg.file.Sweep(t.Context()))
				return web1Log, true, nil
			}
			reg, row := savedRegistry(t, ret, locate, tc.fills...)

			o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 5, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Covered, Proved: tc.want}, o)
			assert.Equal(t, tc.spans, spansOf(t, reg, row))
		})
	}
}

// A continuation from the last saved line of a finished instance whose chunk is not
// yet at-end reads that line alone: it marks the line's chunk at-end, and proves the
// range past it. With the line gone from the file, the proof alone is left.
func TestADemandFromAFinishedInstancesLastLineMarksItsEnd(t *testing.T) {
	t.Parallel()
	finished := web1Log
	finished.Finished = true
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) { return finished, true, nil }
	for _, tc := range []struct {
		name  string
		fills []logstore.Fill
		atEnd []bool
	}{
		{"its line saved", []logstore.Fill{{Lines: web1Lines(50, 59)}}, []bool{true}},
		{"its line gone", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, locate, tc.fills...)

			o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: posAt(59), From: passed(web1Line(59)), Want: 100, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(59).Next(), To: logstore.Newest}}}, o)
			chunks, _ := saved(t, reg, row)
			var atEnd []bool
			for _, c := range chunks {
				atEnd = append(atEnd, c.AtEnd)
			}
			assert.Equal(t, tc.atEnd, atEnd)
		})
	}
}

// The chunk past a demand's gap, inside its far bound, is evicted while the demand
// waits: the read stops at the far bound, not at the log's end.
func TestADemandWhoseNextChunkWentWhileItWaitedKeepsItsFarBound(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.Bytes = 0
	reg, row := savedRegistry(t, ret, servesWeb1, logstore.Fill{Lines: web1Lines(30, 39)})
	require.NoError(t, reg.file.Sweep(t.Context()))

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Far: upTo(35), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(35).Next(), To: *upTo(35)}}}, o)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 35), lines)
}

// Over random saved spans, a caller that walks the file from the log's first line and
// demands each gap it meets, a random count of lines at a time, ends with every line
// of the log in one span that begins the log.
func TestRandomDemandsOverSavedSpansLeaveOneSpan(t *testing.T) {
	t.Parallel()
	seeds := 40
	if testing.Short() {
		seeds = 8
	}
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(uint64(seed), 0))
			ret := noJanitor
			ret.WriteBatch = 1 + rng.IntN(8)
			var fills []logstore.Fill
			for n := rng.IntN(10); n < 60; {
				last := min(n+rng.IntN(10), 59)
				fills = append(fills, logstore.Fill{Lines: web1Lines(n, last)})
				n = last + 1 + rng.IntN(15)
			}
			reg, row := savedRegistry(t, ret, servesWeb1, fills...)
			h := handleOn(t, reg, row, web1Backend())

			at, from := logstore.Oldest, (*PassedLine)(nil)
			for range 200 {
				if at.Compare(posAt(59)) >= 0 {
					break
				}
				chunks, lines := saved(t, reg, row)
				cov := logstore.CoverageOf(chunks, true, nil)
				gap, ok := cov.GapAt(at.Next())
				switch {
				case !ok:
					// A span holds the next place: the walk passes its lines.
					i := slices.IndexFunc(cov.Spans, func(sp logstore.Span) bool { return sp.From.Compare(at.Next()) <= 0 && at.Compare(sp.To) < 0 })
					j := slices.IndexFunc(lines, func(l logstore.Line) bool { return l.Pos == cov.Spans[i].To })
					at, from = lines[j].Pos, passed(lines[j])
				case gap.BeforeBeginning:
					at = gap.Before.Prev()
				default:
					o, err := h.Cover(t.Context(), Demand{At: at, From: from, Far: upTo(59), Want: 1 + rng.IntN(15), Keep: keepAll})
					require.NoError(t, err)
					require.Equal(t, Covered, o.Ending)
					for _, p := range o.Proved {
						if p.From.Compare(at.Next()) <= 0 && at.Compare(p.To) < 0 {
							at = p.To
						}
					}
					h.Walked()
				}
			}

			chunks, lines := saved(t, reg, row)
			cov := logstore.CoverageOf(chunks, true, nil)
			assert.Equal(t, web1Lines(0, 59), lines)
			assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(59)}}, cov.Spans)
			assert.True(t, cov.Gaps[0].BeforeBeginning)
		})
	}
}

// Two identical lines at one time, a demand that saves the first, and a third
// identical line written before the next demand: the next joins the first at the
// line it saved and saves the other two, each once (G18, G19).
func TestIdenticalLinesAtOneTimeJoinAcrossDemands(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := logstest.NewBackend()
	b.Add(stamped(0, "first"), stamped(time.Second, "x"), stamped(time.Second, "x"))
	h := handleOn(t, reg, row, b)
	_, err := h.Cover(t.Context(), Demand{At: from(1), Want: 1, Keep: keepAll})
	require.NoError(t, err)
	x := logstore.Line{Pos: posAt(1), Message: "x"}

	b.Add(stamped(time.Second, "x"))
	o, err := h.Cover(t.Context(), Demand{At: x.Pos, From: passed(x), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: logstore.Pos{TS: x.TS, Ord: 2}.Next(), To: logstore.Newest}}}, o, "the read reached the live end")
	_, lines := saved(t, reg, row)
	assert.Equal(t, []logstore.Line{x, {TS: x.TS, Ord: 1, Message: "x"}, {TS: x.TS, Ord: 2, Message: "x"}}, lines)
	assert.Equal(t, []logstore.Span{{From: x.Pos, To: logstore.Pos{TS: x.TS, Ord: 2}}}, spansOf(t, reg, row))
}

// Two identical lines that begin the log, and a file that no longer holds the first,
// which a reader passed: the kubelet still serves both, numbered as the first read
// numbered them, so the read joins by position alone and saves the second alone
// (G18).
func TestStableHistoryJoinsByPositionWithoutTheFile(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := logstest.NewBackend()
	b.Add(stamped(time.Second, "x"), stamped(time.Second, "x"))

	_, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(1), From: &PassedLine{Pos: posAt(1)}, Want: 100, Keep: keepAll})
	require.NoError(t, err)

	_, lines := saved(t, reg, row)
	assert.Equal(t, []logstore.Line{{TS: posAt(1).TS, Ord: 1, Message: "x"}}, lines)
}

// The node rotates the log between two lines with one timestamp, and the file no
// longer holds the one a reader passed. The kubelet serves the other at the passed
// one's position, and the position alone joins, so it is never saved: G48's loss,
// which a sum would have caught (G47).
func TestARotationInsideATimestampLosesALineTheFileNoLongerHolds(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := logstest.NewBackend()
	b.Add(stamped(time.Second, "y"), stamped(2*time.Second, "z"))

	_, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(1), From: &PassedLine{Pos: posAt(1)}, Want: 100, Keep: keepAll})
	require.NoError(t, err)

	_, lines := saved(t, reg, row)
	assert.Equal(t, []logstore.Line{{Pos: posAt(2), Message: "z"}}, lines)
}

// A context from outlive lives on for the grace once its parent ends, then ends with
// errWriteGraceSpent. Its stop ends it at once.
func TestOutliveEndsTheGraceAfterItsParent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		out, stop := outlive(parent, time.Second)
		defer stop()

		cancel()
		// In the bubble, a sleep moves the fake clock: it waits for nothing.
		time.Sleep(time.Second - time.Nanosecond)
		synctest.Wait()
		require.NoError(t, out.Err(), "the grace is not over")

		time.Sleep(time.Nanosecond)
		synctest.Wait()
		assert.ErrorIs(t, context.Cause(out), errWriteGraceSpent)
	})
}

func TestOutliveEndsWithItsStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		out, stop := outlive(t.Context(), time.Second)

		stop()

		assert.ErrorIs(t, context.Cause(out), context.Canceled)
		synctest.Wait()
	})
}

// The mirror serves an instance as a read asked for it until it restarted, or no
// request serves it.
func TestALogThatMovedNoLongerServesAsRead(t *testing.T) {
	t.Parallel()
	previous := web1Log
	previous.Previous = true
	for name, located := range map[string]bool{"restarted": true, "unserved": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			locate := func(context.Context, Instance) (kubelet.Log, bool, error) { return previous, located, nil }
			reg, row := testRegistry(t, noJanitor, locate)

			err := newSyncer(reg, row, web1).servesAsRead(t.Context(), nil, web1Log)

			assert.ErrorIs(t, err, ErrMoved)
		})
	}
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	assert.NoError(t, newSyncer(reg, row, web1).servesAsRead(t.Context(), nil, web1Log))
}

// A node that restarted the container past the instance whose current log a GET serves
// holds a line in the current log past the second a finished instance finished in, or
// that instance's log as the previous one: a line from past the second the instance
// started in, or the one the instance before finished in where that is later, or the
// line the GET went on from. A previous log, or one the node holds no such line in,
// proves no restart; a fatal failure of its read is the answer.
func TestARestartPastTheInstanceIsFoundInThePreviousLog(t *testing.T) {
	t.Parallel()
	startedAt := func(n int) kubelet.Log {
		log := web1Log
		log.StartedAt = posAt(n).TS
		return log
	}
	// setBack is an instance started at 10:00:04 after one that finished at 10:00:n: the
	// node's clock was set back between them.
	setBack := func(n int) kubelet.Log {
		log := startedAt(4)
		log.PreviousFinishedAt = posAt(n).TS
		return log
	}
	finishedAt := func(n int) kubelet.Log {
		log := web1Log
		log.Finished, log.FinishedAt = true, posAt(n).TS
		return log
	}
	previous := web1Log
	previous.Previous = true
	at := posAt(9)
	joins := func(l logstore.Line) bool { return l.Message == "line 9" }
	restarted := func() *logstest.Backend {
		b := backendUpTo(9)
		b.Restart(stamped(12*time.Second, "next"))
		return b
	}
	// waiting is a container that waits to start again: the node serves its last
	// instance as both logs.
	waiting := startedAt(0)
	waiting.Finished, waiting.Waiting = true, true
	waited := backendUpTo(9)
	waited.Wait()
	for name, tc := range map[string]struct {
		log  kubelet.Log
		b    *logstest.Backend
		at   *logstore.Pos
		want bool
	}{
		"a waiting container":                                {log: waiting, b: waited},
		"a previous log":                                     {log: previous, b: restarted(), at: &at},
		"a line past the start":                              {log: startedAt(0), b: restarted(), want: true},
		"no line past the start":                             {log: startedAt(0), b: backendUpTo(9)},
		"the line in the second it started in":               {log: startedAt(9), b: restarted(), at: &at, want: true},
		"no start and no line":                               {log: web1Log, b: restarted()},
		"no start and the line":                              {log: web1Log, b: restarted(), at: &at, want: true},
		"no start and the line not held":                     {log: web1Log, b: backendUpTo(9), at: &at},
		"the instance before's lines after a clock set back": {log: setBack(9), b: restarted()},
		"a line past the instance before's finish":           {log: setBack(5), b: restarted(), want: true},
		"a line past the finish":                             {log: finishedAt(9), b: backendUpTo(12), want: true},
		"no line past the finish":                            {log: finishedAt(9), b: backendUpTo(9)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := restartedPast(t.Context(), kubelet.New(tc.b.Get), tc.log, kubelet.Options{}, tc.at, joins)

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		b := restarted()
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})

		_, err := restartedPast(t.Context(), kubelet.New(b.Get), startedAt(0), kubelet.Options{}, nil, joins)

		require.ErrorContains(t, err, "Unauthorized")
	})
}

// Lines stamped past the second a finished instance ended in are a later instance's,
// which a node that restarted the container again before the mirror showed it serves
// as the previous log: a batch that holds one no longer serves as read.
func TestLinesPastTheInstancesFinishNoLongerServeAsRead(t *testing.T) {
	t.Parallel()
	previous := web1Log
	previous.Previous, previous.Finished, previous.FinishedAt = true, true, posAt(9).TS+int64(500*time.Millisecond)
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) { return previous, true, nil }
	reg, row := testRegistry(t, noJanitor, locate)
	s := newSyncer(reg, row, web1)

	assert.NoError(t, s.servesLines(t.Context(), nil, previous, web1Lines(8, 9)), "up to the second it finished in")
	assert.ErrorIs(t, s.servesLines(t.Context(), nil, previous, web1Lines(9, 12)), ErrMoved, "past it at the end")
	assert.ErrorIs(t, s.servesLines(t.Context(), nil, previous, web1Lines(10, 12)), ErrMoved)
}

// A read of the current log that began while the mirror showed the instance running
// looked for a restart without its finish. Once the mirror shows the finish, even lines
// from before it no longer serve as read: they may be the next instance's. A read that
// began under the finish, or has nothing to write, still serves.
func TestACurrentLogsLinesNoLongerServeOnceItsFinishIsLearned(t *testing.T) {
	t.Parallel()
	finished := web1Log
	finished.Finished, finished.FinishedAt = true, posAt(9).TS
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) { return finished, true, nil }
	reg, row := testRegistry(t, noJanitor, locate)
	s := newSyncer(reg, row, web1)

	assert.ErrorIs(t, s.servesLines(t.Context(), nil, web1Log, web1Lines(8, 9)), ErrMoved, "begun running")
	assert.NoError(t, s.servesLines(t.Context(), nil, finished, web1Lines(8, 9)), "begun finished")
	assert.NoError(t, s.servesAsRead(t.Context(), nil, web1Log), "no lines")
}

// A demand from 10:00:00 over 200 lines whose query's bytes run out part way ends Cut
// at the last line it saved, with the rest a live gap (G24).
func TestADemandWhoseBytesRunOutPartWayEndsCutAtItsLastLine(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := backendOf(secondsFrom(0, 199), nil)

	o, err := limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{Query: 5000})).Cover(t.Context(), Demand{At: from(0), Want: 1000, Keep: keepAll})
	require.NoError(t, err)

	_, lines := saved(t, reg, row)
	require.Greater(t, len(lines), 1)
	require.Less(t, len(lines), 200)
	last := lines[len(lines)-1]
	assert.Equal(t, web1Lines(0, len(lines)-1), lines)
	assert.Equal(t, Outcome{Ending: Cut, Edge: &last.Pos, Cause: errSpent}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: last.Pos}}, spansOf(t, reg, row))
	assert.Len(t, b.Requests(), 1)
}

// With 10:00:10 saved, a demand from it whose limits are spent before its first line
// still saves one line, 10:00:11, linked down to the line it joined, and ends Cut
// there: the line it joins is not its first (G24).
func TestADemandWhoseLimitsAreSpentStillSavesOneLine(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(10, 10)})
	d := Demand{At: posAt(10), From: passed(web1Line(10)), Want: 100, Keep: keepAll}

	o, err := limitedHandleOn(t, reg, row, web1Backend(), limitsOf(kubelet.Quota{})).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Cut, Edge: new(posAt(11)), Cause: errSpent, Proved: []Proved{between(10, 11)}}, o)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 11), lines)
	assert.Equal(t, []logstore.Span{{From: posAt(10), To: posAt(11)}}, spansOf(t, reg, row))
}

// x is saved, and the node rotates it away: the log holds y and z at its timestamp, then
// w and a later line. A demand from x whose limits are spent replaces the timestamp whole
// and ends there, with nothing said of w. The demand from z reads nothing and ends Cut at
// z. One from z with limits of its own, as the next page's, saves w and ends Cut at it
// (G24, G47).
func TestADemandThatReplacesATimestampOnSpentLimitsLeavesTheNextLineDue(t *testing.T) {
	t.Parallel()
	x := web1Line(9)
	y, z := logstore.Line{Pos: x.Pos, Message: "y"}, logstore.Line{Pos: x.Pos.Next(), Message: "z"}
	w := web1Line(20)
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: []logstore.Line{x}})
	b := logstest.NewBackend(stamped(9*time.Second, "y"), stamped(9*time.Second, "z"), stamped(20*time.Second, w.Message), stamped(21*time.Second, "later"))
	b.Refused = asStatus
	h := limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{}))

	o, err := h.Cover(t.Context(), Demand{At: x.Pos, From: passed(x), Want: 100, Keep: keepAll})
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Covered}, o)
	_, lines := saved(t, reg, row)
	assert.Equal(t, []logstore.Line{y, z}, lines)
	assert.Equal(t, []logstore.Span{{From: y.Pos, To: z.Pos}}, spansOf(t, reg, row))

	fromZ := Demand{At: z.Pos, From: passed(z), Want: 100, Keep: keepAll}
	o, err = h.Cover(t.Context(), fromZ)
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Cut, Edge: &z.Pos, Cause: errSpent}, o)

	o, err = limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{})).Cover(t.Context(), fromZ)
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Cut, Edge: &w.Pos, Cause: errSpent, Proved: []Proved{{From: z.Pos.Next(), To: w.Pos.Prev()}}}, o)
	_, lines = saved(t, reg, row)
	assert.Equal(t, []logstore.Line{y, z, w}, lines)
}

// A demand from 10:00:00 whose log holds over a kilobyte at 10:00:05, the loud limit,
// saves the lines before that second and those of it read before the limit, and ends
// Cut, too loud, past every line of the second: at its last nanosecond's last place.
// It proves the rest of the second, which the walk to the edge passes over (G23).
func TestADemandThatMeetsALoudSecondEndsCutPastIt(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := backendOf(secondsFrom(0, 59), map[int]int{5: 100})

	o, err := limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{Second: 1000, Query: 1 << 20})).Cover(t.Context(), Demand{At: from(0), Want: 1000, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Cut, o.Ending)
	loud, ok := errors.AsType[kubelet.LoudSecond](o.Cause)
	require.True(t, ok, "the cause is %v", o.Cause)
	assert.Equal(t, at(5*time.Second), loud.At)
	edge := logstore.Pos{TS: at(6*time.Second).UnixNano() - 1, Ord: math.MaxInt}
	assert.Equal(t, &edge, o.Edge)
	_, lines := saved(t, reg, row)
	last := lines[len(lines)-1].Pos
	assert.Equal(t, web1Lines(0, 5), lines[:6])
	assert.Greater(t, len(lines), 6, "the lines of the second read before the limit are saved")
	assert.Less(t, last.TS, at(6*time.Second).UnixNano())
	assert.Equal(t, Proved{From: last.Next(), To: edge}, o.Proved[len(o.Proved)-1])
}

// movesAfter is a Locate that finds web1 where web1Log says for its first n calls, and
// as the previous log after: the container restarted.
func movesAfter(n int) Locate {
	calls := 0
	return func(context.Context, Instance) (kubelet.Log, bool, error) {
		previous := web1Log
		previous.Previous = true
		if calls++; calls > n {
			return previous, true, nil
		}
		return web1Log, true, nil
	}
}

// The instance's log moves between two batches: the first is saved, the second is not,
// and the demand ends Replaced at the first batch's last line (G20).
func TestADemandWhoseLogMovesBetweenTwoBatchesEndsReplacedAtTheFirst(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.WriteBatch = 5
	// One locate before the GET, and one before each batch's write.
	reg, row := testRegistry(t, ret, movesAfter(2))

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Replaced, Edge: new(posAt(14))}, o)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 14), lines)
}

// A demand whose instance no request serves, or which moved before its first write,
// sends no GET or writes nothing, and ends Replaced with no edge.
func TestADemandWhoseLogMovedBeforeItsFirstWriteEndsReplacedWithNoEdge(t *testing.T) {
	t.Parallel()
	unserved := func(context.Context, Instance) (kubelet.Log, bool, error) { return kubelet.Log{}, false, nil }
	for name, tc := range map[string]struct {
		locate Locate
		gets   int
	}{
		"before the GET":   {unserved, 0},
		"before the write": {movesAfter(1), 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := testRegistry(t, noJanitor, tc.locate)
			b := web1Backend()

			o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(10), Want: 100, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Replaced}, o)
			assert.Len(t, b.Requests(), tc.gets)
			chunks, _ := saved(t, reg, row)
			assert.Empty(t, chunks)
		})
	}
}

// restartedFile is a file in which web1 finished at 10:00:10 and the next instance
// started in that second, and web1's row.
func restartedFile(t *testing.T) (*logstore.Store, int64) {
	t.Helper()
	file, err := testFiles(t, noJanitor).OpenOrCreate(1)
	require.NoError(t, err)
	done := logstore.Stream{
		Namespace: web1.Namespace, PodName: web1.PodName, PodUID: web1.PodUID, ContainerName: web1.ContainerName,
		ContainerID: web1.ContainerID, FinishedAt: at(10 * time.Second).UnixNano(), LastID: web1.ContainerID, CurrentID: "id-web-1b",
	}
	next := done
	next.ContainerID, next.FinishedAt, next.StartedAt = "id-web-1b", 0, at(10*time.Second).UnixNano()
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{done, next})
	require.NoError(t, err)
	return file, ids[0]
}

// A page's read of the current log, located before another page filed the restart,
// writes into the second the instance finished in: the file refuses it, and the demand
// ends Replaced (G25).
func TestADemandWhoseWriteTheFileRefusesForARestartEndsReplaced(t *testing.T) {
	t.Parallel()
	file, row := restartedFile(t)
	reg := NewRegistry(file, servesWeb1, nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: from(10), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Replaced}, o)
	chunks, _ := saved(t, reg, row)
	assert.Empty(t, chunks)
}

// The file holds 10:00:00 to 10:00:09 and the node rotated the log, which the kubelet
// now serves from 10:00:40: a demand going newer from 10:00:09 writes 10:00:40 on in a
// chunk marked at-beginning, linked to nothing, and leaves a lost gap between (G21).
func TestADemandPastARotationLeavesALostGap(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
	b := backendOf(secondsFrom(40, 59), nil)

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(59).Next(), To: logstore.Newest}}}, o)
	chunks, lines := saved(t, reg, row)
	assert.Equal(t, slices.Concat(web1Lines(0, 9), web1Lines(40, 59)), lines)
	cov := logstore.CoverageOf(chunks, true, nil)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(9)}, {From: posAt(40), To: posAt(59)}}, cov.Spans)
	gap, _ := cov.GapAt(posAt(20))
	assert.True(t, gap.Lost)
}

// The rotation ended inside the saved line's second: the kubelet's first line from that
// second is stamped past the line, which proves it gone as a later second does. A read
// of that timestamp would find no line to put in its place (G21).
func TestADemandPastARotationInsideItsLinesSecondLeavesALostGap(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
	b := logstest.NewBackend(stamped(9*time.Second+500*time.Millisecond, "half past"), stamped(10*time.Second, "line 10"))
	b.Refused = asStatus

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(10).Next(), To: logstore.Newest}}}, o)
	chunks, _ := saved(t, reg, row)
	cov := logstore.CoverageOf(chunks, true, nil)
	halfPast := logstore.Pos{TS: posAt(9).TS + int64(500*time.Millisecond)}
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(9)}, {From: halfPast, To: posAt(10)}}, cov.Spans)
	gap, _ := cov.GapAt(posAt(9).Next())
	assert.True(t, gap.Lost)
	// The read, and the previous log's, which holds no restart past the line.
	assert.Len(t, b.Requests(), 2)
}

// The line a demand goes on from rotated away, and the read reaches the chunk past the
// gap, or another line at its first position. With no line before it the whole gap is
// lost: the file records it where the read returned the chunk's own line, and the demand
// proves it lost where it did not. With lines before it only the range below the first
// is lost, and the one past the last is proved empty (G21).
func TestADemandPastARotationThatReachesTheNextChunkLeavesALostGap(t *testing.T) {
	t.Parallel()
	same, other := web1Lines(20, 29), []logstore.Line{{Pos: posAt(20), Message: "old"}}
	lost := between(9, 20)
	lost.Lost = true
	for _, tc := range []struct {
		name string
		// first is the second of the node's oldest line.
		first   int
		past    []logstore.Line
		proved  []Proved
		gapLost bool
	}{
		{"the chunk's line", 20, same, nil, true},
		{"the chunk's line, past others", 15, same, []Proved{between(19, 20)}, true},
		{"another line", 20, other, []Proved{lost}, false},
		{"another line, past others", 15, other, []Proved{between(19, 20)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)}, logstore.Fill{Lines: tc.past})
			b := backendOf(secondsFrom(tc.first, 29), nil)

			o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Covered, Proved: tc.proved}, o)
			chunks, _ := saved(t, reg, row)
			gap, ok := logstore.CoverageOf(chunks, true, nil).GapAt(posAt(12))
			require.True(t, ok)
			assert.Equal(t, tc.gapLost, gap.Lost)
		})
	}
}

// A log emptied under a saved line holds nothing from its second on: the chunk past the
// gap is marked at-beginning, and the gap is lost. With no chunk past it, the demand
// proves its range lost: the log holds no line of it, and the walk crosses it with a
// hole. With no far bound either, at a running log's live end, the range is proved and
// not lost: the read of the next line written finds the rotation.
func TestADemandOverALogEmptiedUnderItsLine(t *testing.T) {
	t.Parallel()
	t.Run("a chunk past the gap", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)}, logstore.Fill{Lines: web1Lines(30, 39)})
		b := web1Backend()
		b.Clear()

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Outcome{Ending: Covered}, o)
		chunks, _ := saved(t, reg, row)
		gap, _ := logstore.CoverageOf(chunks, true, nil).GapAt(posAt(20))
		assert.True(t, gap.Lost)
	})
	t.Run("a chunk past the gap, the log moved", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, movesAfter(1), logstore.Fill{Lines: web1Lines(0, 9)}, logstore.Fill{Lines: web1Lines(30, 39)})
		b := web1Backend()
		b.Clear()

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Outcome{Ending: Replaced}, o)
	})
	t.Run("a far bound", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
		b := web1Backend()
		b.Clear()

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Far: upTo(20), Want: 100, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(9).Next(), To: *upTo(20), Lost: true}}}, o)
	})
	t.Run("the live end", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
		b := web1Backend()
		b.Clear()

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(9).Next(), To: logstore.Newest}}}, o)
	})
}

// x and y share a timestamp, and a reader went on from y. The node rotates x away, so
// the kubelet serves y where x was, and nothing at y's position. The read cannot join:
// it reads the timestamp whole and writes y over what the file holds there, in a chunk
// marked replaced (G47). It does so whether a later line follows or not. Either way it
// first asks the previous log whether the node restarted past y: a later line is one
// the read met in y's place, and a read that met none says nothing of y's instance.
func TestADemandThatCannotJoinReplacesTheTimestamp(t *testing.T) {
	t.Parallel()
	x, y := logstore.Line{Pos: posAt(1), Message: "x"}, logstore.Line{TS: posAt(1).TS, Ord: 1, Message: "y"}
	for name, tc := range map[string]struct {
		log      []string
		requests int
	}{
		"a line after":  {log: []string{stamped(time.Second, "y"), stamped(2*time.Second, "z")}, requests: 3},
		"no line after": {log: []string{stamped(time.Second, "y")}, requests: 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: []logstore.Line{x, y}})
			b := logstest.NewBackend(tc.log...)
			b.Refused = asStatus

			o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: y.Pos, From: passed(y), Want: 100, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Covered}, o)
			chunks, lines := saved(t, reg, row)
			assert.Equal(t, []logstore.Line{{Pos: posAt(1), Message: "y"}}, lines)
			require.Len(t, chunks, 1)
			assert.True(t, chunks[0].Replaced)
			assert.Len(t, b.Requests(), tc.requests)
		})
	}
}

// The node restarted the container before the mirror showed it: the current log is the
// next instance's, which begins past the line the demand goes on from, and the previous
// log holds that line. The read writes nothing and ends Replaced, for the reader to ask
// again once the mirror shows the restart. A fatal failure of the previous log's read
// fails the demand.
func TestADemandOfARestartTheMirrorDoesNotShowWritesNothing(t *testing.T) {
	t.Parallel()
	restarted := func() *logstest.Backend {
		b := backendUpTo(9)
		b.Restart(stamped(12*time.Second, "next"))
		return b
	}
	d := Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll}
	t.Run("restarted", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})

		o, err := handleOn(t, reg, row, restarted()).Cover(t.Context(), d)
		require.NoError(t, err)

		assert.Equal(t, Outcome{Ending: Replaced}, o)
		_, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 9), lines)
	})
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
		b := restarted()
		b.Script(logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})

		_, err := handleOn(t, reg, row, b).Cover(t.Context(), d)

		require.ErrorContains(t, err, "Unauthorized")
	})
}

// A container that waits to start again serves its last instance's log under either
// request, so its previous log shows no restart: a demand saves its lines, however
// long it waits.
func TestADemandOfAWaitingContainersLogSavesItsLines(t *testing.T) {
	t.Parallel()
	waiting := web1Log
	waiting.StartedAt, waiting.Finished, waiting.Waiting = posAt(0).TS, true, true
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) { return waiting, true, nil }
	reg, row := testRegistry(t, noJanitor, locate)
	b := backendUpTo(9)
	b.Wait()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: logstore.Oldest, Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Covered, o.Ending)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(0, 9), lines)
}

// A look for a restart that could not tell is an error, never proof of none: a
// transient failure, or a cancel, which a read ends clean.
func TestALookForARestartThatCannotTellIsAnError(t *testing.T) {
	t.Parallel()
	log := web1Log
	log.StartedAt = posAt(0).TS
	joins := func(logstore.Line) bool { return true }
	restarted := func() *logstest.Backend {
		b := backendUpTo(9)
		b.Restart(web1Text(12))
		return b
	}
	for name, code := range map[string]int{"unavailable": 503, "throttled": 429} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := restarted()
			b.Script(logstest.Answer{Deny: &logstest.Denial{Code: code, Message: name}})

			_, err := restartedPast(t.Context(), kubelet.New(b.Get), log, kubelet.Options{}, nil, joins)

			assert.Equal(t, kubelet.FailTransient, kubelet.FailureKind(err))
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := restartedPast(ctx, kubelet.New(restarted().Get), log, kubelet.Options{}, nil, joins)

		assert.ErrorIs(t, err, context.Canceled)
	})
}

// A look for a restart that the cluster refused, or whose pod is gone, ends the demand
// as the read's own refusal does: it is not the node's answer that it serves no
// previous log, which proves no restart.
func TestADemandWhoseLookForARestartIsRefusedEnds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		refusal kubelet.StatusError
		denied  bool
	}{
		"denied":   {refusal: kubelet.StatusError{Code: 403, Message: "forbidden"}, denied: true},
		"pod gone": {refusal: kubelet.StatusError{Code: 404, Message: "gone", PodGone: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
			b := backendUpTo(9)
			b.Restart(stamped(12*time.Second, "next"))
			get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
				if q.Get("previous") == "true" {
					return nil, &tc.refusal
				}
				return b.Get(ctx, path, q)
			}
			h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(get)})
			require.NoError(t, err)
			t.Cleanup(h.Release)

			o, err := h.Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, Ended, o.Ending)
			assert.ErrorContains(t, o.Cause, tc.refusal.Message)
			rf, _ := refusal.As(o.Cause)
			assert.Equal(t, tc.denied, rf.Code == refusal.CodeDenied)
			_, lines := saved(t, reg, row)
			assert.Equal(t, web1Lines(0, 9), lines)
		})
	}
}

// A demand whose look for a restart could not tell writes nothing, and proves nothing:
// a transient failure fails the try, which the caller's tries judge, and the demand's
// own end ends it.
func TestADemandWhoseLookForARestartCannotTellWritesNothing(t *testing.T) {
	t.Parallel()
	restarted := func() *logstest.Backend {
		b := backendUpTo(9)
		b.Restart(stamped(12*time.Second, "next"))
		return b
	}
	d := Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll}
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
		b := restarted()
		b.Script(logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 503, Message: "unavailable"}})

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.Empty(t, o.Proved)
		_, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 9), lines)
	})
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
		b := restarted()
		ctx, cancel := context.WithCancel(t.Context())
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			if q.Get("previous") == "true" {
				cancel()
			}
			return b.Get(ctx, path, q)
		}
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(get)})
		require.NoError(t, err)
		t.Cleanup(h.Release)

		_, err = h.Cover(ctx, d)

		require.ErrorIs(t, err, context.Canceled)
		_, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 9), lines)
	})
}

// The node's clock was set back between two instances: the one before wrote through
// 10:00:09, and the current one started at 10:00:04. The previous log holds lines past
// the current instance's start, but none past the second the one before finished in,
// so the demand saves the current instance's lines (G14).
func TestADemandAfterAClockSetBackBetweenInstancesSavesItsLines(t *testing.T) {
	t.Parallel()
	current := web1Log
	current.StartedAt, current.PreviousFinishedAt = posAt(4).TS, posAt(9).TS
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) { return current, true, nil }
	reg, row := testRegistry(t, noJanitor, locate)
	b := backendUpTo(9)
	b.Restart(stamped(4*time.Second, "next"))

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(0), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Covered, o.Ending)
	_, lines := saved(t, reg, row)
	assert.Equal(t, []logstore.Line{{Pos: posAt(4), Message: "next"}}, lines)
}

// The mirror shows instance A running, which wrote only in the second it started in,
// while the node already runs B, which wrote at 10:00:09.9 and 10:00:10.1. A demand for
// one line is served B's first, and the mirror shows A finished at 10:00:09 before the
// write: the read writes nothing and ends Replaced. The reader's next ask, under the
// finish, finds B's line past it in the current log and writes nothing either (G25).
func TestADemandWhoseInstanceFinishesDuringTheReadWritesNoLineOfTheNext(t *testing.T) {
	t.Parallel()
	running := web1Log
	running.StartedAt = posAt(9).TS
	finished := running
	finished.Finished, finished.Waiting, finished.FinishedAt = true, true, posAt(9).TS
	backend := func() *logstest.Backend {
		b := backendUpTo(9)
		b.Restart(stamped(9900*time.Millisecond, "b 1"), stamped(10100*time.Millisecond, "b 2"))
		return b
	}
	d := Demand{At: logstore.Oldest, Want: 1, Keep: keepAll}
	for name, tc := range map[string]struct {
		opened   kubelet.Log
		requests int
	}{
		// The read, and the previous log's, which holds no line past A's start.
		"learned during the read": {opened: running, requests: 2},
		// The read, and the current log's from past A's finish.
		"known at the read's start": {opened: finished, requests: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var located atomic.Int32
			locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
				if located.Add(1) == 1 {
					return tc.opened, true, nil
				}
				return finished, true, nil
			}
			reg, row := testRegistry(t, noJanitor, locate)
			b := backend()

			o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
			require.NoError(t, err)

			assert.Equal(t, Outcome{Ending: Replaced}, o)
			_, lines := saved(t, reg, row)
			assert.Empty(t, lines)
			assert.Len(t, b.Requests(), tc.requests)
		})
	}
}

// The node restarted the container before the mirror showed it, and the log the demand
// reads holds no line past the one it goes on from up to its far bound: the current log
// is the next instance's, which has written nothing yet, or the previous log is a later
// instance's, the node having restarted twice. Either log empty says nothing of the
// instance's: the read proves no range lost, writes nothing and ends Replaced. A
// previous log whose finish the mirror does not give proves no restart: the read ends
// Covered. A fatal failure of the check fails the demand.
func TestAnEmptyReadOfARestartTheMirrorDoesNotShowProvesNoLoss(t *testing.T) {
	t.Parallel()
	previous := func(finishedAt int64) Locate {
		log := web1Log
		log.Previous, log.Finished, log.FinishedAt = true, true, finishedAt
		return func(context.Context, Instance) (kubelet.Log, bool, error) { return log, true, nil }
	}
	finished := posAt(9).TS + int64(500*time.Millisecond)
	restarted := func() *logstest.Backend {
		b := backendUpTo(9)
		b.Restart()
		return b
	}
	restartedTwice := func() *logstest.Backend {
		b := backendUpTo(9)
		b.Restart(stamped(12*time.Second, "next"))
		b.Restart(stamped(15*time.Second, "after"))
		return b
	}
	d := Demand{At: posAt(9), From: passed(web1Line(9)), Far: new(logstore.EndOf(posAt(9).TS)), Want: 100, Keep: keepAll}
	for name, tc := range map[string]struct {
		locate Locate
		b      *logstest.Backend
		want   Ending
	}{
		"the current log":               {locate: servesWeb1, b: restarted(), want: Replaced},
		"a previous log":                {locate: previous(finished), b: restartedTwice(), want: Replaced},
		"a previous log with no finish": {locate: previous(0), b: restartedTwice(), want: Covered},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, tc.locate, logstore.Fill{Lines: web1Lines(0, 9)})

			o, err := handleOn(t, reg, row, tc.b).Cover(t.Context(), d)
			require.NoError(t, err)

			assert.Equal(t, tc.want, o.Ending)
			if tc.want == Replaced {
				assert.Empty(t, o.Proved)
				_, lines := saved(t, reg, row)
				assert.Equal(t, web1Lines(0, 9), lines)
			}
		})
	}
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, previous(finished), logstore.Fill{Lines: web1Lines(0, 9)})
		b := restartedTwice()
		b.Script(logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})

		_, err := handleOn(t, reg, row, b).Cover(t.Context(), d)

		require.ErrorContains(t, err, "Unauthorized")
	})
}

// The chunk past a demand's gap begins with a line the kubelet serves as another: the
// read writes up to it, links nothing up, and replaces that timestamp.
func TestADemandWhoseNextChunksLineIsAnotherReplacesItsTimestamp(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)},
		logstore.Fill{Lines: []logstore.Line{{Pos: posAt(20), Message: "old"}}})

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), Demand{At: posAt(9), From: passed(web1Line(9)), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(9, 10), between(19, 20)}}, o)
	chunks, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(0, 20), lines)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(19)}, {From: posAt(20), To: posAt(20)}}, logstore.CoverageOf(chunks, true, nil).Spans)
}

// A replacement whose read fails is tried again, the gap read again whole; one whose
// write finds the instance moved ends Replaced.
func TestAReplacementThatFailsOrMovesWritesNothing(t *testing.T) {
	t.Parallel()
	x, y := logstore.Line{Pos: posAt(1), Message: "x"}, logstore.Line{TS: posAt(1).TS, Ord: 1, Message: "y"}
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: []logstore.Line{x, y}})
		b := logstest.NewBackend(stamped(time.Second, "y"))
		// The read, the previous log's, which holds no restart, then the replacement.
		b.Script(logstest.Answer{}, logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 500, Message: "broke"}})
		b.Refused = asStatus

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: y.Pos, From: passed(y), Want: 100, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		_, lines := saved(t, reg, row)
		assert.Equal(t, []logstore.Line{x, y}, lines)
	})
	t.Run("moved", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, movesAfter(1), logstore.Fill{Lines: []logstore.Line{x, y}})
		b := logstest.NewBackend(stamped(time.Second, "y"))
		b.Refused = asStatus

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: y.Pos, From: passed(y), Want: 100, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Outcome{Ending: Replaced}, o)
	})
}

// A replacement whose read is refused or cancelled, or whose write the file fails,
// fails the demand with that error.
func TestAReplacementThatCannotReadOrWriteFails(t *testing.T) {
	t.Parallel()
	x, y := logstore.Line{Pos: posAt(1), Message: "x"}, logstore.Line{TS: posAt(1).TS, Ord: 1, Message: "y"}
	d := Demand{At: y.Pos, From: passed(y), Want: 100, Keep: keepAll}
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: []logstore.Line{x, y}})
		b := logstest.NewBackend(stamped(time.Second, "y"))
		b.Script(logstest.Answer{}, logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})
		b.Refused = asStatus

		_, err := handleOn(t, reg, row, b).Cover(t.Context(), d)

		require.ErrorContains(t, err, "Unauthorized")
	})
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: []logstore.Line{x, y}})
		ctx, cancel := context.WithCancel(t.Context())
		b := logstest.NewBackend(stamped(time.Second, "y"))
		b.Refused = asStatus
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(cancelAfter(b.Get, 3, cancel))})
		require.NoError(t, err)
		t.Cleanup(h.Release)

		_, err = h.Cover(ctx, d)

		require.ErrorIs(t, err, context.Canceled)
	})
	t.Run("refused, then cancelled", func(t *testing.T) {
		t.Parallel()
		reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: []logstore.Line{x, y}})
		ctx, cancel := context.WithCancel(t.Context())
		b := logstest.NewBackend(stamped(time.Second, "y"))
		b.Script(logstest.Answer{}, logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})
		b.Refused = asStatus
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(cancelAfter(b.Get, 3, cancel))})
		require.NoError(t, err)
		t.Cleanup(h.Release)

		_, err = h.Cover(ctx, d)

		require.ErrorContains(t, err, "Unauthorized")
	})
	t.Run("the file fails", func(t *testing.T) {
		t.Parallel()
		file, row := testFile(t, noJanitor)
		_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: []logstore.Line{x, y}}})
		require.NoError(t, err)
		calls := 0
		locate := func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
			// One locate before the GET, and one before the replacement's write.
			if calls++; calls == 2 {
				assert.NoError(t, file.Close())
			}
			return servesWeb1(ctx, inst)
		}
		reg := NewRegistry(file, locate, nil, DefaultTiming)
		t.Cleanup(func() { _ = reg.Close() })

		b := logstest.NewBackend(stamped(time.Second, "y"))
		b.Refused = asStatus

		_, err = handleOn(t, reg, row, b).Cover(t.Context(), d)

		require.ErrorIs(t, err, logstore.ErrClosed)
	})
}

// A finished instance read to its last line has its newest chunk at-end. A second
// demand past it sends no request (G21).
func TestADemandPastAFinishedInstancesEndSendsNoRequest(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesFinishedWeb1)
	b := web1Backend()
	h := handleOn(t, reg, row, b)
	_, err := h.Cover(t.Context(), Demand{At: from(50), Want: 100, Keep: keepAll})
	require.NoError(t, err)
	h.Walked()
	chunks, _ := saved(t, reg, row)
	require.Len(t, chunks, 1)
	require.True(t, chunks[0].AtEnd)

	o, err := h.Cover(t.Context(), Demand{At: posAt(59), From: passed(web1Line(59)), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered}, o)
	assert.Len(t, b.Requests(), 1)
}

// A locate that answers another server is kept for the demand's caller, though the
// read that asked drops it: a status is then taken as not answering for the instance.
// A follow's locate, which has no caller, is kept for none.
func TestALocateThatAnswersAnotherServerIsKeptForItsCaller(t *testing.T) {
	t.Parallel()
	moved := fmt.Errorf("resolving: %w", cluster.ErrIdentityMismatch)
	reg, row := testRegistry(t, noJanitor, func(context.Context, Instance) (kubelet.Log, bool, error) {
		return kubelet.Log{}, false, moved
	})
	var move kubelet.ServerMove
	h, err := reg.Handle(row, web1, Caller{Move: &move})
	require.NoError(t, err)
	t.Cleanup(h.Release)

	assert.False(t, h.s.answersInstance(t.Context(), nil, web1Log))
	require.NoError(t, move.Err())
	assert.False(t, h.s.answersInstance(t.Context(), h, web1Log))

	assert.Equal(t, moved, move.Err())
}
