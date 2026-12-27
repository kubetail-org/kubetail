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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// after is a Locate that runs do once the backend has answered gets GETs, before it
// finds web1 where web1Log says.
func after(b *logstest.Backend, gets int, do func()) Locate {
	return func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
		if len(b.Requests()) == gets {
			do()
		}
		return servesWeb1(ctx, inst)
	}
}

// older is a demand going older from at for want lines, every line kept.
func older(at logstore.Pos, want int) Demand {
	return Demand{At: at, Dir: logline.Older, Want: want, Keep: keepAll}
}

// servesFinishedWeb1 is a Locate that finds web1 finished, where web1Log says.
func servesFinishedWeb1(context.Context, Instance) (kubelet.Log, bool, error) {
	finished := web1Log
	finished.Finished = true
	return finished, true, nil
}

// On an empty file, a demand going older from the log's end that wants ten lines reads
// one tailLines window of eleven, which leaves the moment it began in to the next
// window: one chunk of 10:00:50 to 10:00:59, and the rest a live gap. It proves the
// range past the window's newest line.
func TestADemandOlderOffTheEndReadsOneTailLinesWindow(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(59).Next(), To: logstore.Newest.Prev()}}}, o)
	chunks, lines := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.False(t, chunks[0].AtBeginning)
	assert.False(t, chunks[0].AtEnd)
	assert.Equal(t, web1Lines(50, 59), lines)
	// The first request finds the log's first line.
	require.Len(t, b.Requests(), 2)
	assert.Equal(t, "11", b.Requests()[1].Get("tailLines"))
}

// A finished instance's window off the end marks its newest chunk at-end.
func TestADemandOlderOffAFinishedLogsEndMarksItsChunkAtEnd(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesFinishedWeb1)

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	chunks, _ := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.True(t, chunks[0].AtEnd)
	assert.Equal(t, posAt(59), chunks[0].To)
}

// With 10:00:50 to 10:00:59 saved, a demand going older from 10:00:50 reads a window
// of time that ends at that line, and links up to it: one span from 10:00:40 to
// 10:00:59. The link records the range between, but the demand proves it too.
func TestADemandOlderUnderASavedLineLinksUpToIt(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
	b := web1Backend()
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(49, 50)}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(40), To: posAt(59)}}, spansOf(t, reg, row))
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(40, 59), lines)
	require.Len(t, b.Requests(), 2)
	assert.Equal(t, "2026-10-18T10:00:40Z", b.Requests()[1].Get("sinceTime"))
	assert.False(t, b.Requests()[1].Has("tailLines"))
}

// A demand older from a line the file no longer holds joins it by its sum, and writes
// the window alone.
func TestADemandOlderJoinsALineTheFileNoLongerHolds(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(49, 50)}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(40), To: posAt(49)}}, spansOf(t, reg, row))
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(40, 49), lines)
}

// A window that takes every line down to the demand's far bound ends the read: it
// proves the range from the bound to its oldest line, and the range past its newest.
func TestADemandOlderThatReachesItsFarBoundProvesTheRangeDownToIt(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	d := older(*upTo(59), 100)
	d.Far = &logstore.Pos{TS: posAt(54).TS + int64(500*time.Millisecond), Ord: -1}

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), d)
	require.NoError(t, err)

	want := []Proved{{From: *d.Far, To: posAt(55).Prev()}, {From: posAt(59).Next(), To: upTo(59).Prev()}}
	assert.Equal(t, Outcome{Ending: Covered, Proved: want}, o)
	chunks, lines := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.False(t, chunks[0].AtBeginning, "a far bound says nothing of the log's first line")
	assert.Equal(t, web1Lines(55, 59), lines)
}

// With 10:00:00 to 10:00:11 saved, a demand older from before 10:00:20 reads one window
// down to the saved line 10:00:11, and links down to it: one span from 10:00:00 to
// 10:00:19.
func TestADemandOlderThatReachesTheChunkBelowLinksDownToIt(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 11)})
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(from(20), 100))
	require.NoError(t, err)

	want := []Proved{between(11, 12), {From: posAt(19).Next(), To: from(20).Prev()}}
	assert.Equal(t, Outcome{Ending: Covered, Proved: want}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(19)}}, spansOf(t, reg, row))
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(0, 19), lines)
	assert.Equal(t, "2026-10-18T10:00:11Z", b.Requests()[0].Get("sinceTime"))
}

// A window that reaches the log's first line marks its chunk at-beginning, and proves
// the range before that line.
func TestADemandOlderThatReachesTheLogsFirstLineMarksItsChunkAtBeginning(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), older(from(5), 100))
	require.NoError(t, err)

	want := []Proved{{From: logstore.Oldest, To: posAt(0).Prev()}, {From: posAt(4).Next(), To: from(5).Prev()}}
	assert.Equal(t, Outcome{Ending: Covered, Proved: want}, o)
	chunks, lines := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.True(t, chunks[0].AtBeginning)
	assert.Equal(t, web1Lines(0, 4), lines)
}

// A demand older over a range that holds no line writes nothing, and proves the range.
func TestADemandOlderOverNoLineProvesItsRange(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	d := older(fromHalfPast(20), 100)
	d.Far = &logstore.Pos{TS: posAt(20).TS + int64(200*time.Millisecond), Ord: -1}

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: *d.Far, To: fromHalfPast(20).Prev()}}}, o)
	chunks, _ := saved(t, reg, row)
	assert.Empty(t, chunks)
}

// A demand older from the line a chunk marked at-beginning starts with sends no
// request, and proves the range before that line: the walk ends there though the
// janitor evicts the chunk.
func TestADemandOlderBeforeTheLogsBeginningSendsNoRequest(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9), AtBeginning: true})
	b := web1Backend()
	d := older(posAt(0), 10)
	d.From = passed(web1Line(0))

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: logstore.Oldest, To: posAt(0).Prev()}}}, o)
	assert.Empty(t, b.Requests())
}

// A backward read locates its instance before every GET, and again before its write.
func TestADemandOlderLocatesBeforeEveryGET(t *testing.T) {
	t.Parallel()
	calls := 0
	locate := func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
		calls++
		return servesWeb1(ctx, inst)
	}
	reg, row := testRegistry(t, noJanitor, locate)
	b := web1Backend()

	_, err := handleOn(t, reg, row, b).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	// One before the read, one before each GET and one before the write.
	assert.Equal(t, len(b.Requests())+2, calls)
}

// A mirror that cannot be read, before the read, before a GET or before the write,
// fails the demand, which writes nothing.
func TestADemandOlderFailsWhenItCannotLocateItsInstance(t *testing.T) {
	t.Parallel()
	closed := errors.New("mirror closed")
	// Each fails once the backend has answered so many GETs.
	for name, gets := range map[string]int{"before the read": 0, "before a GET": 1, "before the write": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := web1Backend()
			locate := func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
				if len(b.Requests()) == gets {
					return kubelet.Log{}, false, closed
				}
				return servesWeb1(ctx, inst)
			}
			reg, row := testRegistry(t, noJanitor, locate)

			_, err := handleOn(t, reg, row, b).Cover(t.Context(), older(logstore.Newest, 10))

			require.ErrorIs(t, err, closed)
			chunks, _ := saved(t, reg, row)
			assert.Empty(t, chunks)
		})
	}
}

// A demand older whose context ends during its write ends with its context's error,
// though the write goes through.
func TestADemandOlderCancelledDuringItsWriteEndsWithTheContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := web1Backend()
	// Before the write: the read's two GETs are done.
	reg, row := testRegistry(t, noJanitor, after(b, 2, cancel))

	_, err := handleOn(t, reg, row, b).Cover(ctx, older(logstore.Newest, 10))

	require.ErrorIs(t, err, context.Canceled)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(50, 59), lines)
}

// A fatal answer is the demand's error.
func TestAFatalAnswerFailsADemandOlder(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	b.Script(logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})

	_, err := handleOn(t, reg, row, b).Cover(t.Context(), older(logstore.Newest, 10))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Unauthorized")
}

// A demand older whose context ends during its read writes nothing, and ends with its
// context's error.
func TestADemandOlderCancelledDuringItsReadWritesNothing(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := web1Backend()
	// Before the window's GET: the probe for the first line is done.
	reg, row := testRegistry(t, noJanitor, after(b, 1, cancel))

	_, err := handleOn(t, reg, row, b).Cover(ctx, older(logstore.Newest, 10))

	require.ErrorIs(t, err, context.Canceled)
	chunks, _ := saved(t, reg, row)
	assert.Empty(t, chunks)
}

// A read writes the lines its demand's Keep rejects too: Keep counts what fills a page,
// and the file holds every line the kubelet served.
func TestADemandOlderWritesTheLinesItsKeepRejects(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	d := older(logstore.Newest, 10)
	d.Keep = func(int64, string) bool { return false }

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), d)
	require.NoError(t, err)

	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(50, 59), lines)
}

// A log emptied between the read's GETs holds no line older than the demand: it
// writes nothing, and proves the range down to the log's beginning.
func TestADemandOlderOverALogEmptiedUnderItProvesItsRange(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	// Before the window's GET: the probe for the first line is done.
	reg, row := testRegistry(t, noJanitor, after(b, 1, b.Clear))

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: logstore.Oldest, To: logstore.Newest.Prev()}}}, o)
	chunks, _ := saved(t, reg, row)
	assert.Empty(t, chunks)
}
