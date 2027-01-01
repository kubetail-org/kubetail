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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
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

func (s *scriptedSyncer) FollowCommits() uint64 { return 0 }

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

// A reader moving into a counted padding of three lines from 10:00:05 on demands a gap
// with what is left of it, and stops Far at its last line.
func TestAReaderDemandsWhatIsLeftOfItsPadding(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{}
	// The first read saves up to 10:00:06, the second the rest.
	s.cover = writes(t, file, row, func(d logsync.Demand) []logstore.Line {
		if d.At == fromStart {
			return web1Lines(d.At, new(posAt(6*time.Second)))
		}
		return web1Lines(d.At, nil)
	})
	r := web1Reader(file, row, s, fromStart)
	r.pad = &padCount{beyond: func(ts int64) bool { return ts >= posAt(5*time.Second).TS }, left: 3}

	res, err := r.next(t.Context(), 100)
	require.NoError(t, err)

	assert.Len(t, res.records, 8)
	assert.Equal(t, stopFar, res.stop.kind)
	require.Len(t, s.demands, 2)
	assert.Equal(t, 3, s.demands[0].Pad.Left)
	assert.Equal(t, 1, s.demands[1].Pad.Left)
	assert.True(t, s.demands[1].Pad.Beyond(posAt(7*time.Second).TS))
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
	assert.Equal(t, []logsync.PassedLine{logsync.PassedLineOf(web1Line(0)), logsync.PassedLineOf(web1Line(2)), logsync.PassedLineOf(web1Line(4))}, res.passed)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(0))), res.first)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(4))), res.last)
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
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(4))), s.demands[0].From)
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
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(0))), res.first)
}

// A far bound past the gap's newer edge stays in the demand: the chunk that ends the
// gap may be gone by the time the syncer reads it.
func TestAReaderDemandsItsFarBoundPastItsGap(t *testing.T) {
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
	assert.Equal(t, r.far, s.demands[0].Far)
}

// A demand that ends Covered and leaves the reader in its gap is sent once more, since
// a restart can drop a span another read filled. A second that leaves it there too
// fails the reader, which would otherwise demand it for ever.
func TestAReaderFailsWhenACoveredDemandMovesItNowhere(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Covered}, nil
	}}

	_, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	assert.ErrorIs(t, err, errNoProgress)
	assert.Len(t, s.demands, 2)
}

// A covered demand whose span a restart dropped before the walk meets the gap again,
// and its second ending stands: here the instance was replaced, and the reader stops
// where it began, its lines unread.
func TestAReaderSendsACoveredDemandAgainWhenItsSpanIsDropped(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{}
	s.cover = func(logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) == 1 {
			return logsync.Outcome{Ending: logsync.Covered}, nil
		}
		return logsync.Outcome{Ending: logsync.Replaced}, nil
	}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, stop{kind: stopReplaced, edge: &fromStart}, res.stop)
	assert.Len(t, s.demands, 2)
}

// A demand that ends Replaced after its read saved 10:00:00 to 10:00:04 stops the
// reader there, once it has handed out those lines: the page is cut at the edge (G20).
func TestAReaderWhoseInstanceWasReplacedStopsAtTheEdge(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: stopsAfter(t, file, row, 4, logsync.Replaced, nil)}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 4), res.records)
	assert.Equal(t, stop{kind: stopReplaced, edge: new(posAt(4 * time.Second))}, res.stop)
	assert.Len(t, s.demands, 1)
}

// A demand that ends Replaced with no edge, the restart before its first write, stops
// the reader at the last line it read from the file.
func TestAReaderWhoseInstanceWasReplacedBeforeAWriteStopsAtItsLastLine(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 2)}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Replaced}, nil
	}}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 2), res.records)
	assert.Equal(t, stop{kind: stopReplaced, edge: new(posAt(2 * time.Second))}, res.stop)
}

// A demand that ends Replaced at 10:00:04, whose saved lines the file has since
// dropped below it, stops the reader at the last line it reached.
func TestAReaderWhoseReplacedReadsLinesWereDroppedStopsAtItsLastLine(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 2)}, false)
	require.NoError(t, err)
	edge := posAt(4 * time.Second)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Replaced, Edge: &edge}, nil
	}}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 2), res.records)
	assert.Equal(t, stop{kind: stopReplaced, edge: new(posAt(2 * time.Second))}, res.stop)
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

// A walk whose read of the file fails fails the reader with its error: of its chunks,
// its lines, the line it goes on from at a replaced timestamp, or the lines above a
// lost gap, or a range proved lost, it crosses going older.
func TestAReaderFailsWhenAWalkCannotReadTheFile(t *testing.T) {
	t.Parallel()
	c := logstore.Line{Pos: posAt(5 * time.Second), Message: "c"}
	saved := func(row int64) []logstore.Fill {
		return []logstore.Fill{{Stream: row, Lines: web1Lines(fromStart, nil)}}
	}
	for _, tc := range []struct {
		name  string
		table string
		fills func(row int64) []logstore.Fill
		set   func(r *reader)
	}{
		{"chunks", "chunks", saved, func(*reader) {}},
		{"lines", "lines", saved, func(*reader) {}},
		{"the line it goes on from", "lines", func(row int64) []logstore.Fill {
			return []logstore.Fill{{Stream: row, Lines: []logstore.Line{c}, Replace: true}}
		}, func(r *reader) { r.at, r.from = c.Pos, &logsync.PassedLine{Pos: c.Pos} }},
		{"the lines above a lost gap", "lines", func(row int64) []logstore.Fill {
			return rotated(row, [2]int{0, 9}, [2]int{40, 49})
		}, func(r *reader) { r.at, r.dir = posAt(40*time.Second), logline.Older }},
		{"the lines above a range proved lost", "lines", func(row int64) []logstore.Fill {
			return []logstore.Fill{web1Fill(row, 1, 2)}
		}, func(r *reader) {
			r.at, r.dir = pastLine(9), logline.Older
			r.proved = []logsync.Proved{{From: posAt(2 * time.Second).Next(), To: posAt(9 * time.Second), Lost: true}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file, row := readerFileIn(t, dir)
			for _, f := range tc.fills(row) {
				_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
				require.NoError(t, err)
			}
			dropTable(t, dir, tc.table)
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
			tc.set(r)

			_, err := r.next(t.Context(), 10)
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

// followedReader is a reader going newer from 10:00:<from> over s and web-1's file as a
// follow that started at 10:00:30 and has saved up to 10:00:40 leaves it.
func followedReader(t *testing.T, s *scriptedSyncer, from int) (*logstore.Store, int64, *reader) {
	t.Helper()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 30, 40)}, false)
	require.NoError(t, err)
	at := logstore.Pos{TS: posAt(time.Duration(from) * time.Second).TS, Ord: -1}
	return file, row, web1Reader(file, row, s, at)
}

// commit saves web-1's lines at seconds from to upTo, as the follow's next commit does.
func commit(t *testing.T, file *logstore.Store, row int64, from, upTo int) {
	t.Helper()
	f := web1Fill(row, from, upTo)
	f.Prev = new(posAt(time.Duration(from-1) * time.Second))
	_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
	require.NoError(t, err)
}

// atLiveEnd is a syncer's answer past the commit of a connected follow that holds no
// unsaved line.
func atLiveEnd(logsync.Demand) (logsync.Outcome, error) {
	return logsync.Outcome{Ending: logsync.Live}, nil
}

// A reader going newer from 10:00:35 hands out 10:00:35 to 10:00:40 and stops Live,
// with one demand past the follow's commit. After the follow's next commit, it hands
// out the new lines. (Step 12, cases 7 and 8)
func TestAReaderStopsLiveAtTheFollowsCommit(t *testing.T) {
	t.Parallel()
	s := &scriptedSyncer{cover: atLiveEnd}
	file, row, r := followedReader(t, s, 35)

	res, err := r.next(t.Context(), 100)
	require.NoError(t, err)

	assert.Equal(t, web1Records(35, 40), res.records)
	assert.Equal(t, stop{kind: stopLive}, res.stop)
	require.Len(t, s.demands, 1)
	assert.Equal(t, posAt(40*time.Second), s.demands[0].At)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(40))), s.demands[0].From)

	commit(t, file, row, 41, 42)
	res, err = r.next(t.Context(), 100)
	require.NoError(t, err)

	assert.Equal(t, web1Records(41, 42), res.records)
	assert.Equal(t, stop{kind: stopLive}, res.stop)
	require.Len(t, s.demands, 2)
	assert.Equal(t, posAt(42*time.Second), s.demands[1].At)
}

// A follow that stays disconnected proves nothing past its commit: the demand there
// ends Failed once the page's tries are spent, and the reader stops Failed with the
// lines the follow saved. (Step 12, case 9)
func TestAReaderAtADisconnectedFollowStopsFailed(t *testing.T) {
	t.Parallel()
	cause := refusal.New(refusal.CodeReadFailed, "the follow is not connected")
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Failed, Cause: cause}, nil
	}}
	_, _, r := followedReader(t, s, 35)

	res, err := r.next(t.Context(), 100)
	require.NoError(t, err)

	assert.Equal(t, web1Records(35, 40), res.records)
	assert.Equal(t, stop{kind: stopFailed, cause: cause}, res.stop)
	assert.Len(t, s.demands, 1)
}

// A reader that stands at the commit of a quiet follow stops Live on one walk and one
// demand, where it stood. (Step 12, case 10)
func TestAReaderAtAQuietFollowsCommitStopsAtOnce(t *testing.T) {
	t.Parallel()
	s := &scriptedSyncer{cover: atLiveEnd}
	_, _, r := followedReader(t, s, 35)
	_, err := r.next(t.Context(), 100)
	require.NoError(t, err)
	demands, walked := len(s.demands), s.walked

	res, err := r.next(t.Context(), 100)
	require.NoError(t, err)

	assert.Empty(t, res.records)
	assert.Equal(t, stop{kind: stopLive}, res.stop)
	assert.Len(t, s.demands, demands+1)
	assert.Equal(t, walked+1, s.walked)
	assert.Equal(t, posAt(40*time.Second), r.at)
}

// A demand past the follow's commit that waited for the follow to save 10:00:41 and
// 10:00:42 ends Covered: the reader hands out both, then stops Live at the new
// commit. (Step 12, case 11)
func TestAReaderHandsOutTheLinesAFollowSavedWhileItsDemandWaited(t *testing.T) {
	t.Parallel()
	s := &scriptedSyncer{}
	file, row, r := followedReader(t, s, 35)
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) > 1 {
			return atLiveEnd(d)
		}
		commit(t, file, row, 41, 42)
		return logsync.Outcome{Ending: logsync.Covered}, nil
	}

	res, err := r.next(t.Context(), 100)
	require.NoError(t, err)

	assert.Equal(t, web1Records(35, 42), res.records)
	assert.Equal(t, stop{kind: stopLive}, res.stop)
	require.Len(t, s.demands, 2)
	assert.Equal(t, posAt(40*time.Second), s.demands[0].At)
	assert.Equal(t, posAt(42*time.Second), s.demands[1].At)
}

// A reader going newer from 10:00:00 demands the stretch below the follow's start as
// any gap, then crosses into the follow's lines up to its commit. (Step 12, case 12)
func TestAReaderDemandsTheStretchBelowAFollowsStart(t *testing.T) {
	t.Parallel()
	s := &scriptedSyncer{}
	file, row, r := followedReader(t, s, 0)
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) > 1 {
			return atLiveEnd(d)
		}
		f := web1Fill(row, 0, 29)
		f.Next = new(posAt(30 * time.Second))
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Covered}, nil
	}

	res, err := r.next(t.Context(), 100)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 40), res.records)
	assert.Equal(t, stop{kind: stopLive}, res.stop)
	require.Len(t, s.demands, 2)
	assert.Equal(t, fromStart, s.demands[0].At)
	assert.Nil(t, s.demands[0].From)
	assert.Equal(t, posAt(40*time.Second), s.demands[1].At)
}

// failsAfter writes web-1's lines up to second upTo to row of file, as a forward read
// from d.At would before it fails, and ends Failed with its edge at upTo.
func failsAfter(t *testing.T, file *logstore.Store, row int64, upTo int, cause error) func(logsync.Demand) (logsync.Outcome, error) {
	return stopsAfter(t, file, row, upTo, logsync.Failed, cause)
}

// stopsAfter is failsAfter for a demand that ends ending.
func stopsAfter(t *testing.T, file *logstore.Store, row int64, upTo int, ending logsync.Ending, cause error) func(logsync.Demand) (logsync.Outcome, error) {
	return func(d logsync.Demand) (logsync.Outcome, error) {
		edge := posAt(time.Duration(upTo) * time.Second)
		f := logstore.Fill{Stream: row, Lines: web1Lines(d.At, &edge)}
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
		o := logsync.Outcome{Ending: ending, Edge: &edge, Cause: cause}
		if first := f.Lines[0].Pos; d.At.Next().Compare(first) < 0 {
			o.Proved = []logsync.Proved{{From: d.At.Next(), To: first.Prev()}}
		}
		return o, nil
	}
}

// A demand that fails after its read saved 10:00:00 to 10:00:04 stops the reader
// Failed, with the read's edge and cause, once it has handed out those lines. (G26)
func TestAReaderWhoseDemandFailsHandsOutTheLinesUpToItsEdge(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	cause := refusal.New(refusal.CodeReadFailed, "the node answered 503 three times")
	s := &scriptedSyncer{cover: failsAfter(t, file, row, 4, cause)}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 4), res.records)
	assert.Equal(t, stop{kind: stopFailed, edge: new(posAt(4 * time.Second)), cause: cause}, res.stop)
	assert.Len(t, s.demands, 1)
	require.Len(t, res.chunks, 1)
	assert.Equal(t, posAt(0), res.chunks[0].From)
}

// A demand that fails with no edge stops the reader Failed with the lines it had.
// (G26)
func TestAReaderWhoseDemandFailsWithNoEdgeStopsWhereItStood(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	upTo := posAt(2 * time.Second)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(fromStart, &upTo)}}, false)
	require.NoError(t, err)
	cause := refusal.New(refusal.CodeReadFailed, "the node sent nothing")
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Failed, Cause: cause}, nil
	}}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 2), res.records)
	assert.Equal(t, stop{kind: stopFailed, cause: cause}, res.stop)
	assert.Len(t, res.chunks, 1)
}

// A reader that the lines a failed read saved fill stops Full, and so does one an
// ended or a cut read's lines fill: the page has what it needs of the instance, and
// the next page meets the failure, the ending or the limit. (G24, G26)
func TestAReaderThatAFailedReadFillsStopsFull(t *testing.T) {
	t.Parallel()
	for name, ending := range map[string]logsync.Ending{"failed": logsync.Failed, "ended": logsync.Ended, "cut": logsync.Cut} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			s := &scriptedSyncer{cover: stopsAfter(t, file, row, 4, ending, errors.New("the node sent nothing"))}

			res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 3)
			require.NoError(t, err)

			assert.Equal(t, web1Records(0, 2), res.records)
			assert.Equal(t, stop{kind: stopFull}, res.stop)
		})
	}
}

// A reader whose walk to a failed read's edge fails returns the file's error.
func TestAReaderFailsWhenItsWalkToAFailedEdgeFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file, row := readerFileIn(t, dir)
	edge := posAt(4 * time.Second)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		dropTable(t, dir, "chunks")
		return logsync.Outcome{Ending: logsync.Failed, Edge: &edge}, nil
	}}

	_, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)

	require.ErrorContains(t, err, "no such table")
}

// A reader with a far bound walks to a failed read's edge no farther than the bound.
func TestAReaderWalksToAFailedEdgeNoFartherThanItsBound(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: failsAfter(t, file, row, 4, errors.New("the node sent nothing"))}
	r := web1Reader(file, row, s, fromStart)
	far := posAt(2 * time.Second)
	r.far = &far

	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 2), res.records)
	assert.Equal(t, stopFailed, res.stop.kind)
	assert.Equal(t, &far, r.far, "the reader keeps its own bound")
}

// A demand that Ended stops the reader at End, with its cause, after one demand: a
// 403's denial, or a pod gone with none. (G27)
func TestAReaderWhoseDemandEndedStopsAtEnd(t *testing.T) {
	t.Parallel()
	for name, cause := range map[string]error{
		"denied": refusal.New(refusal.CodeDenied, `pods "web-1" is forbidden`),
		"gone":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
				return logsync.Outcome{Ending: logsync.Ended, Cause: cause}, nil
			}}

			res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
			require.NoError(t, err)

			assert.Empty(t, res.records)
			assert.Equal(t, stop{kind: stopEnd, cause: cause}, res.stop)
			assert.Len(t, s.demands, 1)
		})
	}
}

// A demand that Ended after its read saved 10:00:00 to 10:00:04 stops the reader at
// End, with its cause and no edge, once it has handed out those lines: a 403 after a
// try that wrote lines, or a pod gone after one. (G26)
func TestAReaderWhoseDemandEndedHandsOutTheLinesUpToItsEdge(t *testing.T) {
	t.Parallel()
	for name, cause := range map[string]error{
		"denied": refusal.New(refusal.CodeDenied, `pods "web-1" is forbidden`),
		"gone":   errors.New(`pods "web-1" not found`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			s := &scriptedSyncer{cover: stopsAfter(t, file, row, 4, logsync.Ended, cause)}

			res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
			require.NoError(t, err)

			assert.Equal(t, web1Records(0, 4), res.records)
			assert.Equal(t, stop{kind: stopEnd, cause: cause}, res.stop)
			assert.Len(t, s.demands, 1)
			require.Len(t, res.chunks, 1)
			assert.Equal(t, posAt(0), res.chunks[0].From)
		})
	}
}

// A demand for a previous log the cluster no longer serves ends Ended as
// stream-skipped. The reader then hands out what the file holds of the instance with no
// other demand, stops at End, and says where the log broke off: the edge the demand
// reached, or the place it read from. (G22)
func TestAReaderWhosePreviousLogIsNoLongerServedHandsOutWhatTheFileHolds(t *testing.T) {
	t.Parallel()
	cause := refusal.New(refusal.CodeStreamSkipped, "the cluster no longer serves this previous log")
	unserved := func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Ended, Cause: cause}, nil
	}
	for _, tc := range []struct {
		name string
		// held is the seconds the file holds, from and up to, nil for an empty file.
		held    []int
		dir     logline.Direction
		at      logstore.Pos
		saves   bool
		want    []logline.Record
		brokeAt logstore.Pos
	}{
		{"newer, the read saved lines before it failed", nil, logline.Newer, fromStart, true, web1Records(0, 4), posAt(4 * time.Second)},
		{"newer, the file holds nothing", nil, logline.Newer, fromStart, false, nil, fromStart},
		{"newer, to lines the file holds", []int{5, 9}, logline.Newer, fromStart, false, web1Records(5, 9), fromStart},
		{"newer, past the lines the file holds", []int{0, 4}, logline.Newer, fromStart, false, web1Records(0, 4), posAt(4 * time.Second)},
		{"older, to lines the file holds", []int{5, 9}, logline.Older, pastLine(20), false, web1RecordsDown(9, 5), pastLine(20)},
		{"older, past the lines the file holds", []int{5, 9}, logline.Older, pastLine(9), false, web1RecordsDown(9, 5), posAt(5 * time.Second)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			if tc.held != nil {
				_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, tc.held[0], tc.held[1])}, false)
				require.NoError(t, err)
			}
			s := &scriptedSyncer{cover: unserved}
			if tc.saves {
				s.cover = stopsAfter(t, file, row, 4, logsync.Ended, cause)
			}
			r := web1Reader(file, row, s, tc.at)
			r.dir = tc.dir

			res, err := r.next(t.Context(), 10)
			require.NoError(t, err)

			assert.Equal(t, tc.want, res.records)
			assert.Equal(t, stop{kind: stopEnd}, res.stop)
			assert.Equal(t, &unservedLog{at: tc.brokeAt, cause: cause}, res.unserved)
			assert.Len(t, s.demands, 1)
		})
	}
}

// A reader whose instance is past its caller stops at End with no cause where its
// demand ends Ended, Failed or Live: how the read ended is no news. (G22)
func TestAReaderPastItsInstanceIgnoresItsFailure(t *testing.T) {
	t.Parallel()
	for name, o := range map[string]logsync.Outcome{
		"failed":   {Ending: logsync.Failed, Cause: refusal.New(refusal.CodeReadFailed, "503")},
		"denied":   {Ending: logsync.Ended, Cause: refusal.New(refusal.CodeDenied, "403")},
		"unserved": {Ending: logsync.Ended, Cause: refusal.New(refusal.CodeStreamSkipped, "400")},
		"live":     {Ending: logsync.Live},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) { return o, nil }}
			r := web1Reader(file, row, s, fromStart)
			r.past = true

			res, err := r.next(t.Context(), 10)
			require.NoError(t, err)

			assert.Empty(t, res.records)
			assert.Equal(t, stop{kind: stopEnd}, res.stop)
			assert.True(t, res.past)
			assert.Len(t, s.demands, 1)
		})
	}
}

// A demand cut at a limit after its read saved 10:00:00 to 10:00:04 stops the reader
// Cut at that edge, with no cause, once it has handed out those lines. (G24)
func TestAReaderWhoseDemandIsCutHandsOutTheLinesUpToItsEdge(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: stopsAfter(t, file, row, 4, logsync.Cut, nil)}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 4), res.records)
	assert.Equal(t, stop{kind: stopCut, edge: new(posAt(4 * time.Second))}, res.stop)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(4))), res.last)
	assert.Len(t, s.demands, 1)
	require.Len(t, res.chunks, 1)
}

// A reader whose walk to a cut read's edge meets a gap demands it again: here the
// read reports its edge at 10:00:04, but the file holds its lines only to 10:00:02,
// as when a restart trims unproved lines. The reader hands out every line up to the
// edge, and the page goes on from it with none skipped. (G24)
func TestAReaderDemandsAGapBeforeACutEdge(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	edge := posAt(4 * time.Second)
	lost := posAt(2 * time.Second)
	s := &scriptedSyncer{}
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) > 1 {
			return stopsAfter(t, file, row, 4, logsync.Cut, nil)(d)
		}
		_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(d.At, &lost)}}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Cut, Edge: &edge}, nil
	}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 4), res.records)
	assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
	require.Len(t, s.demands, 2)
	assert.Equal(t, lost, s.demands[1].At)
}

// A demand that fails or is denied after its read saved 10:00:00 to 10:00:04, of
// which the file has since dropped some or all, stops the reader as the demand ended,
// once, with the lines the file still holds: a Failed stop's edge is the last line
// the reader reached, kept or not, nil with none. (G26, G27)
func TestAReaderWhoseEndedDemandsLinesAreDroppedKeepsTheEnding(t *testing.T) {
	t.Parallel()
	failed := refusal.New(refusal.CodeReadFailed, "the node sent nothing")
	denied := refusal.New(refusal.CodeDenied, `pods "web-1" is forbidden`)
	keepAll := func(int64, string) bool { return true }
	for name, tc := range map[string]struct {
		ending logsync.Ending
		cause  error
		kept   int // the last second the file keeps, -1 for none
		keep   func(int64, string) bool
		want   []logline.Record
		stop   stop
	}{
		"failed": {logsync.Failed, failed, 2, keepAll, web1Records(0, 2), stop{kind: stopFailed, edge: new(posAt(2 * time.Second)), cause: failed}},
		"failed, its last line rejected": {
			logsync.Failed, failed, 2, func(_ int64, m string) bool { return m != "line 2" },
			web1Records(0, 1), stop{kind: stopFailed, edge: new(posAt(2 * time.Second)), cause: failed},
		},
		"failed, every line dropped": {logsync.Failed, failed, -1, keepAll, nil, stop{kind: stopFailed, cause: failed}},
		"denied":                     {logsync.Ended, denied, 2, keepAll, web1Records(0, 2), stop{kind: stopEnd, cause: denied}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			edge := posAt(4 * time.Second)
			s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
				if tc.kept >= 0 {
					_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, tc.kept)}, false)
					require.NoError(t, err)
				}
				return logsync.Outcome{Ending: tc.ending, Edge: &edge, Cause: tc.cause}, nil
			}}
			r := web1Reader(file, row, s, fromStart)
			r.keep = tc.keep

			res, err := r.next(t.Context(), 10)
			require.NoError(t, err)

			assert.Equal(t, tc.want, res.records)
			assert.Equal(t, tc.stop, res.stop)
			assert.Len(t, s.demands, 1)
		})
	}
}

// A demand cut at 10:00:04 after the reader handed out the saved 10:00:00 to
// 10:00:02, whose own lines the file has all dropped, cuts the reader at 10:00:02:
// it keeps what it handed out, and the next page asks again. (G24)
func TestAReaderWhoseCutDemandsLinesAreAllDroppedIsCutAtItsLastLine(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 2)}, false)
	require.NoError(t, err)
	edge := posAt(4 * time.Second)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Cut, Edge: &edge}, nil
	}}

	res, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 2), res.records)
	assert.Equal(t, stop{kind: stopCut, edge: new(posAt(2 * time.Second))}, res.stop)
	assert.Len(t, s.demands, 1)
}

// A demand cut at 10:00:04 whose saved lines the file has all dropped, before the
// reader handed out any line, leaves it where it stood, and the call fails rather
// than demand the same gap again.
func TestAReaderWhoseCutDemandsLinesAreAllDroppedFails(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	edge := posAt(4 * time.Second)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Cut, Edge: &edge}, nil
	}}
	r := web1Reader(file, row, s, fromStart)

	_, err := r.next(t.Context(), 10)

	require.ErrorIs(t, err, errNoProgress)
	assert.Len(t, s.demands, 1)
	assert.Equal(t, fromStart, r.at)
}

// Going older, a demand cut at 10:00:40 whose read wrote 10:00:50 to 10:00:59, of
// which the file holds only 10:00:57 on, has the reader demand the lost lines before
// it crosses the empty window to the edge. (G24)
func TestAReaderGoingOlderDemandsAGapBeforeACutEdge(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	edge := posAt(40 * time.Second)
	s := &scriptedSyncer{}
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) > 1 {
			return cutOlderAt(t, file, row, 40, 50, 56)(d)
		}
		_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 57, 59)}, false)
		require.NoError(t, err)
		oldest, newest := posAt(50*time.Second), posAt(59*time.Second)
		proved := []logsync.Proved{{From: edge, To: oldest.Prev()}, {From: newest.Next(), To: d.At.Prev()}}
		return logsync.Outcome{Ending: logsync.Cut, Edge: &edge, Proved: proved}, nil
	}

	res, err := web1OlderReader(file, row, s, logstore.Newest).next(t.Context(), 20)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(59, 50), res.records)
	assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
	require.Len(t, s.demands, 2)
	assert.Equal(t, posAt(57*time.Second), s.demands[1].At)
}

// A demand cut with no edge fails the call: the page could not tell where to cut.
func TestAReaderFailsWhenItsDemandIsCutWithNoEdge(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Cut}, nil
	}}

	_, err := web1Reader(file, row, s, fromStart).next(t.Context(), 10)

	require.ErrorIs(t, err, errCutWithNoEdge)
}

// cutOlderAt writes web-1's lines at seconds from to upTo, as a backward read from d.At
// would, and ends Cut at the start of the empty window below them, at second edge:
// the read proved the stretch from there to the lines empty. With from past upTo it
// writes no line.
func cutOlderAt(t *testing.T, file *logstore.Store, row int64, edge, from, upTo int) func(logsync.Demand) (logsync.Outcome, error) {
	return func(d logsync.Demand) (logsync.Outcome, error) {
		start := posAt(time.Duration(edge) * time.Second)
		o := logsync.Outcome{Ending: logsync.Cut, Edge: &start, Proved: []logsync.Proved{{From: start, To: d.At.Prev()}}}
		if from <= upTo {
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, from, upTo)}, false)
			require.NoError(t, err)
			oldest, newest := posAt(time.Duration(from)*time.Second), posAt(time.Duration(upTo)*time.Second)
			o.Proved = []logsync.Proved{{From: start, To: oldest.Prev()}, {From: newest.Next(), To: d.At.Prev()}}
		}
		return o, nil
	}
}

// Going older, a demand whose read wrote 10:00:50 to 10:00:59 and was cut at the start
// of the empty window below them, 10:00:40, stops the reader Cut at 10:00:40, past its
// last line, once it has handed out those lines and crossed the empty stretch. (G24)
func TestAReaderGoingOlderWhoseDemandIsCutBelowItsLinesStopsAtTheEdge(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: cutOlderAt(t, file, row, 40, 50, 59)}

	res, err := web1OlderReader(file, row, s, logstore.Newest).next(t.Context(), 20)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(59, 50), res.records)
	assert.Equal(t, stop{kind: stopCut, edge: new(posAt(40 * time.Second))}, res.stop)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(50))), res.last)
	assert.Len(t, s.demands, 1)
}

// Going older, a demand cut inside its first window, with no line, stops the reader
// Cut at that window's start having read none. (G24)
func TestAReaderGoingOlderWhoseDemandIsCutBeforeItsFirstLineReadsNone(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: cutOlderAt(t, file, row, 58, 1, 0)}

	res, err := web1OlderReader(file, row, s, logstore.Newest).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Empty(t, res.records)
	assert.Nil(t, res.first)
	assert.Equal(t, stop{kind: stopCut, edge: new(posAt(58 * time.Second))}, res.stop)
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

// web1LineCost is what a walk spends on one of web-1's lines below second 10: "line n"
// is 6 bytes.
const web1LineCost = lineCost + 6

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
		{"at a line's end", 3 * web1LineCost, 3},
		{"inside a line", 2*web1LineCost + 1, 3},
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
	r.budget = budgetOf(2 * web1LineCost)

	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)
	assert.Empty(t, res.records)
	edge := posAt(time.Second)
	assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
	assert.Equal(t, edge, res.last.Pos)

	r = web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	r.budget = budgetOf(1000)
	res, err = r.next(t.Context(), 2)
	require.NoError(t, err)
	assert.Equal(t, stop{kind: stopFull}, res.stop)
	assert.Equal(t, int64(1000-2*web1LineCost), r.budget.left.Load())
}

// A line with an empty message spends the budget too: a walk whose test rejects a
// backlog of them stops Cut.
func TestALineWithAnEmptyMessageSpendsTheBudget(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	f := web1Fill(row, 0, 9)
	for i := range f.Lines {
		f.Lines[i].Message = ""
	}
	_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
	require.NoError(t, err)
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, fromStart)
	r.keep = func(int64, string) bool { return false }
	r.budget = budgetOf(2 * lineCost)

	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)
	assert.Empty(t, res.records)
	edge := posAt(time.Second)
	assert.Equal(t, stop{kind: stopCut, edge: &edge}, res.stop)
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
	r.budget = budgetOf(3 * web1LineCost)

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
			r.budget = budgetOf(3 * web1LineCost)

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
	r.budget = budgetOf(10 * web1LineCost)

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
	r.budget = budgetOf(3 * web1LineCost)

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
	r.budget = budgetOf(web1LineCost)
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
			r.budget = budgetOf(10 * web1LineCost)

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
	budget := budgetOf(web1LineCost)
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
	assert.Equal(t, int64(-web1LineCost), budget.left.Load())
	assert.Len(t, sB.demands, 1)
}

// The janitor evicts the chunk of the line a reader goes on from while its syncer
// reads the gap: the link down is lost with it, and the reader crosses to the lines
// the read wrote on what the read proved, rather than demanding its place again.
func TestAReaderGoesOnWhenItsLinkDownIsEvictedDuringTheRead(t *testing.T) {
	t.Parallel()
	file, row := evictingFile(t, 0)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
	require.NoError(t, err)
	// A syncer locates after it has read the file, and before its GET.
	h, b := web1Syncer(t, file, row, func() { assert.NoError(t, file.Sweep(t.Context())) })
	r := &reader{
		file: file, syncer: h, st: web1Stream(), row: row, dir: logline.Newer,
		at: web1Line(9).Pos, from: new(logsync.PassedLineOf(web1Line(9))),
		keep: func(int64, string) bool { return true },
	}

	res, err := r.next(t.Context(), 5)
	require.NoError(t, err)

	assert.Equal(t, web1Records(10, 14), res.records)
	assert.Len(t, b.Requests(), 1)
}

// While a reader's demand waits, another read finds the log to begin at a later
// chunk than the one the reader stands below, and the janitor evicts that chunk
// after the demand ends, under a budget of the span the demand holds: the reader
// crosses the gap on the demand's proof, not on the mark the janitor took.
func TestAReaderCrossesTheLogsBeginningAfterItsMarkIsEvicted(t *testing.T) {
	t.Parallel()
	var budget int64
	for _, l := range web1Fill(0, 0, 9).Lines {
		budget += int64(len(l.Message))
	}
	file, row := evictingFile(t, budget)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
	require.NoError(t, err)
	h, b := web1Syncer(t, file, row, func() {})
	later := web1Fill(row, 20, 30)
	later.AtBeginning = true
	r := &reader{
		file: file, st: web1Stream(), row: row, dir: logline.Newer, at: logstore.Oldest,
		keep: func(int64, string) bool { return true },
		syncer: coverFunc{h: h, cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			_, err := file.Write(ctx, []logstore.Fill{later}, false)
			require.NoError(t, err)
			o, err := h.Cover(ctx, d)
			assert.NoError(t, file.Sweep(ctx))
			return o, err
		}},
	}

	res, err := r.next(t.Context(), 5)
	require.NoError(t, err)

	assert.Equal(t, web1Records(0, 4), res.records)
	assert.Empty(t, b.Requests())
}

// Going older, while a reader's demand waits, another read finds the log to begin at
// the chunk the reader stands below, and the janitor evicts that chunk after the
// demand ends: the reader ends on the demand's proof, not on the mark the janitor
// took.
func TestAReaderGoingOlderEndsAtTheLogsBeginningAfterItsMarkIsEvicted(t *testing.T) {
	t.Parallel()
	file, row := evictingFile(t, 0)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 10, 19)}, false)
	require.NoError(t, err)
	h, b := web1Syncer(t, file, row, func() {})
	marked := web1Fill(row, 10, 19)
	marked.AtBeginning = true
	r := &reader{
		file: file, st: web1Stream(), row: row, dir: logline.Older, at: posAt(10 * time.Second),
		from: new(logsync.PassedLineOf(web1Line(10))),
		keep: func(int64, string) bool { return true },
		syncer: coverFunc{h: h, cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			_, err := file.Write(ctx, []logstore.Fill{marked}, false)
			require.NoError(t, err)
			o, err := h.Cover(ctx, d)
			assert.NoError(t, file.Sweep(ctx))
			return o, err
		}},
	}

	res, err := r.next(t.Context(), 5)
	require.NoError(t, err)

	assert.Empty(t, res.records)
	assert.Equal(t, stop{kind: stopEnd}, res.stop)
	assert.Empty(t, b.Requests())
}

// coverFunc is a coverer whose demands go to cover, and whose walks to h. Its follow's
// commits are commits', or with none set, h's.
type coverFunc struct {
	h       *logsync.Handle
	cover   func(context.Context, logsync.Demand) (logsync.Outcome, error)
	commits func() uint64
}

func (c coverFunc) Cover(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
	return c.cover(ctx, d)
}

func (c coverFunc) Walked() { c.h.Walked() }

func (c coverFunc) FollowCommits() uint64 {
	if c.commits != nil {
		return c.commits()
	}
	return c.h.FollowCommits()
}

// evictingFile is a file with web-1's app filed in it, kept to a budget of budget
// bytes, and the row's id. With none, its sweep evicts every chunk.
func evictingFile(t *testing.T, budget int64) (*logstore.Store, int64) {
	t.Helper()
	ret := testRetention
	ret.Bytes = budget
	files := logstore.NewManager(t.TempDir(), ret)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, err := files.OpenOrCreate(1)
	require.NoError(t, err)
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	return file, ids[0]
}

// web1Syncer is a handle on the syncer of web-1's app in row of file, whose reads go
// to the backend it answers, which holds web-1's lines. Its locate runs located
// first. The test releases it when it ends.
func web1Syncer(t *testing.T, file *logstore.Store, row int64, located func()) (*logsync.Handle, *logstest.Backend) {
	t.Helper()
	b := logstest.NewBackend()
	for n := range 60 {
		b.Add(fmt.Sprintf("%s line %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n))
	}
	id := containerID("uid-web-1", "app", 0)
	locate := func(context.Context, logsync.Instance) (kubelet.Log, bool, error) {
		located()
		return kubelet.Log{Key: web1Stream().key, Instance: id}, true, nil
	}
	reg := logsync.NewRegistry(file, locate, nil, logsync.DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	inst := logsync.Instance{Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app", ContainerID: id}
	h, err := reg.Handle(row, inst, logsync.Caller{Backend: kubelet.New(b.Get)})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	return h, b
}

// A reader that starts below a chunk at the log's beginning crosses the lost gap
// before it with no demand, and hands out the chunk's lines with no hole.
func TestAReaderCrossesTheLostGapBeforeTheLogsBeginning(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	f := web1Fill(row, 5, 9)
	f.AtBeginning = true
	_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
	require.NoError(t, err)
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, logstore.Oldest)

	res, err := r.next(t.Context(), 5)
	require.NoError(t, err)

	assert.Equal(t, web1Records(5, 9), res.records)
	assert.Equal(t, stop{kind: stopFull}, res.stop)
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
		{"with the budget spent on its last line", budgetOf(10 * web1LineCost)},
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

// web1OlderReader is web1Reader going older from at.
func web1OlderReader(file *logstore.Store, row int64, s *scriptedSyncer, at logstore.Pos) *reader {
	r := web1Reader(file, row, s, at)
	r.dir = logline.Older
	return r
}

// web1RecordsDown is web1Record of each second from down to downTo, both included,
// newest first, as a reader going older hands them out.
func web1RecordsDown(from, downTo int) []logline.Record {
	var out []logline.Record
	for n := from; n >= downTo; n-- {
		out = append(out, web1Record(n))
	}
	return out
}

// pastLine is where a reader going older from second n, included, stands.
func pastLine(n int) logstore.Pos { return posAt(time.Duration(n) * time.Second).Next() }

// writesOlder writes the d.Want lines plus one of web-1 before d.At, none past d.Far,
// as a backward read from d.At would, and ends Covered: a syncer reading a gap older.
// It links up to the line the reader goes on from, marks a chunk that reaches
// 10:00:00 at-beginning, and proves the range between its newest line and d.At.
func writesOlder(t *testing.T, file *logstore.Store, row int64) func(logsync.Demand) (logsync.Outcome, error) {
	return func(d logsync.Demand) (logsync.Outcome, error) {
		var lines []logstore.Line
		for _, l := range web1Lines(logstore.Oldest, nil) {
			if l.Pos.Compare(d.At) < 0 && (d.Far == nil || l.Pos.Compare(*d.Far) >= 0) {
				lines = append(lines, l)
			}
		}
		lines = lines[max(len(lines)-(d.Want+1), 0):]
		require.NotEmpty(t, lines, "a test's demand reads at least one line")
		f := logstore.Fill{Stream: row, Lines: lines, AtBeginning: lines[0].Pos == web1Line(0).Pos}
		if d.From != nil {
			f.Next = &d.From.Pos
		}
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
		o := logsync.Outcome{Ending: logsync.Covered}
		if newest := lines[len(lines)-1].Pos.Next(); newest.Compare(d.At.Prev()) <= 0 {
			o.Proved = []logsync.Proved{{From: newest, To: d.At.Prev()}}
		}
		return o, nil
	}
}

// Going older from 10:00:59 for 10 lines over a file that holds them, a reader hands
// out 10:00:59 to 10:00:50, newest first, with no demand.
func TestAReaderGoingOlderReadsSavedLinesNewestFirst(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 59)}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{cover: noDemand(t)}

	res, err := web1OlderReader(file, row, s, pastLine(59)).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(59, 50), res.records)
	assert.Equal(t, stop{kind: stopFull}, res.stop)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(59))), res.first)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(50))), res.last)
	require.Len(t, res.chunks, 1)
	assert.Equal(t, 1, s.walked)
}

// On an empty file, a reader going older from the end that wants 10 lines demands the
// gap older, walks again across what the demand proved, and hands out 10:00:59 to
// 10:00:50.
func TestAReaderGoingOlderOnAnEmptyFileDemandsItsLines(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{}
	s.cover = writesOlder(t, file, row)

	res, err := web1OlderReader(file, row, s, logstore.Newest).next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(59, 50), res.records)
	assert.Equal(t, stop{kind: stopFull}, res.stop)
	require.Len(t, s.demands, 1)
	d := s.demands[0]
	assert.Equal(t, logstore.Newest, d.At)
	assert.Equal(t, logline.Older, d.Dir)
	assert.Nil(t, d.From)
	assert.Equal(t, 10, d.Want)
	assert.Equal(t, 2, s.walked)
}

// A reader going older that reaches the oldest line the file holds demands the gap
// below it from that line, and hands out the chunks its lines came from, oldest first.
func TestAReaderGoingOlderDemandsFromTheLastLineItRead(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 50, 59)}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{}
	s.cover = writesOlder(t, file, row)

	res, err := web1OlderReader(file, row, s, pastLine(59)).next(t.Context(), 15)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(59, 45), res.records)
	require.Len(t, s.demands, 1)
	assert.Equal(t, posAt(50*time.Second), s.demands[0].At)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(50))), s.demands[0].From)
	assert.Equal(t, 5, s.demands[0].Want)
	require.Len(t, res.chunks, 2)
	assert.Equal(t, posAt(44*time.Second), res.chunks[0].From)
	assert.Equal(t, posAt(50*time.Second), res.chunks[1].From)
}

// sinceBound is a page's far bound going older with an inclusive Since at d past
// 10:00, as pageCursor.far gives it: before ordinal 0 of its moment, where no line is.
func sinceBound(d time.Duration) *logstore.Pos {
	return new(logline.StreamPos(logline.Bound{At: logline.MomentAt(at(d)), Inclusive: true}, logline.Cursor{}, logline.Newer))
}

// A reader going older with its far bound at 10:00:20 hands out nothing older than
// 10:00:20, and stops Far. The demand carries the bound.
func TestAReaderGoingOlderStopsAtItsFarBound(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{}
	// The syncer reads the whole log, so only the walk keeps the bound.
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		d.Far, d.Want = nil, 60
		return writesOlder(t, file, row)(d)
	}
	r := web1OlderReader(file, row, s, logstore.Newest)
	r.far = sinceBound(20 * time.Second)

	res, err := r.next(t.Context(), 100)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(59, 20), res.records)
	assert.Equal(t, stop{kind: stopFar}, res.stop)
	require.Len(t, s.demands, 1)
	assert.Equal(t, r.far, s.demands[0].Far)
}

// A reader going older over a span that begins at its far bound's moment stops Far at
// the span's first line, whether or not the walk spent its budget there: the gap below
// lies outside the window, and is neither demanded nor a cut.
func TestAReaderGoingOlderStopsFarAtASpanThatBeginsAtItsBound(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		budget *walkBudget
	}{
		{"with budget left", nil},
		// "line nn" is 7 bytes.
		{"with the budget spent on its first line", budgetOf(10 * (lineCost + 7))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 20, 29)}, false)
			require.NoError(t, err)
			r := web1OlderReader(file, row, &scriptedSyncer{cover: noDemand(t)}, pastLine(29))
			r.far = sinceBound(20 * time.Second)
			r.budget = tc.budget

			res, err := r.next(t.Context(), 100)
			require.NoError(t, err)

			assert.Equal(t, web1RecordsDown(29, 20), res.records)
			assert.Equal(t, stop{kind: stopFar}, res.stop)
		})
	}
}

// With a test that keeps only even seconds, a reader going older that wants 3 lines
// hands out 10:00:58, 10:00:56 and 10:00:54, and reports the first and last line it
// read, the way it reads.
func TestAReaderGoingOlderHandsOutTheLinesItsTestKeeps(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 59)}, false)
	require.NoError(t, err)
	r := web1OlderReader(file, row, &scriptedSyncer{cover: noDemand(t)}, pastLine(59))
	r.keep = func(ts int64, _ string) bool { return time.Unix(0, ts).Second()%2 == 0 }

	res, err := r.next(t.Context(), 3)
	require.NoError(t, err)

	assert.Equal(t, []logline.Record{web1Record(58), web1Record(56), web1Record(54)}, res.records)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(59))), res.first)
	assert.Equal(t, new(logsync.PassedLineOf(web1Line(54))), res.last)
}

// A reader going older does not cross an island's newer edge without a demand: over
// 10:00:30 to 10:00:59 and an island of 10:00:00 to 10:00:19 linked to nothing, it
// demands the gap between, then reads on into the island.
func TestAReaderGoingOlderDoesNotCrossAnIslandsNewerEdge(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 19), web1Fill(row, 30, 59)}, false)
	require.NoError(t, err)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		f := web1Fill(row, 20, 29)
		f.Prev, f.Next = new(posAt(19*time.Second)), &d.From.Pos
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Covered}, nil
	}}

	res, err := web1OlderReader(file, row, s, pastLine(59)).next(t.Context(), 45)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(59, 15), res.records)
	require.Len(t, s.demands, 1)
	assert.Equal(t, posAt(30*time.Second), s.demands[0].At)
}

// A range a demand proved empty is crossed, going older, by the walk that follows it
// alone: past it the reader demands again.
func TestAReaderGoingOlderCrossesAProvedRangeOnce(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	proved := logsync.Proved{From: posAt(50 * time.Second), To: logstore.Newest.Prev()}
	s := &scriptedSyncer{}
	s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
		if len(s.demands) == 1 {
			return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{proved}}, nil
		}
		return writesOlder(t, file, row)(d)
	}

	res, err := web1OlderReader(file, row, s, logstore.Newest).next(t.Context(), 3)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(49, 47), res.records)
	require.Len(t, s.demands, 2)
	assert.Equal(t, proved.From, s.demands[1].At)
}

// Lines saved inside a proved range before a reader going older walks it are read,
// not crossed.
func TestAReaderGoingOlderReadsLinesSavedInsideAProvedRange(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		// Another read saves 10:00:40 to 10:00:44 after this one proved the range empty.
		_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 40, 44)}, false)
		require.NoError(t, err)
		return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: posAt(30 * time.Second), To: d.At.Prev()}}}, nil
	}}

	res, err := web1OlderReader(file, row, s, logstore.Newest).next(t.Context(), 3)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(44, 42), res.records)
	assert.Len(t, s.demands, 1)
}

// A walk going older that spends the page's byte budget stops Cut at its last line
// where a saved line lies before its far bound, and Far where none does.
func TestAReaderGoingOlderThatSpendsItsBudgetStopsCutOrFar(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		far  *logstore.Pos
		want stop
	}{
		{"with no bound", nil, stop{kind: stopCut, edge: new(posAt(7 * time.Second))}},
		{"a line before the bound", sinceBound(5 * time.Second), stop{kind: stopCut, edge: new(posAt(7 * time.Second))}},
		{"no line before the bound", sinceBound(6*time.Second + time.Millisecond), stop{kind: stopFar}},
		{"spent at the bound", sinceBound(7 * time.Second), stop{kind: stopFar}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
			require.NoError(t, err)
			r := web1OlderReader(file, row, &scriptedSyncer{cover: noDemand(t)}, pastLine(9))
			r.far = tc.far
			r.budget = budgetOf(3 * web1LineCost)

			res, err := r.next(t.Context(), 10)
			require.NoError(t, err)
			assert.Equal(t, web1RecordsDown(9, 7), res.records)
			assert.Equal(t, tc.want, res.stop)
		})
	}
}

// A walk going older that spends the page's byte budget at the oldest line the file
// holds stops Cut at that line, with no demand: the gap below it may hold lines.
func TestAReaderGoingOlderThatSpendsItsBudgetBeforeAGapStopsCut(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 7, 9)}, false)
	require.NoError(t, err)
	r := web1OlderReader(file, row, &scriptedSyncer{cover: noDemand(t)}, pastLine(9))
	r.budget = budgetOf(3 * web1LineCost)

	res, err := r.next(t.Context(), 10)
	require.NoError(t, err)

	assert.Equal(t, web1RecordsDown(9, 7), res.records)
	assert.Equal(t, stop{kind: stopCut, edge: new(posAt(7 * time.Second))}, res.stop)
}

// Going older, a lost gap newer than every span is crossed with no demand: no line can
// carry its hole. The reader ends at the log's beginning, or where the file holds
// nothing of an instance no request serves.
func TestAReaderGoingOlderCrossesAndEndsAtLostGaps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		fill   func(row int64) []logstore.Fill
		served bool
		want   []logline.Record
	}{
		{"past a finished instance's last line, to the log's beginning", func(row int64) []logstore.Fill {
			f := web1Fill(row, 0, 9)
			f.AtBeginning, f.AtEnd = true, true
			return []logstore.Fill{f}
		}, true, web1RecordsDown(9, 0)},
		{"an instance no request serves, with nothing saved", nil, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			if tc.fill != nil {
				_, err := file.Write(t.Context(), tc.fill(row), false)
				require.NoError(t, err)
			}
			r := web1OlderReader(file, row, &scriptedSyncer{cover: noDemand(t)}, logstore.Newest)
			if !tc.served {
				r.st.current = "another"
			}

			res, err := r.next(t.Context(), 20)
			require.NoError(t, err)
			assert.Equal(t, tc.want, res.records)
			assert.Equal(t, stop{kind: stopEnd}, res.stop)
		})
	}
}

// Going older on an instance no request serves, the lost gap newer than its saved
// lines is crossed with no demand.
func TestAReaderGoingOlderCrossesTheNewestGapOfAnInstanceNoRequestServes(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, false)
	require.NoError(t, err)
	r := web1OlderReader(file, row, &scriptedSyncer{cover: noDemand(t)}, logstore.Newest)
	r.st.current = "another"

	res, err := r.next(t.Context(), 5)
	require.NoError(t, err)

	want := web1RecordsDown(9, 5)
	for i := range want {
		want[i].Stream.Previous = true
	}
	assert.Equal(t, want, res.records)
	assert.Equal(t, stop{kind: stopFull}, res.stop)
}

// A reader going older reaches Oldest and ends there.
func TestAReaderGoingOlderEndsAtOldest(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	res, err := web1OlderReader(file, row, &scriptedSyncer{cover: noDemand(t)}, logstore.Oldest).next(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, stop{kind: stopEnd}, res.stop)
}

// A reader whose line is gone from its position at a timestamp a read replaced gives
// the timestamp's lines again, from its far side, the oldest with the timestamp's
// hole. One that finds its line, by position and sum or by position alone, or finds no
// replaced mark, reads on past it (G47).
func TestAReaderGivesAReplacedTimestampAgain(t *testing.T) {
	t.Parallel()
	five := 5 * time.Second
	c := logstore.Line{Pos: posAt(five), Message: "c"}
	cRecord := line("web-1", "app", five, "c")
	sumOf := func(message string) *logsync.PassedLine {
		return &logsync.PassedLine{Sum: logsync.PassedLineOf(logstore.Line{Message: message}).Sum, HasSum: true}
	}
	hole := gapOf(five, five)
	for _, tc := range []struct {
		name     string
		replaced bool
		dir      logline.Direction
		// ord is the ordinal of the line the reader goes on from, and from its sum.
		ord  int
		from *logsync.PassedLine
		n    int
		want []logline.Record
	}{
		{"its line gone from its position", true, logline.Newer, 1, sumOf("c"), 3, []logline.Record{withHole(cRecord, hole), web1Record(6), web1Record(7)}},
		{"another line at its position", true, logline.Newer, 0, sumOf("b"), 2, []logline.Record{withHole(cRecord, hole), web1Record(6)}},
		{"going older", true, logline.Older, 1, sumOf("c"), 1, []logline.Record{withHole(cRecord, hole)}},
		{"its line at its position", true, logline.Newer, 0, sumOf("c"), 2, web1Records(6, 7)},
		{"a line at its position, with no sum", true, logline.Newer, 0, &logsync.PassedLine{}, 2, web1Records(6, 7)},
		{"no replaced mark", false, logline.Newer, 1, sumOf("b"), 2, web1Records(6, 7)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			fills := []logstore.Fill{web1Fill(row, 0, 4), {Stream: row, Lines: []logstore.Line{c}, Replace: tc.replaced}, web1Fill(row, 6, 9)}
			fills[2].Prev = &c.Pos
			for _, f := range fills {
				_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
				require.NoError(t, err)
			}
			from := *tc.from
			from.Pos = logstore.Pos{TS: c.TS, Ord: tc.ord}
			r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, from.Pos)
			r.from, r.dir = &from, tc.dir

			res, err := r.next(t.Context(), tc.n)
			require.NoError(t, err)

			assert.Equal(t, tc.want, res.records)
			assert.Equal(t, tc.replaced && tc.want[0].Gap != nil, res.replaced)
			assert.Nil(t, res.hole)
		})
	}
}

// A reader going older gives every line of a replaced timestamp whose replacement was
// cut into two chunks: it starts past the newer chunk's last line.
func TestAReaderGoingOlderGivesAReplacedTimestampCutIntoTwoChunks(t *testing.T) {
	t.Parallel()
	five := 5 * time.Second
	b := logstore.Line{Pos: posAt(five), Message: strings.Repeat("b", int(testRetention.ChunkBytes))}
	c := logstore.Line{TS: b.TS, Ord: 1, Message: "c"}
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: []logstore.Line{b, c}, Replace: true}}, false)
	require.NoError(t, err)
	// The reader's line was at ordinal 2 before the rotation.
	from := logsync.PassedLine{Pos: logstore.Pos{TS: c.TS, Ord: 2}}
	r := web1OlderReader(file, row, &scriptedSyncer{cover: noDemand(t)}, from.Pos)
	r.from = &from

	res, err := r.next(t.Context(), 2)
	require.NoError(t, err)

	bRecord := withHole(line("web-1", "app", five, b.Message), gapOf(five, five))
	assert.Equal(t, []logline.Record{nth("web-1", "app", five, 1, "c"), bRecord}, res.records)
	assert.True(t, res.replaced)
}

// A reader that walks into a timestamp a read replaced from outside it owes the
// timestamp's hole: the rotation inside it dropped lines the file held there, which
// the caller was not given. Going newer the timestamp's first line carries it, going
// older its oldest (G21, G47).
func TestAReaderEnteringAReplacedTimestampOwesItsHole(t *testing.T) {
	t.Parallel()
	five := 5 * time.Second
	b := logstore.Line{Pos: posAt(five), Message: "b"}
	c := logstore.Line{TS: b.TS, Ord: 1, Message: "c"}
	hole := gapOf(five, five)
	bRecord, cRecord := line("web-1", "app", five, "b"), line("web-1", "app", five, "c")
	cRecord.Ordinal = 1
	for _, tc := range []struct {
		name string
		dir  logline.Direction
		at   logstore.Pos
		n    int
		want []logline.Record
	}{
		{"going newer", logline.Newer, posAt(4 * time.Second), 3, []logline.Record{withHole(bRecord, hole), cRecord, web1Record(6)}},
		{"going older", logline.Older, posAt(6 * time.Second), 3, []logline.Record{cRecord, withHole(bRecord, hole), web1Record(4)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			fills := []logstore.Fill{web1Fill(row, 0, 4), {Stream: row, Lines: []logstore.Line{b, c}, Replace: true}, web1Fill(row, 6, 9)}
			fills[2].Prev = &c.Pos
			for _, f := range fills {
				_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
				require.NoError(t, err)
			}
			// The read proves the stretch between 10:00:04 and the replaced timestamp.
			s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
				return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: posAt(4 * time.Second).Next(), To: b.Pos.Prev()}}}, nil
			}}
			r := web1Reader(file, row, s, tc.at)
			r.dir = tc.dir

			res, err := r.next(t.Context(), tc.n)
			require.NoError(t, err)

			assert.Equal(t, tc.want, res.records)
		})
	}
}

// A reader going newer into one chunk that runs across a replaced timestamp gives the
// timestamp's hole to its line there, not to the chunk's first line (G47).
func TestAReaderGivesAReplacedTimestampsHoleToItsLineInsideAChunk(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	x := logstore.Line{Pos: posAt(2 * time.Second), Message: "x"}
	for _, f := range []logstore.Fill{web1Fill(row, 1, 3), {Stream: row, Lines: []logstore.Line{x}, Replace: true}} {
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		require.NoError(t, err)
	}
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, posAt(time.Second).Prev())

	res, err := r.next(t.Context(), 3)
	require.NoError(t, err)

	xRecord := withHole(line("web-1", "app", 2*time.Second, "x"), gapOf(2*time.Second, 2*time.Second))
	assert.Equal(t, []logline.Record{web1Record(1), xRecord, web1Record(3)}, res.records)
}

// A reader going newer from a line the file no longer holds crosses the lost gap
// below the log's first line with a hole from its line: the caller was given that
// line, so the gap lies past it (G21).
func TestAReaderGoingNewerFromALineTheFileDroppedGivesTheHoleAfterIt(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	f := web1Fill(row, 8, 9)
	f.AtBeginning = true
	_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
	require.NoError(t, err)
	r := web1Reader(file, row, &scriptedSyncer{cover: noDemand(t)}, posAt(3*time.Second))
	r.from = &logsync.PassedLine{Pos: posAt(3 * time.Second)}

	res, err := r.next(t.Context(), 2)
	require.NoError(t, err)

	assert.Equal(t, []logline.Record{withHole(web1Record(8), gapOf(3*time.Second, 8*time.Second)), web1Record(9)}, res.records)
}

// The file holds 10:00:01 and 10:00:02, and the node rotated the log to empty. Pages
// from the end of a window closed at 10:00:09 give both lines, and the last names the
// hole above them: the read stays inside the window, and proves the range lost (G21).
func TestPagesOlderOverALogRotatedToEmptyNameTheHoleAboveTheFile(t *testing.T) {
	t.Parallel()
	for _, pageSize := range []int{0, 1} {
		t.Run(fmt.Sprint(pageSize), func(t *testing.T) {
			t.Parallel()
			svc := rotatedService(t, func(row int64) []logstore.Fill { return []logstore.Fill{web1Fill(row, 1, 2)} })

			records, notices := web1Pages(t, svc, FetchRequest{PageFrom: PageFromLast, Until: timeAt(9 * time.Second), PageSize: pageSize})

			assert.Equal(t, []int{1, 2}, secondsOf(records))
			assert.Equal(t, []*logline.Gap{nil, nil}, holesOf(records))
			assert.Equal(t, []Notice{holeNotice(web1Stream().lineKey(), *holeFrom(2, 9))}, notices)
		})
	}
}

// A range a read proved lost, the line the reader went on from gone with no line
// after it up to the window's end, is crossed with a hole the page names (G21).
func TestAReaderCrossesARangeProvedLostWithAHole(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 3)}, false)
	require.NoError(t, err)
	far := posAt(6 * time.Second)
	s := &scriptedSyncer{cover: func(d logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: d.At.Next(), To: far, Lost: true}}}, nil
	}}
	r := web1Reader(file, row, s, posAt(3*time.Second))
	r.far = &far

	res, err := r.next(t.Context(), 2)
	require.NoError(t, err)

	assert.Empty(t, res.records)
	assert.Equal(t, gapOf(3*time.Second, 6*time.Second), res.hole)
}

// restartingSyncer is a handle whose first demand's answer a restart follows, before
// its reader walks again.
type restartingSyncer struct {
	*logsync.Handle
	restart  func()
	outcomes []logsync.Outcome
}

func (s *restartingSyncer) Cover(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
	o, err := s.Handle.Cover(ctx, d)
	if s.outcomes = append(s.outcomes, o); len(s.outcomes) == 1 {
		s.restart()
	}
	return o, err
}

// A walk going older from 10:00:20 meets a follow that has saved up to 10:00:09: its
// demand ends Covered at the follow's stretch, with no request. The container then
// restarts at 10:00:05, and again, so the node serves none of the instance's log, and
// the file drops what the follow saved past that second. The walk meets the gap again
// and sends its demand once more, which the queue answers now the follow has ended:
// the gap past a finished instance is lost. The walk crosses
// it and hands out what is left, and the call does not fail.
func TestAWalkWhoseSpanAtTheFollowARestartDropsReadsOn(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	b := logstest.NewBackend()
	for n := range 10 {
		b.Add(fmt.Sprintf("%s line %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n))
	}
	first, second := containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)
	var moved atomic.Bool
	locate := func(context.Context, logsync.Instance) (kubelet.Log, bool, error) {
		id := first
		if moved.Load() {
			id = second
		}
		return kubelet.Log{Key: web1Stream().key, Instance: id}, true, nil
	}
	backend := kubelet.New(b.Get)
	open := func(context.Context) (logsync.FollowClaim, error) {
		return logsync.FollowClaim{Backend: backend, Release: func() {}}, nil
	}
	timing := logsync.DefaultTiming
	timing.Grace = 0
	reg := logsync.NewRegistry(file, locate, open, timing)
	t.Cleanup(func() { _ = reg.Close() })
	inst := logsync.Instance{Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app", ContainerID: first}
	h, err := reg.Handle(row, inst, logsync.Caller{Backend: backend, Tries: logsync.PageTries})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	hf, err := h.Follow(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(hf.Release)
	newest := func() (to logstore.Pos) {
		require.NoError(t, file.Read(t.Context(), func(rd logstore.Reader) error {
			chunks, err := rd.Chunks(row)
			for _, c := range chunks {
				to = logstore.MaxPos(to, c.To)
			}
			return err
		}))
		return to
	}
	require.Eventually(t, func() bool { return hf.State().Connected && newest() == posAt(9*time.Second) },
		testutil.Timeout, time.Millisecond, "the follow never saved its lines")
	requests := len(b.Requests())

	s := &restartingSyncer{Handle: h}
	s.restart = func() {
		assert.Len(t, b.Requests(), requests, "the first demand sent a request")
		moved.Store(true)
		b.Restart()
		b.Restart()
		require.Eventually(t, func() bool { return !hf.State().Connected }, testutil.Timeout, time.Millisecond, "the follow's GET never ended")
		last, current := rowOf("web-1", "app"), rowOf("web-1", "app")
		last.FinishedAt = at(5 * time.Second).UnixNano()
		current.ContainerID, current.StartedAt = second, at(5*time.Second).UnixNano()
		last.LastID, last.CurrentID = first, second
		current.LastID, current.CurrentID = first, second
		_, err := file.PutStreams(t.Context(), []logstore.Stream{last, current})
		require.NoError(t, err)
		require.Equal(t, posAt(5*time.Second), newest(), "the restart dropped nothing")
	}
	from := posAt(20 * time.Second)
	r := &reader{file: file, syncer: s, st: web1Stream(), row: row, at: from, dir: logline.Older, keep: func(int64, string) bool { return true }}

	res, err := r.next(t.Context(), 20)
	require.NoError(t, err)

	require.Len(t, s.outcomes, 2)
	assert.Equal(t, logsync.Covered, s.outcomes[0].Ending)
	require.Len(t, s.outcomes[0].Proved, 1)
	assert.False(t, s.outcomes[0].Proved[0].Lost)
	assert.Equal(t, logsync.Covered, s.outcomes[1].Ending)
	require.Len(t, s.outcomes[1].Proved, 1)
	assert.True(t, s.outcomes[1].Proved[0].Lost)
	assert.Equal(t, web1RecordsDown(5, 0), res.records)
}
