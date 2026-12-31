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
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// objectWatch is one watch of the mirror's objects of one kind.
type objectWatch = *cluster.Stream[cluster.ClusterCachedDataObjectCollectionWatchFrame]

// objectFrame is one frame of an objectWatch.
type objectFrame = cluster.ClusterCachedDataObjectCollectionWatchFrame

// view is a tail's watch on the mirror: what can change which instances the tail reads.
type view struct {
	// pods watches the pods of the view's namespaces, and no others.
	pods objectWatch
	// workloads watches each kind between a source and its pods: a Deployment's pod
	// can reach the mirror before its ReplicaSet does.
	workloads []objectWatch
	// nodes watches the nodes when a filter names a label: a node that leaves the
	// zone a view filters on ends its pod's stream, with no pod frame.
	nodes objectWatch
	// ended carries each watch that ended. It has room for them all, so none waits for
	// the loop to take it.
	ended chan objectWatch
	// cancel ends every watch.
	cancel context.CancelFunc
	// forwarding counts the watches' forward goroutines.
	forwarding sync.WaitGroup
}

// stop ends every watch and returns once each one's forward has. The wait is short: a
// watch's Frames closes with its context, and ended has room for every watch.
func (v *view) stop() {
	v.cancel()
	v.forwarding.Wait()
}

// watch opens the view's watches on the cache cacheID, which last until the tail
// closes. Each pings the tail's moved for a frame that can move the view
// (view.forwardMoves), and goes to the view's ended once it ends.
func (t *tail) watch(ctx context.Context, cacheID cluster.ClusterCacheID) error {
	ctx, cancel := context.WithCancel(ctx)
	v := &view{cancel: cancel}
	t.view = v
	data := t.s.clusters.CachedData()
	scope := t.start.scope
	namespaces := scope.namespaces()
	var err error
	if v.pods, err = data.WatchObjectCollectionByNamespaces(ctx, t.id, cacheID, "v1", "pods", namespaces); err != nil {
		return err
	}
	for _, kind := range scope.workloadKinds() {
		w, err := data.WatchObjectCollectionByNamespaces(ctx, t.id, cacheID, kind.apiVersion, kind.resource, namespaces)
		if err != nil {
			return err
		}
		v.workloads = append(v.workloads, w)
	}
	labels := slices.ContainsFunc(scope.Filters, func(f ScopeFilter) bool { return filterLabels[f.Field] != "" })
	if labels {
		if v.nodes, err = data.WatchObjectCollection(ctx, t.id, cacheID, "v1", "nodes"); err != nil {
			return err
		}
	}
	v.ended = make(chan objectWatch, 2+len(v.workloads))
	v.forwardMoves(v.pods, t.moved)
	for _, w := range v.workloads {
		v.forwardMoves(w, t.moved)
	}
	if v.nodes != nil {
		v.forwardMoves(v.nodes, t.moved)
	}
	return nil
}

// forwardMoves forwards w, one of the view's watches, to moved on a goroutine of its own
// (forward): every frame of the pods and the workloads, and a node's that moves it.
func (v *view) forwardMoves(w objectWatch, moved chan<- struct{}) {
	moves := func(objectFrame) bool { return true }
	if w == v.nodes {
		moves = nodeMoves()
	}
	v.forwarding.Go(func() { v.forward(w, moved, moves) })
}

// forward pings moved for the bookmark that closes w's opening snapshot, and for each
// frame past it that moves says can move the view. The bookmark pings because the view
// was resolved before w opened: an object that came in between is in the snapshot,
// which no later frame names. moves is asked of every frame, the snapshot's too. A
// ping waiting on moved stands for those after it. Once w ends, it goes to ended.
func (v *view) forward(w objectWatch, moved chan<- struct{}, moves func(objectFrame) bool) {
	synced := false
	for frame := range w.Frames {
		ping := moves(frame) && synced
		if frame.Type == cluster.CollectionWatchFrameBookmark {
			synced, ping = true, true
		}
		if ping {
			select {
			case moved <- struct{}{}:
			default:
			}
		}
	}
	v.ended <- w
}

// nodeMoves answers, of each frame of a nodes watch in turn, whether it can move the
// view: a node that came, went, or moved a label a line carries, which a filter may
// name. A node's other changes are its status, which a tail does not read, and which
// changes often.
func nodeMoves() func(objectFrame) bool {
	places := map[string]logline.Place{}
	return func(frame objectFrame) bool {
		obj := frame.Object
		if obj == nil {
			return false
		}
		if frame.Type == cluster.CollectionWatchFrameDeleted {
			delete(places, obj.Name)
			return true
		}
		// A body that does not parse has no place, as resolve reads it.
		place, _ := placeOf(obj.Name, string(obj.RawJSON))
		was, known := places[obj.Name]
		places[obj.Name] = place
		return !known || was != place
	}
}

// watchEnd is the error that ends a tail under ctx whose watch w, one of its view's,
// has ended. A watch ends clean once its cache is gone, cleared or removed, so the
// tail ends as one whose cache was cleared. One that failed ends it with its reason,
// and one that ended with ctx with ctx's error.
func watchEnd(ctx context.Context, w objectWatch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := w.Err(); err != nil {
		return fmt.Errorf("watching the cluster's cache: %w", err)
	}
	return errCacheCleared
}

// errIdentityMoved ends a tail whose cluster's record names another server than the
// one the tail reads.
var errIdentityMoved = refusal.New(refusal.CodeRevoked, "this cluster now answers as another server, so Kubetail reads it no more")

// retryResolve takes err, why a resolve of the view had no answer, and answers the
// error that ends the tail, nil when the tail asks again after settings.retry
// (tail.retry). It asks again of a mirror still syncing, one with no cache to read, and
// one with no node for a label filter, as while it syncs its nodes. A cluster that
// answers as another server than the tail's ends the tail as revoked, here so that the
// tail sends what it holds first (end). Any other err ends it as it is: an answer cut
// at the mirror's bounds, or a view past MaxStreams, would be refused the same way
// again.
func (t *tail) retryResolve(err error) error {
	_, noNodes := errors.AsType[refusal.NoNodes](err)
	switch {
	case errors.Is(err, ErrSyncing), errors.Is(err, ErrNoCache), noNodes:
		t.retry = time.After(t.s.set.retry)
		return nil
	case errors.Is(err, cluster.ErrIdentityMismatch):
		return errIdentityMoved
	}
	return err
}

// reconcile turns the view into readers. It resolves the scope again, on the tail's
// server, starts a reader for each instance that joined, and stops the reader of each
// that left. It runs once the watches' pings have settled, and at a retry. Once the
// tail is live, it alone starts or stops a reader.
//
// It notes the view's sources first (noteSources), and names a workload newly deleted
// (sendDeleted). A reader whose pod's deletion the mirror records sends to out what the
// file holds of it (drain) before it leaves, whatever source led to it. A pod that
// left another way, as by its node leaving a filter, may come back: its reader stops.
// An excluded reader still to take its turn sends its notice as it leaves, after its
// lines where its pod is deleted (sendLeaving); a deleted one whose reads still settle
// sends them at its turn.
// A reader the resolve does not show, done or not, counts for no source meanwhile
// (viewEnding). A resolve the mirror could not answer leaves the readers as they are
// (retryResolve).
//
// A reader of an instance that joined starts from the tail's start (startOf): its
// place in the start cursor, Seen's included, or else the window's Since, the
// instance's first line when that is open, and the moment the tail resolved at for a
// tail from now. An instance the tail does not read (add) is done, as at its open. A
// reader that left keeps its place, and reads on past the last line it sent when its
// instance joins again. Its pod gone from the mirror, it is dropped (retire). A reader that stays
// takes the instance as the resolve shows it now, so its next line carries its node's
// labels as they stand.
func (t *tail) reconcile(ctx context.Context, out chan<- TailFrame) error {
	resolved, err := t.resolve(ctx)
	switch {
	case ctx.Err() != nil: // coverage:ignore only a cancel while the resolve reads
		return ctx.Err()
	case err != nil:
		return t.retryResolve(err)
	}
	t.noteSources(resolved)
	if err := t.sendDeleted(ctx, out); err != nil { // coverage:ignore only a cancel between the resolve and the notice
		return err
	}
	if resolved.noNodes != nil {
		return t.retryResolve(resolved.noNodes)
	}
	t.retry = nil
	ids, err := t.fileRows(ctx, resolved.streams)
	if err != nil {
		return err
	}
	// left is each reader the resolve has not shown.
	left := map[InstanceKey]*tailReader{}
	for tr := range t.readers() {
		left[keyOf(tr.r.st)] = tr
	}
	// joined is each reader that reads anew or again.
	var joined []*tailReader
	for i, st := range resolved.streams {
		tr := left[keyOf(st)]
		delete(left, keyOf(st))
		switch {
		case tr == nil:
			tr = t.newReader(st, ids[i])
			t.add(tr, resolved.streams)
			if tr.done() {
				continue
			}
			// Joining from here: a reader that stops before the ask for its follow must not
			// count it among those that share a query (share).
			tr.state = readerJoining
			tr.standAtEdge(t.start.startOf(st))
			joined = append(joined, tr)
		case tr.state == readerLeft:
			tr.r.st = st
			joined = append(joined, tr)
		default:
			t.stay(tr, st)
			if tr.outage.ranOut {
				// The view still shows the instance whose outage ran out (ranOutBy). Its
				// follow may have mended while the resolve read: it is looked at again.
				t.observeFollow(tr, time.Now())
			}
			if tr.outage.ranOut {
				t.exclude(ctx, tr, readExclusion(tr.r.st, tr.outage.cause))
			}
		}
	}
	// An instance the view does not show is no source's, whatever its reader's state,
	// until a resolve shows it again (stay).
	for _, tr := range left {
		tr.r.st.sources = nil
	}
	// In restart order: a later instance's held lines follow an earlier one's.
	for tr := range t.readers() {
		if left[keyOf(tr.r.st)] != tr {
			continue
		}
		// The follow's end is acted on before the reader lets the follow go.
		if _, err := t.followEnded(ctx, out, tr); err != nil {
			return err
		}
		switch {
		case tr.podDeleted && (tr.settling || t.instancesOf(tr).turn() != tr):
			// Its reads, or an earlier instance's, still settle: its lines go out at its
			// turn, in restart order.
			if err := t.awaitTurn(tr); err != nil { // coverage:ignore the registry closes between the rows and the handles only in a race
				return err
			}
		case tr.state == readerLeaving:
			// A pod that only left the view sends no more lines (G39).
			if err := t.sendLeaving(ctx, out, tr, tr.podDeleted); err != nil {
				return err
			}
		case tr.active():
			if tr.podDeleted {
				if err := t.drain(ctx, out, []*tailReader{tr}); err != nil {
					return err
				}
			}
			t.leave(tr)
		}
	}
	if err := t.retire(ctx, out, resolved.cacheID, left); err != nil { // coverage:ignore only a cancel between the resolve and the notice
		return err
	}
	for _, tr := range joined {
		if err := t.readLive(ctx, tr); err != nil { // coverage:ignore the registry closes between the rows and the handles only in a race
			return err
		}
	}
	return nil
}

// stay has tr, which stays in the view, take its instance as st, the resolve's. A
// reader whose demand ended Replaced walks again: the resolve shows how its instance
// is served now, its follow may have ended, and no commit would then wake it. One
// whose container still waits to start again waits on: the node answers the same until
// it starts, which a resolve shows.
func (t *tail) stay(tr *tailReader, st stream) {
	tr.r.st = st
	if tr.replaced && !st.waiting() {
		tr.replaced = false
		t.wake(tr)
	}
}

// retire drops each reader of left, those the resolve has not shown, with no line still
// to send (sending), whose pod the mirror no longer holds, and gives back what it
// holds: a done reader can still hold its handle and its follow. A deleted pod never
// joins again, and a tail of pods that come and go would keep every reader. A hole such
// a reader kept for its next line is a stream-skipped notice to out. A pod the mirror
// holds keeps its readers, which read on when it joins again. A mirror that cannot say
// keeps them until the next reconcile.
func (t *tail) retire(ctx context.Context, out chan<- TailFrame, cacheID cluster.ClusterCacheID, left map[InstanceKey]*tailReader) error {
	if len(left) == 0 {
		return nil
	}
	uids := map[string]bool{}
	for _, tr := range left {
		uids[tr.r.st.gen.uid] = true
	}
	deleted, err := t.s.podsGone(ctx, int64(cacheID), slices.Sorted(maps.Keys(uids)))
	if err != nil {
		return nil
	}
	for _, tr := range left {
		if tr.sending() || !slices.Contains(deleted, tr.r.st.gen.uid) {
			continue
		}
		if err := t.sendHole(ctx, out, tr); err != nil { // coverage:ignore only a cancel between the resolve and the notice
			return err
		}
		pc := podContainer{podUID: tr.r.st.gen.uid, container: tr.r.st.key.ContainerName}
		in := t.containers[pc]
		in.readers = slices.DeleteFunc(in.readers, func(r *tailReader) bool { return r == tr })
		if len(in.readers) == 0 {
			delete(t.containers, pc)
		}
		t.release(tr.following, tr.syncer)
		tr.following, tr.syncer, tr.r.syncer = nil, nil, nil
	}
	return nil
}

// add files tr, a reader new to the tail, among its container's in restart order
// (instances.join). It is done when the tail does not read its instance of streams,
// the view: skipped where the tail is past it (past), else excluded where the start
// excludes it. An instance the tail is past is skipped whatever excludes it, so it
// counts toward no ending (viewEnding). Either way the reader keeps the hole the start
// owes its instance, which the tail names as it ends.
func (t *tail) add(tr *tailReader, streams []stream) {
	st := tr.r.st
	pc := podContainer{podUID: st.gen.uid, container: st.key.ContainerName}
	if t.containers[pc] == nil {
		t.containers[pc] = &instances{}
	}
	t.containers[pc].join(tr)
	hole := t.start.startOf(st).hole
	e, excluded := t.start.exclusionOf(st)
	switch {
	case t.past(st, streams):
		tr.state, tr.r.hole = readerSkipped, hole
	case excluded:
		tr.exclude(e, hole)
	}
}

// readLive has tr, which joined the view, read live, one of the instances whose
// demands share a query (tail.sharing). It takes the instance's handle and asks for
// its follow, from the reader's edge, or with none from the log's beginning or the
// newest line the file holds of it: a joiner probes no edge. The follow is asked for
// on a goroutine of its own, whose answer comes back to the loop (followed): it can
// wait behind another caller's demand of the instance, and holds up no other reader.
// Until the loop takes the answer, the goroutine owns the follow; once the tail ends
// it gives back the follow and the handle.
//
// A joiner that reads a previous log probes it first, on that goroutine: one the
// cluster no longer serves has nothing to follow, and reads at once. A fatal failure of
// the probe fails the tail, and any other answer is left to the follow.
func (t *tail) readLive(ctx context.Context, tr *tailReader) error {
	if err := t.take(tr); err != nil {
		return err
	}
	if tr.r.unserved != nil {
		// The reader's own handle: no answer of a reader that left.
		return t.followed(ctx, nil, followAnswer{reader: tr, syncer: tr.syncer})
	}
	joinCtx, stop := context.WithCancel(ctx)
	tr.state, tr.stopJoin = readerJoining, stop
	h, edge, previous := tr.syncer, tr.edge, tr.r.st.ask() == askPrevious
	t.joins++
	t.running.Go(func() {
		defer stop()
		a := followAnswer{reader: tr, syncer: h}
		if previous {
			if _, _, err := h.ProbeEdge(joinCtx, t.claim.Get); err != nil {
				switch failureOf(err) {
				case failureFatal:
					a.err = kubelet.FatalError(err)
				case failureUnserved:
					a.unserved = err
				}
			}
		}
		if a.unserved == nil && a.err == nil {
			a.following, a.err = h.Follow(joinCtx, edge)
		}
		f := a.following
		select {
		case t.follows <- a:
		case <-ctx.Done():
			t.releaseNow(f, h)
		}
	})
	return nil
}

// followAnswer is how the follow a joiner asked for over syncer, its handle, was
// taken: following, or err with none. unserved is why no follow was asked for: the
// joiner's probe found the cluster no longer serves its previous log.
type followAnswer struct {
	reader    *tailReader
	syncer    *logsync.Handle
	following *logsync.Following
	unserved  error
	err       error
}

// takeFollow takes a, how a joiner's follow was taken (followed), and names a previous
// log the joiner found the cluster no longer serves (nameUnserved).
func (t *tail) takeFollow(ctx context.Context, out chan<- TailFrame, a followAnswer) error {
	if err := t.followed(ctx, out, a); err != nil {
		return err
	}
	return t.nameUnserved(ctx, out, a.reader)
}

// followed takes a, how a joiner's follow was taken. The reader holds the follow,
// listens to the instance's row and takes its turn. A follow that was not taken fails
// the tail. A reader that left meanwhile holds another handle or none, and the answer
// owns its follow and handle, which it gives back, once the follow's end has excluded
// the reader's instance (excludeLeft).
func (t *tail) followed(ctx context.Context, out chan<- TailFrame, a followAnswer) error {
	tr := a.reader
	if a.syncer != tr.syncer {
		err := t.excludeLeft(ctx, out, tr, a.following)
		t.release(a.following, a.syncer)
		// A fatal failure is the whole tail's, whoever asked.
		if fatal := fatalOf(a.err); fatal != nil {
			return fatal
		}
		return err
	}
	tr.stopJoin = nil
	if a.err != nil {
		return a.err
	}
	if a.unserved != nil {
		if err := t.markUnserved(ctx, tr, a.unserved); err != nil {
			return err
		}
		// A reader that left and joins again made its first look while the log was
		// served.
		tr.r.lookAgain()
	}
	tr.following, tr.state = a.following, readerReading
	t.share()
	if err := t.listen(ctx, tr); err != nil { // coverage:ignore the file closes between filing the rows and the listen only in a race
		return err
	}
	t.ready = append(t.ready, tr)
	return nil
}

// excludeLeft excludes the instance of tr, which left the view before the loop took
// following, its follow, where a refusal ended the follow as it would exclude a reader
// that reads (followEnded): the view would otherwise read the instance again when it
// comes back. An instance out of the view sends no more lines (G39), so its
// stream-excluded notice goes alone, and may follow a later instance's lines: it names
// only its own instance's. One whose pod is deleted, with lines still to send
// (readerLeaving), sends the notice after them, at its turn (sendLeaving).
func (t *tail) excludeLeft(ctx context.Context, out chan<- TailFrame, tr *tailReader, following *logsync.Following) error {
	// A reader excluded since keeps its exclusion: the answer is older.
	leftOrDeleted := tr.state == readerLeft || tr.state == readerLeaving && !tr.excluded()
	if !leftOrDeleted || following == nil {
		return nil
	}
	cause := following.State().EndedBy
	if cause == nil {
		return nil
	}
	switch failureOf(cause) {
	case failureExcludes, failureRetryable:
		tr.exclusion = readExclusion(tr.r.st, cause)
		if tr.state == readerLeaving {
			return nil
		}
		tr.state = readerExcluded
		return sendTailFrame(ctx, out, TailFrame{Notice: new(excludedNotice(tr.exclusion))})
	}
	return nil
}

// awaitTurn has tr, whose pod is deleted, send what is left of its instance at its
// turn (takeTurn). A reader that reads or joins asks the cluster nothing more and
// shares no demand's bytes (readerLeaving). One already leaving waits as it is.
func (t *tail) awaitTurn(tr *tailReader) error {
	switch tr.state {
	case readerReading:
		t.release(t.quiet(tr, readerLeaving), nil)
	case readerJoining:
		// Its ask for a follow is cancelled, and the ask's answer gives back the follow
		// and the handle (followed): the drain walks with a handle of its own.
		t.quiet(tr, readerLeaving)
		tr.syncer, tr.r.syncer = nil, nil
		if err := t.take(tr); err != nil { // coverage:ignore the registry closes between the rows and the handles only in a race
			return err
		}
	default:
		return nil
	}
	tr.held = true
	return nil
}

// leave stops tr, whose instance left the view (stop). The reader keeps its place.
func (t *tail) leave(tr *tailReader) {
	t.stop(tr, readerLeft)
}
