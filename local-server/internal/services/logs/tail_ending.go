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
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// sendEnded ends a tail whose loop ended with err. A refusal is the Ended frame the
// user reads, and no error of the tail's. So is a cluster that answers as another
// server than the tail's, wherever the tail met it: revoked. Any other err is the
// tail's.
func sendEnded(ctx context.Context, out chan<- TailFrame, err error) error {
	if errors.Is(err, cluster.ErrIdentityMismatch) {
		err = errIdentityMoved
	}
	r, ok := refusal.As(err)
	if !ok {
		return err
	}
	return sendTailFrame(ctx, out, TailFrame{Ended: &r})
}

// endingAtClose is err, how the tail's loop ended under ctx, or the cause of its log
// file's close once the file has closed: the loop then met the close as whichever error
// came first. This is the one place that ranks a tail's endings:
//
//  1. The tail's own cancel: no frame follows it.
//  2. Another server, met by the loop, by any read of the tail (kubelet.ServerMove) or
//     by a follow it holds, though the loop ended before it looked. A tail that met a
//     401 on one pod and another server on a second ends by the server.
//  3. A fatal failure the tail met (tail.fatal), though the ending's drain failed
//     after it.
//  4. Under a closed file: a refusal the tail had reached, one whose drain the close
//     cut short too (tail.refused), then the close's cause.
//  5. err.
func (t *tail) endingAtClose(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	t.claim.Move.Note(err)
	for tr := range t.readers() {
		t.claim.Move.Note(followFailure(tr.following))
	}
	if moved := t.claim.Move.Err(); moved != nil {
		return moved
	}
	if t.fatal != nil {
		return t.fatal
	}
	closed := t.reg.Cause()
	if closed == nil {
		return err
	}
	if _, ok := refusal.As(err); ok {
		return err
	}
	if t.refused != nil {
		return t.refused
	}
	return closed
}

// fatalOf is err where it is fatal, nil otherwise: a 401, a revoked claim or a cluster
// that answers as another server (kubelet.FatalError), or the unauthorized refusal a
// read already made of a 401, which no status underlies.
func fatalOf(err error) error {
	if rf, ok := refusal.As(err); ok && rf.Code == refusal.CodeUnauthorized {
		return err
	}
	return kubelet.FatalError(err)
}

// keepFatal keeps err for the tail's ending where it is fatal, and the first. Another
// server's answer is also noted on the claim, so a 401 kept first does not hide it
// (endingAtClose).
func (t *tail) keepFatal(err error) {
	t.claim.Move.Note(err)
	if fatal := fatalOf(err); fatal != nil && t.fatal == nil {
		t.fatal = fatal
	}
}

// followsFailure is the fatal failure of a follow the tail holds or held (release),
// nil with none. Of several it is the one of the first reader by its instance's key, so
// the tail ends the same on every run. It looks at every follow all the same: one that
// ended on another server is noted on the claim, behind an earlier 401 too. It runs
// after every step of the loop, so it sorts nothing.
func (t *tail) followsFailure() error {
	var first error
	var firstKey InstanceKey
	for tr := range t.readers() {
		err := followFailure(tr.following)
		t.claim.Move.Note(err)
		if err == nil {
			continue
		}
		if key := keyOf(tr.r.st); first == nil || compareInstances(key, firstKey) < 0 {
			first, firstKey = err, key
		}
	}
	return cmp.Or(t.fatal, first)
}

// end is the error that ends the tail after a step of its loop that answered err, nil
// when the tail goes on. With no err, a follow's fatal failure ends the tail
// (followsFailure), ahead of a view from which nothing more can come (viewEnding): a
// reader's last turn can come before its follow's change. Once the step, a follow or
// any read of the tail has met another server (kubelet.ServerMove), the tail ends as
// revoked, whatever the step answered. A refusal, wherever a step met it, ends the tail as the
// user reads it (sendEnded), once the tail has sent what it holds. Every result the loop has yet to take is taken first (collect), so none
// outlives the tail unread. Then go what the file holds of each instance with lines
// still to send (drain), each hole no line will carry, the start cursor's for an
// instance the tail never read too (unread), and the stream-excluded notice of an
// excluded instance still to take its turn, after its lines, so the caller holds the
// exclusion. A fatal failure known by the drain ends the tail in place of the ending it
// had; one met after it is past the ending, but for another server (endingAtClose).
// Any other err ends the tail as it is.
func (t *tail) end(ctx context.Context, out chan<- TailFrame, err error) error {
	// Asked whatever the step answered: it notes a follow that ended on another
	// server. A fatal step gives way to it, so follows that failed together end the
	// tail the same whichever change the loop took first.
	if follows := t.followsFailure(); err == nil || fatalOf(err) != nil {
		err = cmp.Or(follows, err)
	}
	if err == nil {
		err = t.viewEnding()
	}
	t.claim.Move.Note(err)
	if t.claim.Move.Err() != nil {
		err = errIdentityMoved
	}
	if _, ok := refusal.As(err); !ok {
		return err
	}
	t.refused = err
	t.keepFatal(err)
	if err := t.collect(ctx, out); err != nil {
		return err // coverage:ignore only a cancel as a tail ends
	}
	// A follow's end the loop has yet to take still names or excludes its instance, and
	// a fatal one is the ending's, whatever the drain meets after it.
	readers := t.sortedReaders()
	for _, tr := range readers {
		if _, err := t.followEnded(ctx, out, tr); err != nil && ctx.Err() != nil {
			return ctx.Err() // coverage:ignore only a cancel as a tail ends
		}
	}
	t.fatal = t.followsFailure()
	if err := t.drain(ctx, out, readers); err != nil {
		return err
	}
	for _, tr := range readers {
		if err := t.sendHole(ctx, out, tr); err != nil {
			return err
		}
	}
	for _, key := range slices.SortedFunc(maps.Keys(t.unread), compareInstances) {
		notice := holeNotice(lineKeyOfGone(key), t.unread[key])
		if err := sendTailFrame(ctx, out, TailFrame{Notice: &notice}); err != nil {
			return err
		}
	}
	if t.fatal != nil {
		return t.fatal
	}
	return err
}

// collect takes, as the tail ends, every result the loop has yet to take, so none
// outlives the tail unread. It cancels each demand and each joiner's ask for a follow
// still out, then takes each answer that comes, as the loop does
// (takeAnswer, takeFollow), until none is out: a refusal among them still excludes its
// instance, and a fatal failure is kept for the ending (tail.fatal). Any other error
// gives way to the tail's ending.
func (t *tail) collect(ctx context.Context, out chan<- TailFrame) error {
	for tr := range t.readers() {
		if tr.stopDemand != nil {
			tr.stopDemand()
		}
		if tr.stopJoin != nil {
			tr.stopJoin()
		}
	}
	for t.demands > 0 || t.joins > 0 {
		var err error
		select {
		case a := <-t.answers:
			t.demands--
			err = t.takeAnswer(ctx, out, a)
		case a := <-t.follows:
			t.joins--
			err = t.takeFollow(ctx, out, a)
		case <-ctx.Done(): // coverage:ignore only a cancel as a tail ends
			return ctx.Err() // coverage:ignore only a cancel as a tail ends
		}
		t.keepFatal(err)
		if ctx.Err() != nil {
			return ctx.Err() // coverage:ignore only a cancel as a tail ends
		}
	}
	return nil
}

// drain sends the lines the file holds of each of readers past its place, as its
// source goes or the tail ends: a batch a walk, past every gap, each crossed as a lost
// one, so the next line sent carries its hole (G21), and no further than the newest
// line the file held of it when drain began, or for an excluded reader once its reads
// had saved (settle). A follow still saves, and a tailer another tail shares outlives
// this one, so a busy stream would otherwise keep its drain going for good. No request
// serves a deleted pod, and a tail that ends waits for none, so no gap is demanded, and
// a demand in flight is cancelled, its answer dropped; what it saved is sent. A joining
// reader sends what the file holds of it too, and so does an excluded one still to take
// its turn. A reader with no line still to send (sending) sends nothing. Each reader's
// lines, hole and, for an excluded instance still to take its turn, stream-excluded
// notice go out before the next reader's lines.
func (t *tail) drain(ctx context.Context, out chan<- TailFrame, readers []*tailReader) error {
	readers = slices.DeleteFunc(slices.Clone(readers), func(tr *tailReader) bool {
		return !tr.sending()
	})
	// collect has taken every answer, so each settle ends.
	for _, tr := range readers {
		if err := t.waitSettled(ctx, tr); err != nil {
			return err
		}
	}
	held := make([]logstore.Pos, len(readers))
	for i, tr := range readers {
		var err error
		if held[i], err = t.drainBound(ctx, tr); err != nil {
			return err
		}
	}
	for i, tr := range readers {
		if err := t.drainTo(ctx, out, tr, held[i]); err != nil {
			return err
		}
		if tr.state == readerLeaving {
			if err := sendTailFrame(ctx, out, TailFrame{Notice: new(excludedNotice(tr.exclusion))}); err != nil {
				return err
			}
		}
	}
	return nil
}

// drainBound is the newest line a drain sends of tr: where its settle left it, or the
// newest line the file holds of it now.
func (t *tail) drainBound(ctx context.Context, tr *tailReader) (logstore.Pos, error) {
	if tr.settledAt != nil {
		return *tr.settledAt, nil
	}
	saved, err := t.newestSaved(ctx, tr)
	return saved.at, err
}

// drainTo sends the lines the file holds of tr past its place and up to to (drain),
// each walk within a turn's bytes. A hole no line carried is a stream-skipped notice.
func (t *tail) drainTo(ctx context.Context, out chan<- TailFrame, tr *tailReader, to logstore.Pos) error {
	if tr.stopDemand != nil {
		tr.stopDemand()
	}
	tr.demand, tr.stopDemand = nil, nil
	tr.r.far = &to
	defer func() { tr.r.far = nil }()
	// A reader that leaves the view may come back, and then demands its gaps again.
	tr.r.draining = true
	defer func() { tr.r.draining = false }()
	for {
		// A draining walk makes no demand.
		res, _, err := t.walkBatch(ctx, tr)
		if err != nil {
			return err
		}
		if err := t.sendRecords(ctx, out, res.records); err != nil {
			return err
		}
		// A walk that spent its bytes stops Cut with saved lines ahead.
		if res.stop.kind == stopFull || res.stop.kind == stopCut {
			continue
		}
		return t.sendHole(ctx, out, tr)
	}
}

// viewEnding is the refusal that ends the tail once nothing more can come from its
// view, nil while something can. Each source says what can still come from it
// (outlook), and each reader what became of its instance (prospect), for every source
// that leads to it. Nothing more comes from a source that is gone, or that no reader
// still reads and that is finished, or a pod whose instances are all excluded, though
// one of its containers could restart: no new pod joins a pod (G42). A previous
// instance read to its end says nothing of whether its pod can give more, and a reader
// that left, was skipped, or whose instance the view no longer shows says nothing at
// all. A view whose every source ends by its exclusions, a finished pod only where none
// of its instances was read, ends as excludedEnding says, any other as finishedEnding
// does.
func (t *tail) viewEnding() error {
	sources := t.start.scope.Sources
	if len(sources) == 0 {
		// A view with no source has none to end it.
		return nil
	}
	// By source: whether a reader of it still reads, whether an instance of it is
	// excluded, whether an instance of it was read to its end, and whether the next
	// instance of one would be read.
	n := len(sources)
	reading, excluded, read, restarts := make([]bool, n), make([]bool, n), make([]bool, n), make([]bool, n)
	// named is the exclusion of each excluded instance, once for each source of it.
	var named []Exclusion
	for tr := range t.readers() {
		for _, i := range tr.r.st.sources {
			switch tr.prospect() {
			case prospectReading:
				reading[i] = true
			case prospectExcluded:
				excluded[i] = true
				named = append(named, tr.exclusion)
			case prospectRestarts:
				read[i], restarts[i] = true, true
			case prospectRead:
				read[i] = true
			}
		}
	}
	byExclusions := true
	for i, src := range sources {
		switch t.outlooks[i] {
		case outlookUnknown, outlookMore:
			return nil
		case outlookRestarts:
			if reading[i] || !excluded[i] || restarts[i] {
				return nil
			}
		case outlookFinished:
			if reading[i] {
				return nil
			}
			byExclusions = byExclusions && src.Kind == SourcePod && excluded[i] && !read[i]
		case outlookGone:
			byExclusions = false
		}
	}
	if byExclusions {
		return excludedEnding(named)
	}
	return finishedEnding(sources, t.outlooks)
}

// finishedEnding is the ending of a view of sources from which nothing more can come,
// outlooks saying which are finished and which gone, by index. It names each finished
// source once, as kubectl names an object, then each gone one: "pods/web-1 in prod
// finished; pods/web-2 in prod was deleted". A pod whose instances are all excluded is
// neither: a stream-excluded notice named each.
func finishedEnding(sources []ScopeSource, outlooks []outlook) refusal.Refusal {
	var done, deleted []string
	for i, src := range sources {
		name := sourceName(src)
		switch {
		case outlooks[i] == outlookGone && !slices.Contains(deleted, name):
			deleted = append(deleted, name)
		case outlooks[i] == outlookFinished && !slices.Contains(done, name):
			done = append(done, name)
		}
	}
	var parts []string
	if len(done) > 0 {
		parts = append(parts, strings.Join(done, ", ")+" finished")
	}
	switch len(deleted) {
	case 0:
	case 1:
		parts = append(parts, deleted[0]+" was deleted")
	default:
		parts = append(parts, strings.Join(deleted, ", ")+" were deleted")
	}
	return refusal.New(refusal.CodeFinished, strings.Join(parts, "; "))
}

// excludedEnding is the ending of a view whose every instance is excluded, by
// excluded: unauthorized where the cluster denied each, else read-failed, naming each
// container once, in G11's order, as a stream filter spells it.
func excludedEnding(excluded []Exclusion) refusal.Refusal {
	if !slices.ContainsFunc(excluded, func(e Exclusion) bool { return e.Reason != refusal.CodeDenied }) {
		return refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view")
	}
	slices.SortFunc(excluded, func(a, b Exclusion) int { return compareInstances(a.Key(), b.Key()) })
	var names []string
	for _, e := range excluded {
		names = append(names, e.Stream.Namespace+"/"+e.Stream.PodName+"/"+e.Stream.ContainerName)
	}
	return refusal.New(refusal.CodeReadFailed, "no container of this view could be read: "+strings.Join(slices.Compact(names), ", "))
}
