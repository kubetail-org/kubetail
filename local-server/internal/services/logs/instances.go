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
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/amorey/gobus/conflate"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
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
	// readerLeft is a reader whose instance left the view. It holds no handle and no
	// follow, keeps its place, and reads on past the last line it sent when the view
	// shows its instance again.
	readerLeft
	// readerJoining is a reader whose instance joined the view, and whose follow is
	// being asked for. It holds its handle, and reads once the follow is taken.
	readerJoining
)

// tailReader is one instance a tail reads: its reader, its edge, what it holds of the
// instance's syncer, and where it stands.
type tailReader struct {
	r     *reader
	state readerState
	// edge is where catching up ends on the instance, nil for an empty log. With an
	// edge that is a moment, the reader owes its first live line a hole (reader.hole).
	edge *logsync.Edge
	// short is whether catching up gave the reader up short of its edge: the follow it
	// shares went quiet there. It stands where catching up left it, not at its edge.
	short bool
	// waitUntil is when catching up gives the reader up short of its edge, unless its
	// follow saves a line first. Zero while it waits for no follow. waitAt is the last
	// line the follow had saved when the wait began, nil with none.
	waitUntil time.Time
	waitAt    *logstore.Pos
	// owed is the hole catching up left the reader owing, where the cursor holds no
	// position of its instance to carry it.
	owed *logline.Gap
	// saved is, on a tail from now, where catching up leaves the reader: past the
	// newest line the file held of the instance before its probe.
	saved readerStart
	// following holds the instance's follow open while the tail reads it live.
	following *logsync.Following
	// syncer is the tail's handle on the instance's syncer, which it owes back.
	syncer *logsync.Handle
	// stopJoin cancels the ask for a joining reader's follow, nil otherwise.
	stopJoin context.CancelFunc
	// pageLimits is what the instance's demands of one catch-up page spend together,
	// nil for a reader the live part reads. Its demands read it on their own goroutines.
	pageLimits atomic.Pointer[kubelet.Limits]
	// sent is whether the tail has sent a line of the instance.
	sent bool
	// changes pings on each commit to the instance's row, from before the reader's
	// first live walk.
	changes *conflate.Receiver[int64, struct{}]
	// demand is the reader's demand in flight, nil with none, and stopDemand cancels
	// it. Until its answer comes back, the reader does not walk, and its place waits at
	// the gap.
	demand     *logsync.Demand
	stopDemand context.CancelFunc
	// idle is a reader at the live end, which walks again on its next wake: a commit
	// to its row, or its follow reading from a new place. woken is a wake that came
	// while its demand was in flight.
	idle, woken bool
	// covered is where the reader's last demand stood when it ended Covered or Cut,
	// nil otherwise, and resent whether the demand after it stood there too: a third
	// leaves the reader in the gap (errNoProgress).
	covered *logstore.Pos
	resent  bool
}

// ready is whether tr has a walk to make now: it reads, with no demand in flight, and
// is not waiting for a commit.
func (tr *tailReader) ready() bool {
	return tr.state == readerReading && tr.demand == nil && !tr.idle
}

// unlisten closes tr's listen on its row's commits, if it has one.
func (tr *tailReader) unlisten() {
	if tr.changes != nil {
		tr.changes.Close()
		tr.changes = nil
	}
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

// join puts tr in restart order among in's readers: before the first whose instance
// started after its own, or else last. Only tr's stream tells the order: the readers
// it joins may hold theirs from an earlier resolve. Live, an instance first seen once
// the tail has sent a line of a later one is not read: tr is done.
func (in *instances) join(tr *tailReader) {
	at := slices.IndexFunc(in.readers, func(other *tailReader) bool {
		return startedAfter(tr.r.st, other.r.st.gen.instance)
	})
	if at < 0 {
		at = len(in.readers)
	}
	in.readers = slices.Insert(in.readers, at, tr)
	if in.sentAfter(tr) {
		tr.state = readerDone
	}
}

// sentAfter is whether the tail has sent a line of an instance after tr's, so tr's
// sends no more.
func (in *instances) sentAfter(tr *tailReader) bool {
	at := slices.Index(in.readers, tr)
	return slices.ContainsFunc(in.readers[at+1:], func(later *tailReader) bool { return later.sent })
}

// startedAfter is whether id names an instance of st's container that started after
// the one st reads. The pod's status names only the container's current and last
// instances, so one it does not name is older than both.
func startedAfter(st stream, id string) bool {
	if id == "" || id == st.gen.instance {
		return false
	}
	switch st.ask() {
	case askPrevious:
		return id == st.current
	case askNone:
		return id == st.current || id == st.last
	}
	return false
}

// turn is the reader whose lines go out now, nil with none: the earliest one reading,
// from the last that has sent a line on, since no instance before that one sends
// again. A reader done, stopped or left passes the turn on. A refusal of a later
// instance is kept for its turn.
func (in *instances) turn() *tailReader {
	from := 0
	for i, tr := range in.readers {
		if tr.sent {
			from = i
		}
	}
	for _, tr := range in.readers[from:] {
		if tr.state == readerReading {
			return tr
		}
	}
	return nil
}

// heldUp is the earlier reader to give up at now, nil with none: one that has held up a
// later instance for wait with no progress. A walk past lines is progress, whether the
// grep passes them or not. The tail sends what was saved of it, says so in a notice,
// and goes on with the later instance, its first line marked with the hole.
func (in *instances) heldUp(now time.Time, wait time.Duration) *tailReader {
	panic("not implemented: step 15")
}
