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
	"net/http"
	"net/url"
	"slices"
	"sync"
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
// window: 10:00:50 to 10:00:59. That is ten, one short of eleven, so a window of time
// follows, sized at the first window's rate for the one line missing: two seconds,
// 10:00:47 to 10:00:49. It links up to the first, and the rest is a live gap. The
// demand proves the range past the newest line, and the one between the windows.
func TestADemandOlderOffTheEndReadsATailLinesWindowThenWindowsOfTime(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	want := []Proved{between(49, 50), {From: posAt(59).Next(), To: logstore.Newest.Prev()}}
	assert.Equal(t, Outcome{Ending: Covered, Proved: want}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(47), To: posAt(59)}}, spansOf(t, reg, row))
	chunks, lines := saved(t, reg, row)
	for _, c := range chunks {
		assert.False(t, c.AtBeginning)
		assert.False(t, c.AtEnd)
	}
	assert.Equal(t, web1Lines(47, 59), lines)
	// The first request finds the log's first line.
	require.Len(t, b.Requests(), 3)
	assert.Equal(t, "11", b.Requests()[1].Get("tailLines"))
	assert.Equal(t, "2026-10-18T10:00:47Z", b.Requests()[2].Get("sinceTime"))
}

// A finished instance's first window off the end marks its newest chunk at-end, and no
// other window marks one (G21).
func TestADemandOlderOffAFinishedLogsEndMarksItsChunkAtEnd(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesFinishedWeb1)

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	chunks, _ := saved(t, reg, row)
	require.Len(t, chunks, 2)
	for _, c := range chunks {
		assert.Equal(t, c.To == posAt(59), c.AtEnd, "chunk to %v", c.To)
	}
}

// A finished instance whose one line the tailLines window off the end leaves out, as
// the moment it began in, marks the chunk the next window writes it in at-end and
// at-beginning (G21).
func TestADemandOlderOffAFinishedLogOfOneLineMarksItsChunkAtEnd(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesFinishedWeb1)

	_, err := handleOn(t, reg, row, backendOf([]int{30}, nil)).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	chunks, lines := saved(t, reg, row)
	assert.Equal(t, []logstore.Line{web1Line(30)}, lines)
	require.Len(t, chunks, 1)
	assert.True(t, chunks[0].AtEnd)
	assert.True(t, chunks[0].AtBeginning)
}

// With 10:00:50 to 10:00:59 saved, a demand going older from 10:00:50 for ten lines
// reads a window of time that ends at that line, and links up to it. The window is
// sized from the rate of the saved lines above, a line a second, for eleven lines and
// half again: fifteen seconds, which hold enough. One span from 10:00:35 to 10:00:59.
// The link records the range between, but the demand proves it too.
func TestADemandOlderUnderASavedLineLinksUpToIt(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
	b := web1Backend()
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(49, 50)}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(35), To: posAt(59)}}, spansOf(t, reg, row))
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(35, 59), lines)
	require.Len(t, b.Requests(), 2)
	assert.Equal(t, "2026-10-18T10:00:35Z", b.Requests()[1].Get("sinceTime"))
	assert.False(t, b.Requests()[1].Has("tailLines"))
}

// With too few saved lines above the gap to measure a rate, the first window of time
// reaches back ten seconds.
func TestADemandOlderUnderTooFewSavedLinesReachesBackTenSeconds(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(55, 59)})
	b := web1Backend()
	d := older(posAt(55), 10)
	d.From = passed(web1Line(55))

	_, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, "2026-10-18T10:00:45Z", b.Requests()[1].Get("sinceTime"))
}

// A demand older from a line the file no longer holds joins it by its sum, and writes
// the windows alone: ten seconds back, which hold ten lines, one short, then two more.
func TestADemandOlderJoinsALineTheFileNoLongerHolds(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(39, 40), between(49, 50)}}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(38), To: posAt(49)}}, spansOf(t, reg, row))
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(38, 49), lines)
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

	// One before the read, one before each GET and one before each of its two windows'
	// writes.
	assert.Equal(t, len(b.Requests())+3, calls)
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
// though the write goes through (G35).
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

// cancelAfter is get, which calls cancel once it has answered its nth GET, before the
// read takes the GET's lines.
func cancelAfter(get kubelet.Getter, n int, cancel func()) kubelet.Getter {
	gets := 0
	return func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		body, err := get(ctx, path, q)
		if gets++; gets == n {
			cancel()
		}
		return body, err
	}
}

// A demand older whose context ends inside a window stops its read only once the window
// has ended: the window is written, no GET follows, though the file holds only ten of
// the eleven lines the demand wants, and the demand ends with its context's error
// (G35).
func TestADemandOlderCancelledInsideAWindowStopsWhenTheWindowEnds(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	// Inside the tailLines window: the probe for the first line is done.
	h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(cancelAfter(b.Get, 2, cancel))})
	require.NoError(t, err)
	defer h.Release()

	_, err = h.Cover(ctx, older(logstore.Newest, 10))

	require.ErrorIs(t, err, context.Canceled)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(50, 59), lines)
	assert.Len(t, b.Requests(), 2)
}

// A demand older whose context ends while the read locates its instance before a GET
// sends no GET, writes nothing, and ends with its context's error (G35).
func TestADemandOlderCancelledWhileItLocatesBeforeAGETSendsNone(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := web1Backend()
	// Before the tailLines window's GET: the probe for the first line is done.
	reg, row := testRegistry(t, noJanitor, after(b, 1, cancel))

	_, err := handleOn(t, reg, row, b).Cover(ctx, older(logstore.Newest, 10))

	require.ErrorIs(t, err, context.Canceled)
	chunks, _ := saved(t, reg, row)
	assert.Empty(t, chunks)
	assert.Len(t, b.Requests(), 1)
}

// A demand older whose context ends inside a window that is then cut part way writes
// the island, and sends no GET for the window that would replace it (G35).
func TestADemandOlderCancelledInsideACutWindowSendsNoGETAfter(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
	b := backendOf(secondsFrom(0, 59), map[int]int{36: 100})
	// Inside the window from 10:00:35, which a hundred lines at 10:00:36 cut.
	h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(cancelAfter(b.Get, 2, cancel))})
	require.NoError(t, err)
	defer h.Release()
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	_, err = h.Cover(ctx, d)

	require.ErrorIs(t, err, context.Canceled)
	assert.Len(t, b.Requests(), 2)
	spans := spansOf(t, reg, row)
	require.Len(t, spans, 2)
	assert.Equal(t, posAt(35), spans[0].From)
	assert.Equal(t, logstore.Span{From: posAt(50), To: posAt(59)}, spans[1])
}

// A read writes the lines its demand's Keep rejects too: Keep counts what fills a page,
// and the file holds every line the kubelet served. With no line kept, the read goes
// back to the log's first line.
func TestADemandOlderWritesTheLinesItsKeepRejects(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	d := older(logstore.Newest, 10)
	d.Keep = func(int64, string) bool { return false }

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(59)}}, spansOf(t, reg, row))
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(0, 59), lines)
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

// backendOf is a log of the given seconds past 10:00, one line each, saying as web-1's
// line at that second does, then extra lines at each second extras names.
func backendOf(seconds []int, extras map[int]int) *logstest.Backend {
	b := logstest.NewBackend()
	for _, n := range seconds {
		b.Add(stamped(time.Duration(n)*time.Second, web1Line(n).Message))
		for i := range extras[n] {
			b.Add(stamped(time.Duration(n)*time.Second+time.Duration(i+1)*time.Millisecond, fmt.Sprintf("burst %d", i)))
		}
	}
	b.Refused = asStatus
	return b
}

// secondsFrom is the seconds from first to last.
func secondsFrom(first, last int) []int {
	var out []int
	for n := first; n <= last; n++ {
		out = append(out, n)
	}
	return out
}

// A demand for 20 lines before 10:00:59 leaves at least 21 saved lines ending at
// 10:00:59, in one span (G18).
func TestADemandOlderLeavesWhatItWantsInOneSpan(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), older(*upTo(59), 20))
	require.NoError(t, err)

	spans := spansOf(t, reg, row)
	require.Len(t, spans, 1)
	assert.Equal(t, posAt(59), spans[0].To)
	_, lines := saved(t, reg, row)
	assert.GreaterOrEqual(t, len(lines), 21)
}

// With 10:00:50 to 10:00:59 saved, the first window of time reaches back fifteen
// seconds. A hundred lines at 10:00:36 make it far busier than planned, so it is cut
// in that second, and what it read before that second is an island linked to nothing.
// The window that replaces it reads from 10:00:37, and holds enough. The island claims
// no line it did not read whole, and none of the second it was cut in (G18, G23).
func TestADemandOlderLeavesAnIslandOfAWindowCutPartWay(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
	b := backendOf(secondsFrom(0, 59), map[int]int{36: 100})
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{between(49, 50)}}, o)
	spans := spansOf(t, reg, row)
	require.Len(t, spans, 2)
	assert.Equal(t, logstore.Span{From: posAt(35), To: posAt(35)}, spans[0], "the island ends before the busy second")
	assert.Equal(t, logstore.Span{From: posAt(37), To: posAt(59)}, spans[1])
	require.Len(t, b.Requests(), 3)
	assert.Equal(t, "2026-10-18T10:00:35Z", b.Requests()[1].Get("sinceTime"))
	assert.Equal(t, "2026-10-18T10:00:37Z", b.Requests()[2].Get("sinceTime"))
}

// An island the file fails to write fails the demand.
func TestADemandOlderFailsWhenTheFileFailsAnIslandsWrite(t *testing.T) {
	t.Parallel()
	b := backendOf(secondsFrom(0, 59), map[int]int{36: 100})
	file, row := testFile(t, noJanitor)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(50, 59)}}, false)
	require.NoError(t, err)
	var once sync.Once
	locate := func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
		// The window cut part way has been read: the file goes before its island's write.
		if len(b.Requests()) == 2 {
			once.Do(func() { assert.NoError(t, file.Close()) })
		}
		return servesWeb1(ctx, inst)
	}
	reg := NewRegistry(file, locate, nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	_, err = handleOn(t, reg, row, b).Cover(t.Context(), d)

	require.ErrorIs(t, err, logstore.ErrClosed)
}

// With 10:00:50 to 10:00:59 saved and no line from 10:00:30 to 10:00:49, the first
// window holds no line but the one it goes on from: it writes nothing. The window older
// than it reaches the log's first line, links up over it, and marks its chunk
// at-beginning: one span from 10:00:00 (G18, G21).
func TestADemandOlderLinksUpOverAnEmptyWindow(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
	b := backendOf(append(secondsFrom(0, 29), secondsFrom(50, 59)...), nil)
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	want := []Proved{{From: logstore.Oldest, To: posAt(0).Prev()}, between(29, 50)}
	assert.Equal(t, Outcome{Ending: Covered, Proved: want}, o)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(59)}}, spansOf(t, reg, row))
	chunks, _ := saved(t, reg, row)
	for _, c := range chunks {
		assert.Equal(t, c.From == posAt(0), c.AtBeginning, "chunk from %v", c.From)
	}
	// The probe for the first line, then two windows.
	assert.Len(t, b.Requests(), 3)
}

// With a test that keeps one line a minute, a demand for 3 lines reads back until the
// span that ends at the log's last line holds 4 kept lines. The tailLines window off
// the end keeps none, and a window stopped part way stays an island below the span
// (G18, G19).
func TestADemandOlderWithASparseGrepReadsUntilItHoldsOneMore(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := backendOf(secondsFrom(0, 599), nil)
	d := older(logstore.Newest, 3)
	everyMinute := func(ts int64, _ string) bool { return time.Unix(0, ts).Second() == 0 }
	d.Keep = everyMinute

	_, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	spans := spansOf(t, reg, row)
	require.NotEmpty(t, spans)
	newest := spans[len(spans)-1]
	assert.Equal(t, posAt(599), newest.To)
	_, lines := saved(t, reg, row)
	kept := 0
	for _, l := range lines {
		if l.Pos.Compare(newest.From) >= 0 && everyMinute(l.TS, l.Message) {
			kept++
		}
	}
	assert.GreaterOrEqual(t, kept, 4)
}

// On an empty file, a demand going older from the log's end whose query's bytes run out
// inside its first window, the tailLines window off the end, ends Cut after that
// window, at its oldest line: 10:00:51, since the window leaves out the moment it began
// in. The window is saved (G24).
func TestADemandOlderWhoseLimitsRunOutInsideAWindowEndsCutAfterIt(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()

	o, err := limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{Query: 200, MinWindow: 256})).Cover(t.Context(), older(logstore.Newest, 100))
	require.NoError(t, err)

	want := Outcome{Ending: Cut, Edge: new(posAt(51)), Cause: errSpent, Proved: []Proved{{From: posAt(59).Next(), To: logstore.Newest.Prev()}}}
	assert.Equal(t, want, o)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(51, 59), lines)
	require.Len(t, b.Requests(), 2)
	assert.Equal(t, "10", b.Requests()[1].Get("tailLines"))
}

// On an empty file, a demand going older from the end of a log whose last twelve lines
// are all at 10:00:50 spends its query's bytes on a tailLines window of ten of them,
// which sends none. It reads that moment whole with the one-second window, saves it, and
// ends Cut at its first line (G24).
func TestADemandOlderWhoseFirstWindowHoldsOneMomentEndsCutAtItsFirstLine(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := backendOf([]int{30}, nil)
	var moment []logstore.Line
	for i := range 12 {
		l := logstore.Line{TS: posAt(50).TS, Ord: i, Message: fmt.Sprintf("same %d", i)}
		moment = append(moment, l)
		b.Add(stamped(50*time.Second, l.Message))
	}

	o, err := limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{Query: 200, MinWindow: 256})).Cover(t.Context(), older(logstore.Newest, 100))
	require.NoError(t, err)

	want := Outcome{Ending: Cut, Edge: new(posAt(50)), Cause: errSpent, Proved: []Proved{{From: moment[11].Pos.Next(), To: logstore.Newest.Prev()}}}
	assert.Equal(t, want, o)
	_, lines := saved(t, reg, row)
	assert.Equal(t, moment, lines)
	require.Len(t, b.Requests(), 3)
	assert.Equal(t, "10", b.Requests()[1].Get("tailLines"))
	assert.Equal(t, "2026-10-18T10:00:49Z", b.Requests()[2].Get("sinceTime"))
}

// With 10:00:50 to 10:00:59 saved and no line from 10:00:30 to 10:00:49, a demand going
// older from 10:00:50 that has sent its GETs once the first window ends is cut at
// that window's start, 10:00:35: the window held no line but the one it goes on from.
// It proves the window (G19, G24).
func TestADemandOlderCutAfterAnEmptyWindowEndsAtItsStart(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
	b := backendOf(append(secondsFrom(0, 29), secondsFrom(50, 59)...), nil)
	d := older(posAt(50), 10)
	d.From = passed(web1Line(50))

	o, err := limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{Gets: 2, Query: 1 << 20})).Cover(t.Context(), d)
	require.NoError(t, err)

	edge := posAt(35)
	assert.Equal(t, Outcome{Ending: Cut, Edge: &edge, Cause: errSpent, Proved: []Proved{{From: edge, To: posAt(50).Prev()}}}, o)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(50, 59), lines)
	require.Len(t, b.Requests(), 2)
	assert.Equal(t, "2026-10-18T10:00:35Z", b.Requests()[1].Get("sinceTime"))
}

// A backward read cut before any window completed ends Cut with no edge and proves
// nothing: the page cannot tell where to cut, and fails.
func TestABackwardReadCutBeforeAnyWindowHasNoEdge(t *testing.T) {
	t.Parallel()
	b := &backwardRead{}

	assert.Equal(t, Outcome{Ending: Cut, Cause: errSpent}, b.cut(&kubelet.Read{Short: true}))
}

// With 10:00:50 to 10:00:59 saved, a demand going older from 10:00:50 over a log that
// holds over a kilobyte at 10:00:45, the loud limit, saves the lines above that second
// and ends Cut, too loud, at its top. It proves the second up to the oldest line it
// saved, which the walk to the edge passes over (G23).
func TestADemandOlderThatMeetsALoudSecondEndsCutAtItsTop(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
	b := backendOf(secondsFrom(0, 59), map[int]int{45: 100})
	d := older(posAt(50), 100)
	d.From = passed(web1Line(50))

	o, err := limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{Second: 1000, Query: 1 << 20})).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Cut, o.Ending)
	loud, ok := errors.AsType[kubelet.LoudSecond](o.Cause)
	require.True(t, ok, "the cause is %v", o.Cause)
	assert.Equal(t, at(45*time.Second), loud.At)
	edge := posAt(45)
	assert.Equal(t, &edge, o.Edge)
	assert.Equal(t, Proved{From: edge, To: posAt(46).Prev()}, o.Proved[0])
	spans := spansOf(t, reg, row)
	assert.Equal(t, logstore.Span{From: posAt(46), To: posAt(59)}, spans[len(spans)-1])
}

// With 10:00:50 to 10:00:59 saved, a demand going older from 10:00:50 that one window
// fills gives back to the query's pool, as the window ends, what the stream reserved
// and did not spend: the pool holds what it began with and the stream's allowance,
// less what the stream downloaded (G24).
func TestADemandOlderGivesBackWhatItDidNotSpend(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
	q := kubelet.Quota{Second: 1 << 20, Stream: 1 << 20, Gets: 16, Query: 4 << 20, Window: 1 << 20, MinWindow: 1, Part: 64}
	l := kubelet.QueryLimits(q, 2)[0]
	before := l.Pool.Load()
	d := older(posAt(50), 5)
	d.From = passed(web1Line(50))

	o, err := limitedHandleOn(t, reg, row, web1Backend(), l).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Covered, o.Ending)
	require.Positive(t, l.Spent)
	assert.Equal(t, before+(1<<20)-l.Spent, l.Pool.Load())
}

// With 10:00:50 to 10:00:59 saved, a read going newer from half past 10:00:44 found
// 10:00:50 first, so it proved the stretch between empty. A demand going older from the
// same moment links up to that line (Up), and the file holds one span. A line Up that
// is not the gap's newer edge links nothing.
func TestADemandOlderLinksUpToTheLineAReadGoingNewerFoundFirst(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		up    logstore.Pos
		spans []logstore.Span
	}{
		{"the gap's edge", posAt(50), []logstore.Span{{From: posAt(29), To: posAt(59)}}},
		{"inside the chunk", posAt(55), []logstore.Span{{From: posAt(29), To: posAt(44)}, {From: posAt(50), To: posAt(59)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(50, 59)})
			d := older(fromHalfPast(44), 10)
			d.Up = &tc.up

			_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), d)
			require.NoError(t, err)
			assert.Equal(t, tc.spans, spansOf(t, reg, row))
		})
	}
}

// A backward read stops at a restart between two windows, after the window's write,
// and ends Replaced at that window's oldest line (G20).
func TestADemandOlderStopsAtARestartBetweenTwoWindows(t *testing.T) {
	t.Parallel()
	// One locate before the read, one before each of the first two GETs, and one before
	// the first window's write: the locate before the third GET finds the log moved.
	reg, row := testRegistry(t, noJanitor, movesAfter(4))
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Replaced, Edge: new(posAt(50)), Proved: []Proved{{From: posAt(59).Next(), To: logstore.Newest.Prev()}}}, o)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(50, 59), lines)
	assert.Len(t, b.Requests(), 2)
}

// A backward read whose window's write finds the log moved ends Replaced, with no
// edge where no window was written.
func TestADemandOlderWhoseWriteFindsTheLogMovedEndsReplaced(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, movesAfter(3))

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Replaced}, o)
	chunks, _ := saved(t, reg, row)
	assert.Empty(t, chunks)
}

// The file holds 10:00:00 to 10:00:09 and 10:00:40 on, and the node rotated the log,
// which the kubelet now serves from 10:00:30: a demand going older from 10:00:40 reads
// down to the kubelet's first line, above the chunk below its gap, and marks its oldest
// chunk at-beginning. The range between is a lost gap (G21).
func TestADemandOlderPastARotationLeavesALostGap(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)}, logstore.Fill{Lines: web1Lines(40, 49)})
	b := backendOf(secondsFrom(30, 59), nil)
	d := older(posAt(40), 100)
	d.From = passed(web1Line(40))

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Covered, o.Ending)
	chunks, lines := saved(t, reg, row)
	assert.Equal(t, slices.Concat(web1Lines(0, 9), web1Lines(30, 49)), lines)
	cov := logstore.CoverageOf(chunks, true, nil)
	assert.Equal(t, []logstore.Span{{From: posAt(0), To: posAt(9)}, {From: posAt(30), To: posAt(49)}}, cov.Spans)
	gap, _ := cov.GapAt(posAt(20))
	assert.True(t, gap.Lost)
}

// The file holds 10:00:00 to 10:00:09, and the node rotated the log, which the kubelet
// now serves from 10:00:30, or rotated it to empty: a demand going older from 10:00:20,
// at no line, reads no line down to the chunk below its gap. A read newer from that
// chunk's last line, up to 10:00:20, finds none, and proves the range between lost
// (G21). It reads nothing past 10:00:20, which a closed window's bound can be. A first
// line written there since marks its chunk at-beginning, so the range is a lost gap.
// Where the read newer finds the log moved, the demand ends Replaced, and where it is
// refused, Failed.
func TestADemandOlderUnderTheLogsFirstLineLeavesALostGap(t *testing.T) {
	t.Parallel()
	for name, seconds := range map[string][]int{"the first line past its start": secondsFrom(30, 59), "an empty log": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(0, 9)})
			b := backendOf(seconds, nil)

			o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(*upTo(20), 100))
			require.NoError(t, err)

			assert.Equal(t, Covered, o.Ending)
			require.NotEmpty(t, o.Proved)
			assert.Equal(t, Proved{From: posAt(9).Next(), To: upTo(20).Prev(), Lost: true}, o.Proved[0])
			_, lines := saved(t, reg, row)
			assert.Equal(t, web1Lines(0, 9), lines)
		})
	}
	t.Run("a first line written since", func(t *testing.T) {
		t.Parallel()
		b := backendOf(nil, nil)
		reg, row := savedRegistry(t, noJanitor, after(b, 1, func() { b.Add(stamped(15*time.Second, web1Line(15).Message)) }), logstore.Fill{Lines: web1Lines(0, 9)})

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(*upTo(20), 100))
		require.NoError(t, err)

		assert.Equal(t, Covered, o.Ending)
		chunks, lines := saved(t, reg, row)
		assert.Equal(t, slices.Concat(web1Lines(0, 9), web1Lines(15, 15)), lines)
		gap, _ := logstore.CoverageOf(chunks, true, nil).GapAt(posAt(12))
		assert.True(t, gap.Lost)
	})
	t.Run("the log moved", func(t *testing.T) {
		t.Parallel()
		b := backendOf(secondsFrom(30, 59), nil)
		locate := func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
			if len(b.Requests()) > 0 {
				return kubelet.Log{}, false, nil
			}
			return servesWeb1(ctx, inst)
		}
		reg, row := savedRegistry(t, noJanitor, locate, logstore.Fill{Lines: web1Lines(0, 9)})

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(*upTo(20), 100))
		require.NoError(t, err)

		assert.Equal(t, Outcome{Ending: Replaced}, o)
	})
	t.Run("the read refused", func(t *testing.T) {
		t.Parallel()
		b := backendOf(secondsFrom(30, 59), nil)
		reg, row := savedRegistry(t, noJanitor, after(b, 1, func() {
			b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusInternalServerError, Message: "broke"}})
		}), logstore.Fill{Lines: web1Lines(0, 9)})

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(*upTo(20), 100))
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.ErrorContains(t, o.Cause, "broke")
	})
}

// The kubelet no longer serves the timestamp of the line a demand going older goes on
// from: the line is gone, as a rotation leaves it, and its chunk is marked
// at-beginning, so the walk ends there.
func TestADemandOlderUnderALineTheLogNoLongerHoldsMarksItAtBeginning(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: web1Lines(40, 49)})
	d := older(posAt(40), 10)
	d.From = passed(web1Line(40))

	o, err := handleOn(t, reg, row, backendOf([]int{39}, nil)).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered}, o)
	chunks, _ := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.True(t, chunks[0].AtBeginning)
}

// x and y share a timestamp, and the file holds y and z after it, which a reader going
// older went on from y. The node rotates x away, so the kubelet serves y where x was:
// the first window does not end at y's position, and the read replaces the timestamp
// (G47).
func TestADemandOlderThatCannotJoinReplacesTheTimestamp(t *testing.T) {
	t.Parallel()
	y, z := logstore.Line{TS: posAt(1).TS, Ord: 1, Message: "y"}, logstore.Line{Pos: posAt(2), Message: "z"}
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: []logstore.Line{y, z}})
	b := logstest.NewBackend(stamped(time.Second, "y"), stamped(2*time.Second, "z"))
	d := older(y.Pos, 10)
	d.From = passed(y)

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered}, o)
	chunks, lines := saved(t, reg, row)
	assert.Equal(t, []logstore.Line{{Pos: posAt(1), Message: "y"}, z}, lines)
	require.Len(t, chunks, 2)
	assert.True(t, chunks[0].Replaced)
	assert.Equal(t, posAt(2), chunks[1].From)
}

// The chunk below a backward read's gap ends with a line the kubelet serves as
// another: the window writes its lines above that timestamp, linked up and not down,
// and the read replaces the timestamp.
func TestADemandOlderWhoseChunkBelowEndsWithAnotherLineReplacesItsTimestamp(t *testing.T) {
	t.Parallel()
	old := append(web1Lines(0, 8), logstore.Line{Pos: posAt(9), Message: "old"})
	reg, row := savedRegistry(t, noJanitor, servesWeb1, logstore.Fill{Lines: old}, logstore.Fill{Lines: web1Lines(40, 49)})
	d := older(posAt(40), 100)
	d.From = passed(web1Line(40))

	o, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Covered, o.Ending)
	chunks, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(0, 49), lines)
	assert.True(t, slices.ContainsFunc(chunks, func(c logstore.Chunk) bool { return c.Replaced && c.From == posAt(9) }))
}

// A demand going older whose instance no request serves sends no GET, and ends
// Replaced with no edge.
func TestADemandOlderWhoseInstanceNoRequestServesEndsReplaced(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, func(context.Context, Instance) (kubelet.Log, bool, error) { return kubelet.Log{}, false, nil })
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), older(logstore.Newest, 10))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Replaced}, o)
	assert.Empty(t, b.Requests())
}

// locates is how many calls run makes of the Locate it is given, which finds web1
// where web1Log says, run on a fresh file.
func locates(run func(Locate)) int {
	calls := 0
	run(func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
		calls++
		return servesWeb1(ctx, inst)
	})
	return calls
}

// movesAtLast is a Locate that finds web1's log moved at the last of the calls run
// makes (locates).
func movesAtLast(run func(Locate)) Locate { return movesAfter(locates(run) - 1) }

// A backward read's last write, the mark at-beginning of the log's first line or of a
// line that is gone, finds the log moved: the demand ends Replaced at the oldest line
// written, and nothing is marked.
func TestADemandOlderWhoseMarkFindsTheLogMovedEndsReplaced(t *testing.T) {
	t.Parallel()
	gone := older(posAt(40), 10)
	gone.From = passed(web1Line(40))
	for name, tc := range map[string]struct {
		fills []logstore.Fill
		b     func() *logstest.Backend
		d     Demand
		edge  *logstore.Pos
	}{
		"the log's first line": {nil, web1Backend, older(from(5), 100), new(posAt(0))},
		"a line that is gone":  {[]logstore.Fill{{Lines: web1Lines(40, 49)}}, func() *logstest.Backend { return backendOf([]int{39}, nil) }, gone, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			locate := movesAtLast(func(locate Locate) {
				reg, row := savedRegistry(t, noJanitor, locate, tc.fills...)
				_, err := handleOn(t, reg, row, tc.b()).Cover(t.Context(), tc.d)
				require.NoError(t, err)
			})
			reg, row := savedRegistry(t, noJanitor, locate, tc.fills...)

			o, err := handleOn(t, reg, row, tc.b()).Cover(t.Context(), tc.d)
			require.NoError(t, err)

			assert.Equal(t, Replaced, o.Ending)
			assert.Equal(t, tc.edge, o.Edge)
			chunks, _ := saved(t, reg, row)
			for _, c := range chunks {
				assert.False(t, c.AtBeginning)
			}
		})
	}
}

// A backward read whose last write the file fails fails the demand.
func TestADemandOlderWhoseMarkTheFileFailsFails(t *testing.T) {
	t.Parallel()
	last := locates(func(locate Locate) {
		reg, row := testRegistry(t, noJanitor, locate)
		_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), older(from(5), 100))
		require.NoError(t, err)
	})
	file, row := testFile(t, noJanitor)
	calls := 0
	locate := func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
		if calls++; calls == last {
			assert.NoError(t, file.Close())
		}
		return servesWeb1(ctx, inst)
	}
	reg := NewRegistry(file, locate, nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })

	_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), older(from(5), 100))

	require.ErrorIs(t, err, logstore.ErrClosed)
}
