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
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// podContainer names one container of one pod. A pod recreated under its name is
// another pod, whose containers are read afresh.
type podContainer struct{ podUID, container string }

// containerTail is one container as a tail reads it: a reader per instance, in
// restart order, and the hole its next line carries. The instances are read one
// after another, so its lines go out in restart order.
type containerTail struct {
	readers []*instanceReader
	// gap is the holes the walks crossed since the container's last line sent, and
	// missingAfter where the lines of an instance whose end the tail missed begin,
	// which the next line closes as a hole. Both outlive the reader that met them.
	gap          *logline.Gap
	missingAfter *time.Time
}

// reader is c's reader of instance, nil with none.
func (c *containerTail) reader(instance string) *instanceReader {
	for _, rd := range c.readers {
		if rd.st.gen.instance == instance {
			return rd
		}
	}
	return nil
}

// add puts rd in restart order, which only the pod's status tells: start times are
// whole seconds and rows are numbered as they were filed. The last instance goes
// just before the current one, any other after every one known. An earlier reader
// held for a backoff is let out of it, since the restart changed what it asks. Every
// reader before an instance the caller has a line of is done: its own lines would take
// the container back.
func (c *containerTail) add(rd *instanceReader) {
	rd.c = c
	at := len(c.readers)
	if rd.st.ask() == askPrevious && c.reader(rd.st.current) != nil {
		at--
	}
	if slices.ContainsFunc(c.readers[at:], func(later *instanceReader) bool { return later.begun }) {
		rd.state = readerDone
	}
	c.readers = slices.Insert(c.readers, at, rd)
	for _, earlier := range c.readers[:at] {
		earlier.endBackoff()
		if rd.begun {
			earlier.finish()
		}
	}
}

// see has every reader of c that is not done take st, a stream of c off the latest
// resolve.
func (c *containerTail) see(st stream) {
	for _, rd := range c.readers {
		if rd.state != readerDone {
			rd.see(st)
		}
	}
}

// turn is the one reader of c that may send: the first still reading, nil with none.
func (c *containerTail) turn() *instanceReader {
	for _, rd := range c.readers {
		if rd.reading() {
			return rd
		}
	}
	return nil
}

// holdsUp is whether a later instance waits for rd, whose turn it is.
func (c *containerTail) holdsUp(rd *instanceReader) bool {
	return slices.ContainsFunc(c.readers[slices.Index(c.readers, rd)+1:], (*instanceReader).reading)
}

// stoppedBefore is the stopped readers of the instances before rd's.
func (c *containerTail) stoppedBefore(rd *instanceReader) []*instanceReader {
	var out []*instanceReader
	for _, earlier := range c.readers[:slices.Index(c.readers, rd)] {
		if earlier.state == readerStopped {
			out = append(out, earlier)
		}
	}
	return out
}

// markMissed keeps wm, the watermark of a reader that gave up, as where the lines the
// tail missed begin. The first end missed since the container's last line stands.
func (c *containerTail) markMissed(wm logstore.Pos) {
	if c.missingAfter == nil {
		c.missingAfter = new(time.Unix(0, wm.TS).UTC())
	}
}

// takeMissed is the hole from the end the tail missed to a line at pos, nil if it
// missed none, and clears it.
func (c *containerTail) takeMissed(pos logstore.Pos) *logline.Gap {
	if c.missingAfter == nil {
		return nil
	}
	// A clock set back between the instances puts the line before the watermark.
	before := time.Unix(0, pos.TS).UTC()
	g := &logline.Gap{After: minTime(*c.missingAfter, before), Before: before}
	c.missingAfter = nil
	return g
}

// readerState is whether an instance's reader has more to do.
type readerState int

const (
	// readerAsking is a reader that asks the cluster for what the file lacks, or waits
	// its turn to.
	readerAsking readerState = iota
	// readerRefused is a reader the cluster refused while it waited its turn, or was out
	// of the view. It asks for nothing more, and on its turn sends what its tailer
	// saved, then fails.
	readerRefused
	// readerFileOnly is a reader that asks the cluster for nothing more, and reads what
	// the file holds up to the first stretch no read served.
	readerFileOnly
	// readerPastGaps is a file-only reader that steps over those stretches.
	readerPastGaps
	// readerStopped is a reader the cluster answered in a way that may change. It
	// keeps its watermark, and reads on once the view sees its instance at another
	// generation.
	readerStopped
	// readerDone is a reader that read all it can of a finished instance, whose log
	// never changes. It is never read again.
	readerDone
)

// instanceReader is a tail's one reader of one instance of a container, whichever
// sources lead to it.
type instanceReader struct {
	c *containerTail
	// st is the instance as the latest resolve saw it, whose two ids say what the
	// next request asks for, and row its file row.
	st  stream
	row int64
	// asked is whether a source leads to the instance now.
	asked bool
	state readerState

	// h is the tailer it holds, nil with none, since attached; unwatch stops telling the
	// tail of that tailer's end.
	h        *handle
	attached time.Time
	unwatch  context.CancelFunc
	// saved is what the first tailer to drop while the reader waited its turn had
	// written, nil with none and once a walk has read it: the cluster may not serve
	// those lines again.
	saved *tailedStretch
	// wm is the watermark, past every line sent of the row, and looked whether the
	// reader has sent one, the first looking back for its holes. begun is whether the
	// caller has a line of the instance, sent by this tail or before it.
	wm     logstore.Pos
	looked bool
	begun  bool

	// fill is the read of the live gap at the watermark in flight, nil with none: no
	// walk goes on until it ends. release lets go of what the last fill wrote, nil once
	// a walk has crossed the gap it read.
	fill    *gapFill
	release func()

	// hold is the backoff a dropped reader waits out, nil with none, drops how many of
	// its reads dropped in a row and failure what the last one failed on.
	hold    *wait
	drops   int
	failure error
	// clock is how long the reader may still hold up a later instance with no progress,
	// nil while it holds up none.
	clock *wait
	// outage is the container's reads failing, nil while they work.
	outage *outage
	// stoppedAt is the generation a stopped or refused reader was answered at.
	stoppedAt generation
	// releaseRow lets go of the hold on the row, which keeps any sweep from taking it
	// until the reader is done.
	releaseRow func()
}

// reading is whether rd reads now, or waits its turn to. A reader that ended does
// not, and nor does one of a running instance no source leads to, whose log has no
// end to finish.
func (rd *instanceReader) reading() bool {
	return rd.state != readerStopped && rd.state != readerDone && (rd.asked || rd.st.finished())
}

// leave ends rd, whose instance no request serves, at the first stretch of its log the
// file lacks. What it did not send is missed, from the container's last line the caller
// has.
func (rd *instanceReader) leave() {
	for _, r := range slices.Backward(rd.c.readers[:slices.Index(rd.c.readers, rd)+1]) {
		if r.begun {
			rd.c.markMissed(r.wm)
			break
		}
	}
	rd.finish()
}

// see takes st, a stream of rd's container off the latest resolve: whole when it is
// rd's own instance, else what it says of the container and its pod. A fill of a
// request that no longer serves the instance is let go.
func (rd *instanceReader) see(st stream) {
	if st.gen.instance == rd.st.gen.instance {
		rd.st = st
	} else {
		rd.st.current, rd.st.last, rd.st.gen.state, rd.st.place = st.current, st.last, st.gen.state, st.place
	}
	if rd.fill != nil && rd.fill.ask != rd.st.ask() {
		rd.dropFill()
	}
}

// giveUp has rd ask the cluster for nothing more. What the instance wrote past the
// watermark is missed, but for what the file holds of it; an instance the caller
// has no line of has no end to miss.
func (rd *instanceReader) giveUp() {
	if rd.begun {
		rd.c.markMissed(rd.wm)
	}
	rd.state = readerPastGaps
}

// stop ends rd on err, the cluster's answer for its log, which may change: rd lets go
// of all but its row and its watermark.
func (rd *instanceReader) stop(err error) {
	rd.letGo()
	rd.state, rd.stoppedAt, rd.failure = readerStopped, rd.st.gen, err
	rd.passTurn()
}

// refuse keeps err, the cluster's answer for the log of rd, for rd's turn.
func (rd *instanceReader) refuse(err error) {
	rd.state, rd.stoppedAt, rd.failure = readerRefused, rd.st.gen, err
}

// resume has rd, when the cluster's answer ended it, read on once its instance is at
// another generation than it was answered at. A stopped one needs a source too.
func (rd *instanceReader) resume() {
	answered := rd.state == readerRefused || rd.state == readerStopped && rd.asked
	if answered && rd.stoppedAt != rd.st.gen {
		rd.state, rd.failure = readerAsking, nil
	}
}

// finish ends rd for good, its instance read as far as it can be: rd lets go of all
// it holds, its row included.
func (rd *instanceReader) finish() {
	rd.letGo()
	rd.state = readerDone
	if rd.releaseRow != nil {
		rd.releaseRow()
		rd.releaseRow = nil
	}
	rd.passTurn()
}

// passTurn lets the reader whose turn it is now out of any backoff, so the lines its
// tailer saved go out at once.
func (rd *instanceReader) passTurn() {
	if next := rd.c.turn(); next != nil {
		next.endBackoff()
	}
}

// endBackoff lets rd out of its backoff, if it waits one out.
func (rd *instanceReader) endBackoff() {
	rd.hold.stop()
	rd.hold = nil
}

// resetClock has rd's clock start afresh: it made progress, or holds up no instance
// the view reads.
func (rd *instanceReader) resetClock() {
	rd.clock.stop()
	rd.clock = nil
}

// outage is a container's reads failing one after another, until one works or the limit
// runs out.
type outage struct {
	// failure is what the last try failed on.
	failure error
	// from is how far the reads had brought the log when they began to fail: a line past it
	// is one a try brought.
	from logstore.Pos
	// limit is how long the tail still tries, and overdue whether it has run out.
	limit   *wait
	overdue bool
	// opened closes once the try in flight is connected, and steady runs out once it has
	// stayed so for the service's steady; both nil between tries.
	opened <-chan struct{}
	steady *wait
}

// connected is whether the try in flight is.
func (o *outage) connected() bool {
	select {
	case <-o.opened:
		return true
	default:
		return false
	}
}

// recovered ends rd's outage, if it is in one: a read of it worked, or it is read no more.
func (rd *instanceReader) recovered() {
	if rd.outage != nil {
		rd.endTry()
		rd.outage.limit.stop()
		rd.outage = nil
	}
}

// endTry forgets the try in flight of rd's outage, if there is one.
func (rd *instanceReader) endTry() {
	if rd.outage != nil {
		rd.outage.steady.stop()
		rd.outage.opened, rd.outage.steady = nil, nil
	}
}

// detach lets go of rd's tailer, if it holds one.
func (rd *instanceReader) detach() {
	if rd.h != nil {
		rd.endTry()
		rd.unwatch()
		rd.h.Release()
		rd.h, rd.unwatch = nil, nil
	}
}

// dropFill lets go of rd's fill, if one is in flight, whose end is then thrown away.
func (rd *instanceReader) dropFill() {
	if rd.fill != nil {
		rd.fill.cancel()
		if rd.fill.try {
			rd.endTry()
		}
		rd.fill = nil
	}
}

// releaseFill lets go of what the last fill wrote, if a walk has yet to cross it.
func (rd *instanceReader) releaseFill() {
	if rd.release != nil {
		rd.release()
		rd.release = nil
	}
}

// letGo lets go of the tailer, the fill and what it brought, both waits and any outage.
func (rd *instanceReader) letGo() {
	rd.detach()
	rd.dropFill()
	rd.releaseFill()
	rd.endBackoff()
	rd.resetClock()
	rd.recovered()
}

// tailedStretch is what a tailer that dropped had read, from its start to the last
// line it wrote.
type tailedStretch struct{ start, committed logstore.Pos }

// dropTailer lets go of rd's tailer, which ended. While rd waits its turn, what the
// tailer wrote is saved for it, unless one before it left some.
func (rd *instanceReader) dropTailer() {
	if rd.h != nil && rd.saved == nil && rd.c.turn() != rd {
		rd.saved = &tailedStretch{start: rd.h.Start(), committed: rd.h.Committed()}
	}
	rd.detach()
}

// tail is where rd's tailer reads on from, every gap past which is the tailer's;
// nil with no tailer. A saved stretch goes first.
func (rd *instanceReader) tail() *logstore.Pos {
	switch {
	case rd.saved != nil:
		return &rd.saved.start
	case rd.h != nil:
		return new(rd.h.Start())
	}
	return nil
}

// committed is how far rd's tailer has written into the file, its start at least;
// nil with no tailer, which leaves no gap tailed. A saved stretch goes first.
func (rd *instanceReader) committed() *logstore.Pos {
	switch {
	case rd.saved != nil:
		return &rd.saved.committed
	case rd.h != nil:
		return new(rd.h.Committed())
	}
	return nil
}

// pageStream is rd's stream as a page's fill reads it: a copy, since only the tail's
// goroutine reads rd.
func (rd *instanceReader) pageStream() pageStream {
	st := rd.st
	key := st.lineKey()
	return pageStream{
		row: logstore.Stream{ID: rd.row, Namespace: key.Namespace, PodName: key.PodName, ContainerName: key.ContainerName, ContainerID: st.gen.instance},
		st:  &st, key: key, place: st.place,
	}
}

// record is l, a line of rd's instance, as the tail sends it.
func (rd *instanceReader) record(l logstore.Line) logline.Record {
	return recordOf(l, rd.st.lineKey(), rd.st.place, rd.st.gen.instance)
}

// wait is a timer of rd's, compared by identity: one its reader has let go of may
// still fire, and is then nothing.
type wait struct {
	rd  *instanceReader
	end func()
}

// stop stops w; a nil wait is stopped already.
func (w *wait) stop() {
	if w != nil && w.end != nil {
		w.end()
	}
}
