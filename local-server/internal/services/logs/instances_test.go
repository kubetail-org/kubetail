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
