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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// instanceStream is instance id of web-1's app container, as a resolve that names
// the container's current and last instances shows it.
func instanceStream(id, current, last string) stream {
	return stream{
		key:     logline.StreamKey{Namespace: "default", PodName: "web-1", ContainerName: "app"},
		gen:     generation{uid: "uid-web-1", instance: id, state: stateRunning},
		current: current,
		last:    last,
	}
}

// instanceReader is a reader of instanceStream's instance.
func instanceReader(id, current, last string) *tailReader {
	return &tailReader{r: &reader{st: instanceStream(id, current, last)}}
}

// idsOf is the instances of in's readers, in their order.
func idsOf(in *instances) []string {
	ids := make([]string, len(in.readers))
	for i, tr := range in.readers {
		ids[i] = tr.r.st.gen.instance
	}
	return ids
}

// Acceptance case 1.
func TestInstancesJoinInRestartOrderWhateverTheStartTimes(t *testing.T) {
	// A, B and C ran in that order, and a node's clock set back gave each a start
	// before the one it followed. The resolve that shows C does not name A.
	a := instanceReader("A", "C", "B")
	b := instanceReader("B", "C", "B")
	c := instanceReader("C", "C", "B")
	a.r.st.startedAt, b.r.st.startedAt, c.r.st.startedAt = 300, 200, 100
	cases := map[string][]*tailReader{
		"oldest first":   {a, b, c},
		"newest first":   {c, b, a},
		"current first":  {c, a, b},
		"previous first": {b, c, a},
		"oldest between": {b, a, c},
	}
	for name, joiners := range cases {
		t.Run(name, func(t *testing.T) {
			in := &instances{}
			for _, tr := range joiners {
				in.join(tr)
			}
			assert.Equal(t, []string{"A", "B", "C"}, idsOf(in))
			for _, tr := range in.readers {
				assert.Equal(t, readerReading, tr.state)
			}
		})
	}
}

// The readers a restart's instance joins hold their streams from an earlier resolve,
// which showed no restart.
func TestInstancesJoinARestartLast(t *testing.T) {
	in := &instances{}
	in.join(instanceReader("A", "A", ""))
	in.join(instanceReader("B", "B", "A"))
	assert.Equal(t, []string{"A", "B"}, idsOf(in))
}

// Acceptance case 3.
func TestInstancesJoinBetweenTwoIsRead(t *testing.T) {
	// Two restarts in a row: the view showed C before it showed B.
	in := &instances{}
	in.join(instanceReader("A", "A", ""))
	in.join(instanceReader("C", "C", "B"))

	b := instanceReader("B", "C", "B")
	in.join(b)
	assert.Equal(t, []string{"A", "B", "C"}, idsOf(in))
	assert.Equal(t, readerReading, b.state)
}

// A reader read to its end says its container's next instance would be read only where
// a plain request serves its instance: the current one, or the last one while the
// container waits to restart (G42).
func TestAReadersProspectGoesByTheRequestThatServesIt(t *testing.T) {
	for _, tc := range []struct {
		name              string
		id, current, last string
		state             readerState
		want              prospect
	}{
		{"reading", "B", "B", "A", readerReading, prospectReading},
		{"joining", "B", "B", "A", readerJoining, prospectReading},
		{"excluded, its notice to send", "B", "B", "A", readerLeaving, prospectReading},
		{"excluded", "B", "B", "A", readerExcluded, prospectExcluded},
		{"the current instance, read", "B", "B", "A", readerEnded, prospectRestarts},
		{"the last instance of a waiting container, read", "A", "", "A", readerEnded, prospectRestarts},
		{"the previous instance, read", "A", "B", "A", readerEnded, prospectRead},
		{"an instance no request serves, read", "Z", "B", "A", readerEnded, prospectRead},
		{"skipped", "A", "B", "A", readerSkipped, prospectUnknown},
		{"left", "B", "B", "A", readerLeft, prospectUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := instanceReader(tc.id, tc.current, tc.last)
			tr.state = tc.state

			assert.Equal(t, tc.want, tr.prospect())
		})
	}
}

func TestInstancesTurnIsTheEarliestWithLinesToSend(t *testing.T) {
	// want is the index of the reader with the turn, -1 with none.
	cases := map[string]struct {
		readers []tailReader
		want    int
	}{
		"no readers":         {want: -1},
		"all reading":        {readers: []tailReader{{}, {}}, want: 0},
		"done passes":        {readers: []tailReader{{state: readerEnded}, {}}, want: 1},
		"left passes":        {readers: []tailReader{{state: readerLeft}, {}}, want: 1},
		"none reading":       {readers: []tailReader{{state: readerEnded}, {state: readerLeft}}, want: -1},
		"joining keeps it":   {readers: []tailReader{{state: readerJoining}, {}}, want: 0},
		"excluding keeps it": {readers: []tailReader{{state: readerLeaving}, {}}, want: 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			in := &instances{}
			for i := range tc.readers {
				in.readers = append(in.readers, &tc.readers[i])
			}
			if tc.want < 0 {
				assert.Nil(t, in.turn())
				return
			}
			assert.Same(t, in.readers[tc.want], in.turn())
		})
	}
}

func TestStartedAfterGoesByThePodsStatusAlone(t *testing.T) {
	// The resolve shows C as the current instance and B as the last.
	cases := map[string]struct {
		id, other string
		want      bool
	}{
		"nothing after the current":      {id: "C", other: "B", want: false},
		"the current after the last":     {id: "B", other: "C", want: true},
		"an unnamed one before the last": {id: "B", other: "A", want: false},
		"the current after an unnamed":   {id: "A", other: "C", want: true},
		"the last after an unnamed":      {id: "A", other: "B", want: true},
		"two unnamed have no order":      {id: "A", other: "Z", want: false},
		"not after itself":               {id: "B", other: "B", want: false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, startedAfter(tc.other, instanceStream(tc.id, "C", "B")))
		})
	}

	// A waiting container has no current instance, and a reader with no instance is
	// not it.
	assert.False(t, startedAfter("", instanceStream("A", "", "B")))
	assert.True(t, startedAfter("B", instanceStream("A", "", "B")))
}

// A joining reader keeps its container's turn while its follow is asked for, so a
// later instance whose follow answered first sends nothing before it (G16).
func TestAJoiningReaderKeepsTheTurn(t *testing.T) {
	t.Parallel()
	a, b := &tailReader{state: readerJoining}, &tailReader{}
	in := &instances{readers: []*tailReader{a, b}}

	assert.Same(t, a, in.turn())

	a.state = readerLeft
	assert.Same(t, b, in.turn())
}

// Once the earlier instance stops reading, the held reader after it is released, and
// the one after that only in its own turn. A later reader that stops releases no one
// (G16).
func TestTheTurnPassesToTheHeldReaderNext(t *testing.T) {
	t.Parallel()
	a, b, c := &tailReader{}, &tailReader{held: true}, &tailReader{held: true}
	in := &instances{readers: []*tailReader{a, b, c}}

	c.state, c.held = readerLeft, false
	assert.Nil(t, in.release(), "the turn is still the earlier instance's")
	assert.True(t, b.held)

	c.state, c.held = readerReading, true
	a.state = readerEnded
	assert.Same(t, b, in.release())
	assert.False(t, b.held)
	assert.Nil(t, in.release(), "the turn is the released reader's")
	assert.True(t, c.held)

	b.state = readerEnded
	assert.Same(t, c, in.release())
}

// A reader stands at its edge owing the hole catching up left it. At an edge that is
// a moment alone it stands before the moment, and owes its first live line the hole
// over the moment too. A start past the edge, the window's or a resumed tail's, is
// where it stands instead, still owing the moment's hole until it has passed the whole
// moment (G21, G37).
func TestAReaderStandsAtItsEdgeOwingItsHoles(t *testing.T) {
	t.Parallel()
	edgeAt := logstore.Pos{TS: at(3 * time.Second).UnixNano()}
	owed := &logline.Gap{After: at(time.Second), Before: at(2 * time.Second)}
	moment := &logline.Gap{After: at(3 * time.Second), Before: at(3 * time.Second)}
	since := logstore.Pos{TS: at(3 * time.Second).UnixNano(), Ord: -1}
	past := logstore.Pos{TS: at(4 * time.Second).UnixNano(), Ord: -1}
	lineEdge := logsync.Edge{At: edgeAt, Message: "c"}
	momentEdge := logsync.Edge{At: edgeAt.Prev(), Moment: true}
	for name, tc := range map[string]struct {
		edge  logsync.Edge
		start readerStart
		at    logstore.Pos
		from  *logsync.PassedLine
		hole  *logline.Gap
	}{
		"a line":                    {lineEdge, readerStart{}, edgeAt, new(logsync.PassedLineOf(logstore.Line{Pos: edgeAt, Message: "c"})), nil},
		"a line, a hole owed":       {lineEdge, readerStart{hole: owed}, edgeAt, new(logsync.PassedLineOf(logstore.Line{Pos: edgeAt, Message: "c"})), owed},
		"a moment":                  {momentEdge, readerStart{}, momentEdge.At, nil, moment},
		"a moment, a hole owed":     {momentEdge, readerStart{hole: owed}, momentEdge.At, nil, &logline.Gap{After: at(time.Second), Before: at(3 * time.Second)}},
		"a line before the start":   {lineEdge, readerStart{at: past, hole: owed}, past, nil, owed},
		"a moment at the start":     {momentEdge, readerStart{at: since}, since, nil, moment},
		"a moment before the start": {momentEdge, readerStart{at: past}, past, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tr := &tailReader{r: &reader{}, edge: &tc.edge}

			tr.standAtEdge(tc.start)

			assert.Equal(t, tc.at, tr.r.at)
			assert.Equal(t, tc.from, tr.r.from)
			assert.Equal(t, tc.hole, tr.r.hole)
		})
	}
}
