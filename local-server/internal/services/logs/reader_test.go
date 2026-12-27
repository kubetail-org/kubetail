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
	"database/sql"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// scriptedSyncer answers each demand with its function and counts the walks it is
// told of.
type scriptedSyncer struct {
	cover   func(d logsync.Demand) (logsync.Outcome, error)
	demands []logsync.Demand
	walked  int
}

func (s *scriptedSyncer) Cover(_ context.Context, d logsync.Demand) (logsync.Outcome, error) {
	s.demands = append(s.demands, d)
	return s.cover(d)
}

func (s *scriptedSyncer) Walked() { s.walked++ }

// noDemand is a syncer's answer in a test whose reader must demand nothing.
func noDemand(t *testing.T) func(logsync.Demand) (logsync.Outcome, error) {
	return func(d logsync.Demand) (logsync.Outcome, error) {
		t.Errorf("unexpected demand %+v", d)
		return logsync.Outcome{}, errors.New("unexpected demand")
	}
}

// readerFile is an empty log file with web-1's app filed in it, and the row's id.
func readerFile(t *testing.T) (*logstore.Store, int64) {
	t.Helper()
	return readerFileIn(t, t.TempDir())
}

// readerFileIn is readerFile, kept in dir as 1.db.
func readerFileIn(t *testing.T, dir string) (*logstore.Store, int64) {
	t.Helper()
	files := logstore.NewManager(dir, testRetention)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, err := files.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	return file, ids[0]
}

// web1Stream is the instance rowOf("web-1", "app") files, running.
func web1Stream() stream {
	id := containerID("uid-web-1", "app", 0)
	return stream{
		key:     logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"},
		gen:     generation{uid: "uid-web-1", instance: id, state: stateRunning},
		current: id,
	}
}

// web1Line is web-1's line at its second n, one a second from 10:00:00 to 10:00:59.
func web1Line(n int) logstore.Line {
	return logstore.Line{Pos: posAt(time.Duration(n) * time.Second), Message: fmt.Sprintf("line %d", n)}
}

// web1Record is web1Line(n) as a reader hands it out.
func web1Record(n int) logline.Record {
	return line("web-1", "app", time.Duration(n)*time.Second, fmt.Sprintf("line %d", n))
}

// posAt is the place of the first line at d past 10:00.
func posAt(d time.Duration) logstore.Pos { return logstore.Pos{TS: at(d).UnixNano()} }

// fromStart is where a reader going newer from 10:00:00, included, stands.
var fromStart = logstore.Pos{TS: at(0).UnixNano(), Ord: -1}

// web1Lines is web-1's lines in (after, upTo], upTo nil for no bound.
func web1Lines(after logstore.Pos, upTo *logstore.Pos) []logstore.Line {
	var out []logstore.Line
	for n := range 60 {
		l := web1Line(n)
		if l.Pos.Compare(after) > 0 && (upTo == nil || l.Pos.Compare(*upTo) <= 0) {
			out = append(out, l)
		}
	}
	return out
}

// writes writes lines to row of file, as a forward read from d.At would, and ends
// Covered: a syncer reading a gap. A chunk claims nothing before its first line, so
// the outcome proves the range between.
func writes(t *testing.T, file *logstore.Store, row int64, lines func(d logsync.Demand) []logstore.Line) func(logsync.Demand) (logsync.Outcome, error) {
	return func(d logsync.Demand) (logsync.Outcome, error) {
		f := logstore.Fill{Stream: row, Lines: lines(d)}
		if d.From != nil {
			f.Prev = &d.From.Pos
		}
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
		o := logsync.Outcome{Ending: logsync.Covered}
		if first := f.Lines[0].Pos; d.At.Next().Compare(first) < 0 {
			o.Proved = []logsync.Proved{{From: d.At.Next(), To: first.Prev()}}
		}
		return o, nil
	}
}

// web1Reader is a reader of web-1's app going newer from at, over file's row and s.
func web1Reader(file *logstore.Store, row int64, s *scriptedSyncer, at logstore.Pos) *reader {
	return &reader{
		file: file, syncer: s, st: web1Stream(), row: row, at: at, dir: logline.Newer,
		keep: func(int64, string) bool { return true },
	}
}

// On an empty file, a reader that wants 10 lines demands the gap, walks again, and
// hands out 10:00:00 to 10:00:09, oldest first, Full.
func TestAReaderOnAnEmptyFileDemandsItsLines(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{}
	s.cover = writes(t, file, row, func(d logsync.Demand) []logstore.Line { return web1Lines(d.At, d.Far) })

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	var want []logline.Record
	for n := range 10 {
		want = append(want, web1Record(n))
	}
	assert.Equal(t, want, res.records)
	assert.Equal(t, stop{kind: stopFull}, res.stop)
	require.Len(t, s.demands, 1)
	d := s.demands[0]
	assert.Equal(t, fromStart, d.At)
	assert.Equal(t, logline.Newer, d.Dir)
	assert.Nil(t, d.From)
	assert.Nil(t, d.Far)
	assert.Equal(t, 10, d.Want)
	assert.Equal(t, 2, s.walked, "it tells the syncer of each walk")
}

// A reader with a far bound of 10:00:20 hands out nothing past it, and stops Far.
func TestAReaderStopsAtItsFarBound(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{}
	// The syncer reads the whole log, so only the walk keeps the bound.
	s.cover = writes(t, file, row, func(d logsync.Demand) []logstore.Line { return web1Lines(d.At, nil) })
	r := web1Reader(file, row, s, fromStart)
	far := logstore.Pos{TS: at(20 * time.Second).UnixNano(), Ord: math.MaxInt}
	r.far = &far

	res, err := r.next(t.Context(), 100)
	require.NoError(t, err)

	require.Len(t, res.records, 21)
	assert.Equal(t, web1Record(20), res.records[20])
	assert.Equal(t, stop{kind: stopFar}, res.stop)
	require.Len(t, s.demands, 1)
	assert.Equal(t, &far, s.demands[0].Far, "the demand carries the bound inside its gap")
}

// With a test that keeps only even seconds, a reader that wants 3 lines hands out
// 10:00:00, 10:00:02 and 10:00:04, and reports the first and last line it read.
func TestAReaderHandsOutTheLinesItsTestKeeps(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{}
	s.cover = writes(t, file, row, func(d logsync.Demand) []logstore.Line { return web1Lines(d.At, d.Far) })
	r := web1Reader(file, row, s, fromStart)
	r.keep = func(ts int64, _ string) bool { return time.Unix(0, ts).Second()%2 == 0 }

	res, err := r.next(t.Context(), 3)
	require.NoError(t, err)

	assert.Equal(t, []logline.Record{web1Record(0), web1Record(2), web1Record(4)}, res.records)
	assert.Equal(t, []logsync.PassedLine{passedLine(web1Line(0)), passedLine(web1Line(2)), passedLine(web1Line(4))}, res.passed)
	assert.Equal(t, new(passedLine(web1Line(0))), res.first)
	assert.Equal(t, new(passedLine(web1Line(4))), res.last)
}

// A reader over lines the file holds hands them out with no demand, and the chunk
// they came from.
func TestAReaderReadsSavedLinesWithNoDemand(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(fromStart, nil)}}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{cover: noDemand(t)}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 5)
	require.NoError(t, err)

	assert.Len(t, res.records, 5)
	require.Len(t, res.chunks, 1)
	assert.Equal(t, posAt(0), res.chunks[0].From)
	assert.Equal(t, 1, s.walked)
}

// A reader that reaches the end of what the file holds demands the gap from the line
// it goes on from, and hands out the chunks its lines came from, oldest first.
func TestAReaderDemandsFromTheLastLineItRead(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	upTo := posAt(4 * time.Second)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(fromStart, &upTo)}}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{}
	s.cover = writes(t, file, row, func(d logsync.Demand) []logstore.Line { return web1Lines(d.At, d.Far) })

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Len(t, res.records, 10)
	require.Len(t, s.demands, 1)
	assert.Equal(t, upTo, s.demands[0].At)
	assert.Equal(t, new(passedLine(web1Line(4))), s.demands[0].From)
	assert.Equal(t, 5, s.demands[0].Want)
	require.Len(t, res.chunks, 2)
	assert.Equal(t, posAt(0), res.chunks[0].From)
	assert.Equal(t, posAt(5*time.Second), res.chunks[1].From)
}

// A chunk a demand grows is reported once, as the last walk read it.
func TestAReaderReportsAGrownChunkOnce(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	upTo := posAt(4 * time.Second)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(fromStart, &upTo)}}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		f := logstore.Fill{Stream: row, Lines: web1Lines(d.At, nil), Prev: &d.From.Pos, Merge: true}
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Covered}, nil
	}}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	require.Len(t, res.chunks, 1)
	assert.Equal(t, posAt(59*time.Second), res.chunks[0].To)
}

// A range a demand proved empty is crossed by the walk that follows it alone: past it
// the reader demands again.
func TestAReaderCrossesAProvedRangeOnce(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	proved := logsync.Proved{From: fromStart.Next(), To: posAt(9*time.Second + 1)}
	s := &scriptedSyncer{}
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) == 1 {
			return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{proved}}, nil
		}
		return writes(t, file, row, func(d logsync.Demand) []logstore.Line { return web1Lines(d.At, d.Far) })(d)
	}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 3)
	require.NoError(t, err)

	assert.Equal(t, []logline.Record{web1Record(10), web1Record(11), web1Record(12)}, res.records)
	require.Len(t, s.demands, 2)
	assert.Equal(t, proved.To, s.demands[1].At)
}

// Lines saved inside a proved range before the reader walks it are read, not crossed.
func TestAReaderReadsLinesSavedInsideAProvedRange(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		// Another read saves 10:00:05 to 10:00:07 after this one proved the range empty.
		after, upTo := posAt(4*time.Second), posAt(7*time.Second)
		_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(after, &upTo)}}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: d.At.Next(), To: posAt(20 * time.Second)}}}, nil
	}}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 3)
	require.NoError(t, err)

	assert.Equal(t, []logline.Record{web1Record(5), web1Record(6), web1Record(7)}, res.records)
	assert.Len(t, s.demands, 1)
}

// A range proved empty through Newest ends the reader there, past the lines saved
// inside it, each read once.
func TestAReaderEndsAtAProofThroughNewest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		saved []int
	}{
		{"with no line saved", nil},
		{"with a line saved inside it", []int{5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
				var lines []logstore.Line
				for _, n := range tc.saved {
					lines = append(lines, web1Line(n))
				}
				if len(lines) > 0 {
					_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: lines}}, false)
					require.NoError(t, err)
				}
				return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: d.At.Next(), To: logstore.Newest}}}, nil
			}}

			res, err := web1Reader(file, row, s, logstore.Oldest).next(t.Context(), 2)
			require.NoError(t, err)

			var want []logline.Record
			for _, n := range tc.saved {
				want = append(want, web1Record(n))
			}
			assert.Equal(t, want, res.records)
			assert.Equal(t, stop{kind: stopEnd}, res.stop)
			assert.Len(t, s.demands, 1)
		})
	}
}

// A range proved empty up to the far bound stops the reader Far with no line.
func TestAReaderStopsFarPastAProvedRange(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	far := posAt(9 * time.Second)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: d.At.Next(), To: *d.Far}}}, nil
	}}
	r := web1Reader(file, row, s, fromStart)
	r.far = &far

	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)

	assert.Empty(t, res.records)
	assert.Nil(t, res.first)
	assert.Equal(t, stop{kind: stopFar}, res.stop)
	assert.Len(t, s.demands, 1)
}

// A reader called again goes on from the last line it read.
func TestAReaderGoesOnFromItsLastLine(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(fromStart, nil)}}, false)
	require.NoError(t, err)
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)

	_, err = r.next(t.Context(), 3)
	require.NoError(t, err)
	res, err := r.next(t.Context(), 2)
	require.NoError(t, err)

	assert.Equal(t, []logline.Record{web1Record(3), web1Record(4)}, res.records)
}

// A reader whose demand fails after it read saved lines stays where it stood: called
// again, it hands those lines out.
func TestAReaderThatFailsStaysWhereItStood(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	upTo := posAt(4 * time.Second)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(fromStart, &upTo)}}, false)
	require.NoError(t, err)
	revoked := errors.New("claim revoked")
	s := &scriptedSyncer{}
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) == 1 {
			return logsync.Outcome{}, revoked
		}
		return writes(t, file, row, func(d logsync.Demand) []logstore.Line { return web1Lines(d.At, d.Far) })(d)
	}
	r := web1Reader(file, row, s, fromStart)

	_, err = r.next(t.Context(), 10)
	require.ErrorIs(t, err, revoked)
	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)

	require.Len(t, res.records, 10)
	assert.Equal(t, web1Record(0), res.records[0])
	assert.Equal(t, new(passedLine(web1Line(0))), res.first)
}

// A far bound past the gap's newer edge is left out of the demand: the gap ends
// before it.
func TestAReaderDemandsNoFarBoundPastItsGap(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	newer := web1Lines(posAt(9*time.Second), nil)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: newer}}, false)
	require.NoError(t, err)
	stopped := errors.New("stopped")
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) { return logsync.Outcome{}, stopped }}
	r := web1Reader(file, row, s, fromStart)
	r.far = new(posAt(20 * time.Second))

	_, err = r.next(t.Context(), 10)
	require.ErrorIs(t, err, stopped)

	require.Len(t, s.demands, 1)
	assert.Nil(t, s.demands[0].Far)
}

// A demand that ends Covered and leaves the reader in its gap fails the reader, which
// would otherwise demand it for ever.
func TestAReaderFailsWhenACoveredDemandMovesItNowhere(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Covered}, nil
	}}

	_, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	assert.ErrorIs(t, err, errNoProgress)
	assert.Len(t, s.demands, 1)
}

// A demand that fails fails the reader with its error.
func TestAReaderFailsWithItsDemandsError(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	revoked := errors.New("claim revoked")
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) { return logsync.Outcome{}, revoked }}

	_, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	assert.ErrorIs(t, err, revoked)
}

// A file that cannot be read fails the reader, which still tells the syncer it has
// walked.
func TestAReaderFailsWhenItsFileFails(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	require.NoError(t, file.Close())
	s := &scriptedSyncer{cover: noDemand(t)}

	_, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	assert.ErrorIs(t, err, logstore.ErrClosed)
	assert.Equal(t, 1, s.walked)
}

// A walk whose read of the file fails fails the reader with its error.
func TestAReaderFailsWhenAWalkCannotReadTheFile(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"chunks", "lines"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file, row := readerFileIn(t, dir)
			_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(fromStart, nil)}}, false)
			require.NoError(t, err)
			dropTable(t, dir, table)
			s := &scriptedSyncer{cover: noDemand(t)}

			_, err = web1Reader(file, row, s, fromStart).next(t.Context(), 10)
			assert.ErrorContains(t, err, "no such table")
		})
	}
}

// dropTable drops table from the log file readerFileIn keeps in dir, from under the
// store.
func dropTable(t *testing.T, dir, table string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "1.db"))
	require.NoError(t, err)
	_, err = db.Exec(`DROP TABLE ` + table)
	require.NoError(t, err)
	require.NoError(t, db.Close())
}

// A call that fails before it walks the range its demand proved leaves no proof behind:
// the next call demands the range again.
func TestAReaderThatFailsKeepsNoProofOfTheCall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file, row := readerFileIn(t, dir)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		dropTable(t, dir, "chunks")
		return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: d.At.Next(), To: posAt(9 * time.Second)}}}, nil
	}}
	r := web1Reader(file, row, s, fromStart)

	_, err := r.next(t.Context(), 10)
	require.ErrorContains(t, err, "no such table")

	assert.Nil(t, r.proved)
	assert.Equal(t, fromStart, r.at)
}

// What a reader meets that a later step builds panics with that step.
func TestAReaderPanicsWhereItsStepIsNotBuilt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		ending logsync.Ending
		step   int
	}{
		{"cut", logsync.Cut, 9},
		{"ended", logsync.Ended, 8},
		{"failed", logsync.Failed, 8},
		{"replaced", logsync.Replaced, 11},
		{"live", logsync.Live, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
				return logsync.Outcome{Ending: tc.ending}, nil
			}}
			r := web1Reader(file, row, s, fromStart)
			assert.PanicsWithValue(t, fmt.Sprintf("not implemented: step %d", tc.step), func() { _, _ = r.next(t.Context(), 1) })
		})
	}
	t.Run("older", func(t *testing.T) {
		t.Parallel()
		file, row := readerFile(t)
		r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, logstore.Newest)
		r.dir = logline.Older
		assert.PanicsWithValue(t, "not implemented: step 7", func() { _, _ = r.next(t.Context(), 1) })
	})
}

// web1Fill is a fill of web-1's lines at seconds from to upTo, both included.
func web1Fill(row int64, from, upTo int) logstore.Fill {
	upToPos := posAt(time.Duration(upTo) * time.Second)
	return logstore.Fill{Stream: row, Lines: web1Lines(posAt(time.Duration(from)*time.Second).Prev(), &upToPos)}
}

// web1Records is web1Record of each second from to upTo, both included.
func web1Records(from, upTo int) []logline.Record {
	var out []logline.Record
	for n := from; n <= upTo; n++ {
		out = append(out, web1Record(n))
	}
	return out
}

// Over 10:00:00 to 10:00:09 and 10:00:30 to 10:00:39 saved apart, a reader demands the
// gap between them once, from its last line, and crosses to the second span through
// the links the read wrote.
func TestAReaderCrossesFromSpanToSpanThroughLinks(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9), web1Fill(row, 30, 39)}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		f := web1Fill(row, 10, 29)
		f.Prev, f.Next = &d.From.Pos, new(posAt(30*time.Second))
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Covered}, nil
	}}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 35)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 34), res.records)
	require.Len(t, s.demands, 1)
	assert.Equal(t, posAt(9*time.Second), s.demands[0].At)
	assert.Equal(t, posAt(9*time.Second), s.demands[0].From.Pos)
}

// A chunk evicted between two walks is a gap on the second, which the reader demands
// again: no line is skipped (G18).
func TestAReaderDemandsAChunkEvictedBetweenWalks(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	written, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9), web1Fill(row, 20, 29)}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{}
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) == 1 {
			f := web1Fill(row, 10, 19)
			f.Prev, f.Next = &d.From.Pos, new(posAt(20*time.Second))
			// The read links up to 10:00:20's chunk, which the janitor then evicts.
			_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
			require.NoError(t, err)
			require.NoError(t, file.Evict(t.Context(), written.Chunks[len(written.Chunks)-1], math.MaxInt64))
			return logsync.Outcome{Ending: logsync.Covered}, nil
		}
		f := web1Fill(row, 20, 29)
		f.Prev = &d.From.Pos
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Covered}, nil
	}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 25)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 24), res.records)
	require.Len(t, s.demands, 2)
	assert.Equal(t, posAt(19*time.Second), s.demands[1].At)
}

// budgetOf is a page's budget with left bytes to spend.
func budgetOf(left int64) *walkBudget {
	b := &walkBudget{}
	b.left.Store(left)
	return b
}

// A walk that spends the page's byte budget stops Cut at its last line, with no
// demand. One whose budget another reader spent reads one line first.
func TestAReaderThatSpendsItsBudgetStopsCut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		left  int64
		lines int
	}{
		// "line n" is 6 bytes.
		{"at a line's end", 18, 3},
		{"inside a line", 13, 3},
		{"spent by another reader", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
			require.NoError(t, err)
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
			r.budget = budgetOf(tc.left)

			res, err := r.next(t.Context(), 10)
			require.NoError(t, err)

			assert.Equal(t, web1Records(0, tc.lines-1), res.records)
			edge := posAt(time.Duration(tc.lines-1) * time.Second)
			assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
			assert.Equal(t, edge, r.at)
		})
	}
}

// A line the caller's test rejects spends the budget as a kept one does, and so does
// the line that fills the page.
func TestEveryLineReadSpendsTheBudget(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
	require.NoError(t, err)
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	r.keep = func(int64, string) bool { return false }
	r.budget = budgetOf(12)

	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)
	assert.Empty(t, res.records)
	edge := posAt(time.Second)
	assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
	assert.Equal(t, edge, res.last.Pos)

	r = web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	r.budget = budgetOf(100)
	res, err = r.next(t.Context(), 2)
	require.NoError(t, err)
	assert.Equal(t, stop{kind: stopFull}, res.stop)
	assert.Equal(t, int64(100-12), r.budget.left.Load())
}

// A walk that spends its budget on the last line before its far bound stops Far: the
// page has nothing more to read.
func TestAReaderThatSpendsItsBudgetAtItsFarBoundStopsFar(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
	require.NoError(t, err)
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	r.far = new(posAt(2 * time.Second))
	r.budget = budgetOf(18)

	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, web1Records(0, 2), res.records)
	assert.Equal(t, stop{kind: stopFar}, res.stop)
}

// A walk that spends its budget inside a span its far bound cuts stops Cut where a
// saved line lies before the bound, and Far where none does.
func TestAReaderThatSpendsItsBudgetBeforeItsFarBoundLooksForALine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		far  time.Duration
		want stopKind
	}{
		{"a line before the bound", 5 * time.Second, stopCut},
		{"no line before the bound", 2*time.Second + time.Millisecond, stopFar},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
			require.NoError(t, err)
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
			r.far = new(posAt(tc.far))
			r.budget = budgetOf(18)

			res, err := r.next(t.Context(), 10)
			require.NoError(t, err)
			assert.Equal(t, web1Records(0, 2), res.records)
			assert.Equal(t, tc.want, res.stop.kind)
		})
	}
}

// A walk that spends its budget on the last line a demand read crosses the range the
// demand proved empty, and stops Far: the page has nothing more to read.
func TestAReaderThatSpendsItsBudgetCrossesAProvedSuffix(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	far := posAt(20 * time.Second)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{
			{From: d.At.Next(), To: posAt(0).Prev()},
			{From: posAt(9 * time.Second).Next(), To: *d.Far},
		}}, nil
	}}
	r := web1Reader(file, row, s, fromStart)
	r.far = &far
	r.budget = budgetOf(60)

	res, err := r.next(t.Context(), 20)
	require.NoError(t, err)
	assert.Equal(t, web1Records(0, 9), res.records)
	assert.Equal(t, stop{kind: stopFar}, res.stop)
	assert.Len(t, s.demands, 1)
}

// A walk that spends its budget before a gap no demand proved stops Cut at its last
// line, and demands nothing.
func TestAReaderThatSpendsItsBudgetBeforeAGapStopsCut(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 2)}, false)
	require.NoError(t, err)
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	r.budget = budgetOf(18)

	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, web1Records(0, 2), res.records)
	edge := posAt(2 * time.Second)
	assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
}

// A walk whose look for a line fails fails with the file's error.
func TestAReaderFailsWhenItsLookForALineFails(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	r.far = new(posAt(5 * time.Second))
	r.budget = budgetOf(6)
	// The read transaction ends with ctx, so the look after the first line fails.
	r.keep = func(int64, string) bool { cancel(); return true }

	_, err = r.next(ctx, 10)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, fromStart, r.at)
	assert.Nil(t, r.from)
	assert.Nil(t, r.proved)

	// Called again, it hands the line out. The failed call spent the budget.
	r.keep = func(int64, string) bool { return true }
	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, web1Records(0, 0), res.records)
	edge := posAt(0)
	assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
}

// A walk that spends its budget crosses what the last demand proved only up to a
// span or a gap inside it, and stops Cut at its last line where one lies before the
// far bound: the lines saved inside the proof are the next page's.
func TestAReaderThatSpendsItsBudgetStopsAtWhatAProofHolds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// saved is the seconds another read saves inside the proof, none for none.
		saved []int
		// provedTo is the proof's last second.
		provedTo int
	}{
		{"a span saved inside the proof", []int{15, 16, 17}, 20},
		{"a gap past the proof", nil, 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			far := posAt(20 * time.Second)
			s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
				fills := []logstore.Fill{web1Fill(row, 0, 9)}
				if len(tc.saved) > 0 {
					fills = append(fills, web1Fill(row, tc.saved[0], tc.saved[len(tc.saved)-1]))
				}
				_, err := file.Write(t.Context(), fills, false)
				require.NoError(t, err)
				return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{
					{From: d.At.Next(), To: posAt(0).Prev()},
					{From: posAt(9 * time.Second).Next(), To: posAt(time.Duration(tc.provedTo) * time.Second)},
				}}, nil
			}}
			r := web1Reader(file, row, s, fromStart)
			r.far = &far
			r.budget = budgetOf(60)

			res, err := r.next(t.Context(), 20)
			require.NoError(t, err)
			assert.Equal(t, web1Records(0, 9), res.records)
			edge := posAt(9 * time.Second)
			assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
			assert.Len(t, s.demands, 1)
		})
	}
}

// Readers share the page's budget: one whose demand returns after another spent it
// charges the one line it reads, and stops Cut there.
func TestAReaderChargesTheBudgetAnotherReaderSpent(t *testing.T) {
	t.Parallel()
	budget := budgetOf(6)
	fileA, rowA := readerFile(t)
	_, err := fileA.Write(t.Context(), []logstore.Fill{web1Fill(rowA, 0, 9)}, false)
	require.NoError(t, err)
	a := web1Reader(fileA, rowA, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	a.budget = budget
	_, err = a.next(t.Context(), 10)
	require.NoError(t, err)

	fileB, rowB := readerFile(t)
	sB := &scriptedSyncer{}
	sB.cover = writes(t, fileB, rowB, func(d logsync.Demand) []logstore.Line { return web1Lines(d.At, d.Far) })
	b := web1Reader(fileB, rowB, sB, fromStart)
	b.far = new(posAt(9 * time.Second))
	b.budget = budget

	res, err := b.next(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, web1Records(0, 0), res.records)
	edge := posAt(0)
	assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
	assert.Equal(t, int64(-6), budget.left.Load())
	assert.Len(t, sB.demands, 1)
}

// A finished instance read to its last line ends its reader, whether or not the walk
// spent its budget there: the lost gap past it holds nothing to read.
func TestAReaderEndsPastAFinishedInstancesLastLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		budget *walkBudget
	}{
		{"with budget left", nil},
		{"with the budget spent on its last line", budgetOf(60)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			f := web1Fill(row, 0, 9)
			f.AtEnd = true
			_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
			require.NoError(t, err)
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
			r.far = new(posAt(20 * time.Second))
			r.budget = tc.budget

			res, err := r.next(t.Context(), 20)
			require.NoError(t, err)
			assert.Equal(t, web1Records(0, 9), res.records)
			assert.Equal(t, stop{kind: stopEnd}, res.stop)
		})
	}
}
