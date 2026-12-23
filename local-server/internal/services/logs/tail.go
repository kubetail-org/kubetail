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
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amorey/gobus"
	"github.com/amorey/gobus/conflate"
	"github.com/amorey/gochan/mpsc"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// ===== The tail =====

// errStopped ends a tail with no stream left running.
var errStopped = refusal.New(refusal.CodeFinished, "every container of this view has stopped")

// tailRetry is how long a tail waits to resolve its view again after the
// mirror refused it, to open its mirror watches again after a clean end, or to
// reopen a stream the connection dropped the first time. Each drop in a row doubles
// the stream's wait, up to tailRetryCap.
const (
	tailRetry    = 2 * time.Second
	tailRetryCap = time.Minute
)

// tailSettle is how long a tail waits after a pod or workload frame before it
// resolves its view again, so a burst of frames costs one resolve.
const tailSettle = 250 * time.Millisecond

// tailInstanceWait is how long the read of an instance may go without progress while
// a later instance of its container waits for it: room for four tries of a transient
// failure under the backoff.
const tailInstanceWait = 30 * time.Second

// tailOutageLimit is how long a tail tries a container whose reads fail before it ends,
// and tailSteady how long a try stays connected, with no line, to have worked.
const (
	tailOutageLimit = 2 * time.Minute
	tailSteady      = 10 * time.Second
)

// TailRequest is one tail. It starts from now, or from Since, that moment's
// lines included, or from Cursor, a page's Next or Follow: each stream reads past
// where the page left it, and the scope is the cursor's. Seen, sent with either,
// is the last line the caller has of each container: that container reads past its
// line, and one not in Seen reads from the start. MaxMessageBytes cuts each
// message, 0 for the service's own cap; ForModel redacts it first, as a page's.
type TailRequest struct {
	Scope
	Since           *time.Time
	Seen            []string
	Cursor          *string
	MaxMessageBytes int
	ForModel        bool
}

// TailResponse is a tail as it opened: Request as it ran, the scope decoded from
// the cursor on a token start; ResolvedAt, the first page's clock the cursor carries,
// or now; and Frames, the tail itself.
type TailResponse struct {
	Request    TailRequest
	ResolvedAt time.Time
	Frames     *cluster.Stream[TailFrame]
}

// TailFrame is one frame of a tail, exactly one field set. Record is a line.
// Notice is something the tail wants the caller to know. Ended is why the
// tail ended, and is the last frame: tailing again would end the same way, but for
// read-failed, which names a container that may answer later.
type TailFrame struct {
	Record *logline.Record
	Notice *Notice
	Ended  *refusal.Refusal
}

// tailBatch and tailBatchBytes are the most lines the tail's walks read, and
// the most bytes of lines they keep, across every stream, before it sends them and
// walks on.
const (
	tailBatch      = 1000
	tailBatchBytes = 4 << 20
)

// TailFromCursor is q's scope's lines on cluster id as they are written, from q's start.
// The lines are read from the cluster cache's log file, which a tailer per stream
// writes, shared by every tail of it. The tail has one reader per instance, whichever
// sources lead to it, walked from its own watermark on every commit, so a line goes out
// once per instance. A line sent under the old instance while the mirror lagged a restart
// is not taken back: it may go out again under the new one, and a line of the old one
// behind the watermark is not sent.
// The lines stamped before the tail opened go out first, in time order, as its pages would
// show them. Every later one goes out as it arrives, ordered per container alone: an
// instance's in line order, after every earlier instance's. An instance that restarts
// twice while it is read is sent as far as the file holds it whole; a Gap marks the rest
// when a line of its container was sent. A scope with no container yet — a Job not
// scheduled, a Deployment at zero — waits for its pods.
//
//  1. A tail starts from now, from Since, a moment whose lines are in, or from
//     Cursor, a page's Next or Follow, whose scope it reads. Cursor beside Since,
//     or Seen beside neither, is conflicting-parameters.
//  2. Seen is the last line the caller has of each container: that container reads
//     past it, never before the start; every other from the start. Beside a
//     Cursor it merges into the cursor's entries, the newer line standing.
//  3. A tail from a Cursor reads every line a poll of it would, then goes on
//     past the window's end: it ignores the cursor's Until and After.
//  4. The grep applies to every line sent, padding included, and each message
//     is cut at MaxMessageBytes, saying the bytes cut in TruncatedBytes; with
//     ForModel, cut after logline.ForModel.
//  5. A container the user may not read is named once in a stream-skipped Notice. The
//     rest of an instance that lost its place to a restart is a Gap, when it cannot
//     be read.
//  6. A container whose reads fail is named in one stream-skipped Notice an outage, and
//     tried again. An outage ends when a line comes, or once a try has stayed connected
//     for ten seconds. One of two minutes ends the tail with read-failed, naming the
//     container, as an answer that explains nothing does at once. A read the server
//     does not answer in 30 seconds fails, to be tried again. Before the tail is live, a
//     container that fails a page's tries ends it the same way.
//  7. A tail hands out no cursor: what a caller needs to go on is its start
//     and the lines it saw, sent back as Seen.
//
// A tail that ends for a reason the user can read — the claim revoked, the
// cluster refusing the user's credentials, every container of the scope stopped,
// every source of it a Pod whose pod was deleted or a workload bound to a UID
// gone, a label filter with no nodes to apply it over, the scope grown past what
// Kubetail reads at once, a kind the cache no longer mirrors, a container that keeps
// failing — sends one Ended frame saying so and ends clean. Any other ending sets Err,
// the log file closing under it included, and its context ending is a clean end with no
// frame.
func (s *Service) TailFromCursor(ctx context.Context, id cluster.ClusterID, q TailRequest) (TailResponse, error) {
	maxMessage, err := messageCap(q.MaxMessageBytes)
	if err != nil {
		return TailResponse{}, err
	}
	opened := s.now()
	start, err := tailStartCursor(q, opened)
	if err != nil {
		return TailResponse{}, err
	}
	scope := start.Scope
	grep, err := logline.CompileGrep(scope.Grep)
	if err != nil {
		return TailResponse{}, err
	}
	t, err := resolve(ctx, s.clusters, id, "", scope, true)
	if err != nil {
		return openFailed(ctx, q, err)
	}
	// owned ends the mirror watches and every tailer's watch on any ending. The
	// stream itself runs on ctx: one ended by its own context files no error.
	owned, stop := context.WithCancel(ctx)
	f := &cursorTail{
		s: s, id: id, scope: scope, start: start, opened: opened, maxMessage: maxMessage, forModel: q.ForModel, grep: grep, tails: s.registryFor(id, t), target: t,
		containers: map[podContainer]*containerTail{}, nodes: map[string]logline.Place{},
		deleted: map[int]string{}, podUIDs: map[int]string{}, gone: map[int]bool{}, listed: map[string]bool{},
		dueHub: mpsc.New[*wait](0, mpsc.WithKeepOpen()), endedHub: mpsc.New[*handle](0, mpsc.WithKeepOpen()),
		filled: make(chan fillDone), leftOut: map[refusal.Stream]string{}, lost: map[logline.ContainerKey]time.Time{},
	}
	if err := f.open(owned); err != nil {
		stop()
		f.close()
		return openFailed(ctx, q, err)
	}
	q.Scope, q.MaxMessageBytes = scope, maxMessage
	frames := cluster.NewStream(ctx, func(ctx context.Context, out chan<- TailFrame) error {
		defer f.close()
		// A fill in flight reads over the claim and writes the file: both outlive it.
		defer f.fills.Wait()
		defer stop()
		f.out = out
		err := f.run(owned)
		// A cancel ends the watches too, which can read as an ending of their own.
		if ctx.Err() != nil {
			return nil
		}
		if r, ok := refusal.As(err); ok {
			send(ctx, out, TailFrame{Ended: &r})
			return nil
		}
		return err
	})
	return TailResponse{Request: q, ResolvedAt: start.ResolvedAt, Frames: frames}, nil
}

// openFailed answers a tail that failed to open with err. One whose context
// ended as it opened ends clean, as it would once open: no error, and frames that
// end at once.
func openFailed(ctx context.Context, q TailRequest, err error) (TailResponse, error) {
	if ctx.Err() == nil {
		return TailResponse{}, err
	}
	frames := cluster.NewStream(ctx, func(context.Context, chan<- TailFrame) error { return nil })
	return TailResponse{Request: q, Frames: frames}, nil
}

// tailStartCursor is q's start cursor, which holds its scope and seeds every stream:
// from a moment, a first page from Since, now with none, with q's Seen as its
// entries; from a page cursor, the cursor with q's Seen merged into its entries.
func tailStartCursor(q TailRequest, now time.Time) (pageCursor, error) {
	switch {
	case q.Cursor != nil && q.Since != nil:
		return pageCursor{}, refusal.New(refusal.CodeConflictingParameters, "a tail starts from since or from a page cursor, not both")
	case q.Cursor != nil && !q.Scope.empty():
		return pageCursor{}, refusal.New(refusal.CodeConflictingParameters, "a page cursor holds its scope, so a tail from one sends none")
	case q.Cursor != nil:
		return cursorStart(*q.Cursor, q.Seen)
	case len(q.Sources) == 0:
		return pageCursor{}, refusal.New(refusal.CodeConflictingParameters, "a tail sends a scope or a page cursor")
	case q.Since == nil && len(q.Seen) > 0:
		return pageCursor{}, refusal.New(refusal.CodeConflictingParameters, "seen goes with since or a page cursor: a stream it does not name would read from now")
	}
	since := now
	if q.Since != nil {
		since = *q.Since
	}
	return firstPage(FetchRequest{Scope: q.Scope, Since: &since, PageFrom: PageFromFirst, Seen: q.Seen}, now)
}

// cursorStart is the start cursor a tail from the page cursor s reads from, seen
// merged into its entries. A tail does not stop, so the window's end goes: its
// Until, its After and the count past the range.
func cursorStart(s string, seen []string) (pageCursor, error) {
	c, err := decodePageCursor(s)
	if err != nil {
		return pageCursor{}, err
	}
	if !c.newer {
		return pageCursor{}, refusal.New(refusal.CodeCursorInvalid, "a tail goes on from a page's next or follow, not its prev")
	}
	if c.seen, err = mergeSeen(c.seen, seen); err != nil {
		return pageCursor{}, err
	}
	c.Until, c.Window.After, c.after = nil, Padding{}, 0
	return c, nil
}

// open takes what the tail reads over: a claim on the cluster, the cache's log
// file and its mirror watches. A label filter the mirror has no nodes for is refused.
func (f *cursorTail) open(ctx context.Context) error {
	t := f.target
	if t.noNodes != nil {
		return t.noNodes
	}
	var err error
	if f.claim, err = kubelet.Open(ctx, f.s.clusters, f.id, t.serverUID, f.s.retry); err != nil {
		return err
	}
	f.claim.AnswerWait = f.s.answerWait
	for _, b := range f.s.backends {
		f.backends, f.names = append(f.backends, b.build(f.claim.Get)), append(f.names, b.name)
	}
	if f.file, err = f.s.files.OpenOrCreate(int64(t.cacheID)); err != nil {
		return err
	}
	_, index := f.live()
	f.notePods(index, t)
	return f.watch(ctx, t.cacheID)
}

// close lets go of what open took, as far as it got, and every row the tail holds.
func (f *cursorTail) close() {
	for rd := range f.readers() {
		if rd.releaseRow != nil {
			rd.releaseRow()
		}
	}
	if f.file != nil {
		f.file.Close()
	}
	if f.claim != nil {
		f.claim.Close()
	}
}

// keep is the tail's test of a line: the grep, every line, padding included.
func (f *cursorTail) keep(_ int64, message string) bool { return logline.Matches(f.grep, message) }

// objectWatch is a watch of mirrored objects.
type objectWatch = *cluster.Stream[cluster.ClusterCachedDataObjectCollectionWatchFrame]

// watches is what a tail watches of the mirror besides its streams, and the
// cancel that ends them all. workloads carries the watches of the view's workload
// kinds, each a frame at a time.
type watches struct {
	pods, nodes objectWatch
	workloads   *mpsc.Hub[workloadEvent]
	stop        context.CancelFunc
}

// workloadEvent is frame, of the workload watch w on resource past its snapshot,
// the bookmark closing it included, or w's end.
type workloadEvent struct {
	w        objectWatch
	resource string
	frame    cluster.ClusterCachedDataObjectCollectionWatchFrame
	ended    bool
}

// watch opens the tail's mirror watches on cacheID. A node's labels moving sends
// no pod frame, so the nodes are watched too, and so is each workload kind the
// view walks through to its pods, since an object of one arriving late or changing
// owner sends none either. Only the view's namespaces' objects can move it, and
// nothing reads a pod's or a workload's body.
func (f *cursorTail) watch(ctx context.Context, cacheID cluster.ClusterCacheID) error {
	ctx, stop := context.WithCancel(ctx)
	data := f.s.clusters.CachedData()
	namespaces := f.scope.namespaces()
	w := &watches{workloads: mpsc.New[workloadEvent](0, mpsc.WithKeepOpen()), stop: stop}
	var err error
	w.pods, err = data.WatchObjectCollectionByNamespaces(ctx, f.id, cacheID, "v1", "pods", namespaces)
	if err == nil {
		w.nodes, err = data.WatchObjectCollection(ctx, f.id, cacheID, "v1", "nodes")
	}
	for _, kind := range f.scope.workloadKinds() {
		if err != nil {
			break
		}
		var kw objectWatch
		kw, err = data.WatchObjectCollectionByNamespaces(ctx, f.id, cacheID, kind.apiVersion, kind.resource, namespaces)
		if err == nil {
			w.forward(ctx, kw, kind.resource)
		}
	}
	if err != nil {
		stop()
		return err
	}
	f.w = w
	return nil
}

// forward sends kw's frames past its snapshot on workloads, then its end. It stops
// once ctx ends, which ends kw too.
func (w *watches) forward(ctx context.Context, kw objectWatch, resource string) {
	events := w.workloads.Sender()
	go func() {
		defer events.Close()
		synced := false
		for frame := range kw.Frames {
			synced = synced || frame.Type == cluster.CollectionWatchFrameBookmark
			if synced && events.SendContext(ctx, workloadEvent{w: kw, resource: resource, frame: frame}) != nil { // coverage:ignore only the tail ending while a frame is in flight
				return
			}
		}
		_ = events.SendContext(ctx, workloadEvent{w: kw, resource: resource, ended: true}) // an error is the watches stopping, which no longer read it
	}()
}

// watchEnded takes the end of a mirror watch: its error, or, for a clean end — the
// cache cleared or torn down — every watch closed, to be opened again by the
// reconcile after the retry, whose resolve says what became of the cache.
func (f *cursorTail) watchEnded(w objectWatch) error {
	if err := w.Err(); err != nil {
		return err
	}
	f.w.stop()
	f.w, f.synced, f.nodesSynced, f.nodes = nil, false, false, map[string]logline.Place{}
	// A snapshot of a watch now closed says nothing of the mirror its replacement lists.
	f.snapshot = false
	clear(f.listed)
	f.askAgain()
	return nil
}

// cursorTail is one tail's state. Its readers, one per instance, are reconciled
// against the view after every event — a pod or workload frame, a node's labels
// moving, a tailer's end, a retry — by one rule: an instance the view wants is read
// unless it is done, or stopped at the generation the view sees now.
type cursorTail struct {
	s     *Service
	id    cluster.ClusterID
	scope Scope
	grep  *regexp.Regexp
	claim *kubelet.Claim
	// start is the tail's start cursor: every stream, at open or joining later,
	// starts at its keyFor. maxMessage is where each message is cut, after
	// logline.ForModel with forModel.
	start      pageCursor
	maxMessage int
	forModel   bool
	// opened is when the tail opened: the lines stamped before it are caught up on, and
	// the rest are live. leftOut is what the catching up's notices said of each stream,
	// so the live part does not say it again.
	opened  time.Time
	leftOut map[refusal.Stream]string
	// lost is the end of each instance out of reach that no line caught up on has marked:
	// its container's first live line does.
	lost map[logline.ContainerKey]time.Time
	// file is the tail's claim on the cache's log file, tails its tailers, and
	// backends and names the cluster's backends over the tail's claim, which fill a
	// live gap a walk meets.
	file     *logstore.Store
	tails    *registry
	backends []kubelet.Backend
	names    []string
	target   target
	out      chan<- TailFrame
	// w is the tail's mirror watches, nil while they are to be opened again.
	w *watches
	// containers is what the tail knows of each container the view has held, and
	// wanted the ones it holds now, in its order.
	containers map[podContainer]*containerTail
	wanted     []*containerTail
	// pings is the file's bus under pingRows, the rows of the wanted containers' active
	// readers.
	pings    *conflate.Receiver[int64, struct{}]
	pingRows []int64
	// batch is the lines walked and not yet sent.
	batch []walkedLine
	// lines and bytes are what the walks may still read and keep before the next send.
	lines, bytes int
	// again fires when a resolve the mirror refused is due to be asked again, or
	// the mirror watches opened again; settled fires once the frames a resolve
	// waits on have settled. rejudge is set when a reader ended, so the view's end is
	// judged again.
	again, settled <-chan time.Time
	rejudge        bool
	// dueHub carries each reader's backoff and clock as it runs out, from a timer of its
	// own, and endedHub each tailer that ended.
	dueHub   *mpsc.Hub[*wait]
	endedHub *mpsc.Hub[*handle]
	// filled carries each gap fill's end from its goroutine, and fills counts the
	// fills in flight.
	filled chan fillDone
	fills  sync.WaitGroup
	// synced is whether the pods watch's snapshot has closed, and nodesSynced the
	// nodes watch's.
	synced, nodesSynced bool
	// nodes is each node's place a line carries, as the nodes watch last sent it.
	nodes map[string]logline.Place
	// deleted is the UID of each source's object a watch deleted, by the source's
	// index in scope, for the next resolve to judge: gone unless the mirror holds
	// that object again, as a cache's clear and relist leave it.
	deleted map[int]string
	// podUIDs is the UID of each unbound Pod source's pod as a resolve first read
	// it, by the source's index, so a pod of its name with another UID, or none in a
	// snapshot, reads as gone even when no Deleted frame came, as across a cache's
	// clear.
	podUIDs map[int]string
	// snapshot is whether a pods watch's snapshot has closed since a resolve last
	// judged the pods: only then is a pod the mirror lacks known to be gone, not
	// yet to be listed again.
	snapshot bool
	// listed is each workload resource whose watch's snapshot has closed since a
	// resolve last judged the sources: a workload of it the mirror lacks is gone,
	// though the pods' snapshot closed before it was deleted.
	listed map[string]bool
	// gone is each source that is gone, by its index in scope: a Pod source's pod,
	// or a workload bound to a UID. It leaves the view, and an object of the same
	// name later is another object, which only another source can read.
	gone map[int]bool
	// unbrought is whether a source went gone since the readers were last brought
	// to the view: until the view resolves again, the tail reads none of them.
	unbrought bool
}

// run catches up to the moment the tail opened, brings the readers to the view, then
// follows the view's pods and walks the readers on every commit until an ending.
func (f *cursorTail) run(ctx context.Context) error {
	defer func() {
		for rd := range f.readers() {
			rd.letGo()
		}
		if f.pings != nil {
			f.pings.Close()
		}
	}()
	last := f.opened.Add(-time.Nanosecond)
	if from := f.start.from().At; !from.IsZero() && from.Timestamp.After(last) {
		if err := f.bring(ctx, f.target); err != nil {
			return err
		}
		return f.relay(ctx)
	}
	if err := f.catchUp(ctx, last); err != nil {
		return err
	}
	// The view may have moved on since the tail opened.
	if err := f.reconcile(ctx); err != nil {
		return err
	}
	return f.relay(ctx)
}

// catchUp sends every line of the view up to last, read as pages from the tail's start so
// they go out in time order, then moves the start past them: the live readers go on from
// each stream's last line. Its end is fixed, so it always gets there. A page that fails
// ends the tail; one the mirror cannot resolve yet is asked for again.
func (f *cursorTail) catchUp(ctx context.Context, last time.Time) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		select {
		case <-f.claim.Revoked:
			cancel(kubelet.ErrRevoked)
		case <-ctx.Done():
		}
	}()
	c := f.start
	c.Until = &last
	// The scope holds every source, so a page's resolve is over all of them.
	index := make([]int, len(f.scope.Sources))
	for i := range index {
		index[i] = i
	}
	for more := true; more; {
		scope := f.openedScope()
		ms, err := f.s.page(ctx, f.id, f.target.serverUID, pageQuery{scope: scope, grep: f.grep, mode: logline.Newer, cur: &c, limit: MaxPageSize, tail: true})
		_, noNodes := errors.AsType[refusal.NoNodes](err)
		switch {
		case ctx.Err() != nil:
			return context.Cause(ctx)
		case noNodes, errors.Is(err, ErrNoCache), errors.Is(err, ErrSyncing), errors.Is(err, errReplaced):
			// errReplaced is Kubetail's own retirement of the connection: no container failed.
			select {
			case <-time.After(f.s.retry):
			case <-ctx.Done():
			}
			continue
		case errors.Is(err, cluster.ErrIdentityMismatch):
			return kubelet.ErrRevoked
		case err != nil:
			return err
		}
		m := ms[0]
		// A pod first found now is the source's, so the next page reads no other.
		f.notePods(index, target{sourceUIDs: m.sourceUIDs})
		for _, n := range m.skipped {
			if f.leftOut[*n.Stream] != n.Message {
				f.leftOut[*n.Stream] = n.Message
				send(ctx, f.out, TailFrame{Notice: &n}) // false is the tail ending, which the next page sees
			}
		}
		for name, after := range m.lost {
			if _, ok := f.lost[name]; !ok {
				f.lost[name] = after
			}
		}
		for _, rec := range m.records {
			name := logline.CursorOf(rec).ContainerKey
			if after, ok := f.lost[name]; ok {
				// A clock set back between the instances puts the record before the end.
				rec.Gap = joined(rec.Gap, &logline.Gap{After: minTime(after, rec.Timestamp), Before: rec.Timestamp})
				delete(f.lost, name)
			}
			if !f.sendLine(ctx, rec) {
				return context.Cause(ctx)
			}
		}
		more = !m.cut.IsZero()
		next, _ := c.edges(m)
		// A page keeps no entry of a stream it did not resolve, but a tail reads that
		// stream on from its entry if it comes back.
		if len(c.seen) > 0 {
			kept := maps.Clone(c.seen)
			maps.Copy(kept, next.seen)
			next.seen = kept
		}
		c = next
	}
	c.Until = nil
	f.start = c
	return nil
}

// openedScope is the view with each unbound Pod source bound to the pod the tail first
// resolved it to, so a pod recreated under its name is not read before a resolve sees the
// source gone.
func (f *cursorTail) openedScope() Scope {
	v := f.scope
	v.Sources = slices.Clone(f.scope.Sources)
	for i, src := range v.Sources {
		if src.Kind == SourcePod && src.UID == "" {
			v.Sources[i].UID = f.podUIDs[i]
		}
	}
	return v
}

// relay walks the readers each ping names and reconciles the readers on every event
// until an ending, which it answers.
func (f *cursorTail) relay(ctx context.Context) error {
	for {
		f.startClocks(ctx)
		var again bool
		var err error
		// A nil channel never delivers, so no frame is read while the watches are closed, and
		// no ping before a resolve has first brought the readers.
		var pods, nodes <-chan cluster.ClusterCachedDataObjectCollectionWatchFrame
		var workloads <-chan workloadEvent
		var pings <-chan gobus.Event[int64, struct{}]
		if f.pings != nil {
			pings = f.pings.Chan()
		}
		if f.w != nil {
			pods, nodes, workloads = f.w.pods.Frames, f.w.nodes.Frames, f.w.workloads.Receiver().Chan()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-f.claim.Revoked:
			return kubelet.ErrRevoked
		case ping, ok := <-pings:
			if !ok {
				return fmt.Errorf("tail: %w", logstore.ErrClosed)
			}
			err = f.walkRows(ctx, f.pinged(ping.Key))
		case <-f.again:
			again = true
		case <-f.settled:
			again = true
		case h := <-f.endedHub.Receiver().Chan():
			err = f.ended(ctx, h)
		case d := <-f.filled:
			err = f.filledGap(ctx, d)
		case w := <-f.dueHub.Receiver().Chan():
			switch w {
			case w.rd.hold:
				w.rd.hold, again = nil, true
			case w.rd.clock:
				err = f.retire(ctx, w.rd)
			default:
				err = f.outageDue(w)
			}
		case frame, ok := <-pods:
			switch {
			case !ok:
				err = f.watchEnded(f.w.pods)
			case f.podsMoved(frame, pods):
				again = f.settle()
			}
		case frame, ok := <-nodes:
			if !ok {
				err = f.watchEnded(f.w.nodes)
			} else {
				again = f.nodesMoved(frame, nodes)
			}
		case e := <-workloads:
			if e.ended {
				err = f.watchEnded(e.w)
			} else {
				if e.frame.Type == cluster.CollectionWatchFrameBookmark {
					f.listed[e.resource] = true
				}
				f.noteDeleted(e.frame, false)
				again = f.settle()
			}
		}
		if err != nil {
			return err
		}
		if again || f.rejudge {
			if err := f.reconcile(ctx); err != nil {
				return err
			}
		}
	}
}

// pinged is row and every row whose ping is already waiting behind it.
func (f *cursorTail) pinged(row int64) []int64 {
	rows := []int64{row}
	more, _ := f.pings.TryRecvAll() // an error is the bus closed, which the next receive reports
	for _, ping := range more {
		rows = append(rows, ping.Key)
	}
	return rows
}

// askAgain arms the retry, unless it is armed already.
func (f *cursorTail) askAgain() {
	if f.again == nil {
		f.again = time.After(f.s.retry)
	}
}

// settle is whether a pod or workload frame's resolve runs now: with no settle it
// does, and otherwise it waits for the frames after it, the first frame arming the
// wait.
func (f *cursorTail) settle() bool {
	if f.s.settle == 0 {
		return true
	}
	if f.settled == nil {
		f.settled = time.After(f.s.settle)
	}
	return false
}

// sendLine sends rec, its message cut at the tail's cap, and is false once ctx
// has ended.
func (f *cursorTail) sendLine(ctx context.Context, rec logline.Record) bool {
	rec = capMessage(rec, f.maxMessage, f.forModel)
	return send(ctx, f.out, TailFrame{Record: &rec})
}

// send puts frame on out, and is false once ctx has ended.
func send(ctx context.Context, out chan<- TailFrame, frame TailFrame) bool {
	select {
	case out <- frame:
		return true
	case <-ctx.Done():
		return false
	}
}

// readers is every reader the tail has.
func (f *cursorTail) readers() iter.Seq[*instanceReader] {
	return func(yield func(*instanceReader) bool) {
		for _, c := range f.containers {
			for _, rd := range c.readers {
				if !yield(rd) {
					return
				}
			}
		}
	}
}

// active is the readers that read, of the containers the view holds.
func (f *cursorTail) active() []*instanceReader {
	var out []*instanceReader
	for _, c := range f.wanted {
		for _, rd := range c.readers {
			if rd.reading() {
				out = append(out, rd)
			}
		}
	}
	return out
}

// after starts a wait of rd's, which dueHub carries once d has passed.
func (f *cursorTail) after(ctx context.Context, rd *instanceReader, d time.Duration) *wait {
	w := &wait{rd: rd}
	timer := time.AfterFunc(d, func() { f.due(ctx, w) })
	w.end = func() { timer.Stop() }
	return w
}

// due has dueHub carry w.
func (f *cursorTail) due(ctx context.Context, w *wait) {
	due := f.dueHub.Sender()
	defer due.Close()
	_ = due.SendContext(ctx, w) // an error is the tail ending, which no longer reads it
}

// watchTry has rd's outage, if it is in one, watch the try that closes opened once it is
// connected.
func (f *cursorTail) watchTry(ctx context.Context, rd *instanceReader, opened <-chan struct{}) {
	if rd.outage == nil {
		return
	}
	if rd.outage.overdue {
		// Its limit has run out, so the try has only its steady time to connect.
		rd.outage.limit = f.after(ctx, rd, f.s.steady)
	}
	ctx, cancel := context.WithCancel(ctx)
	w := &wait{rd: rd, end: cancel}
	rd.outage.opened, rd.outage.steady = opened, w
	go func() {
		defer cancel()
		select {
		case <-opened:
		case <-ctx.Done():
			return
		}
		select {
		case <-time.After(f.s.steady):
			f.due(ctx, w)
		case <-ctx.Done():
		}
	}()
}

// tryFailed takes a try of rd that ended on err, nil for a clean close: the start of an
// outage, which the tail says in a notice, or one more try of it, which ends the tail
// once the outage has run past its limit. A clean close and a read Kubetail itself cut
// are no outage, but do not end one.
func (f *cursorTail) tryFailed(ctx context.Context, rd *instanceReader, err error) error {
	if err != nil && !errors.Is(err, kubelet.ErrRetired) && !errors.Is(err, errRowGone) {
		if rd.outage == nil {
			rd.outage = &outage{limit: f.after(ctx, rd, f.s.outageLimit), from: rd.wm}
			if rd.saved != nil {
				rd.outage.from = logstore.MaxPos(rd.wm, rd.saved.committed)
			}
			f.notice(ctx, rd, err)
		}
		rd.outage.failure = err
	}
	if rd.outage == nil || !rd.outage.overdue || rd.c.holdsUp(rd) {
		return nil
	}
	return readFailed(rd.st.lineKey(), rd.outage.failure)
}

// outageDue takes w, a wait of an outage that ran out. A try that stayed connected ends
// the outage. The limit ends the tail, unless a try is connected, which has its steady
// time to finish, or a later instance waits, whose instanceWait is what ends this one.
func (f *cursorTail) outageDue(w *wait) error {
	rd := w.rd
	switch {
	case rd.outage == nil:
	case w == rd.outage.steady:
		rd.recovered()
	case w == rd.outage.limit:
		rd.outage.overdue = true
		if !rd.outage.connected() && !rd.c.holdsUp(rd) {
			return readFailed(rd.st.lineKey(), rd.outage.failure)
		}
	}
	return nil
}

// attach holds rd's tailer, its row's, and tells endedHub once it ends.
func (f *cursorTail) attach(ctx context.Context, rd *instanceReader) error {
	h, err := f.tails.attach(ctx, rd.st, rd.row, rd.wm)
	if err != nil {
		return err
	}
	ctx, unwatch := context.WithCancel(ctx)
	rd.h, rd.attached, rd.unwatch, rd.failure = h, f.s.now(), unwatch, nil
	// A fill that is the outage's try stays it: the walk waits on the fill.
	if rd.fill == nil || !rd.fill.try {
		f.watchTry(ctx, rd, h.Opened())
	}
	ended := f.endedHub.Sender()
	go func() {
		defer ended.Close()
		select {
		case <-h.Done():
			_ = ended.SendContext(ctx, h) // an error is the tail ending, which no longer reads it
		case <-ctx.Done():
		}
	}()
	return nil
}

// ended takes the end of the tailer h: an ending of the tail when it was Kubetail
// no longer connecting to the cluster, else the reader walked once more, since the
// tailer's last lines are in the file. The log of a finished instance may hold lines
// past the tailer's last, so its reader reads on to the end with the request that
// serves it now, however a tailer of the instance before the current ended. Any other
// is judged by how the tailer ended.
func (f *cursorTail) ended(ctx context.Context, h *handle) error {
	var rd *instanceReader
	for r := range f.readers() {
		if r.h == h {
			rd = r
		}
	}
	if rd == nil { // coverage:ignore only a tailer's end racing its reader's detach
		return nil
	}
	if f.claim.IsRevoked() { // coverage:ignore only a revocation racing a tailer's end, which relay takes first
		return kubelet.ErrRevoked
	}
	if err := f.walkContainers(ctx, rd.c); err != nil {
		return err
	}
	kind := kubelet.FailureKind(h.Err())
	if kind != kubelet.FailFatal && rd.st.finished() && (kind == kubelet.FailNone || rd.st.ask() != askPlain) {
		rd.dropTailer()
		return f.walkContainers(ctx, rd.c)
	}
	return f.failed(ctx, rd, h.Err())
}

// failed takes how rd stopped being read, by its tailer's end or a fill that failed,
// letting its tailer go: an ending of the tail when it was the cluster refusing the
// user's credentials. A reader no source leads to gives up. A read the connection
// dropped, or the server failed, is an outage, tried again after its backoff until its
// limit, and a clean end on an instance the view sees running is tried again too, since a
// proxy or the API server can close an idle stream. Any other end is the server's answer
// for this log, taken on the reader's turn if it waits for one: its tailer's lines go out
// first. A previous log the server does not serve never will be, so its reader gives up:
// what the file holds of it is sent. An answer that explains nothing ends the tail. The
// rest stop the reader, which says so in a stream-skipped notice, unless its container is
// waiting to start or its pod is gone.
func (f *cursorTail) failed(ctx context.Context, rd *instanceReader, err error) error {
	ran := time.Duration(0)
	if rd.h != nil {
		ran = f.s.now().Sub(rd.attached)
	}
	rd.dropTailer()
	kind := kubelet.FailureKind(err)
	switch {
	case kind == kubelet.FailFatal:
		return kubelet.FatalError(err)
	case !rd.asked:
		rd.giveUp()
		return f.walkContainers(ctx, rd.c)
	case kind == kubelet.FailTransient, kind == kubelet.FailNone && rd.st.gen.state == stateRunning:
		rd.failure = err
		rd.hold = f.after(ctx, rd, f.backoff(rd, ran))
		return f.tryFailed(ctx, rd, err)
	case rd.c.turn() != rd:
		rd.refuse(err)
		return nil
	case rd.st.unserved(err):
		f.notice(ctx, rd, err)
		rd.giveUp()
		f.rejudge = true
		return f.walkContainers(ctx, rd.c)
	case rd.st.failed(err):
		return readFailed(rd.st.lineKey(), err)
	}
	rd.stop(err)
	f.rejudge = true
	if skips(&rd.st, err) {
		f.notice(ctx, rd, err)
	}
	return f.walkContainers(ctx, rd.c)
}

// notice says in a stream-skipped notice that rd failed on err. It goes out once a
// generation, since rd has just stopped at this one, given up or been retired, and not
// at all when the catching up has just said it.
func (f *cursorTail) notice(ctx context.Context, rd *instanceReader, err error) {
	n := skippedNotice(rd.st.lineKey(), err)
	if f.leftOut[*n.Stream] == n.Message {
		delete(f.leftOut, *n.Stream)
		return
	}
	send(ctx, f.out, TailFrame{Notice: &n}) // false is the tail ending, which the loop sees
}

// backoff counts a drop of rd's read, which ran for ran, and is how long rd waits:
// the service's retry, doubled for each drop in a row, up to retryCap. A read that ran
// for retryCap or longer starts the count again, so an idle stream a proxy closes now
// and then reopens after the retry alone.
func (f *cursorTail) backoff(rd *instanceReader, ran time.Duration) time.Duration {
	if ran >= f.s.retryCap {
		rd.drops = 0
	}
	wait := min(f.s.retry<<min(rd.drops, 16), f.s.retryCap)
	rd.drops++
	return wait
}

// startClocks runs the clock of each reader whose turn it is while a later instance
// of its container waits for it, and no longer.
func (f *cursorTail) startClocks(ctx context.Context) {
	for _, c := range f.wanted {
		rd := c.turn()
		switch {
		case rd == nil:
		case !c.holdsUp(rd):
			rd.resetClock()
		case rd.clock == nil:
			rd.clock = f.after(ctx, rd, f.s.instanceWait)
		}
	}
}

// retire ends the reading of rd, which held up a later instance with no progress for
// the service's instanceWait: it asks the cluster for nothing more, and sends what the
// file holds. One a source asks for says why when its last read failed, or never
// answered with no line sent, which no gap would tell. An answer on its way to the
// loop is progress, so it is taken instead.
func (f *cursorTail) retire(ctx context.Context, rd *instanceReader) error {
	if rd.fill != nil && rd.fill.answered.Load() {
		rd.resetClock()
		return nil
	}
	err := rd.failure
	if err == nil && rd.fill != nil && !rd.begun {
		err = errStalled
	}
	// An outage was said once, as it began.
	if rd.asked && err != nil && rd.outage == nil {
		f.notice(ctx, rd, err)
	}
	rd.letGo()
	rd.state = readerFileOnly
	return f.walkContainers(ctx, rd.c)
}

// podsMoved takes frame and every frame already waiting behind it, and is whether
// the view is to be resolved again: when the watch's opening snapshot closed among
// them, since the view was resolved before the watch opened, or when one is a pod
// past it, every one of which is in the view's namespaces. A Pod source's pod
// deleted is kept for that resolve to judge.
func (f *cursorTail) podsMoved(frame cluster.ClusterCachedDataObjectCollectionWatchFrame, more <-chan cluster.ClusterCachedDataObjectCollectionWatchFrame) bool {
	relevant := false
	for {
		switch {
		case frame.Type == cluster.CollectionWatchFrameBookmark:
			f.synced, f.snapshot, relevant = true, true, true
		case f.synced:
			f.noteDeleted(frame, true)
			relevant = relevant || frame.Object != nil
		}
		select {
		case next, ok := <-more:
			if !ok { // coverage:ignore only the pods watch closing while frames wait behind one
				return relevant
			}
			frame = next
		default:
			return relevant
		}
	}
}

// nodesMoved takes frame and every frame already waiting behind it, and is whether
// the view is to be resolved again: when the watch's opening snapshot closed among
// them, since the view was resolved before the watch opened, or when a node past
// it came, went, or moved one of the labels a line carries. A node's other changes
// are its status, which a tail does not read. With no filter on a label, only a
// node a stream runs on can move the view, and no other is read.
func (f *cursorTail) nodesMoved(frame cluster.ClusterCachedDataObjectCollectionWatchFrame, more <-chan cluster.ClusterCachedDataObjectCollectionWatchFrame) bool {
	relevant := false
	labels := filtersLabels(f.scope.Filters)
	for {
		switch {
		case frame.Type == cluster.CollectionWatchFrameBookmark:
			f.nodesSynced, relevant = true, true
		case frame.Object == nil:
		case !labels && !f.runsOn(frame.Object.Name):
			delete(f.nodes, frame.Object.Name)
		case frame.Type == cluster.CollectionWatchFrameDeleted:
			delete(f.nodes, frame.Object.Name)
			relevant = relevant || f.nodesSynced
		default:
			place, ok := placeOf(frame.Object.Name, string(frame.Object.RawJSON))
			was, known := f.nodes[frame.Object.Name]
			f.nodes[frame.Object.Name] = place
			relevant = relevant || f.nodesSynced && (!ok || !known || was != place)
		}
		select {
		case next, ok := <-more:
			if !ok {
				return relevant
			}
			frame = next
		default:
			return relevant
		}
	}
}

// filtersLabels is whether any of filters reads a node's labels.
func filtersLabels(filters []ScopeFilter) bool {
	for _, flt := range filters {
		if flt.Field != FilterNode {
			return true
		}
	}
	return false
}

// runsOn is whether a stream the tail reads runs on node.
func (f *cursorTail) runsOn(node string) bool {
	for rd := range f.readers() {
		if rd.h != nil && rd.st.place.NodeName == node {
			return true
		}
	}
	return false
}

// placeOf is the place of node name, whose body is raw, as resolve reads it, and
// false for a body that does not parse.
func placeOf(name, raw string) (logline.Place, bool) {
	var node struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(raw), &node); err != nil {
		return logline.Place{}, false
	}
	l := node.Metadata.Labels
	return logline.Place{NodeName: name, Region: l[labelRegion], Zone: l[labelZone], OS: l[labelOS], Arch: l[labelArch]}, true
}

// reconcile resolves the view and brings the readers to it. A mirror with no cache,
// or still syncing, or holding no node a label filter reads, is asked again after
// the service's retry, since its recovery sends no pod frame. Closed mirror watches
// open again on the cache the view resolved against, nodes or none, since only
// they say a source is gone.
func (f *cursorTail) reconcile(ctx context.Context) error {
	f.again, f.settled, f.rejudge = nil, nil, false
	t, ok, err := f.resolve(ctx)
	if err != nil {
		return err
	}
	if ok && f.w == nil {
		if err := f.watch(ctx, t.cacheID); err != nil {
			return err
		}
	}
	if !ok || t.noNodes != nil {
		f.askAgain()
		if f.unbrought {
			return f.dropReaders()
		}
		return nil
	}
	return f.bring(ctx, t)
}

// dropReaders lets go of every reader's tailer, and takes every container out of the
// view, so none of a gone source's lines reaches it while it cannot be resolved to
// say which instances the other sources lead to. The next bring takes up each reader
// still wanted from its watermark, and fills what it missed. A tailer that has
// ended has its end waiting for the loop, which a detach unhooks: when it was the
// cluster refusing the user's credentials, the tail ends here instead.
func (f *cursorTail) dropReaders() error {
	for rd := range f.readers() {
		rd.resetClock()
		rd.recovered()
		if rd.h == nil {
			continue
		}
		select {
		case <-rd.h.Done():
			if err := kubelet.FatalError(rd.h.Err()); err != nil {
				return err
			}
		default:
		}
		rd.detach()
	}
	f.wanted = nil
	return nil
}

// admit files streams, off one resolve, and brings the containers they are of into
// the view: each instance the tail has no reader for gets one, from the tail's start,
// and every reader of the container that is not done sees what the resolve says of it. A
// previous instance no source asks for that finished before the start has nothing to
// send, so it is done.
func (f *cursorTail) admit(ctx context.Context, streams []stream) error {
	rows, err := fileStreams(ctx, f.file, streams)
	if err != nil {
		return err
	}
	// first holds the containers this resolve brought their first reader: their instances
	// are those the tail caught up on.
	first := map[*containerTail]bool{}
	for i, st := range streams {
		c := f.want(podContainer{st.gen.uid, st.key.ContainerName})
		rd := c.reader(st.gen.instance)
		if len(c.readers) == 0 {
			first[c] = true
		}
		if rd == nil {
			rd = &instanceReader{st: st, row: rows[i].ID, wm: f.start.keyFor(pageStream{row: rows[i]}), begun: f.start.holds(st.run())}
			finishedBefore := st.finishedBefore(rd.wm.TS)
			if finishedBefore && st.optional() {
				rd.state = readerDone
			}
			if len(c.readers) == 0 && !finishedBefore && f.start.lostEnd(st) {
				c.markMissed(rd.wm)
			}
			name := st.run().ContainerKey
			if after, ok := f.lost[name]; ok {
				c.missingAfter = &after
				delete(f.lost, name)
			}
			if !first[c] {
				// A later instance's refusal is news, though it reads as one already said.
				key := refusal.Stream(st.lineKey())
				for _, previous := range []bool{false, true} {
					key.Previous = previous
					delete(f.leftOut, key)
				}
			}
			c.add(rd)
		}
		rd.asked = true
		c.see(st)
		if rd.state != readerDone && rd.releaseRow == nil {
			rd.releaseRow = f.file.Hold(rd.row)
		}
	}
	return nil
}

// want is the container name, which it takes into the view. Until a stream of this
// resolve leads to one of its readers, none is asked for.
func (f *cursorTail) want(name podContainer) *containerTail {
	c := f.containers[name]
	if c == nil {
		c = &containerTail{}
		f.containers[name] = c
	}
	if !slices.Contains(f.wanted, c) {
		f.wanted = append(f.wanted, c)
		for _, rd := range c.readers {
			rd.asked = false
		}
	}
	return c
}

// bring brings the readers to t, walks those with news, and ends the tail when the
// view has nothing left to read: every reader ended, and no container waiting to
// start with a source that reads its current log. A view with no container waits for
// one.
func (f *cursorTail) bring(ctx context.Context, t target) error {
	f.wanted, f.unbrought = nil, false
	if err := f.admit(ctx, t.streams); err != nil {
		return err
	}
	f.pauseUnwanted()
	// A walk that ends a reader lets the next out of its backoff, to be taken up too.
	for again := true; again; again = f.rejudge {
		f.rejudge = false
		if err := f.readOn(ctx); err != nil {
			return err
		}
	}
	// A container waiting to start has a log to come, whatever its last read answered,
	// when a source reads its current log.
	toCome := func(st stream) bool { return st.fromCurrent && st.gen.state == stateWaiting }
	if len(t.streams) == 0 || t.starting || len(f.active()) > 0 || slices.ContainsFunc(t.streams, toCome) {
		return nil
	}
	return f.stopped()
}

// readOn takes up the readers the view holds, and walks those with news.
func (f *cursorTail) readOn(ctx context.Context) error {
	fresh, err := f.takeUp(ctx)
	if err != nil {
		return err
	}
	resubscribed, err := f.subscribe(f.activeRows())
	if err != nil { // coverage:ignore only the file closing between filing the streams and subscribing
		return err
	}
	// A commit before a new receiver reached only the last, so every container is
	// walked then; otherwise only those with a reader just taken up have news.
	if resubscribed {
		fresh = f.wanted
	}
	return f.walkContainers(ctx, fresh...)
}

// pauseUnwanted lets go of the tailers of each container that left the view. Its
// readers keep their watermarks, and hold up nothing while the view reads none of it.
func (f *cursorTail) pauseUnwanted() {
	for _, c := range f.containers {
		if slices.Contains(f.wanted, c) {
			continue
		}
		for _, rd := range c.readers {
			rd.resetClock()
			rd.recovered()
			rd.detach()
		}
	}
}

// takeUp has each reader the view holds read, unless it is tailed already, held for
// its backoff or not reading, and is the containers of those it took up. A stopped
// reader reads on once the view sees its instance at another generation. An instance
// that has finished gets no tailer: its log never grows, so it is walked to its end.
// Nor does a refused one, which only has its saved lines to send.
func (f *cursorTail) takeUp(ctx context.Context) ([]*containerTail, error) {
	var fresh []*containerTail
	for _, c := range f.wanted {
		for _, rd := range c.readers {
			rd.resume()
			if !rd.reading() {
				rd.detach()
				continue
			}
			if rd.h != nil || rd.hold != nil {
				continue
			}
			if rd.state != readerRefused && !rd.st.finished() {
				if err := f.attach(ctx, rd); err != nil {
					return nil, err
				}
			}
			fresh = append(fresh, c)
		}
	}
	return slices.Compact(fresh), nil
}

// activeRows is the row of each active reader, sorted.
func (f *cursorTail) activeRows() []int64 {
	var ids []int64
	for _, rd := range f.active() {
		ids = append(ids, rd.row)
	}
	slices.Sort(ids)
	return ids
}

// subscribe makes the bus's receiver anew for ids, the sorted rows the view reads,
// unless it covers them already, and is whether it did.
func (f *cursorTail) subscribe(ids []int64) (bool, error) {
	if f.pings != nil && !slices.ContainsFunc(ids, func(id int64) bool { return !slices.Contains(f.pingRows, id) }) {
		return false, nil
	}
	pings, err := f.file.ListenForStreamChanges(ids...)
	if err != nil { // coverage:ignore only the file closing between filing the streams and subscribing
		return false, err
	}
	if f.pings != nil {
		f.pings.Close()
	}
	f.pings, f.pingRows = pings, ids
	return true, nil
}

// walkRows walks each container the view holds whose turn is a row of rows.
func (f *cursorTail) walkRows(ctx context.Context, rows []int64) error {
	var containers []*containerTail
	for _, c := range f.wanted {
		if rd := c.turn(); rd != nil && slices.Contains(rows, rd.row) {
			containers = append(containers, c)
		}
	}
	return f.walkContainers(ctx, containers...)
}

// ready is the reader of c to walk now, nil with none: the one whose turn it is, when
// the view holds c, and it holds a tailer, reads a log that has ended or was refused,
// not waiting out a backoff.
func (f *cursorTail) ready(c *containerTail) *instanceReader {
	rd := c.turn()
	if rd == nil || rd.hold != nil || !slices.Contains(f.wanted, c) {
		return nil
	}
	if rd.h == nil && !rd.st.finished() && rd.state != readerRefused {
		return nil
	}
	return rd
}

// walkContainers walks the ready reader of each of containers, one at a time, and
// sends what they read in line order, then walks on at once: a reader that stopped
// with more to read, and, once an instance is read to its end, its container's next. A
// batch holds one instance of a container, since line order would mix two.
func (f *cursorTail) walkContainers(ctx context.Context, containers ...*containerTail) error {
	for len(containers) > 0 {
		f.lines, f.bytes = tailBatch, tailBatchBytes
		var again []*containerTail
		for _, c := range containers {
			rd := f.ready(c)
			if rd == nil {
				continue
			}
			if rd.state == readerRefused && rd.saved == nil {
				rd.state = readerAsking
				if err := f.failed(ctx, rd, rd.failure); err != nil { // coverage:ignore a refusal is never the tail's end, so only the file failing in the next instance's walk
					return err
				}
				continue
			}
			end, err := f.walk(ctx, rd)
			if err != nil {
				return err
			}
			switch {
			case end == walkPart:
				again = append(again, c)
			case end == walkYields:
				for _, earlier := range c.stoppedBefore(rd) {
					earlier.state, earlier.failure = readerFileOnly, nil
				}
				again = append(again, c)
			case rd.h == nil && rd.fill == nil:
				rd.finish()
				f.rejudge = true
				again = append(again, c)
			}
		}
		if !f.flush(ctx) {
			return nil
		}
		containers = again
	}
	return nil
}

// walkedLine is one line a walk read and its reader.
type walkedLine struct {
	rec logline.Record
	rd  *instanceReader
}

// walkEnd is why a walk stopped.
type walkEnd int

const (
	// walkWhole is a walk that read what it could, or left a fill in flight.
	walkWhole walkEnd = iota
	// walkPart is a walk with more to read at once.
	walkPart
	// walkYields is a walk that read nothing, since its first line would go out while
	// an earlier instance is stopped: that one gives up first, so the container never
	// goes back.
	walkYields
)

// walk reads rd's row from its watermark, in line order, as far as reach allows,
// keeping the lines the grep passes for the next send and moving the watermark to
// the last line it read. At a live gap it holds the watermark and starts a fill of
// the gap, then stops: the fill's end walks the reader again. With no request left
// that serves the instance, rd leaves there instead. A reader already filling is not
// walked.
func (f *cursorTail) walk(ctx context.Context, rd *instanceReader) (walkEnd, error) {
	if rd.fill != nil {
		return walkWhole, nil
	}
	if f.lines <= 0 || f.bytes <= 0 {
		return walkPart, nil
	}
	// Read before the snapshot, so the snapshot holds every line up to it.
	committed := rd.committed()
	names := f.names
	if rd.state == readerPastGaps {
		// No backend serves it, so every gap is lost and crossed.
		names = nil
	}
	yields := !rd.looked && len(rd.c.stoppedBefore(rd)) > 0
	var gap *logstore.Gap
	reach, hole, end := rd.wm, rd.c.gap, walkWhole
	err := f.file.Read(ctx, func(r logstore.Reader) error {
		chunks, err := r.Chunks(rd.row, f.scope.Grep)
		if err != nil {
			return err
		}
		cov := logstore.CoverageOf(chunks, names, rd.tail())
		// A fill that read the gap from the watermark lets the walk cross it, lines or none.
		reach, gap = f.reach(cov, rd, committed)
		held := heldBy(chunks)
		upto, first := rd.wm, -1
		err = r.Lines(rd.row, rd.wm, reach, func(l logstore.Line) bool {
			hole, upto = joined(hole, holesBetween(cov.Gaps, committed, upto, l.Pos)), l.Pos
			if held(l.Pos) && logline.Matches(f.grep, l.Message) {
				if yields {
					end = walkYields
					return false
				}
				rec := rd.record(l)
				rec.Gap = joined(hole, rd.c.takeMissed(l.Pos))
				if !rd.looked {
					first = len(f.batch)
				}
				hole, rd.looked, rd.begun = nil, true, true
				f.batch = append(f.batch, walkedLine{rec, rd})
				f.bytes -= len(l.Message)
			}
			if f.lines--; f.lines <= 0 || f.bytes <= 0 {
				reach, end = l.Pos, walkPart
				return false
			}
			return true
		})
		if err != nil || end == walkYields {
			return err
		}
		hole = joined(hole, holesBetween(cov.Gaps, committed, upto, reach))
		if first < 0 {
			return nil
		}
		// The tail may start past a hole no page carried: past the last line a
		// page sent, or a moment past the hole. A look its bytes cut keeps what the
		// walk crossed.
		l := looker{
			r: r, row: rd.row, cov: cov, committed: committed, held: held, keep: f.keep,
			bytes: f.s.files.Retention().LookBytes,
		}
		rec := &f.batch[first].rec
		found, err := l.back(lineOf(*rec).Pos)
		rec.Gap = joined(rec.Gap, found)
		return err
	})
	if err != nil || end == walkYields {
		return end, err
	}
	if reach.Compare(rd.wm) > 0 {
		rd.wm = reach
		rd.resetClock()
		if rd.outage != nil && reach.Compare(rd.outage.from) > 0 {
			rd.recovered()
		}
		delete(f.leftOut, refusal.Stream(rd.st.lineKey()))
	}
	rd.c.gap = hole
	// The fill's chunks are held, not stamped, until the walk has read them.
	rd.releaseFill()
	switch {
	case end == walkWhole && gap == nil && rd.saved != nil:
		rd.saved = nil
		return walkPart, nil
	case end == walkPart || gap == nil:
		return end, nil
	case rd.state == readerRefused:
		// The cluster refuses what the gap needs, and the saved lines are past it.
		rd.saved = nil
		return walkPart, nil
	case rd.st.ask() == askNone:
		rd.leave()
		f.rejudge = true
		return walkPart, nil
	case rd.state != readerAsking:
		rd.giveUp()
		return walkPart, nil
	}
	f.fill(ctx, rd, *gap)
	return walkWhole, nil
}

// reach is how far from rd's watermark a walk may read: along the spans of cov,
// across every gap no fill may be offered, a lost gap or its tailer's, and, once a
// fill read it, the gap the watermark sits in; and the live gap it stops at, nil for
// none. A span past a tailer's gap that the tailer has not committed up to is a
// page's, written ahead of it, and the lines before it are the tailer's, still to
// come: the walk stops at the gap and waits for the tailer's ping. committed is what
// the tailer had written before chunks were read.
func (f *cursorTail) reach(cov logstore.Coverage, rd *instanceReader, committed *logstore.Pos) (logstore.Pos, *logstore.Gap) {
	reach := rd.wm
	for i, seg := range segmentsFrom(cov, rd.wm, logline.Newer) {
		switch {
		case seg.span != nil:
			reach = seg.span.To
		case seg.gap.Live() && !(i == 0 && rd.release != nil):
			return reach, seg.gap
		case seg.gap.Tailed && seg.gap.Before != nil && committed.Compare(seg.gap.Before.Prev()) < 0:
			return reach, nil
		}
	}
	return reach, nil
}

// errStalled is a read given up with no answer: it held up a later instance.
var errStalled = errors.New("logs: no answer in time, so its log was skipped")

// errRowGone is a gap fill whose stream row the janitor took: the stream's pod is
// gone, so the reader waits out its backoff until a reconcile drops it.
var errRowGone = errors.New("logs: the stream's row is gone from the log file")

// gapFill is a gap fill of rd in flight: the request it reads with, and its cancel.
// It is compared by identity, so the end of one its reader let go of is nothing.
type gapFill struct {
	rd     *instanceReader
	ask    ask
	cancel context.CancelFunc
	// try is whether the fill is its reader's outage's try.
	try bool
	// answered is whether the read ended, its end on its way to the tail's loop.
	answered atomic.Bool
}

// fillDone is the end of a gap fill: what it read (with whether the janitor took the
// row first), the hold on what it wrote, and its failure, fatal or the file's.
type fillDone struct {
	fill    *gapFill
	out     streamFill
	release func()
	err     error
}

// fill starts a read of the live gap g of rd's row from its watermark, as a newer
// page's fill reads it, under the reader's share of one query's limits, and the write
// of what it read. It runs on its own, so a slow read holds up no other container, and
// its end comes back on filled. What it writes is unstamped, since a tail's lines
// are in the viewer's window, and held until the walk after it has read them.
func (f *cursorTail) fill(ctx context.Context, rd *instanceReader, g logstore.Gap) {
	fl := &filler{
		file: f.file, clusters: f.s.clusters, id: f.id, ret: f.s.files.Retention(), ps: rd.pageStream(), backends: f.backends, names: f.names,
		q:      pageQuery{scope: f.scope, grep: f.grep, mode: logline.Newer, limit: MaxPageSize},
		limits: kubelet.FollowLimits(f.s.caps, len(f.active())),
	}
	wm := rd.wm
	read, cancel := context.WithCancel(ctx)
	fill := &gapFill{rd: rd, ask: rd.st.ask(), cancel: cancel}
	rd.fill = fill
	if rd.outage != nil {
		// The fill is the try: a tailer connected beside it brings the reader nothing
		// until the fill has read up to the tailer's start.
		rd.endTry()
		fill.try = true
		opened := make(chan struct{})
		fl.onOpen = sync.OnceFunc(func() { close(opened) })
		f.watchTry(ctx, rd, opened)
	}
	f.fills.Go(func() {
		defer cancel()
		d := f.readGap(read, fl, g, wm)
		d.fill = fill
		fill.answered.Store(true)
		select {
		case f.filled <- d:
		case <-ctx.Done():
			d.release()
		}
	})
}

// readGap runs fl's read of g from wm, writing what it read, held. On an error it
// releases what it held, and the release it answers is a no-op.
func (f *cursorTail) readGap(ctx context.Context, fl *filler, g logstore.Gap, wm logstore.Pos) fillDone {
	var releases []func()
	fl.save = func(ctx context.Context, fills []logstore.Fill) (logstore.Written, error) {
		w, release, err := f.file.WriteHeld(ctx, fills)
		releases = append(releases, release)
		return w, err
	}
	release := func() {
		for _, r := range releases {
			r()
		}
	}
	d := fillDone{release: func() {}}
	if _, d.err = fl.fillGap(ctx, g, wm, true); d.err != nil {
		release()
		return d
	}
	d.out, d.release = fl.out, release
	return d
}

// filledGap takes the end of a gap fill. One its reader let go of is thrown away. A
// failure fatal or of the file ends the tail. A read that came back without the last
// line sent found the instance's log rotated, so the reader gives up on it. One that
// read nothing is judged as its failure says. Otherwise the reader is walked on across
// the gap, unless it lost its tailer in the meantime, when the next attach walks it
// from its watermark. Nothing of a container that left the view reaches it, but a
// reader no source leads to that failed is spent all the same, and a refusal is kept:
// neither log is asked for again.
func (f *cursorTail) filledGap(ctx context.Context, d fillDone) error {
	rd := d.fill.rd
	if rd.fill != d.fill {
		d.release()
		return nil
	}
	rd.fill = nil
	if d.fill.try {
		rd.endTry()
	}
	if d.err != nil {
		d.release()
		return d.err
	}
	if d.out.wrote && f.s.afterFill != nil {
		f.s.afterFill()
	}
	// A log that broke off past the lines read failed as one that gave none: the
	// lines are the file's.
	failed, cause := d.out.gone || !d.out.fromKey || rd.st.unserved(d.out.err), d.out.err
	switch {
	case d.out.gone: // coverage:ignore only a sweep between filing the row and the tail holding it
		// The row went before the tail held it: its pod is gone.
		cause = errRowGone
	case failed && cause == nil:
		// The connection's retirement cut the read before its first line.
		cause = kubelet.ErrRetired
	}
	rotated := !failed && d.out.rotated && rd.st.finished()
	switch {
	case !slices.Contains(f.wanted, rd.c):
		d.release()
		if failed && kubelet.FailureKind(cause) == kubelet.FailFatal {
			return kubelet.FatalError(cause)
		}
		switch {
		case rotated || failed && !rd.asked:
			rd.giveUp()
		case failed && kubelet.FailureKind(cause) != kubelet.FailTransient:
			rd.refuse(cause)
		}
		return nil
	case failed:
		d.release()
		return f.failed(ctx, rd, cause)
	case rd.h == nil && !rd.st.finished():
		d.release()
		return nil
	case rotated:
		rd.giveUp()
	}
	rd.failure = nil
	switch {
	case rd.h == nil:
		rd.recovered()
	case d.fill.try:
		// The tailer is the try again.
		f.watchTry(ctx, rd, rd.h.Opened())
	}
	rd.release = d.release
	return f.walkContainers(ctx, rd.c)
}

// flush sends the lines walked in line order. It is false once the tail's
// context has ended.
func (f *cursorTail) flush(ctx context.Context) bool {
	slices.SortStableFunc(f.batch, func(a, b walkedLine) int { return logline.CompareLines(a.rec, b.rec) })
	for _, l := range f.batch {
		if !f.sendLine(ctx, l.rec) {
			return false
		}
		l.rd.drops = 0
	}
	f.batch = f.batch[:0]
	return true
}

// stopped is the ending of a tail whose every reader ended: the cluster's refusal when
// that is how one stopped, since tailing again would end the same way.
func (f *cursorTail) stopped() error {
	for _, c := range f.wanted {
		for _, rd := range c.readers {
			if rd.state == readerStopped && kubelet.FailureKind(rd.failure) == kubelet.FailDenied {
				return refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: "+rd.failure.Error())
			}
		}
	}
	return errStopped
}

// noteDeleted keeps the object frame deletes for each live source it is: a
// source bound to its UID, or, on the pods watch, an unbound Pod source of its
// name.
func (f *cursorTail) noteDeleted(frame cluster.ClusterCachedDataObjectCollectionWatchFrame, pods bool) {
	if frame.Type != cluster.CollectionWatchFrameDeleted || frame.Object == nil {
		return
	}
	o := frame.Object
	for i, src := range f.scope.Sources {
		switch {
		case f.gone[i]:
		case src.UID != "":
			if src.UID == o.UID {
				f.deleted[i] = o.UID
			}
		case pods && src.Kind == SourcePod && src.Namespace == o.Namespace && src.Name == o.Name:
			f.deleted[i] = o.UID
		}
	}
}

// resolve resolves the view less each source that is gone, and is false when the
// mirror is to be asked again. A resolve that finds a source newly gone is run
// again without it, since another source may read a pod of its name. Sources are
// judged though a label filter has no nodes to apply it over: whether an object
// is gone does not wait for nodes.
func (f *cursorTail) resolve(ctx context.Context) (target, bool, error) {
	for {
		live, index := f.live()
		t, err := resolve(ctx, f.s.clusters, f.id, "", live, true)
		switch {
		case errors.Is(err, ErrNoCache), errors.Is(err, ErrSyncing):
			f.askAgain()
			return target{}, false, nil
		case err != nil:
			return target{}, false, err
		case t.serverUID != f.target.serverUID:
			return target{}, false, kubelet.ErrRevoked
		}
		gone, err := f.sourcesGone(index, t)
		switch {
		case err != nil:
			return target{}, false, err
		case gone:
			continue
		}
		f.snapshot = false
		clear(f.listed)
		return t, true, nil
	}
}

// live is the view less each source that is gone, and the index in scope of each
// source it keeps.
func (f *cursorTail) live() (Scope, []int) {
	v := f.scope
	v.Sources = nil
	var index []int
	for i, src := range f.scope.Sources {
		if !f.gone[i] {
			v.Sources, index = append(v.Sources, src), append(index, i)
		}
	}
	return v, index
}

// notePods keeps the UID of each unbound Pod source's pod t holds, unless one is
// kept: t is resolved over the sources at index in scope.
func (f *cursorTail) notePods(index []int, t target) {
	for j, i := range index {
		src := f.scope.Sources[i]
		if src.Kind == SourcePod && src.UID == "" && f.podUIDs[i] == "" {
			f.podUIDs[i] = t.sourceUIDs[j]
		}
	}
}

// sourcesGone is whether t, resolved over the live sources at index in scope,
// shows a source newly gone. A Pod source's pod is gone once deleted and t does
// not hold it again by its UID, once t holds its name under another UID than the
// first, or, after a snapshot, once t no longer holds it; a source bound to a UID
// holds no other. A workload bound to a UID is gone once t lacks it after a watch
// deleted it, the pods' snapshot or its own kind's, since no object of that UID
// comes back. A view whose every source is gone ends the tail; any other follows
// its other sources.
func (f *cursorTail) sourcesGone(index []int, t target) (bool, error) {
	newly := false
	for j, i := range index {
		src := f.scope.Sources[i]
		uid, deleted := f.deleted[i]
		delete(f.deleted, i)
		var gone bool
		if src.Kind == SourcePod {
			held, first := t.sourceUIDs[j], cmp.Or(src.UID, f.podUIDs[i])
			gone = deleted && (held == "" || held != uid) ||
				first != "" && held != "" && held != first ||
				first != "" && held == "" && f.snapshot
		} else {
			gone = src.UID != "" && t.sourceUIDs[j] == "" && (deleted || f.snapshot || f.listed[mirrorKinds[src.Kind].resource])
		}
		if gone {
			f.gone[i], newly, f.unbrought = true, true, true
		}
	}
	f.notePods(index, t)
	var names, podNames []string
	for i, src := range f.scope.Sources {
		if !f.gone[i] {
			return newly, nil
		}
		name := string(src.Kind) + " " + src.Namespace + "/" + src.Name
		if slices.Contains(names, name) {
			continue
		}
		names = append(names, name)
		if src.Kind == SourcePod {
			podNames = append(podNames, src.Namespace+"/"+src.Name)
		}
	}
	switch {
	case len(names) == 1:
		return true, refusal.New(refusal.CodeFinished, names[0]+" was deleted")
	case len(podNames) == len(names):
		return true, refusal.New(refusal.CodeFinished, "pods "+strings.Join(podNames, ", ")+" were deleted")
	}
	return true, refusal.New(refusal.CodeFinished, strings.Join(names, ", ")+" were deleted")
}

// ===== The tailer =====

// tailer is one stream's following read, writing what it reads into the file through the
// file's writer. Its fields past done are guarded by the registry's mu, but err, which
// the read's end sets before done closes.
type tailer struct {
	r      *registry
	st     stream
	row    int64
	cancel context.CancelFunc
	// ready closes once the start has run, read or failed, and done once the read has
	// ended, err then saying how.
	ready chan struct{}
	done  chan struct{}
	err   error

	refs     int
	stopping bool
	grace    *time.Timer
	// start is where the read reads on from: every gap past it is the tailer's. A walk
	// reads it holding one of the file's reader connections, so it takes no lock.
	start atomic.Pointer[logstore.Pos]
	// opened closes, by open, once the read is first answered.
	opened chan struct{}
	open   func()
	// current is the file's tail the read writes into, nil until its first line.
	current atomic.Pointer[logstore.Tail]
}

// started is whether t's start has run; a tailer not started is being started.
func (t *tailer) started() bool {
	select {
	case <-t.ready:
		return true
	default:
		return false
	}
}

// committed is how far t has written into the file: the last line its tail has landed,
// or its start before that.
func (t *tailer) committed() logstore.Pos {
	p := *t.start.Load()
	if tail := t.current.Load(); tail != nil {
		if c := tail.Committed(); c != nil {
			p = logstore.MaxPos(p, *c)
		}
	}
	return p
}

// join holds t for one more tail, and keeps it past its grace. It is called with
// mu held.
func (t *tailer) join() {
	t.refs++
	if t.grace != nil {
		t.grace.Stop()
		t.grace = nil
	}
}

// tailRead is one following read and the moment its GET's first line came at, which is
// set before that line goes out.
type tailRead struct {
	read   *kubelet.Read
	oldest time.Time
}

// read opens a following read of the stream past start.
func (t *tailer) read(ctx context.Context, backend kubelet.Backend, start logstore.Pos) *tailRead {
	r := &tailRead{}
	r.read = backend.Forward(ctx, t.st.log(), kubelet.Options{
		Since:    logline.Bound{At: t.st.run().At(start), Inclusive: false},
		Follow:   true,
		OnOldest: func(ts time.Time) { r.oldest = ts },
		OnOpen:   t.open,
	})
	return r
}

// shed ends a tailer that fell behind the writer while no tail holds it: nobody
// is reading it, so it stops competing for the writer rather than reading again. An
// attach that lands first keeps it reading; one after waits on done and starts a
// tailer afresh.
func (t *tailer) shed() bool {
	t.r.mu.Lock()
	defer t.r.mu.Unlock()
	if t.refs > 0 {
		return false
	}
	t.stop()
	return true
}

// stop ends the tailer. It is called with mu held.
func (t *tailer) stop() {
	t.stopping = true
	t.cancel()
}

// run reads the stream until the read ends or the tailer stops, reading again from
// now whenever the writer falls behind while a tail holds it, and records how the
// read ended. release is the registry's hold on its stream's row, let go as it ends.
func (t *tailer) run(ctx context.Context, file *logstore.Store, backend kubelet.Backend, read *tailRead, prev *logstore.Pos, release func()) {
	defer func() {
		release()
		t.r.ended(t)
		close(t.done)
	}()
	defer t.cancel()
	for {
		behind, err := t.tail(ctx, file, read, prev)
		if !behind {
			t.err = err
			return
		}
		if t.shed() {
			return
		}
		// The lines it could not hand over are a live gap below the new start, which a
		// tail or a page that reaches them fills.
		start := logstore.Pos{TS: t.r.s.now().UnixNano(), Ord: -1}
		t.start.Store(&start)
		read, prev = t.read(ctx, backend, start), nil
	}
}

// tail takes tr's lines into the file, continuing the chunk ending at prev when it is
// set, and hands them to the writer in batches: whatever has arrived, up to
// WriteBatch lines or WriteBatchBytes. It answers whether it stopped because the
// writer could not take a batch within WriteWait, and otherwise how the read ended.
func (t *tailer) tail(ctx context.Context, file *logstore.Store, tr *tailRead, prev *logstore.Pos) (bool, error) {
	ret := t.r.s.files.Retention()
	read := tr.read
	defer drainReading(read)
	defer read.Cancel()
	var tail *logstore.Tail
	var failed <-chan struct{}
	ch := read.Lines.Chan()
	for {
		var rec kubelet.Item
		var ok bool
		select {
		case rec, ok = <-ch:
		case <-failed:
			// What the writer lost is a gap a fill reads once this tailer has ended.
			return false, t.close(tail, nil, tail.Err())
		}
		if !ok {
			return false, t.close(tail, nil, read.Err)
		}
		if tail == nil {
			// The first line has come, so the moment the read began at is known.
			var err error
			atBeginning := rotatedAway(tr.oldest, prev)
			if atBeginning {
				prev = nil
			}
			if tail, err = file.OpenTail(t.row, t.r.s.backends[0].name, prev, atBeginning); err != nil { // coverage:ignore only the file closing as the first line arrives; the close ends the read
				return false, err
			}
			t.current.Store(tail)
			failed = tail.Failed()
		}
		lines, open := gather(ch, ret, lineOf(rec.Record))
		if !open { // coverage:ignore only a read ending while gather takes what has arrived
			return false, t.close(tail, lines, read.Err)
		}
		wctx, cancel := context.WithTimeout(ctx, ret.WriteWait)
		err := tail.Write(wctx, lines)
		cancel()
		switch {
		case err == nil:
		case ctx.Err() != nil: // coverage:ignore only the tailer stopping while a batch waits on the writer
			return false, t.close(tail, nil, nil)
		case errors.Is(err, context.DeadlineExceeded):
			// Stop reading before waiting on the writer to close the chunk.
			read.Cancel()
			return true, t.close(tail, nil, nil)
		default: // coverage:ignore only a write failing between the Failed check and the send; Failed catches the rest
			return false, t.close(tail, nil, err)
		}
	}
}

// gather is first and whatever else has arrived on ch, up to WriteBatch lines or
// WriteBatchBytes, and whether ch is still open. A tail's read ends no window.
func gather(ch <-chan kubelet.Item, ret logstore.Retention, first logstore.Line) ([]logstore.Line, bool) {
	lines, bytes := []logstore.Line{first}, int64(len(first.Message))
	for len(lines) < ret.WriteBatch && bytes < ret.WriteBatchBytes {
		select {
		case rec, ok := <-ch:
			if !ok { // coverage:ignore only a read ending while gather takes what has arrived
				return lines, false
			}
			l := lineOf(rec.Record)
			lines, bytes = append(lines, l), bytes+int64(len(l.Message))
		default:
			return lines, true
		}
	}
	return lines, true
}

// lineOf is rec as the file stores it.
func lineOf(rec logline.Record) logstore.Line {
	return logstore.Line{TS: rec.Timestamp.UnixNano(), Ord: rec.Ordinal, Message: rec.Message}
}

// close closes tail with its last lines, when it was opened, and answers the read's
// failure, else the close's.
func (t *tailer) close(tail *logstore.Tail, lines []logstore.Line, readErr error) error {
	if tail == nil {
		return readErr
	}
	// The tailer's own context may have ended; its chunk still has to close.
	err := tail.Close(context.Background(), lines)
	if readErr != nil {
		return readErr
	}
	return err
}

// ===== The registry =====

// registry is one log file's tailers: one per stream, shared by every tail that
// attaches to it and kept the service's grace after the last lets go. Every tailer is
// unlabelled, since the grep runs where the lines are read. While any runs, the
// registry holds a claim on the file and one on the cluster, which the tailers read
// over. It reconciles nothing: a tailer that ends is dropped, and the next attach
// starts one afresh. A registry lives as long as the service, since a tail holds
// its registry for its own life: one per cache id ever tailed.
type registry struct {
	s       *Service
	cacheID cluster.ClusterCacheID

	mu      sync.Mutex
	tailers map[int64]*tailer
	// id and serverUID are the cluster the file was resolved against, as the last
	// attach with no tailer running found it, since a context can be repointed.
	id        cluster.ClusterID
	serverUID string

	// claimMu guards file, claim and backend, held while any tailer runs or starts and
	// nil otherwise; a start takes them outside mu, since taking them is slow.
	claimMu sync.Mutex
	file    *logstore.Store
	claim   *kubelet.Claim
	backend kubelet.Backend
}

// registryFor is the registry of the file t was resolved against, on cluster id.
func (s *Service) registryFor(id cluster.ClusterID, t target) *registry {
	s.tailsMu.Lock()
	r := s.tails[t.cacheID]
	if r == nil {
		r = &registry{s: s, cacheID: t.cacheID, tailers: map[int64]*tailer{}}
		s.tails[t.cacheID] = r
	}
	s.tailsMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.tailers) == 0 {
		r.id, r.serverUID = id, t.serverUID
	}
	return r
}

// tailOf is the start of the tailer running on the stream row of cacheID's file and
// how far it has written, both nil with none or before the tailer's start has run.
// Both are read under the one lock, so committed never runs ahead of the start it is
// read against.
func (s *Service) tailOf(cacheID cluster.ClusterCacheID, row int64) (start, committed *logstore.Pos) {
	s.tailsMu.Lock()
	r := s.tails[cacheID]
	s.tailsMu.Unlock()
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.tailers[row]
	if t == nil || t.stopping || t.start.Load() == nil {
		return nil, nil
	}
	c := t.committed()
	return t.start.Load(), &c
}

// attach joins the tailer of st, the stream row of the file, starting it when none
// runs at the later of the stream's newest line and watermark. Release the handle.
func (r *registry) attach(ctx context.Context, st stream, row int64, watermark logstore.Pos) (*handle, error) {
	for {
		r.mu.Lock()
		t := r.tailers[row]
		switch {
		case t == nil:
			t = &tailer{r: r, st: st, row: row, done: make(chan struct{}), ready: make(chan struct{}), opened: make(chan struct{}), refs: 1}
			t.open = sync.OnceFunc(func() { close(t.opened) })
			r.tailers[row] = t
			r.mu.Unlock()
			if err := r.start(ctx, t, watermark); err != nil {
				return nil, err
			}
			return &handle{t: t}, nil
		case !t.started():
			// Another attach is starting it.
			r.mu.Unlock()
			select {
			case <-t.ready: // coverage:ignore only two attaches racing to start one tailer
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case !t.stopping:
			t.join()
			r.mu.Unlock()
			return &handle{t: t}, nil
		}
		// Its chunk closes as it ends; one started now would race it.
		r.mu.Unlock()
		select {
		case <-t.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// start runs t, in tailers and not yet ready, from the later of its stream's newest
// line and watermark, over the registry's claims, taken when none runs. It runs with
// mu released: t's place in tailers keeps the claims held meanwhile, and the other
// attaches wait on ready. A start that fails drops t, and gives the claims back when
// no tailer is left.
func (r *registry) start(ctx context.Context, t *tailer, watermark logstore.Pos) error {
	defer close(t.ready)
	err := r.run(ctx, t, watermark)
	if err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.tailers, t.row)
		if len(r.tailers) == 0 {
			r.letGo()
		}
	}
	return err
}

// run takes the claims and starts t's read from the later of its stream's newest
// line and watermark.
func (r *registry) run(ctx context.Context, t *tailer, watermark logstore.Pos) error {
	if err := r.hold(ctx); err != nil {
		return err
	}
	chunks, err := r.file.Chunks(context.Background(), t.row, "")
	if err != nil {
		return err
	}
	start, prev := watermark, (*logstore.Pos)(nil)
	if newest := newestOf(chunks); newest != nil && newest.Compare(watermark) >= 0 {
		start, prev = *newest, newest
	}
	// A tailer in its grace has no tail to end it, so the file closing does.
	fileCtx, err := r.file.Context()
	if err != nil { // coverage:ignore only the file closing between the tailer's read of its chunks and this
		return err
	}
	ctx, t.cancel = context.WithCancel(fileCtx)
	t.start.Store(&start)
	file, backend := r.file, r.backend
	release := file.Hold(t.row)
	first := t.read(ctx, backend, start)
	go t.run(ctx, file, backend, first, prev, release)
	return nil
}

// hold takes the claims the tailers run over, unless they are held.
func (r *registry) hold(ctx context.Context) error {
	r.claimMu.Lock()
	defer r.claimMu.Unlock()
	if r.file != nil {
		return nil
	}
	file, err := r.s.files.OpenOrCreate(int64(r.cacheID))
	if err != nil {
		return err
	}
	c, err := kubelet.Open(ctx, r.s.clusters, r.id, r.serverUID, r.s.retry)
	if err != nil {
		file.Close()
		return err
	}
	c.AnswerWait = r.s.answerWait
	r.file, r.claim, r.backend = file, c, r.s.backends[0].build(c.Get)
	return nil
}

// letGo gives back the claims once no tailer runs. It is called with mu held.
func (r *registry) letGo() {
	r.claimMu.Lock()
	defer r.claimMu.Unlock()
	if r.file == nil {
		return
	}
	r.claim.Close()
	_ = r.file.Close() // the claim's file closing is no failure of anything still running
	r.file, r.claim, r.backend = nil, nil, nil
}

// release lets go of one hold on t, which stops once its grace has passed with none.
func (r *registry) release(t *tailer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t.refs--
	if t.refs > 0 || t.stopping {
		return
	}
	if r.s.grace <= 0 {
		t.stop()
		return
	}
	t.grace = time.AfterFunc(r.s.grace, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if t.refs == 0 && !t.stopping {
			t.stop()
		}
	})
}

// ended drops t, which has ended, and lets go of the claims once no tailer runs.
func (r *registry) ended(t *tailer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Ended in its grace, the timer would fire on a tailer the registry has dropped.
	if t.grace != nil {
		t.grace.Stop()
		t.grace = nil
	}
	if r.tailers[t.row] == t {
		delete(r.tailers, t.row)
	}
	if len(r.tailers) == 0 {
		r.letGo()
	}
}

// handle is one tail's hold on a tailer.
type handle struct {
	t    *tailer
	once sync.Once
}

// Done closes once the tailer has ended, its last lines in the file; Err is then
// how its read ended.
func (h *handle) Done() <-chan struct{} { return h.t.done }
func (h *handle) Err() error            { return h.t.err }

// Opened closes once the tailer's read is answered.
func (h *handle) Opened() <-chan struct{} { return h.t.opened }

// Start is where the tailer reads on from now: every gap of its stream past it is
// the tailer's.
func (h *handle) Start() logstore.Pos { return *h.t.start.Load() }

// Committed is how far the tailer has written into the file: the last line its tail
// has landed, or its start before that. It holds once the tailer has ended.
func (h *handle) Committed() logstore.Pos { return h.t.committed() }

// Release lets go of the hold; a second call does nothing.
func (h *handle) Release() { h.once.Do(func() { h.t.r.release(h.t) }) }
