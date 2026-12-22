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
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// runningAs is a stream of instance, of a running container whose status names
// current and last.
func runningAs(instance, current, last string) stream {
	return stream{gen: generation{instance: instance, state: stateRunning}, current: current, last: last}
}

// A container's readers stand in restart order as the pod's status tells it: the last
// instance just before the current one, any other after every one known. The first
// that has not ended has the turn.
func TestAContainerKeepsItsReadersInRestartOrder(t *testing.T) {
	t.Parallel()
	a, b, c := &instanceReader{st: runningAs("a", "a", ""), asked: true}, &instanceReader{st: runningAs("b", "c", "b"), asked: true}, &instanceReader{st: runningAs("c", "c", "b"), asked: true}
	ct := &containerTail{}

	ct.add(a)
	ct.add(c)
	ct.add(b)

	assert.Equal(t, []*instanceReader{a, b, c}, ct.readers)
	assert.Same(t, a, ct.turn())
	a.finish()
	assert.Same(t, b, ct.turn())
}

// A reader that joins lets each earlier one out of its backoff, and no later one.
func TestALaterReaderEndsAnEarlierOnesBackoff(t *testing.T) {
	t.Parallel()
	a, b, c := &instanceReader{st: runningAs("a", "a", ""), asked: true}, &instanceReader{st: runningAs("b", "c", "b"), asked: true}, &instanceReader{st: runningAs("c", "c", "b"), asked: true}
	ct := &containerTail{}
	ct.add(a)
	ct.add(c)
	a.hold, c.hold = &wait{rd: a}, &wait{rd: c}

	ct.add(b)

	assert.Nil(t, a.hold)
	assert.NotNil(t, c.hold)
}

// A stopped reader passes the turn on, and reads on only once a source leads to its
// instance at another generation than it stopped at.
func TestAStoppedReaderReadsOnAtAnotherGeneration(t *testing.T) {
	t.Parallel()
	denied := errors.New("denied")
	a, b := &instanceReader{st: runningAs("a", "b", "a"), asked: true}, &instanceReader{st: runningAs("b", "b", "a"), asked: true}
	ct := &containerTail{}
	ct.add(a)
	ct.add(b)

	a.stop(denied)
	a.resume()

	assert.Equal(t, readerStopped, a.state)
	assert.Same(t, b, ct.turn())
	assert.Equal(t, []*instanceReader{a}, ct.stoppedBefore(b))

	terminated := runningAs("b", "b", "a")
	terminated.gen.state = stateTerminated
	a.asked = false
	ct.see(terminated)
	a.resume()
	assert.Equal(t, readerStopped, a.state, "carried")

	a.asked = true
	a.resume()
	assert.Equal(t, readerAsking, a.state)
	assert.NoError(t, a.failure)
	assert.Same(t, a, ct.turn())
}

// An instance first seen once the caller has a line of a later one is not read: its lines
// would take the container back.
func TestAReaderThatJoinsBehindOneThatSentIsDone(t *testing.T) {
	t.Parallel()
	a, b := &instanceReader{st: runningAs("a", "b", "a"), asked: true}, &instanceReader{st: runningAs("b", "b", "a"), asked: true}
	ct := &containerTail{}
	ct.add(b)
	b.begun = true

	ct.add(a)

	assert.Equal(t, []*instanceReader{a, b}, ct.readers)
	assert.Equal(t, readerDone, a.state)
	assert.Same(t, b, ct.turn())
}

// A middle instance whose id no cursor takes is not read.
func TestAMiddleInstanceHasAnIDACursorTakes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		last string
		want bool
	}{
		"an id":             {last: "b", want: true},
		"none":              {},
		"a control in it":   {last: "b\n"},
		"longer than an id": {last: strings.Repeat("b", 257)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			current := runningAs("c", "c", c.last)
			current.fromCurrent = true
			ct := &containerTail{}
			ct.add(&instanceReader{st: runningAs("a", "a", "")})
			ct.add(&instanceReader{st: current})

			middle, ok := ct.middle()

			assert.Equal(t, c.want, ok)
			if ok {
				assert.Equal(t, c.last, middle.gen.instance)
			}
		})
	}
}
