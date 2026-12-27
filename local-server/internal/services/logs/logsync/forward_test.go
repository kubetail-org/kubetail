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
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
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

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: logstore.Oldest.Next(), To: posAt(0).Prev()}}}, o)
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
