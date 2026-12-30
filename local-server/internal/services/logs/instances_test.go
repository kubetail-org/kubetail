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

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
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
func TestInstancesJoinBehindASentLineIsDone(t *testing.T) {
	// Two restarts in a row: the tail sent a line of C before the view showed B.
	in := &instances{}
	c := instanceReader("C", "C", "B")
	in.join(instanceReader("A", "A", ""))
	in.join(c)
	c.sent = true

	b := instanceReader("B", "C", "B")
	in.join(b)
	assert.Equal(t, []string{"A", "B", "C"}, idsOf(in))
	assert.Equal(t, readerDone, b.state)

	// One that joins after the sender is read.
	d := instanceReader("D", "D", "C")
	in.join(d)
	assert.Equal(t, []string{"A", "B", "C", "D"}, idsOf(in))
	assert.Equal(t, readerReading, d.state)
}

// Acceptance case 2.
func TestInstancesTurnPassesAStoppedReaderUntilAnotherGeneration(t *testing.T) {
	in := &instances{}
	a := instanceReader("A", "B", "A")
	b := instanceReader("B", "B", "A")
	in.join(a)
	in.join(b)
	assert.Same(t, a, in.turn())

	a.state = readerStopped
	assert.Same(t, b, in.turn())

	// Another generation shows A, which reads again.
	a.state = readerReading
	assert.Same(t, a, in.turn())
}

func TestInstancesTurnIsTheEarliestReadingFromTheLastSender(t *testing.T) {
	// want is the index of the reader with the turn, -1 with none.
	cases := map[string]struct {
		readers []tailReader
		want    int
	}{
		"no readers":            {want: -1},
		"all reading":           {readers: []tailReader{{}, {}}, want: 0},
		"done passes":           {readers: []tailReader{{state: readerDone}, {}}, want: 1},
		"stopped passes":        {readers: []tailReader{{state: readerStopped}, {}}, want: 1},
		"left passes":           {readers: []tailReader{{state: readerLeft}, {}}, want: 1},
		"none reading":          {readers: []tailReader{{state: readerDone}, {state: readerStopped}}, want: -1},
		"sender keeps the turn": {readers: []tailReader{{sent: true}, {}}, want: 0},
		"no turn before a sender": {
			readers: []tailReader{{}, {sent: true}, {}},
			want:    1,
		},
		"no turn before the last sender": {
			readers: []tailReader{{sent: true}, {}, {sent: true, state: readerDone}, {}},
			want:    3,
		},
		"none reading from the sender on": {
			readers: []tailReader{{}, {sent: true, state: readerDone}},
			want:    -1,
		},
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
			assert.Equal(t, tc.want, startedAfter(instanceStream(tc.id, "C", "B"), tc.other))
		})
	}

	// A waiting container has no current instance, and a reader with no instance is
	// not it.
	assert.False(t, startedAfter(instanceStream("A", "", "B"), ""))
	assert.True(t, startedAfter(instanceStream("A", "", "B"), "B"))
}
