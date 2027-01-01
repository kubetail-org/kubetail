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
	"sync/atomic"
	"time"

	"github.com/amorey/gobus/conflate"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// readerState is where a tail's reader stands. In each state the reader owes what the
// table says, which the function named pays, for the guarantee named (README.md):
//
//	Joining (readerJoining)
//	  its saved lines, if its pod is deleted      reconcile (drain)         G39
//	  its saved lines, if the tail ends           end (drain)               G42
//	  the follow and handle its ask holds         followed, readLive
//	Reading (readerReading)
//	  its place, and the lines past it            walkAndSend               G38
//	  the lines up to an edge it went live short
//	  of, or the stretch in a notice              walkAndSend, sendHole     G21, G37
//	  a hole, on the next line it sends           reader.readTo             G21
//	  a hole no line carries, in a notice         sendHole                  G21
//	  a look at its follow's failure              followEnded               G40, G42
//	  its unserved previous log, in a notice      nameUnserved              G22
//	  its saved lines, if the tail ends           end (drain)               G42
//	Left the view (readerLeft)
//	  its place, to read on from if it is back    reconcile (readLive)      G39
//	  its hole, on its next line if it is back    reader.readTo             G21
//	  its hole, in a notice if it is not          retire, end (sendHole)    G21
//	  a join's refusal that comes late            excludeLeft               G29
//	  nothing for a demand's late answer, but a
//	  fatal one, which ends the tail              takeAnswer, answered      G42
//	Excluded (readerExcluded)
//	  its hole, in a notice, then its
//	  stream-excluded notice, at once             exclude, excludeLeft      G21, G40
//	  no saved line after that notice, though a
//	  shared follow saves on                      exclude (stop), drain     G29
//	  the hole of one the tail never read live,
//	  in a notice                                 retire, end (sendHole)    G21
//	  nothing for an edge it went live short of:
//	  its stream-excluded notice reports it       exclude                   G40
//	  the exclusion, though it leaves the view    reconcile (stay), retire  G29
//	  its part in how the tail ends               viewEnding                G42
//	Pod deleted (podDeleted)
//	  its saved lines, now                        reconcile (drain)         G39
//	  its saved lines, if the tail ends           end (drain)               G42
//	  its hole, in a notice                       drainTo (sendHole)        G21
//	Ended (readerEnded)
//	  that it was read to its end                 viewEnding                G42
//	Skipped (readerSkipped)
//	  nothing to how the tail ends: it was not    viewEnding                G42
//	  read, so it says neither finished nor
//	  excluded
//	  its hole from the cursor, in a notice       retire, end (sendHole)    G21
//	Any, on stopping (stop)
//	  its demand and its join, cancelled          stop
//	  its follow and its handle, given back       release
//	  a fatal failure its follow has met          release (keepFatal)       G42
//
// A hole paid by sendHole includes the stretch up to an edge the reader went live short
// of, whose line it has not read (reader.unsaved).
//
// An instance excluded live sends nothing after its stream-excluded notice: no line the
// file holds of it, though one reconcile finds its pod deleted too. One excluded while
// catching up sends its notice after its page's lines, and its hole is named later, as
// the tail ends or the pod goes. One the start cursor or the request excludes sends no
// line and no notice, and its hole is named the same way.
//
// A follow's fatal failure is the tail's until its reader gives the follow back: release
// reads it once, on the loop. One the follow meets later, held by another tail, does not
// end this tail.
//
// A tail whose watch or log file closes ends with no drain (tail.live), and names no
// hole its readers owe.
type readerState int

const (
	// readerReading is a reader that reads its instance.
	readerReading readerState = iota
	// readerEnded is a reader that sent its instance's lines to their end.
	readerEnded
	// readerExcluded is a reader whose instance is excluded, by the start cursor or by a
	// read that failed (tailReader.exclusion). It sends no more of its lines.
	readerExcluded
	// readerSkipped is a reader whose instance the tail is past (tail.past). It
	// sent none of its lines.
	readerSkipped
	// readerLeft is a reader whose instance left the view. It holds no handle and no
	// follow, keeps its place, and reads on past the last line it sent when the view
	// shows its instance again.
	readerLeft
	// readerJoining is a reader whose instance joined the view, and whose follow is
	// being asked for. It holds its handle, and reads once the follow is taken.
	readerJoining
)

// tailReader is one instance a tail reads: its reader, its edge, what it holds of the
// instance's syncer, and where it stands. What only catching up reads is its
// catchUpState, and what only the live part reads its liveState.
type tailReader struct {
	r     *reader
	state readerState
	// edge is where catching up ends on the instance, nil for an empty log and for a
	// reader that catching up left to read on live from its place (leaveEdge). With an
	// edge that is a moment, the reader owes its first live line a hole (reader.hole).
	edge *logsync.Edge
	// exclusion is the exclusion of a readerExcluded reader's instance.
	exclusion Exclusion
	// stopJoin cancels the ask for a joining reader's follow, nil otherwise.
	stopJoin context.CancelFunc
	// pageLimits is what the instance's demands of one catch-up page spend together,
	// nil for a reader the live part reads. Its demands read it on their own goroutines.
	pageLimits atomic.Pointer[kubelet.Limits]
	// named is whether the tail has named the instance's previous log, which the cluster
	// no longer serves (reader.unserved), in a notice.
	named bool
	// podDeleted is whether a resolve found the instance's pod deleted (noteSources). A
	// deleted pod never comes back, and the mirror may forget it while the resolve
	// retries.
	podDeleted bool
	// asked is the request that served the reader's instance when its demand was sent.
	asked ask
	catchUpState
	liveState
}

// catchUpState is what catching up keeps of a reader, dead once the tail is live.
type catchUpState struct {
	// owed is the hole catching up left the reader owing, where the cursor holds no
	// position of its instance to carry it.
	owed *logline.Gap
	// saved is, on a tail from now, where catching up leaves the reader: past the
	// newest line the file held of the instance before its probe.
	saved readerStart
}

// liveState is what the live part keeps of a reader it reads. A reader that stops
// gives back what it holds, then drops all of it (tail.stop).
type liveState struct {
	// following holds the instance's follow open while the tail reads it live.
	following *logsync.Following
	// syncer is the tail's handle on the instance's syncer, which it owes back.
	syncer *logsync.Handle
	// changes pings on each commit to the instance's row, from before the reader's
	// first live walk.
	changes *conflate.Receiver[int64, struct{}]
	// demand is the reader's demand in flight, nil with none, and stopDemand cancels
	// it. Until its answer comes back, the reader does not walk, and its place waits at
	// the gap.
	demand     *logsync.Demand
	stopDemand context.CancelFunc
	// demandSaved is whether the demand's own read has written a line
	// (logsync.Demand.Saved), set on the read's goroutine.
	demandSaved *atomic.Bool
	// idle is a reader at the live end, which walks again on its next wake: a commit
	// to its row, or its follow reading from a new place. woken is a wake that came
	// while its demand was in flight.
	idle, woken bool
	// replaced is a reader whose demand ended Replaced under the request that serves it
	// still (tailReader.asked), or found its container waiting to start again or its
	// pod gone: it walks again at the view's next resolve (stay).
	replaced bool
	// covered is where the reader's last demand stood when it ended Covered or Cut,
	// nil otherwise, and resent whether the demand after it stood there too: a third
	// leaves the reader in the gap (errNoProgress).
	covered *logstore.Pos
	resent  bool
	// outage is the clock of the instance's failing follow or, with no follow trying,
	// of its failing demands: the zero outage while none runs.
	outage outage
	// retryAt is when the reader's next demand may be sent after one whose tries were
	// spent, whoever holds the clock: zero for at once. askedRetryAt is the part of it
	// the server asked for; the wait past it is a trying follow's (tail.outageFailed).
	retryAt, askedRetryAt time.Time
}

// demandHasSaved is whether tr's last demand's own read has written a line
// (liveState.demandSaved).
func (tr *tailReader) demandHasSaved() bool {
	return tr.demandSaved != nil && tr.demandSaved.Load()
}

// retryLater holds the reader's next demand back after one that failed at now by
// cause, its tries spent: for wait, or longer where the server asked for longer
// (kubelet.StatusError.RetryAfter).
func (tr *tailReader) retryLater(cause error, now time.Time, wait time.Duration) {
	tr.retryAt, tr.askedRetryAt = time.Time{}, time.Time{}
	if se, ok := errors.AsType[*kubelet.StatusError](cause); ok && se.RetryAfter > 0 {
		tr.askedRetryAt = now.Add(se.RetryAfter)
		wait = max(wait, se.RetryAfter)
	}
	if wait > 0 {
		tr.retryAt = now.Add(wait)
	}
}

// liftFollowWait drops the wait a trying follow added to the reader's next demand,
// once the follow has ended: the demand goes when the server asked, or at once. It
// answers whether it dropped one.
func (tr *tailReader) liftFollowWait() bool {
	if !tr.retryAt.After(tr.askedRetryAt) {
		return false
	}
	tr.retryAt = tr.askedRetryAt
	return true
}

// beforeRetry is whether now is too soon for the instance's next demand (retryAt).
func (tr *tailReader) beforeRetry(now time.Time) bool {
	return now.Before(tr.retryAt)
}

// demandsWorked ends what the reader's demands set: a demand worked, or met an answer
// the tail waits out. Its next demand goes at once, and the clock ends where its
// demands hold it.
func (tr *tailReader) demandsWorked() {
	tr.retryAt, tr.askedRetryAt = time.Time{}, time.Time{}
	tr.outage.endDemands()
}

// ready is whether tr has a walk to make now: it reads, with no demand in flight, and
// is not waiting for a commit.
func (tr *tailReader) ready() bool {
	return tr.state == readerReading && tr.demand == nil && !tr.idle
}

// active is whether tr reads live or is joining: its instance is in the view, and its
// lines are still to send.
func (tr *tailReader) active() bool {
	return tr.state == readerReading || tr.state == readerJoining
}

// done is whether tr reads no more, for good: its instance was read to its end, is
// excluded or is skipped. A done reader stays done.
func (tr *tailReader) done() bool {
	return tr.state == readerEnded || tr.state == readerExcluded || tr.state == readerSkipped
}

// exclude has tr read no more: e excludes its instance. It is the one way a reader is
// excluded before the tail is live; the live part's is tail.exclude. The reader keeps
// hole, what it owes its instance, which none of its lines will carry now: the tail
// names it as it ends (tail.end).
func (tr *tailReader) exclude(e Exclusion, hole *logline.Gap) {
	// The stream-excluded notice reports the lines up to an edge the reader never reached.
	tr.state, tr.exclusion, tr.r.hole, tr.r.unsaved = readerExcluded, e, hole, nil
}

// prospect is what a reader says of whether more can come from the sources that lead
// to its instance, which is all a tail's ending reads of a reader (tail.viewEnding).
type prospect int

const (
	// prospectUnknown is a reader that says nothing: it left, or the tail does not read
	// its instance.
	prospectUnknown prospect = iota
	// prospectReading is a reader with lines still to send (tailReader.active).
	prospectReading
	// prospectExcluded is a reader whose instance is excluded.
	prospectExcluded
	// prospectRestarts is a reader that sent to its end the instance a plain request
	// serves: its container's next instance would be read.
	prospectRestarts
	// prospectRead is a reader that sent an earlier instance to its end, which says
	// nothing of whether its container can give more.
	prospectRead
)

// prospect is tr's prospect, by its state and how the latest resolve serves its
// instance (stream.ask), the same answer its reads go by.
func (tr *tailReader) prospect() prospect {
	switch tr.state {
	case readerReading, readerJoining:
		return prospectReading
	case readerExcluded:
		return prospectExcluded
	case readerEnded:
		if tr.r.st.ask() == askPlain {
			return prospectRestarts
		}
		return prospectRead
	}
	return prospectUnknown
}

// unlisten closes tr's listen on its row's commits, if it has one.
func (tr *tailReader) unlisten() {
	if tr.changes != nil {
		tr.changes.Close()
		tr.changes = nil
	}
}

// standAtEdge stands tr's reader where the live part reads on from: at its edge's
// line, or, at an edge that is a moment, before the moment, owing its first live line
// the hole the follow leaves there (G21). start is where catching up left the
// instance, whose hole the reader still owes. With no edge, or a start past the edge,
// the reader stands at start: the file may hold lines before the window or lines a
// resumed tail sent, and a line written later may be stamped before the window, none of
// which the live part may send. It hands the reader to the live part ready to walk, with
// no far bound: the edge ends catching up, not the reader.
func (tr *tailReader) standAtEdge(start readerStart) {
	r, e := tr.r, tr.edge
	r.from, r.hole, r.lookFrom, r.far = nil, start.hole, nil, nil
	tr.idle, tr.demand = false, nil
	switch {
	case e == nil || start.at.Compare(e.At) > 0:
		r.at, r.from, r.lookFrom = start.at, start.from, start.lookFrom()
	case e.Moment:
		r.at = e.At
	case start.at == e.At && start.from != nil:
		// The line a page passed at the edge's place. Where it is not the probe's, it
		// carried the stretch up to the edge (reader.meetUnsaved).
		r.at, r.from = start.at, start.from
	default:
		r.at = e.At
		r.from = new(tr.edgeLine())
	}
	if e != nil && e.Moment && tr.shortOfMoment(r.at) {
		moment := e.At.Next().TS
		r.hole = joinHoles(r.hole, holeOver(moment, moment))
	}
}

// owesEdge is whether a reader that starts catching up at start owes the line at tr's
// edge: it starts short of the edge, or on another line at the edge's place, which the
// log replaced after the caller was given it. A Seen line holds no sum to tell. An edge
// that is a moment has no line to owe (standAtEdge).
func (tr *tailReader) owesEdge(start readerStart) bool {
	e := tr.edge
	switch {
	case e.Moment:
		return false
	case start.from != nil && start.from.Pos == e.At:
		return start.from.HasSum && *start.from != tr.edgeLine()
	}
	return start.at.Compare(e.At) < 0
}

// edgeLine is the line at tr's edge, with no sum at an edge that is a moment, whose
// place is then the moment's start.
func (tr *tailReader) edgeLine() logsync.PassedLine {
	e := tr.edge
	if e.Moment {
		return logsync.PassedLine{Pos: e.At.Next()}
	}
	return logsync.PassedLineOf(logstore.Line{Pos: e.At, Message: e.Message})
}

// shortOfMoment is whether a reader at at has yet to pass every line of tr's edge, a
// moment. A place inside the moment has not passed all of it.
func (tr *tailReader) shortOfMoment(at logstore.Pos) bool {
	return at.Compare(logstore.EndOf(tr.edge.At.Next().TS)) < 0
}

// leaveEdge has tr, short of its edge, read on live from its place. It owes the lines up
// to the edge (reader.unsaved), the line at an edge that is a moment among them, from
// where it stands once catching up ends (tail.stand).
func (tr *tailReader) leaveEdge() {
	tr.r.unsaved = &unsavedEdge{line: tr.edgeLine()}
	tr.edge = nil
}

// standAt stands tr's reader at start, where the pages a tail sent left its instance
// short of its edge, ready to walk with no far bound.
func (tr *tailReader) standAt(start readerStart) {
	r := tr.r
	r.at, r.from, r.hole, r.lookFrom, r.far = start.at, start.from, start.hole, start.lookFrom(), nil
	tr.idle, tr.demand = false, nil
}
