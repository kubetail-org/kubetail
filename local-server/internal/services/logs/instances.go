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

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// readerState is where a tail's reader stands.
type readerState int

const (
	// readerReading is a reader that has the turn, or waits for it.
	readerReading readerState = iota
	// readerDone is a reader whose instance was read to its end, or given up. It stays
	// done.
	readerDone
	// readerStopped is a reader whose log is gone from the node. It keeps its place,
	// and reads on when the view shows its instance at another generation. A reader a
	// 403 ended is excluded, and is done.
	readerStopped
)

// tailReader is one instance a tail reads: its reader, its edge, what it holds of the
// instance's syncer, and where it stands.
type tailReader struct {
	r     *reader
	state readerState
	// edge is where catching up ends on the instance, nil for an empty log. With an
	// edge that is a moment, the reader owes its first live line a hole (reader.hole).
	edge *logsync.Edge
	// following holds the instance's follow open while the tail reads it live.
	following *logsync.Following
	// syncer is the tail's handle on the instance's syncer, which it owes back.
	syncer *logsync.Handle
	// sent is whether the tail has sent a line of the instance.
	sent bool
}

// instances is one container's readers, in restart order, which only the pod's status
// tells: a node's clock can be set back, so timestamps cannot. A later instance's lines
// wait for an earlier one's, though its follow may have saved them first. Once a later
// instance sends a line, no earlier one does.
type instances struct {
	readers []*tailReader
	// waitSince is when a later instance began to wait on an earlier one that is not
	// being read, zero while none waits.
	waitSince time.Time
}

// join puts tr in restart order among in's readers. Live, an instance first seen once
// the tail has sent a line of a later one is not read: tr is done.
func (in *instances) join(tr *tailReader) {
	panic("not implemented: step 15")
}

// turn is the reader whose lines go out now, nil with none: the earliest one not done
// or stopped. A refusal of a later instance is kept for its turn.
func (in *instances) turn() *tailReader {
	panic("not implemented: step 15")
}

// heldUp is the earlier reader to give up at now, nil with none: one that has held up a
// later instance for wait with no progress. A walk past lines is progress, whether the
// grep passes them or not. The tail sends what was saved of it, says so in a notice,
// and goes on with the later instance, its first line marked with the hole.
func (in *instances) heldUp(now time.Time, wait time.Duration) *tailReader {
	panic("not implemented: step 15")
}
