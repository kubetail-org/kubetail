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
	"slices"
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
//	  its turn, ahead of a later instance         instances.turn            G16
//	  the follow and handle its ask holds         followed, readLive
//	Reading (readerReading)
//	  its place, and the lines past it            walkAndSend               G38
//	  a hole, on the next line it sends           reader.readTo             G21
//	  a hole no line carries, in a notice         sendHole                  G21
//	  a look at its follow's failure              followEnded               G40, G42
//	  its unserved previous log, in a notice      nameUnserved              G22, G41
//	  its saved lines, if the tail ends           end (drain)               G42
//	Left the view (readerLeft)
//	  its place, to read on from if it is back    reconcile (readLive)      G39
//	  its hole, on its next line if it is back    reader.readTo             G21
//	  its hole, in a notice if it is not          retire, end (sendHole)    G21
//	  a join's refusal that comes late            excludeLeft               G29
//	  nothing for a demand's late answer, but a
//	  fatal one, which ends the tail              takeAnswer, answered      G42
//	Excluded (readerLeaving until its turn, then readerExcluded)
//	  its lines saved until its reads settled,
//	  its hole's notice, then its
//	  stream-excluded notice                      sendLeaving               G21, G32
//	  the same, if the tail ends before its turn  end (drain)               G21, G42
//	  no line saved after its reads settled,
//	  though a shared follow saves on             settle, drainBound        G29
//	  the exclusion, though it leaves the view    reconcile (stay), retire  G29
//	  its part in how the tail ends               viewEnding                G42
//	Pod deleted (podDeleted; readerLeaving while it waits for its turn)
//	  its saved lines, now                        reconcile (drain)         G39
//	  its saved lines, at its turn                awaitTurn, sendLeaving    G16, G39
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
//	  its demand and its join, cancelled          quiet
//	  its follow and its handle, given back       release
//	  a fatal failure its follow has met          release (keepFatal)       G42
//	  the turn, to the next instance              instances.release         G16
//
// An instance excluded as its pod is deleted sends its saved lines, then its
// stream-excluded notice. One that left the view before its turn sends the notice
// alone, and one excluded while catching up sends it at once: the hole of either is
// named later, as the tail ends or the pod goes. One the start cursor or the request
// excludes sends no line and no notice, and its hole is named the same way.
//
// A follow that outlives its reader, held by another tail, is not this tail's: a 401 it
// meets after the release does not end the tail. Until an excluded reader's turn the
// reader still holds the follow, and a 401 does.
//
// A tail whose watch or log file closes ends with no drain (tail.live), and names no
// hole its readers owe.
type readerState int

const (
	// readerReading is a reader that has the turn, or waits for it.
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
	// readerLeaving is a reader the live part reads no more: its instance is excluded
	// (tailReader.exclusion), or its pod deleted (tailReader.podDeleted). Its saved
	// lines, and an excluded instance's notice, are still to send, at its container's
	// turn (tail.sendLeaving). It holds its handle, no follow but an excluded one's
	// until its turn, and asks the cluster nothing. Then it is readerExcluded, or
	// readerLeft.
	readerLeaving
)

// tailReader is one instance a tail reads: its reader, its edge, what it holds of the
// instance's syncer, and where it stands. What only catching up reads is its
// catchUpState, and what only the live part reads its liveState.
type tailReader struct {
	r     *reader
	state readerState
	// edge is where catching up ends on the instance, nil for an empty log. With an
	// edge that is a moment, the reader owes its first live line a hole (reader.hole).
	edge *logsync.Edge
	// exclusion is the exclusion of a readerLeaving or readerExcluded reader's
	// instance.
	exclusion Exclusion
	// settled closes once the file holds every line the reads of a reader excluded
	// live had to save (tail.settle), nil for any other reader. Its drain waits for it.
	// settling is whether the loop has yet to take the settle's end (tail.takeSettle):
	// until then the reader waits for no turn. settledAt is the newest line the file
	// held of the instance then, which its drain sends nothing past: settle writes it
	// before settled closes, and nil where it could not read the file.
	settled   <-chan struct{}
	settling  bool
	settledAt *logstore.Pos
	// settleErr is why settle could not read settledAt: the drain fails with it, since
	// without the bound it would send lines past the exclusion.
	settleErr error
	// short is whether catching up gave the reader up short of its edge: the follow it
	// shares went quiet there. It stands where catching up left it, not at its edge.
	short bool
	// stopJoin cancels the ask for a joining reader's follow, nil otherwise.
	stopJoin context.CancelFunc
	// pageLimits is what the instance's demands of one catch-up page spend together,
	// nil for a reader the live part reads. Its demands read it on their own goroutines.
	pageLimits atomic.Pointer[kubelet.Limits]
	// named is whether the tail has named the instance's previous log, which the cluster
	// no longer serves (reader.unserved), in a notice.
	named bool
	// podDeleted is whether a resolve found the instance's pod deleted (noteSources). A
	// deleted pod never comes back, and the mirror may forget it before the reader's
	// turn comes.
	podDeleted bool
	// asked is the request that served the reader's instance when its demand was sent.
	asked ask
	catchUpState
	liveState
}

// catchUpState is what catching up keeps of a reader, dead once the tail is live.
type catchUpState struct {
	// waitUntil is when catching up gives the reader up short of its edge, unless its
	// follow saves a line first. Zero while it waits for no follow. waitAt is the
	// follow's commits when the wait began.
	waitUntil time.Time
	waitAt    uint64
	// owed is the hole catching up left the reader owing, where the cursor holds no
	// position of its instance to carry it.
	owed *logline.Gap
	// saved is, on a tail from now, where catching up leaves the reader: past the
	// newest line the file held of the instance before its probe.
	saved readerStart
}

// liveState is what the live part keeps of a reader it reads. A reader that stops
// gives back what it holds, then drops all of it (tail.stop). An excluded one keeps
// its handle alone until its turn (tail.quiet).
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
	// demandDone closes once the demand's read has returned, cancelled or not: it
	// writes nothing more. demandSaved is whether the demand's own read has written a
	// line (logsync.Demand.Saved), set on the read's goroutine.
	demandDone  chan struct{}
	demandSaved *atomic.Bool
	// idle is a reader at the live end, which walks again on its next wake: a commit
	// to its row, or its follow reading from a new place. woken is a wake that came
	// while its demand was in flight.
	idle, woken bool
	// held is a reader with a walk to make that waits for an earlier instance of its
	// container to pass the turn on.
	held bool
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

// sending is whether tr has lines still to send: it is active, or waits for its turn
// to send what the file holds of an excluded instance.
func (tr *tailReader) sending() bool {
	return tr.active() || tr.state == readerLeaving
}

// excluded is whether an exclusion of tr's instance is known (tailReader.exclusion).
func (tr *tailReader) excluded() bool {
	return tr.exclusion != (Exclusion{})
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
	tr.state, tr.exclusion, tr.r.hole = readerExcluded, e, hole
}

// prospect is what a reader says of whether more can come from the sources that lead
// to its instance, which is all a tail's ending reads of a reader (tail.viewEnding).
type prospect int

const (
	// prospectUnknown is a reader that says nothing: it left, or the tail does not read
	// its instance.
	prospectUnknown prospect = iota
	// prospectReading is a reader with lines still to send (tailReader.sending).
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
	case readerReading, readerJoining, readerLeaving:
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

// instances is one container's readers, in restart order, which only the pod's status
// tells: a node's clock can be set back, so timestamps cannot. A later instance's lines
// wait for an earlier one's, though its follow may have saved them first.
type instances struct {
	readers []*tailReader
}

// join puts tr in restart order among in's readers: before the first whose instance
// started after its own, or else last. Only tr's stream tells the order: the readers
// it joins may hold theirs from an earlier resolve.
func (in *instances) join(tr *tailReader) {
	at := slices.IndexFunc(in.readers, func(other *tailReader) bool {
		return startedAfter(other.r.st.gen.instance, tr.r.st)
	})
	if at < 0 {
		at = len(in.readers)
	}
	in.readers = slices.Insert(in.readers, at, tr)
}

// startedAfter is whether id names an instance of st's container that started after
// the one st reads. The pod's status names only the container's current and last
// instances, so one it does not name is older than both.
func startedAfter(id string, st stream) bool {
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

// turn is the reader whose lines go out now, nil with none: the earliest one with
// lines still to send (sending). A joining reader keeps the turn while its follow is
// asked for: its lines go before a later instance's. So does an excluded one until it
// has sent its saved lines and its notice. A reader done or left passes the turn on.
func (in *instances) turn() *tailReader {
	for _, tr := range in.readers {
		if tr.sending() {
			return tr
		}
	}
	return nil
}

// holds is whether a reader of the container is held.
func (in *instances) holds() bool {
	return slices.ContainsFunc(in.readers, func(tr *tailReader) bool { return tr.held })
}

// release is the held reader whose turn has come, held no longer, nil with none.
func (in *instances) release() *tailReader {
	tr := in.turn()
	if tr == nil || !tr.held {
		return nil
	}
	tr.held = false
	return tr
}

// standAtEdge stands tr's reader where the live part reads on from: at its edge's
// line, or, at an edge that is a moment, before the moment, owing its first live line
// the hole the follow leaves there (G21). start is where catching up left the
// instance, whose hole the reader still owes. With no edge, an empty log, or a start
// past the edge, the reader stands at start: the file may hold lines before the window
// or lines a resumed tail sent, and a line written later may be stamped before the
// window, none of which the live part may send. A reader given up short of its edge
// stands at start too, and reads on from there. It hands the reader to the live part
// ready to walk, with no far bound: the edge ends catching up, not the reader.
func (tr *tailReader) standAtEdge(start readerStart) {
	r, e := tr.r, tr.edge
	r.from, r.hole, r.lookFrom, r.far = nil, start.hole, nil, nil
	tr.idle, tr.demand = false, nil
	switch {
	case e == nil || tr.short || start.at.Compare(e.At) > 0:
		r.at, r.from, r.lookFrom = start.at, start.from, start.lookFrom()
	case e.Moment:
		r.at = e.At
	default:
		r.at = e.At
		r.from = new(logsync.PassedLineOf(logstore.Line{Pos: r.at, Message: e.Message}))
	}
	if e != nil && e.Moment {
		// A start inside the moment has not passed all of it.
		moment := e.At.Next().TS
		if r.at.Compare(logstore.EndOf(moment)) < 0 {
			r.hole = joinHoles(r.hole, holeOver(moment, moment))
		}
	}
}

// standAt stands tr's reader at start, where the pages a tail sent left its instance
// short of its edge, ready to walk with no far bound.
func (tr *tailReader) standAt(start readerStart) {
	r := tr.r
	r.at, r.from, r.hole, r.lookFrom, r.far = start.at, start.from, start.hole, start.lookFrom(), nil
	tr.idle, tr.demand = false, nil
}
