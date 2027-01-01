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
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// rotated is web-1's chunks of seconds from to upTo, each pair the span a read saved:
// the first from the log's start, each later one marked at-beginning and linked to
// nothing, as a read that found the node had rotated the log away below it writes.
// The file then holds a lost gap below each later span.
func rotated(row int64, spans ...[2]int) []logstore.Fill {
	var fills []logstore.Fill
	for i, s := range spans {
		f := web1Fill(row, s[0], s[1])
		f.AtBeginning = i > 0
		fills = append(fills, f)
	}
	return fills
}

// rotatedFile is a file holding web-1's spans (rotated), and the row's id.
func rotatedFile(t *testing.T, spans ...[2]int) (*logstore.Store, int64) {
	t.Helper()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), rotated(row, spans...))
	require.NoError(t, err)
	return file, row
}

// holeFrom is the hole from second after to second before.
func holeFrom(after, before int) *logline.Gap {
	return gapOf(time.Duration(after)*time.Second, time.Duration(before)*time.Second)
}

// withHole is rec carrying h.
func withHole(rec logline.Record, h *logline.Gap) logline.Record {
	rec.Gap = h
	return rec
}

// rejecting is a test that keeps every line but those at the seconds given.
func rejecting(seconds ...int) func(int64, string) bool {
	return func(ts int64, _ string) bool {
		for _, s := range seconds {
			if ts == at(time.Duration(s)*time.Second).UnixNano() {
				return false
			}
		}
		return true
	}
}

// beforeLine is the place a reader going newer gives second n's line from.
func beforeLine(n int) logstore.Pos {
	return logstore.Pos{TS: at(time.Duration(n) * time.Second).UnixNano(), Ord: -1}
}

// keepingBelow is a test that keeps the lines before second s and rejects the rest.
func keepingBelow(s int) func(int64, string) bool {
	return func(ts int64, _ string) bool { return ts < at(time.Duration(s)*time.Second).UnixNano() }
}

// A lost gap between two lines is a hole between their stamps. One with no line on a
// side, as before the log's beginning, is none (G21).
func TestALostGapIsAHoleBetweenTheLinesAtItsEdges(t *testing.T) {
	t.Parallel()
	nine, forty := posAt(9*time.Second), posAt(40*time.Second)
	for _, tc := range []struct {
		name string
		gap  logstore.Gap
		want *logline.Gap
	}{
		{"between two spans", logstore.Gap{After: &nine, Before: &forty, Lost: true}, holeFrom(9, 40)},
		{"before the log's beginning", logstore.Gap{Before: &forty, Lost: true, BeforeBeginning: true}, nil},
		{"with no line before it", logstore.Gap{Before: &forty, Lost: true}, nil},
		{"with no line past it", logstore.Gap{After: &nine, Lost: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, holeOf(tc.gap))
		})
	}
}

// Two holes are carried as one, from the older edge to the newer (G21).
func TestHolesJoinIntoOne(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		a, b *logline.Gap
		want *logline.Gap
	}{
		{"none", nil, nil, nil},
		{"one", holeFrom(9, 40), nil, holeFrom(9, 40)},
		{"the other", nil, holeFrom(9, 40), holeFrom(9, 40)},
		{"older then newer", holeFrom(9, 20), holeFrom(29, 40), holeFrom(9, 40)},
		{"newer then older", holeFrom(29, 40), holeFrom(9, 20), holeFrom(9, 40)},
		{"the same", holeFrom(9, 40), holeFrom(9, 40), holeFrom(9, 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, joinHoles(tc.a, tc.b))
		})
	}
}

// Over 10:00:00 to 10:00:09, a lost gap and 10:00:40 on, the record for 10:00:40
// carries the hole from 10:00:09 to 10:00:40, read either way. The reader crosses the
// gap with no demand. Going older, a reader full at 10:00:40 looks below it for the
// hole (G21).
func TestARecordCarriesTheHoleBeforeItEitherWay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		dir  logline.Direction
		at   logstore.Pos
		n    int
		want []logline.Record
	}{
		{"newer", logline.Newer, fromStart, 12, append(web1Records(0, 9), withHole(web1Record(40), holeFrom(9, 40)), web1Record(41))},
		{"older, past the gap", logline.Older, pastLine(49), 12, append(web1RecordsDown(49, 41), withHole(web1Record(40), holeFrom(9, 40)), web1Record(9), web1Record(8))},
		{"older, full at the line", logline.Older, pastLine(49), 10, append(web1RecordsDown(49, 41), withHole(web1Record(40), holeFrom(9, 40)))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := rotatedFile(t, [2]int{0, 9}, [2]int{40, 49})
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, tc.at)
			r.dir, r.lookBytes = tc.dir, testRetention.LookBytes

			res, err := r.next(t.Context(), tc.n)
			require.NoError(t, err)

			assert.Equal(t, tc.want, res.records)
			assert.Equal(t, stop{kind: stopFull}, res.stop)
			assert.Nil(t, res.hole)
		})
	}
}

// A tail's reader that went live short of its edge owes the stretch up to it, from where
// it stood or the last line it read short of it, until it reads the edge's own line. The
// first line past the edge otherwise carries the stretch, however the walk crossed the
// edge: a lost gap, a range a demand proved empty, or another line at the edge's place.
// From the log's beginning the stretch starts at the edge's own time. Past an edge that
// is a moment, a reader on a line owes the moment alone (G21, G37).
func TestAReaderOwesTheStretchToAnEdgeItLeftUntilItReadsItsLine(t *testing.T) {
	t.Parallel()
	edgeAt := func(n int) logsync.PassedLine { return logsync.PassedLineOf(web1Line(n)) }
	moment := logsync.PassedLine{Pos: logstore.Pos{TS: at(5 * time.Second).UnixNano()}}
	// fromBeginning saves from to upTo as a log's first lines, below a lost gap.
	fromBeginning := func(from, upTo int) func(*testing.T, *logstore.Store, int64) {
		return func(t *testing.T, file *logstore.Store, row int64) {
			f := web1Fill(row, from, upTo)
			f.AtBeginning = true
			_, err := file.Write(t.Context(), []logstore.Fill{f})
			require.NoError(t, err)
		}
	}
	for name, tc := range map[string]struct {
		save   func(*testing.T, *logstore.Store, int64)
		proves bool
		at     logstore.Pos
		edge   logsync.PassedLine
		onLine bool
		keep   func(int64, string) bool
		want   []logline.Record
	}{
		"a lost gap past it, from the log's beginning": {save: fromBeginning(40, 49), at: logstore.Oldest, edge: edgeAt(5), want: []logline.Record{withHole(web1Record(40), holeFrom(5, 40)), web1Record(41)}},
		"a lost gap past it, from a place":             {save: fromBeginning(40, 49), at: beforeLine(2), edge: edgeAt(5), want: []logline.Record{withHole(web1Record(40), holeFrom(2, 40)), web1Record(41)}},
		"a lost gap short of it":                       {save: fromBeginning(40, 49), at: logstore.Oldest, edge: edgeAt(41), want: []logline.Record{web1Record(40), web1Record(41)}},
		"its own line":                                 {save: fromBeginning(40, 49), at: logstore.Oldest, edge: edgeAt(40), want: []logline.Record{web1Record(40), web1Record(41)}},
		"another line at its place": {
			save: fromBeginning(40, 49), at: beforeLine(2), edge: logsync.PassedLineOf(logstore.Line{Pos: posAt(40 * time.Second), Message: "rotated away"}),
			want: []logline.Record{withHole(web1Record(40), holeFrom(2, 40)), web1Record(41)},
		},
		"a range proved empty past it":      {proves: true, at: fromStart, edge: edgeAt(5), want: []logline.Record{withHole(web1Record(10), holeFrom(0, 10)), web1Record(11)}},
		"a moment, on a line":               {save: fromBeginning(0, 9), at: posAt(2 * time.Second), edge: moment, onLine: true, want: []logline.Record{web1Record(3), web1Record(4), withHole(web1Record(5), holeFrom(5, 5))}},
		"a moment, its line rejected":       {save: fromBeginning(0, 9), at: posAt(2 * time.Second), edge: moment, onLine: true, keep: rejecting(5), want: []logline.Record{web1Record(3), web1Record(4), withHole(web1Record(6), holeFrom(5, 5))}},
		"a moment, no line short of it":     {save: fromBeginning(5, 9), at: beforeLine(2), edge: moment, want: []logline.Record{withHole(web1Record(5), holeFrom(2, 5)), web1Record(6)}},
		"a moment, a line read short of it": {save: fromBeginning(4, 9), at: beforeLine(2), edge: moment, want: []logline.Record{web1Record(4), withHole(web1Record(5), holeFrom(5, 5))}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			s := &scriptedSyncer{cover: noDemand(t)}
			if tc.save != nil {
				tc.save(t, file, row)
			}
			if tc.proves {
				// The first demand proves the stretch to 10:00:09 empty, past the edge.
				s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
					if len(s.demands) == 1 {
						return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: d.At.Next(), To: posAt(9*time.Second + 1)}}}, nil
					}
					return writes(t, file, row, func(d logsync.Demand) []logstore.Line { return web1Lines(d.At, d.Far) })(d)
				}
			}
			r := web1Reader(file, row, s, tc.at)
			if tc.keep != nil {
				r.keep = tc.keep
			}
			r.unsaved = &unsavedEdge{line: tc.edge, after: tc.at, onLine: tc.onLine}

			res, err := r.next(t.Context(), len(tc.want))
			require.NoError(t, err)

			assert.Equal(t, tc.want, res.records)
			assert.Nil(t, r.unsaved)
		})
	}
}

// A reader that starts at 10:00:40, past the lost gap below it, carries the hole on its
// first line, read either way. A reader going newer with no look to make, from a line
// the caller holds, gives none (G21).
func TestAReadersFirstLineCarriesTheHoleBehindWhereItStarted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		dir      logline.Direction
		at       logstore.Pos
		lookFrom *logstore.Pos
		want     *logline.Gap
	}{
		{"newer, looking back", logline.Newer, beforeLine(40), new(beforeLine(40)), holeFrom(9, 40)},
		{"newer, with no look", logline.Newer, beforeLine(40), nil, nil},
		{"older", logline.Older, pastLine(40), nil, holeFrom(9, 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := rotatedFile(t, [2]int{0, 9}, [2]int{40, 49})
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, tc.at)
			r.dir, r.lookFrom, r.lookBytes = tc.dir, tc.lookFrom, testRetention.LookBytes

			res, err := r.next(t.Context(), 1)
			require.NoError(t, err)

			assert.Equal(t, []logline.Record{withHole(web1Record(40), tc.want)}, res.records)
			assert.Nil(t, r.lookFrom, "a reader looks once")
		})
	}
}

// A reader going newer that starts past a replaced timestamp whose lines the test
// rejects, in the chunk the replacement wrote, gives the timestamp's hole to its first
// line (G21, G47).
func TestAReadersFirstLineCarriesAReplacedTimestampsHoleBehindIt(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	info := logstore.Line{Pos: posAt(2 * time.Second), Message: "INFO"}
	grown := logstore.Fill{Stream: row, Lines: []logstore.Line{info, {Pos: posAt(3 * time.Second), Message: "INFO"}, {Pos: posAt(4 * time.Second), Message: "ERROR"}}}
	for _, f := range []logstore.Fill{{Stream: row, Lines: []logstore.Line{info}, Replace: true}, grown} {
		_, err := file.Write(t.Context(), []logstore.Fill{f})
		require.NoError(t, err)
	}
	start := posAt(3 * time.Second).Prev()
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, start)
	r.lookFrom, r.lookBytes = &start, testRetention.LookBytes
	r.far = new(posAt(4 * time.Second))
	r.keep = func(_ int64, message string) bool { return message == "ERROR" }

	res, err := r.next(t.Context(), 1)
	require.NoError(t, err)

	errorRecord := line("web-1", "app", 4*time.Second, "ERROR")
	assert.Equal(t, []logline.Record{withHole(errorRecord, gapOf(2*time.Second, 2*time.Second))}, res.records)
}

// Under a test that rejects 10:00:40, the hole rides on 10:00:41, read either way: a
// hole before a line the test rejects is carried by the next line that passes (G21).
func TestAHoleBeforeARejectedLineRidesOnTheNextKeptOne(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		dir      logline.Direction
		at       logstore.Pos
		lookFrom *logstore.Pos
		want     []logline.Record
	}{
		{"newer", logline.Newer, fromStart, nil, append(web1Records(0, 9), withHole(web1Record(41), holeFrom(9, 40)))},
		{"newer, looking back from 10:00:40", logline.Newer, beforeLine(40), new(beforeLine(40)), []logline.Record{withHole(web1Record(41), holeFrom(9, 40))}},
		{"older", logline.Older, pastLine(41), nil, []logline.Record{withHole(web1Record(41), holeFrom(9, 40)), web1Record(9)}},
		{"older, full at 10:00:41", logline.Older, pastLine(41), nil, []logline.Record{withHole(web1Record(41), holeFrom(9, 40))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := rotatedFile(t, [2]int{0, 9}, [2]int{40, 49})
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, tc.at)
			r.dir, r.lookFrom, r.lookBytes, r.keep = tc.dir, tc.lookFrom, testRetention.LookBytes, rejecting(40)

			res, err := r.next(t.Context(), len(tc.want))
			require.NoError(t, err)

			assert.Equal(t, tc.want, res.records)
		})
	}
}

// A reader going newer that crosses a lost gap and keeps no line past it reports the
// hole, and owes it to its next line, joined with those it crosses on the way (G21).
func TestAReaderOwesAHoleNoLineCarriedToItsNextLine(t *testing.T) {
	t.Parallel()
	file, row := rotatedFile(t, [2]int{0, 9}, [2]int{20, 29}, [2]int{40, 49})
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	r.far, r.keep = new(posAt(25*time.Second)), keepingBelow(10)

	res, err := r.next(t.Context(), 20)
	require.NoError(t, err)
	assert.Equal(t, web1Records(0, 9), res.records)
	assert.Equal(t, stop{kind: stopFar}, res.stop)
	assert.Equal(t, holeFrom(9, 20), res.hole)

	r.far, r.keep = nil, func(ts int64, _ string) bool { return ts > at(40*time.Second).UnixNano() }
	res, err = r.next(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, []logline.Record{withHole(web1Record(41), holeFrom(9, 40))}, res.records)
	assert.Nil(t, res.hole)
	assert.Nil(t, r.hole)
}

// A reader that started owing a hole and crossed none gives it to its first line.
func TestAReaderGivesTheHoleItCameWithToItsFirstLine(t *testing.T) {
	t.Parallel()
	file, row := rotatedFile(t, [2]int{0, 9})
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, posAt(4*time.Second))
	r.hole = holeFrom(1, 3)

	res, err := r.next(t.Context(), 2)
	require.NoError(t, err)

	assert.Equal(t, []logline.Record{withHole(web1Record(5), holeFrom(1, 3)), web1Record(6)}, res.records)
}

// A look back reads through the lines its test rejects and crosses each lost gap. It
// stops at a line its test keeps, at a gap no read has lost, at the log's beginning,
// and once it has read its bytes, with what it found (G21).
func TestALookBackStopsWithWhatItFound(t *testing.T) {
	t.Parallel()
	threeSpans := func(row int64) []logstore.Fill { return rotated(row, [2]int{0, 9}, [2]int{20, 29}, [2]int{40, 49}) }
	emptyLines := func(row int64) []logstore.Fill {
		fills := threeSpans(row)
		for _, f := range fills {
			for i := range f.Lines {
				f.Lines[i].Message = ""
			}
		}
		return fills
	}
	// Each line of web-1 is "line n", 7 bytes.
	for _, tc := range []struct {
		name      string
		fills     func(row int64) []logstore.Fill
		lookBytes int64
		want      *logline.Gap
	}{
		{"at a line the test keeps", threeSpans, 1 << 20, holeFrom(9, 40)},
		{"once it has read its bytes", threeSpans, 12 * (lineCost + 7), holeFrom(29, 40)},
		{"once empty lines have spent its bytes", emptyLines, 12 * lineCost, holeFrom(29, 40)},
		{"before it finds a hole", threeSpans, 5 * (lineCost + 7), nil},
		{"at a live gap", func(row int64) []logstore.Fill { return []logstore.Fill{web1Fill(row, 0, 9), web1Fill(row, 40, 49)} }, 1 << 20, nil},
		{"at the log's beginning", func(row int64) []logstore.Fill { return rotated(row, [2]int{0, 0}, [2]int{40, 49})[1:] }, 1 << 20, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			_, err := file.Write(t.Context(), tc.fills(row))
			require.NoError(t, err)
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
			r.keep, r.lookBytes = keepingBelow(10), tc.lookBytes

			got, err := r.lookBack(t.Context(), pastLine(49))
			require.NoError(t, err)

			assert.Equal(t, tc.want, got)
		})
	}
}

// A reader going older that crosses a lost gap with no line kept yet in its call owes
// the hole, whether or not an earlier call gave a line above it: no line it keeps can
// carry it, and the window's last page names it (G21).
func TestAReaderGoingOlderOwesAHoleItCrossesBeforeItKeepsALine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		keep func(int64, string) bool
	}{
		{"no line above kept", keepingBelow(10)},
		{"a line above kept", rejecting(40, 41, 42, 43, 44, 45)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := rotatedFile(t, [2]int{0, 9}, [2]int{40, 49})
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, pastLine(45))
			r.dir, r.keep, r.lookBytes = logline.Older, tc.keep, testRetention.LookBytes

			res, err := r.next(t.Context(), 3)
			require.NoError(t, err)

			assert.Equal(t, web1RecordsDown(9, 7), res.records)
			assert.Equal(t, holeFrom(9, 40), res.hole)
		})
	}
}

// A reader going older that owes a hole gives it to the oldest line it keeps at or past
// the hole's Before, once it reads past that line or finds no other kept line there,
// and to none older. It owes it on while a kept line lies there below it (G21, G47).
func TestAReaderGoingOlderGivesTheHoleItOwesToTheOldestLineAtItsTimestamp(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		hole  *logline.Gap
		keep  func(int64, string) bool
		n     int
		want  []logline.Record
		owing *logline.Gap
	}{
		{"read past it", holeFrom(5, 5), func(int64, string) bool { return true }, 3, []logline.Record{web1Record(6), withHole(web1Record(5), holeFrom(5, 5)), web1Record(4)}, nil},
		{"full at it", holeFrom(5, 5), func(int64, string) bool { return true }, 2, []logline.Record{web1Record(6), withHole(web1Record(5), holeFrom(5, 5))}, nil},
		{"full above it", holeFrom(5, 5), func(int64, string) bool { return true }, 1, []logline.Record{web1Record(6)}, holeFrom(5, 5)},
		{"full above it, the line below rejected", holeFrom(5, 5), rejecting(5), 1, []logline.Record{withHole(web1Record(6), holeFrom(5, 5))}, nil},
		{"a hole above every line", holeFrom(7, 8), func(int64, string) bool { return true }, 2, web1RecordsDown(6, 5), holeFrom(7, 8)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := rotatedFile(t, [2]int{0, 9})
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, pastLine(6))
			r.dir, r.keep, r.hole, r.lookBytes = logline.Older, tc.keep, tc.hole, testRetention.LookBytes

			res, err := r.next(t.Context(), tc.n)
			require.NoError(t, err)

			assert.Equal(t, tc.want, res.records)
			assert.Equal(t, tc.owing, res.hole)
		})
	}
}

// failingReads is a file whose reads fail once ok of them have run.
type failingReads struct {
	logsync.File
	ok   int
	runs atomic.Int64
}

var errReadFailed = errors.New("the file failed")

func (f *failingReads) Read(ctx context.Context, fn func(logstore.Reader) error) error {
	if f.runs.Add(1) > int64(f.ok) {
		return errReadFailed
	}
	return f.File.Read(ctx, fn)
}

// A call whose look back, walk or look for the line an owed hole goes to cannot read the
// file fails, and the reader stays where it stood, owing what it owed and still to look
// (G21).
func TestAReaderWhoseLookBackFailsStaysWhereItStood(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		dir      logline.Direction
		at       logstore.Pos
		lookFrom *logstore.Pos
		hole     *logline.Gap
		// ok is the reads that run before the one that fails.
		ok int
	}{
		{"newer, before its walk", logline.Newer, fromStart, new(fromStart), holeFrom(1, 3), 0},
		{"newer, in the walk after its look", logline.Newer, fromStart, new(fromStart), holeFrom(1, 3), 1},
		{"older, after its walk", logline.Older, pastLine(49), nil, nil, 1},
		{"older, after its look, owing a hole", logline.Older, pastLine(49), nil, holeFrom(45, 45), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := rotatedFile(t, [2]int{0, 9}, [2]int{40, 49})
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, tc.at)
			r.file = &failingReads{File: file, ok: tc.ok}
			r.dir, r.lookFrom, r.hole = tc.dir, tc.lookFrom, tc.hole

			_, err := r.next(t.Context(), 3)
			require.ErrorIs(t, err, errReadFailed)

			assert.Equal(t, tc.at, r.at)
			assert.Nil(t, r.from)
			assert.Equal(t, tc.hole, r.hole)
			assert.Equal(t, tc.lookFrom, r.lookFrom)
		})
	}
}

// A look back whose read of the file fails fails with its error.
func TestALookBackFailsWhenItCannotReadTheFile(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"chunks", "lines"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file, row := readerFileIn(t, dir)
			_, err := file.Write(t.Context(), rotated(row, [2]int{0, 9}, [2]int{40, 49}))
			require.NoError(t, err)
			dropTable(t, dir, table)
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)

			_, err = r.lookBack(t.Context(), pastLine(49))
			assert.ErrorContains(t, err, "no such table")
		})
	}
}

// rotatedService is the service over the mirror's web-1, whose file holds web-1's
// fills, and no log the kubelet serves: a page whose window the file holds whole sends
// no request.
func rotatedService(t *testing.T, fills func(row int64) []logstore.Fill) *Service {
	t.Helper()
	svc, f := serviceOver(t, sharedMirror(t), newLogServer())
	seed(t, svc, f, rowOf("web-1", "app"), fills(0)...)
	return svc
}

// web1Pages is the records, oldest first, and the notices of every page from first
// over web-1.
func web1Pages(t *testing.T, svc *Service, first FetchRequest) (records []logline.Record, notices []Notice) {
	t.Helper()
	first.Sources = web1Scope.Sources
	for _, page := range pagesFrom(t, svc, first) {
		if first.PageFrom == PageFromLast {
			records = append(page.Records, records...)
		} else {
			records = append(records, page.Records...)
		}
		notices = append(notices, page.Notices...)
	}
	return records, notices
}

// Through the service, over 10:00:00 to 10:00:09, a lost gap and 10:00:40 on, the
// record for 10:00:40 carries the hole from 10:00:09 to 10:00:40, paging either way at
// any page size, and from a window that starts at 10:00:40. No other record carries a
// hole. Paging older a line a page, the page below 10:00:40 crosses the gap with no
// line above it and owes the hole, so the window's last page names it again (G21).
func TestPagesPutTheHoleOnTheLaterLine(t *testing.T) {
	t.Parallel()
	upTo45 := append(secondsTo(10), 40, 41, 42, 43, 44, 45)
	for _, tc := range []struct {
		name    string
		req     FetchRequest
		seconds []int
		named   bool
	}{
		{"newer", FetchRequest{PageFrom: PageFromFirst, Until: timeAt(45 * time.Second)}, upTo45, false},
		{"newer, a line a page", FetchRequest{PageFrom: PageFromFirst, Until: timeAt(45 * time.Second), PageSize: 1}, upTo45, false},
		{"older", FetchRequest{PageFrom: PageFromLast, Until: timeAt(45 * time.Second)}, upTo45, false},
		{"older, a line a page", FetchRequest{PageFrom: PageFromLast, Until: timeAt(45 * time.Second), PageSize: 1}, upTo45, true},
		{"newer from 10:00:40", FetchRequest{PageFrom: PageFromFirst, Since: timeAt(40 * time.Second), Until: timeAt(45 * time.Second)}, []int{40, 41, 42, 43, 44, 45}, false},
		{"older to 10:00:40", FetchRequest{PageFrom: PageFromLast, Until: timeAt(40 * time.Second)}, append(secondsTo(10), 40), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := rotatedService(t, func(row int64) []logstore.Fill { return rotated(row, [2]int{0, 9}, [2]int{40, 49}) })

			records, notices := web1Pages(t, svc, tc.req)

			var want []*logline.Gap
			for _, rec := range records {
				var h *logline.Gap
				if rec.Timestamp.Equal(at(40 * time.Second)) {
					h = holeFrom(9, 40)
				}
				want = append(want, h)
			}
			require.Equal(t, tc.seconds, secondsOf(records))
			assert.Equal(t, want, holesOf(records), strings.Join(stamps(records), ", "))
			if tc.named {
				assert.Equal(t, []Notice{holeNotice(web1Stream().lineKey(), *holeFrom(9, 40))}, notices)
			} else {
				assert.Empty(t, notices)
			}
		})
	}
}

// web-1 holds an ERROR line, a lost gap, then INFO lines to the window's end. A closed
// window with the grep ERROR gives the one line, and its last page names the hole in a
// stream-skipped notice, paging either way. A later ERROR line carries the hole
// instead, across pages (G21), and paging older a line a page the last page names it
// as well.
func TestAHoleTheGrepHidesIsNamedByTheWindowsLastPage(t *testing.T) {
	t.Parallel()
	infoAt := func(seconds ...int) []logstore.Line {
		var out []logstore.Line
		for _, s := range seconds {
			out = append(out, logstore.Line{Pos: posAt(time.Duration(s) * time.Second), Message: fmt.Sprintf("INFO %d", s)})
		}
		return out
	}
	errorAt := func(s int) logstore.Line {
		return logstore.Line{Pos: posAt(time.Duration(s) * time.Second), Message: fmt.Sprintf("ERROR %d", s)}
	}
	type testCase struct {
		name     string
		later    []logstore.Line
		pageSize int
		from     PageFrom
		want     []int
		holes    []*logline.Gap
		notices  []Notice
	}
	var cases []testCase
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		// Paging older a line a page, the page below 10:00:42 crosses the gap with no
		// line above it and owes the hole, so the window's last page names it again.
		var named []Notice
		if from == PageFromLast {
			named = []Notice{holeNotice(web1Stream().lineKey(), *holeFrom(9, 40))}
		}
		cases = append(cases,
			testCase{"with no later match", infoAt(40, 41, 42, 43, 44, 45, 46), 0, from, []int{0}, []*logline.Gap{nil}, []Notice{holeNotice(web1Stream().lineKey(), *holeFrom(9, 40))}},
			testCase{"with no later match, a line a page", infoAt(40, 41, 42, 43, 44, 45, 46), 1, from, []int{0}, []*logline.Gap{nil}, []Notice{holeNotice(web1Stream().lineKey(), *holeFrom(9, 40))}},
			testCase{"with a later match", append(infoAt(40, 41), append([]logstore.Line{errorAt(42)}, infoAt(43, 44, 45, 46)...)...), 0, from, []int{0, 42}, []*logline.Gap{nil, holeFrom(9, 40)}, nil},
			testCase{"with a later match, a line a page", append(infoAt(40, 41), append([]logstore.Line{errorAt(42)}, infoAt(43, 44, 45, 46)...)...), 1, from, []int{0, 42}, []*logline.Gap{nil, holeFrom(9, 40)}, named},
		)
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s, %s", tc.name, tc.from), func(t *testing.T) {
			t.Parallel()
			svc := rotatedService(t, func(row int64) []logstore.Fill {
				return []logstore.Fill{
					{Stream: row, Lines: append([]logstore.Line{errorAt(0)}, infoAt(1, 2, 3, 4, 5, 6, 7, 8, 9)...)},
					{Stream: row, Lines: tc.later, AtBeginning: true},
				}
			})

			records, notices := web1Pages(t, svc, FetchRequest{Grep: "ERROR", PageFrom: tc.from, Until: timeAt(45 * time.Second), PageSize: tc.pageSize})

			assert.Equal(t, tc.want, secondsOf(records))
			assert.Equal(t, tc.holes, holesOf(records))
			assert.Equal(t, tc.notices, notices)
		})
	}
}

// The hole notice names the container and the stretch that may be missing.
func TestAHoleNoticeNamesItsContainer(t *testing.T) {
	t.Parallel()
	n := holeNotice(web1Stream().lineKey(), *holeFrom(9, 40))

	assert.Equal(t, refusal.CodeStreamSkipped, n.Code)
	assert.Equal(t, new(web1Stream().lineKey()), n.Stream)
	assert.Contains(t, n.Message, "10:00:09Z and 2026-10-08T10:00:40Z")
}

// Reads that cannot join the lines a page delivered leave a lost gap where the node
// rotated the log away, or where a pod recreated under its name began a new log. The
// next page gives the lines past it, the first with a hole, and repeats none (G19,
// G21, G25).
func TestAPagePastAReadThatCouldNotJoinCarriesAHole(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		spans  [][2]int
		until  time.Duration
		want   []int
		holeAt int
		hole   *logline.Gap
	}{
		{"a rotation between pages", [][2]int{{0, 1}, {3, 4}}, 3 * time.Second, []int{0, 1, 3}, 2, holeFrom(1, 3)},
		{"a pod recreated under its name", [][2]int{{0, 1}, {5, 7}}, 6 * time.Second, []int{0, 1, 5, 6}, 2, holeFrom(1, 5)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := rotatedService(t, func(row int64) []logstore.Fill { return rotated(row, tc.spans...) })

			records, _ := web1Pages(t, svc, FetchRequest{PageFrom: PageFromFirst, Until: timeAt(tc.until), PageSize: 2})

			assert.Equal(t, tc.want, secondsOf(records))
			want := make([]*logline.Gap, len(records))
			want[tc.holeAt] = tc.hole
			assert.Equal(t, want, holesOf(records))
		})
	}
}

// Paging older, a page gives 10:00:40, cut there with a gap below it. The node then
// rotates away what lies below. 10:00:40 was delivered before the hole was found, so
// the next page, which crosses the lost gap and reaches the window's start, names the
// hole in a notice. A later read of 10:00:40 carries it (G21).
func TestAHoleFoundBelowADeliveredLineIsNamed(t *testing.T) {
	t.Parallel()
	// Unmarked, the gap below 10:00:40 is live, until a read finds the rotation.
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9), web1Fill(row, 40, 49)})
	require.NoError(t, err)
	cutAtForty := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Cut, Edge: new(posAt(40 * time.Second))}, nil
	}}
	c, err := firstCursor(FetchRequest{Until: timeAt(45 * time.Second), PageFrom: PageFromLast}, closed)
	require.NoError(t, err)

	first := web1Page(t, c, 10, file, row, cutAtForty)
	require.Equal(t, []int{40, 41, 42, 43, 44, 45}, secondsOf(first.Records))
	assert.Nil(t, first.Records[0].Gap)
	require.NotNil(t, first.Page.Prev)

	found := web1Fill(row, 40, 40)
	found.AtBeginning = true
	_, err = file.Write(t.Context(), []logstore.Fill{found})
	require.NoError(t, err)
	next := web1Page(t, cursorOf(t, *first.Page.Prev), 10, file, row, &scriptedSyncer{cover: noDemand(t)})
	assert.Equal(t, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}, secondsOf(next.Records))
	assert.Equal(t, make([]*logline.Gap, 10), holesOf(next.Records))
	assert.Nil(t, next.Page.Prev)
	assert.Equal(t, []Notice{holeNotice(web1Stream().lineKey(), *holeFrom(9, 40))}, next.Notices)

	for _, req := range []FetchRequest{
		{Since: timeAt(40 * time.Second), Until: timeAt(45 * time.Second), PageFrom: PageFromFirst},
		{Until: timeAt(40 * time.Second), PageFrom: PageFromLast},
	} {
		c, err := firstCursor(req, closed)
		require.NoError(t, err)
		later := web1Page(t, c, 1, file, row, &scriptedSyncer{cover: noDemand(t)})
		require.Equal(t, []int{40}, secondsOf(later.Records))
		assert.Equal(t, holeFrom(9, 40), later.Records[0].Gap)
	}
}

// Paging older a line a page over ERROR lines at 10:00:08 and 10:00:09, a lost gap
// from 10:00:09 to 10:00:40 and INFO lines from 10:00:40, the first page gives 10:00:09
// and its Prev owes the hole. Before Prev is read, web-1 restarts twice, so the view no
// longer reads its first instance, or the request excludes that instance. The page with
// no reader of it names the hole (G21).
func TestAHoleOwedAnInstanceThePageDoesNotReadIsNamed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		instance int
		excluded []string
	}{
		{"it left the view", 2, nil},
		{"it is excluded", 1, []string{exclusionOf(webStream).Encode()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			later := grepped(0, 40, 49)
			later.AtBeginning = true
			seed(t, svc, f, rowOf("web-1", "app"), grepped(0, 0, 9, 8, 9), later)
			first, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, Grep: "ERROR", PageFrom: PageFromLast, Until: timeAt(45 * time.Second), PageSize: 1})
			require.NoError(t, err)
			require.Equal(t, []int{9}, secondsOf(first.Records))
			require.Nil(t, first.Records[0].Gap)
			require.NotNil(t, first.Page.Prev)

			f.store.Apply(t, web1At(tc.instance))
			next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Prev, PageSize: 1, Excluded: tc.excluded})
			require.NoError(t, err)

			assert.Empty(t, next.Records)
			gone := web1Stream().lineKey()
			gone.Previous = true
			assert.Contains(t, next.Notices, holeNotice(gone, *holeFrom(9, 40)))
		})
	}
}

// Paging newer a line a page under a walk budget of one byte, over an ERROR line at
// 10:00:09, a lost gap from 10:00:09 to 10:00:40 and INFO lines from 10:00:40, the page
// that stops on 10:00:40 hands on a Next that owes the hole. web-1 restarts, and the
// pages go on with its first instance excluded and Seen at 10:00:41. The page names
// the hole: a Seen line takes the position's place and keeps the hole it owes (G21,
// G33).
func TestAHoleOwedAnExcludedInstanceOutlivesASeenLine(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	later := grepped(0, 40, 49)
	later.AtBeginning = true
	seed(t, svc, f, rowOf("web-1", "app"), grepped(0, 0, 9, 9), later)
	svc.set.walkBudget = 1
	fetch := func(req FetchRequest) FetchResponse {
		t.Helper()
		resp, err := svc.Fetch(t.Context(), "7", req)
		require.NoError(t, err)
		return resp
	}

	first := fetch(FetchRequest{Sources: web1Scope.Sources, Grep: "ERROR", PageFrom: PageFromFirst, Since: timeAt(9 * time.Second), Until: timeAt(45 * time.Second), PageSize: 1})
	require.Equal(t, []int{9}, secondsOf(first.Records))
	require.NotNil(t, first.Page.Next)
	crossed := fetch(FetchRequest{Cursor: first.Page.Next, PageSize: 1})
	require.Empty(t, crossed.Records)
	require.NotNil(t, crossed.Page.Next)
	require.Equal(t, holeFrom(9, 40), cursorOf(t, *crossed.Page.Next).positions[keyOf(web1Stream())].hole)

	f.store.Apply(t, web1At(1))
	seen := []string{logline.Encode(lineAt(webStream.key, 41*time.Second, 0))}
	last := fetch(FetchRequest{Cursor: crossed.Page.Next, PageSize: 1, Excluded: []string{exclusionOf(webStream).Encode()}, Seen: seen})

	assert.Empty(t, last.Records)
	gone := web1Stream().lineKey()
	gone.Previous = true
	assert.Contains(t, last.Notices, holeNotice(gone, *holeFrom(9, 40)))
}

// A reader the page excludes as it fails, owing a hole no line carried, gets no
// position, so the page names the hole though it hands on a cursor (G21).
func TestAHoleOfAReaderThePageExcludesIsNamed(t *testing.T) {
	t.Parallel()
	pq := webView()
	failed := failedAt(readerRead(webStream, stopFailed, 0), 2)
	failed.hole = holeFrom(0, 2)
	pq.readerResults = []readerResult{failed, readerRead(web2Stream, stopFull, 3)}
	records, _, _ := pq.cut()
	_, err := pq.excludeStopped(records, pq.resolved.streams)
	require.NoError(t, err)

	notices := pq.holesLeft(Page{Next: new("next")})

	assert.Equal(t, []Notice{holeNotice(webStream.lineKey(), *holeFrom(0, 2))}, notices)
}

// grepped is web-1's lines of seconds from to upTo, each "INFO n" but "ERROR n" at the
// seconds errors names.
func grepped(row int64, from, upTo int, errors ...int) logstore.Fill {
	var lines []logstore.Line
	for s := from; s <= upTo; s++ {
		level := "INFO"
		if slices.Contains(errors, s) {
			level = "ERROR"
		}
		lines = append(lines, logstore.Line{Pos: posAt(time.Duration(s) * time.Second), Message: fmt.Sprintf("%s %d", level, s)})
	}
	return logstore.Fill{Stream: row, Lines: lines}
}

// Paging older a line a page over ERROR lines at 10:00:09 and 10:00:41, with a lost
// gap from 10:00:09 to 10:00:40 and an INFO line at 10:00:40, the page of 10:00:09
// turns back to 10:00:41, which carries the hole again (G21).
func TestAPageTurnedBackGivesTheHoleAgainWithItsLine(t *testing.T) {
	t.Parallel()
	svc := rotatedService(t, func(row int64) []logstore.Fill {
		later := grepped(row, 40, 49, 41)
		later.AtBeginning = true
		return []logstore.Fill{grepped(row, 0, 9, 9), later}
	})
	fetch := func(req FetchRequest) FetchResponse {
		t.Helper()
		resp, err := svc.Fetch(t.Context(), "7", req)
		require.NoError(t, err)
		return resp
	}

	first := fetch(FetchRequest{Sources: web1Scope.Sources, Grep: "ERROR", PageFrom: PageFromLast, Until: timeAt(45 * time.Second), PageSize: 1})
	require.Equal(t, []int{41}, secondsOf(first.Records))
	require.Equal(t, holeFrom(9, 40), first.Records[0].Gap)
	require.NotNil(t, first.Page.Prev)
	older := fetch(FetchRequest{Cursor: first.Page.Prev, PageSize: 1})
	require.Equal(t, []int{9}, secondsOf(older.Records))
	require.NotNil(t, older.Page.Next)

	back := fetch(FetchRequest{Cursor: older.Page.Next, PageSize: 1})
	require.Equal(t, []int{41}, secondsOf(back.Records))
	assert.Equal(t, holeFrom(9, 40), back.Records[0].Gap)
}

// A first page from the end, with a counted After of one line, gives the lines below
// a lost gap of one instance, while the padding's one line is another's. No line in
// the window carries the hole, so the page names it, whether or not a line of the
// instance past the gap lies at the padding's edge (G3, G21).
func TestAHoleBelowALineThePaddingLeftOutIsNamed(t *testing.T) {
	t.Parallel()
	span := func(seconds ...int) logstore.Fill {
		var lines []logstore.Line
		for _, s := range seconds {
			lines = append(lines, logstore.Line{Pos: posAt(time.Duration(s) * time.Second), Message: fmt.Sprint(s)})
		}
		return logstore.Fill{Lines: lines, AtBeginning: true}
	}
	web2 := web2Stream
	web2.gen.state, web2.current = stateRunning, web2.gen.instance
	for _, tc := range []struct {
		name       string
		web1, web2 []logstore.Fill
		seconds    []int
		holed      stream
		hole       *logline.Gap
	}{
		// The padding ends at web-2's 10:00:05, short of web-1's 10:00:06.
		{"past the edge", []logstore.Fill{span(1, 2), span(6, 7)}, []logstore.Fill{span(3, 5, 8)}, []int{1, 2, 3, 5}, web1Stream(), holeFrom(2, 6)},
		// The padding is web-1's 10:00:05, and web-2's 10:00:05 is left out.
		{"at the edge", []logstore.Fill{span(3, 5, 8)}, []logstore.Fill{span(1, 2), span(5, 6, 7)}, []int{1, 2, 3, 5}, web2, holeFrom(2, 5)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := sharedMirror(t)
			svc, _ := serviceOver(t, f, newLogServer())
			seed(t, svc, f, rowOf("web-1", "app"), tc.web1...)
			seed(t, svc, f, rowOf("web-2", "app"), tc.web2...)

			resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromLast, Until: timeAt(4 * time.Second), After: Padding{Lines: 1}})
			require.NoError(t, err)

			assert.Equal(t, tc.seconds, secondsOf(resp.Records))
			assert.Equal(t, []*logline.Gap{nil, nil, nil, nil}, holesOf(resp.Records))
			assert.Equal(t, []Notice{holeNotice(tc.holed.lineKey(), *tc.hole)}, resp.Notices)
		})
	}
}

// Paging older a line a page under a walk budget of one byte, over ERROR lines at
// 10:00:09 and 10:00:42, a lost gap from 10:00:09 to 10:00:40 and INFO lines at
// 10:00:40 and 10:00:41, the page after 10:00:42 stops on 10:00:41, short of the gap.
// Turned back, it gives 10:00:42 again with its hole: its look back from 10:00:41
// crosses the gap the older page did not (G21).
func TestAPageTurnedBackShortOfTheHoleGivesItAgainWithItsLine(t *testing.T) {
	t.Parallel()
	svc := rotatedService(t, func(row int64) []logstore.Fill {
		later := grepped(row, 40, 49, 42)
		later.AtBeginning = true
		return []logstore.Fill{grepped(row, 0, 9, 9), later}
	})
	svc.set.walkBudget = 1
	fetch := func(req FetchRequest) FetchResponse {
		t.Helper()
		resp, err := svc.Fetch(t.Context(), "7", req)
		require.NoError(t, err)
		return resp
	}

	first := fetch(FetchRequest{Sources: web1Scope.Sources, Grep: "ERROR", PageFrom: PageFromLast, Until: timeAt(42 * time.Second), PageSize: 1})
	require.Equal(t, []int{42}, secondsOf(first.Records))
	require.Equal(t, holeFrom(9, 40), first.Records[0].Gap)
	require.NotNil(t, first.Page.Prev)
	older := fetch(FetchRequest{Cursor: first.Page.Prev, PageSize: 1})
	require.Empty(t, older.Records)
	require.NotNil(t, older.Page.Next)

	back := fetch(FetchRequest{Cursor: older.Page.Next, PageSize: 1})
	require.Equal(t, []int{42}, secondsOf(back.Records))
	assert.Equal(t, holeFrom(9, 40), back.Records[0].Gap)
}

// Paging newer a line a page under a walk budget of one byte, over ERROR lines at
// 10:00:09, 10:00:40 and 10:00:43, a lost gap from 10:00:09 to 10:00:40 and INFO lines
// past 10:00:40, the pages stop on 10:00:40 and on each INFO line. 10:00:40 carries
// the hole, and 10:00:43 none: each page's look back stops at the line an earlier page
// gave (G21).
func TestAPageGoingNewerLooksBackNoFurtherThanTheLineBeforeIt(t *testing.T) {
	t.Parallel()
	svc := rotatedService(t, func(row int64) []logstore.Fill {
		later := grepped(row, 40, 49, 40, 43)
		later.AtBeginning = true
		return []logstore.Fill{grepped(row, 0, 9, 9), later}
	})
	svc.set.walkBudget = 1

	records, notices := web1Pages(t, svc, FetchRequest{Grep: "ERROR", PageFrom: PageFromFirst, Since: timeAt(9 * time.Second), Until: timeAt(45 * time.Second), PageSize: 1})

	assert.Equal(t, []int{9, 40, 43}, secondsOf(records))
	assert.Equal(t, []*logline.Gap{nil, holeFrom(9, 40), nil}, holesOf(records))
	assert.Empty(t, notices)
}

// B's log is gone from the node, a 400, and the file holds 10:00:00 to 10:00:09 and
// 10:00:40 to 10:00:49 of it, with a gap between that no read has lost. A page from
// 10:00:40 looks back before its walk finds the log unserved, and stops at the gap. It
// looks again once the gap is lost: 10:00:40 carries its hole (G21, G22).
func TestALookBackBeforeTheLogTurnsOutUnservedLooksAgain(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	// With no restart, the server has no previous log, and answers a 400.
	s.Add(key, stampedLines(8, 9)...)
	f := webMirror(t)
	f.store.Apply(t, web1At(2))
	svc, _ := serviceOver(t, f, s)
	b := rowOf("web-1", "app")
	b.ContainerID = containerID("uid-web-1", "app", 1)
	seed(t, svc, f, b, web1Fill(0, 0, 9), web1Fill(0, 40, 49))

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Since: timeAt(40 * time.Second), Until: timeAt(51 * time.Second)})
	require.NoError(t, err)

	require.Equal(t, []int{40, 41, 42, 43, 44, 45, 46, 47, 48, 49}, secondsOf(resp.Records))
	want := make([]*logline.Gap, 10)
	want[0] = holeFrom(9, 40)
	assert.Equal(t, want, holesOf(resp.Records))
	assert.True(t, namesWebPrevious(resp.Notices), "%v", resp.Notices)
}

// Going older, a reader whose previous log the cluster no longer serves looks below
// the last line it keeps across a gap no read could fill: it is lost (G21, G22).
func TestALookBackCrossesAnUnservedLogsGaps(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9), web1Fill(row, 40, 49)})
	require.NoError(t, err)
	unserved := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Ended, Cause: refusal.New(refusal.CodeStreamSkipped, "400")}, nil
	}}
	r := web1Reader(file, row, unserved, pastLine(59))
	r.dir, r.far, r.lookBytes = logline.Older, new(beforeLine(40)), testRetention.LookBytes

	res, err := r.next(t.Context(), 20)
	require.NoError(t, err)

	require.NotNil(t, res.unserved)
	assert.Equal(t, stop{kind: stopFar}, res.stop)
	assert.Equal(t, append(web1RecordsDown(49, 41), withHole(web1Record(40), holeFrom(9, 40))), res.records)
}

// A reader going newer from 10:00:40 looks back again once its walk finds the cluster
// no longer serves its previous log: the gap below 10:00:40, live when it first
// looked, is then lost. Its first kept line carries the hole, and with none it owes
// it. A second look that cannot read the file fails the call (G21, G22).
func TestAReaderLooksBackAgainOnceItsLogTurnsOutUnserved(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		keep func(int64, string) bool
		want []logline.Record
		hole *logline.Gap
	}{
		{"on its first kept line", rejecting(40), append([]logline.Record{withHole(web1Record(41), holeFrom(9, 40))}, web1Records(42, 49)...), nil},
		{"owed with none", keepingBelow(10), nil, holeFrom(9, 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9), web1Fill(row, 40, 49)})
			require.NoError(t, err)
			unserved := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
				return logsync.Outcome{Ending: logsync.Ended, Cause: refusal.New(refusal.CodeStreamSkipped, "400")}, nil
			}}
			r := web1Reader(file, row, unserved, beforeLine(40))
			r.lookFrom, r.lookBytes, r.keep = new(beforeLine(40)), testRetention.LookBytes, tc.keep

			res, err := r.next(t.Context(), 20)
			require.NoError(t, err)

			require.NotNil(t, res.unserved)
			assert.Equal(t, tc.want, res.records)
			assert.Equal(t, tc.hole, res.hole)
		})
	}
	t.Run("failing", func(t *testing.T) {
		t.Parallel()
		file, row := readerFile(t)
		_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9), web1Fill(row, 40, 49)})
		require.NoError(t, err)
		unserved := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
			return logsync.Outcome{Ending: logsync.Ended, Cause: refusal.New(refusal.CodeStreamSkipped, "400")}, nil
		}}
		r := web1Reader(file, row, unserved, beforeLine(40))
		// The first look and the two walks read; the second look fails.
		r.file = &failingReads{File: file, ok: 3}
		r.lookFrom = new(beforeLine(40))

		_, err = r.next(t.Context(), 20)
		require.ErrorIs(t, err, errReadFailed)

		assert.Equal(t, new(beforeLine(40)), r.lookFrom)
	})
}

// A window from 10:00:41 to 10:00:45 of INFO lines, with a lost gap from 10:00:09 to
// 10:00:40 behind its start, has no ERROR line, and names no hole: the window lost
// nothing. An ERROR line in it carries the hole its look back found (G21).
func TestAHoleBehindTheWindowIsNamedOnlyOnALine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		errors []int
		want   []int
		holes  []*logline.Gap
	}{
		{"with no match", nil, []int{}, nil},
		{"with a match", []int{43}, []int{43}, []*logline.Gap{holeFrom(9, 40)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := rotatedService(t, func(row int64) []logstore.Fill {
				later := grepped(row, 40, 49, tc.errors...)
				later.AtBeginning = true
				return []logstore.Fill{grepped(row, 0, 9), later}
			})

			records, notices := web1Pages(t, svc, FetchRequest{Grep: "ERROR", PageFrom: PageFromFirst, Since: timeAt(41 * time.Second), Until: timeAt(45 * time.Second)})

			assert.Equal(t, tc.want, secondsOf(records))
			assert.Equal(t, tc.holes, holesOf(records))
			assert.Empty(t, notices)
		})
	}
}

// stampedAt is a kubelet line stamped d past 10:00 with message.
func stampedAt(d time.Duration, message string) string {
	return at(d).Format(logline.KubeletTimeFormat) + " " + message
}

// messagesOf is each record's message.
func messagesOf(records []logline.Record) []string {
	out := make([]string, len(records))
	for i, rec := range records {
		out[i] = rec.Message
	}
	return out
}

// evictWeb1 evicts every chunk the file behind svc holds of web-1.
func evictWeb1(t *testing.T, svc *Service, f *fakeService) {
	t.Helper()
	file := fileOf(t, svc, f)
	for _, row := range rowsOf(t, f, "prod", "web-1") {
		for _, chunk := range chunksOf(t, file, row) {
			evictChunk(t, file, chunk)
		}
	}
}

// x and y share a timestamp, and a page ends on one of them. The file then drops
// web-1's lines, and the node rotates x away, so the kubelet serves y first at that
// timestamp. The next page's read cannot join the line it goes on from: it replaces
// the timestamp with y alone. The page gives y again with the timestamp's hole, though
// the file holds no line at the old position, then goes on; going on from x, it gives
// the other line now at x's position (G47).
func TestAPageGivesAReplacedTimestampAgainWithAHole(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	ts := 9*time.Second + 500*time.Millisecond
	for _, tc := range []struct {
		name string
		size int
		// ended is the line the first page ends on.
		ended string
	}{
		{"the page ended on y", 2, "y"},
		{"another line at the position of x", 1, "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedAt(ts, "x"), stampedAt(ts, "y"), stampedAt(20*time.Second, "z"))
			svc, f := serviceOver(t, webMirror(t), s)
			first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: tc.size})
			require.NoError(t, err)
			require.Equal(t, tc.ended, first.Records[len(first.Records)-1].Message)
			require.NotNil(t, first.Page.Next)

			evictWeb1(t, svc, f)
			s.Clear(key)
			s.Add(key, stampedAt(ts, "y"), stampedAt(20*time.Second, "z"))
			next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, PageSize: 2})
			require.NoError(t, err)

			assert.Equal(t, []string{"y", "z"}, messagesOf(next.Records))
			assert.Equal(t, []*logline.Gap{gapOf(ts, ts), nil}, holesOf(next.Records))
			assert.Equal(t, 0, next.Records[0].Ordinal)
			assert.Nil(t, next.Page.Next)
		})
	}
}

// Going older a line a page, a page ends on m3, the last of four lines at one
// timestamp. The file then drops web-1's lines, and the node rotates m0 away. The next
// page's read cannot join m3 and replaces the timestamp with its three lines left.
// Three pages give the three, none twice, and the oldest carries the timestamp's hole
// (G19, G47).
func TestPagesGoingOlderGiveAReplacedTimestampOnceWithTheHoleOnItsOldest(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	ts := 9*time.Second + 500*time.Millisecond
	s := newLogServer()
	s.Add(key, stampedAt(ts, "m0"), stampedAt(ts, "m1"), stampedAt(ts, "m2"), stampedAt(ts, "m3"), stampedAt(20*time.Second, "z"))
	svc, f := serviceOver(t, webMirror(t), s)
	req := FetchRequest{Scope: web1Scope, PageFrom: PageFromLast, Until: timeAt(time.Minute), PageSize: 1}
	var pages [][]string
	var holes []*logline.Gap
	for range 10 {
		resp, err := svc.Fetch(t.Context(), "7", req)
		require.NoError(t, err)
		pages = append(pages, messagesOf(resp.Records))
		holes = append(holes, holesOf(resp.Records)...)
		if len(pages) == 2 {
			evictWeb1(t, svc, f)
			s.Clear(key)
			s.Add(key, stampedAt(ts, "m1"), stampedAt(ts, "m2"), stampedAt(ts, "m3"), stampedAt(20*time.Second, "z"))
		}
		if resp.Page.Prev == nil {
			break
		}
		req = FetchRequest{Cursor: resp.Page.Prev, PageSize: 1}
	}

	assert.Equal(t, [][]string{{"z"}, {"m3"}, {"m3"}, {"m2"}, {"m1"}}, pages)
	assert.Equal(t, []*logline.Gap{nil, nil, nil, nil, gapOf(ts, ts)}, holes)
}
