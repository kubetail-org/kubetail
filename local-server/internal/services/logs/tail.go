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
	"iter"
	"maps"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// TailFromCursor streams req's lines on cluster id as they are written, from req's
// start. It first catches up: each instance's lines up to its edge, the newest finished
// line its log held when the tail opened, sent in time order as pages. It then sends
// each line past its instance's edge as it is saved: in log order within an instance,
// and in no order between two. A line is sent once. A failing instance is tried, then
// excluded, and the tail goes on. An ending the user can read is an Ended frame; a
// cancel ends it with no frame and no error.
func (s *Service) TailFromCursor(ctx context.Context, id cluster.ClusterID, req TailRequest) (resp TailResponse, err error) {
	// The stream reads the end of the caller's ctx as no failure. The tail's own ends
	// with the service's close too, which is one.
	caller := ctx
	ctx, leave, err := s.admit(ctx)
	if err != nil {
		return TailResponse{}, err
	}
	// A tail that opens hands on what it holds. Keyed on handing over, not on err, so
	// a panic gives back too.
	var tl *tail
	handed := false
	defer func() {
		if handed {
			return
		}
		if tl != nil {
			tl.close()
		}
		leave()
	}()

	req, c, grep, err := tailStartCursor(req, s.set.now())
	if err != nil {
		return TailResponse{}, err
	}
	resolved, err := resolveScope(ctx, s.clusters, id, "", c.scope, true)
	if err != nil {
		return TailResponse{}, err
	}
	if resolved.noNodes != nil {
		return TailResponse{}, resolved.noNodes
	}
	reg, err := s.registry(id, resolved.cacheID, resolved.serverUID)
	if err != nil {
		return TailResponse{}, err
	}
	claim, err := kubelet.Open(ctx, s.clusters, id, resolved.serverUID, s.set.retry)
	if err != nil {
		return TailResponse{}, err
	}
	tl = newTail(s, id, claim, reg, c, grep, req)
	if err := tl.open(ctx, resolved); err != nil {
		// A probe that met another server refuses the open, even when the open
		// itself failed with something else, such as a cancel.
		return TailResponse{}, cmp.Or(claim.Move.Err(), err)
	}
	frames := cluster.NewStream(caller, func(_ context.Context, out chan<- TailFrame) error {
		err := sendEnded(ctx, out, tl.runWhileOpen(ctx, out))
		if err != nil && ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	})
	handed = true
	// The tail leaves once its stream has recorded its ending and closed its frames,
	// so Close returns with no stream still ending.
	go func() {
		<-frames.Done()
		leave()
	}()
	return TailResponse{Request: tl.req, ResolvedAt: c.window.resolvedAt, Frames: frames}, nil
}

// runWhileOpen runs the tail for as long as its log file is open. The file's close, as
// a cache's clear or removal or the service's close makes it, ends every wait of the
// tail, whatever it was doing, and the tail ends with the close's cause (ending). It
// gives back what the tail holds before it answers, so a caller slow to take the tail's
// ending holds no claim and no watch meanwhile.
func (t *tail) runWhileOpen(ctx context.Context, out chan<- TailFrame) error {
	defer t.close()
	open, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(t.reg.Context(), cancel)
	defer stop()
	return t.endingAtClose(ctx, t.run(open, out))
}

// tailStartCursor is req as it runs, its cap filled, its Since the window's and its
// scope the cursor's on a start from one; its start as one page cursor (tailCursor),
// with Seen merged into its positions and req's Excluded into its exclusions; and its
// scope's grep.
//
// It refuses what a page's request would, and a start that does not go together: Seen
// with no start is conflicting-parameters, since a tail from now has no line to read
// past.
func tailStartCursor(req TailRequest, now time.Time) (TailRequest, pageCursor, *regexp.Regexp, error) {
	switch {
	case req.Cursor != nil && req.Since != nil:
		return TailRequest{}, pageCursor{}, nil, refusal.New(refusal.CodeConflictingParameters, "a tail starts from since or from a page cursor, not both")
	case req.Cursor != nil && !req.Scope.isZero():
		return TailRequest{}, pageCursor{}, nil, refusal.New(refusal.CodeConflictingParameters, "a page cursor holds its scope, so a tail from one sends none")
	case req.Cursor == nil && req.Since == nil && len(req.Seen) > 0:
		return TailRequest{}, pageCursor{}, nil, refusal.New(refusal.CodeConflictingParameters, "seen goes beside since or a page cursor")
	case req.MaxMessageBytes < 0:
		return TailRequest{}, pageCursor{}, nil, refusal.New(refusal.CodeBadPage, "a byte cap is not negative")
	}
	if req.MaxMessageBytes == 0 || req.MaxMessageBytes > MaxMessageBytesCap {
		req.MaxMessageBytes = MaxMessageBytesCap
	}
	c, err := tailCursor(req, now)
	if err != nil {
		return TailRequest{}, pageCursor{}, nil, err
	}
	seen, err := decodeSeen(req.Seen)
	if err != nil {
		return TailRequest{}, pageCursor{}, nil, err
	}
	excluded, err := decodeExclusions(req.Excluded)
	if err != nil {
		return TailRequest{}, pageCursor{}, nil, err
	}
	// No window holds a tail's Seen: an entry older than the start still positions its
	// instance (G43). One of an instance the view does not read starts no reader.
	c.positions = mergeSeen(c.positions, seen, c.dir, nil)
	c.excluded = mergeExclusions(c.excluded, excluded)
	grep, err := logline.CompileGrep(c.scope.Grep)
	if err != nil {
		return TailRequest{}, pageCursor{}, nil, err
	}
	req.Scope = c.scope
	if req.Since != nil {
		// As the window runs it: a Since no line can be stamped at is brought inside.
		req.Since = c.window.Since
	}
	return req, c, grep, nil
}

// errTailFromPrev refuses a tail from a Prev cursor: a tail reads newer alone.
var errTailFromPrev = refusal.New(refusal.CodeCursorInvalid, "a tail starts from a page's next or follow, not its prev")

// tailCursor is req's start as one page cursor, before Seen: a first page's from Since,
// or from now, or req's Cursor, a page's Next or Follow, with its Until and its padding
// dropped, since a tail does not stop. What the padding counted goes with it, so Seen
// goes beside a cursor whose After is a count (G36). An instance with no position
// starts at the window's Since (G39).
func tailCursor(req TailRequest, now time.Time) (pageCursor, error) {
	if req.Cursor == nil {
		since := req.Since
		if since == nil {
			// The moment resolveWindow reads as the page's clock.
			since = new(now.UTC().Round(0))
		}
		return firstCursor(FetchRequest{Scope: req.Scope, Since: since, PageFrom: PageFromFirst}, now)
	}
	c, err := decodeCursor(*req.Cursor)
	if err != nil {
		return pageCursor{}, err
	}
	if c.dir == logline.Older {
		return pageCursor{}, errTailFromPrev
	}
	c.window.Until, c.window.Before, c.window.After = nil, Padding{}, Padding{}
	c.passedBefore, c.passedAfter, c.padEdge = 0, 0, nil
	c.start = c.window.edgeBehind(c.dir)
	return c, nil
}

// tail is one tail's loop and what it holds. The loop takes one thing at a time, a
// commit's ping, a demand's answer, a mirror frame or a timer, and shares no state with
// another goroutine but what its demands' limits read (demandLimits).
type tail struct {
	s       *Service
	id      cluster.ClusterID
	claim   *kubelet.Claim
	backend kubelet.Backend
	reg     *logsync.Registry
	start   pageCursor
	grep    *regexp.Regexp
	req     TailRequest
	view    *view
	// serverUID is the server every resolve of the view reads.
	serverUID string
	// resolve resolves the view's scope on serverUID, as the mirror stands (reconcile).
	resolve func(context.Context) (resolvedScope, error)
	// outlooks is what can still come from each source of the view, and deleted whether
	// its object is deleted, by its index in the start's scope, as of the last resolve
	// (noteSources). told is each source whose deletion a notice has named
	// (sendDeleted).
	outlooks      []outlook
	deleted, told []bool
	// unread is the hole the start cursor owes each instance the tail has had no
	// reader of. A reader takes its instance's (newReader); end names the rest.
	unread map[InstanceKey]logline.Gap
	// byKey is each reader of the tail, by the instance it reads.
	byKey map[InstanceKey]*tailReader
	// excluded is the exclusions the probes made, and once the tail has caught up,
	// the start cursor's and catching up's too. A live exclusion is its reader's
	// (tailReader.exclusion).
	excluded []Exclusion
	// batch is the most lines a reader sends in one turn, and batchBytes the most bytes
	// of the file its turn reads, kept or not, so a stream with a long backlog holds
	// up no other, whatever its grep.
	batch      int
	batchBytes int64
	// refused is the refusal the tail ends with, once a reconcile has answered one (end).
	refused error
	// fatal is a fatal failure the loop met where it could not end the tail at once,
	// which ends the tail at its next step, or as it ends (end): a follow's the tail
	// gave back before the loop heard of it (release).
	fatal error
	// demands is the demands sent whose answer the loop has yet to take, and joins the
	// joiners' asks for a follow whose answer it has yet to take (readLive).
	demands, joins int
	// retry is the wait to resolve the view again after a resolve the mirror could not
	// answer (retryResolve), nil once the view resolves. While it is set, no reader takes
	// a turn.
	retry <-chan time.Time
	// ready is the live readers with a walk to make, in the order of their turns.
	ready []*tailReader
	// answers carries each demand's answer back to the loop, and woke each reader with
	// a reason to walk again. follows carries the follow each joiner asked for. moved
	// holds one ping for every mirror frame that can move the view since the loop last
	// took it. changed carries each reader whose follow's state changed, and settles
	// each excluded reader whose reads have settled (settle).
	answers chan demandAnswer
	follows chan followAnswer
	moved   chan struct{}
	woke    chan *tailReader
	changed chan *tailReader
	settles chan *tailReader
	// running is the goroutines the loop started: its demands, its joiners' asks for
	// their follows and the pings of its readers' rows and follows.
	running sync.WaitGroup
	// sharing is the instances the live part still reads, whose demands share one
	// query's bytes. A demand's limits read it on the demand's goroutine.
	sharing atomic.Int64
	// releaseHandle gives back a handle the tail took: Handle.Release, which a test
	// wraps to see each handle given back.
	releaseHandle func(*logsync.Handle)
}

// newTail is the tail of req from start, over claim, which it owes back, and reg, the
// log file's registry.
func newTail(s *Service, id cluster.ClusterID, claim *kubelet.Claim, reg *logsync.Registry, start pageCursor, grep *regexp.Regexp, req TailRequest) *tail {
	// noteSources binds the view's pod sources in place, which the request does not see.
	start.scope.Sources = slices.Clone(start.scope.Sources)
	unread := map[InstanceKey]logline.Gap{}
	for key, p := range start.positions {
		if p.hole != nil {
			unread[key] = *p.hole
		}
	}
	t := &tail{
		s:          s,
		id:         id,
		claim:      claim,
		backend:    kubelet.New(claim.Get),
		reg:        reg,
		start:      start,
		grep:       grep,
		req:        req,
		outlooks:   make([]outlook, len(start.scope.Sources)),
		deleted:    make([]bool, len(start.scope.Sources)),
		told:       make([]bool, len(start.scope.Sources)),
		unread:     unread,
		byKey:      map[InstanceKey]*tailReader{},
		batch:      liveBatch,
		batchBytes: liveBatchBytes,
		answers:    make(chan demandAnswer),
		follows:    make(chan followAnswer),
		moved:      make(chan struct{}, 1),
		woke:       make(chan *tailReader),
		changed:    make(chan *tailReader),
		settles:    make(chan *tailReader),

		releaseHandle: (*logsync.Handle).Release,
	}
	t.resolve = func(ctx context.Context) (resolvedScope, error) {
		resolved, err := resolveWith(ctx, t.s.clusters, t.id, t.serverUID, t.start.scope, true, t.podsHeld())
		t.claim.Move.Note(err)
		return resolved, err
	}
	return t
}

// open readies the tail over resolved, its view, which TailFromCursor has checked: it
// opens the mirror's watches, notes its sources (noteSources), then files each
// instance's row, takes its syncer and probes its edge. An instance the tail does not
// read (add) is done, and its edge is not probed. A failed probe is a failed read
// (probe). What open took, close gives back, though open fails.
func (t *tail) open(ctx context.Context, resolved resolvedScope) error {
	t.serverUID = resolved.serverUID
	if err := t.watch(ctx, resolved.cacheID); err != nil {
		return err
	}
	t.noteSources(resolved)
	ids, err := t.fileRows(ctx, resolved.streams)
	if err != nil {
		return err
	}
	for i, st := range resolved.streams {
		tr := t.newReader(st, ids[i])
		t.add(tr, resolved.streams)
		if tr.done() {
			continue
		}
		if err := t.take(tr); err != nil {
			return err
		}
		if t.fromNow() {
			// Read before the probe, so a line saved after it is live.
			if tr.saved, err = t.newestSaved(ctx, tr); err != nil {
				return err
			}
		}
		if err := t.probe(ctx, tr); err != nil {
			return err
		}
	}
	return nil
}

// past is whether the tail is past st, an instance of streams, its view: a previous
// one that finished before its start, or before the place its start's pages passed of
// a later instance. Such an instance has nothing for the tail to read, whatever else
// is known of it.
func (t *tail) past(st stream, streams []stream) bool {
	// A Seen line of a later instance proves nothing of an earlier one: a tail sends a
	// later instance's lines while an earlier one's are still to come (G37).
	if len(t.req.Seen) > 0 {
		streams = nil
	}
	return t.start.pastNewer(st, t.start.startOf(st).at, streams)
}

// demandLimits is the limits of one demand of tr. The tail demands for as long as it
// runs, and limits for a handle's life would be spent after its first demands. So a
// catch-up page's demands of one instance spend one set (tailReader.pageLimits), and
// each live demand has its own, a share of a query among the instances still read.
func (t *tail) demandLimits(tr *tailReader) *kubelet.Limits {
	if l := tr.pageLimits.Load(); l != nil {
		return l
	}
	return kubelet.FollowLimits(t.s.set.quota, int(t.sharing.Load()))
}

// fileRows files the row of each of streams, writing only what moved, and answers the
// rows' ids in their order.
func (t *tail) fileRows(ctx context.Context, streams []stream) ([]int64, error) {
	rows := make([]logstore.Stream, len(streams))
	for i, st := range streams {
		rows[i] = st.fileRow()
	}
	return t.reg.PutStreams(ctx, rows)
}

// newReader is a reader of st's instance, filed at row, going newer. The hole the
// start cursor owes the instance is the reader's from here (startOf), whether it reads
// or not (add).
func (t *tail) newReader(st stream, row int64) *tailReader {
	delete(t.unread, keyOf(st))
	return &tailReader{r: &reader{file: t.reg.File(), st: st, row: row, dir: logline.Newer, keep: t.keep, lookBytes: t.s.set.lookBytes}}
}

// take takes tr's handle on its instance's syncer, whose demands read under the
// tail's limits (demandLimits).
func (t *tail) take(tr *tailReader) error {
	h, err := t.reg.Handle(tr.r.row, tr.r.st.syncerInstance(), logsync.Caller{Backend: t.backend, DemandLimits: func() *kubelet.Limits { return t.demandLimits(tr) }, Tries: t.s.set.pageTries, Move: &t.claim.Move})
	if err != nil { // coverage:ignore the registry closes between the rows and the handles only in a race
		return err
	}
	tr.syncer, tr.r.syncer = h, h
	if t.s.covering != nil {
		tr.r.syncer = t.s.covering(tr.r.row, h)
	}
	return nil
}

// fromNow is whether the tail starts from now: from no cursor and no Since.
func (t *tail) fromNow() bool {
	return t.req.Cursor == nil && t.req.Since == nil
}

// newestSaved is past the newest line the file holds of tr's instance, or the log's
// beginning where it holds none.
func (t *tail) newestSaved(ctx context.Context, tr *tailReader) (readerStart, error) {
	start := readerStart{at: logstore.Oldest}
	err := tr.r.file.Read(ctx, func(rd logstore.Reader) error {
		return rd.Lines(tr.r.row, logstore.Newest, logstore.Oldest, func(l logstore.Line) bool {
			start = readerStart{at: l.Pos, from: new(logsync.PassedLineOf(l))}
			return false
		})
	})
	return start, err
}

// keep is a tail's test of a line, in its padding too: the grep alone.
func (t *tail) keep(_ int64, message string) bool {
	return logline.Matches(t.grep, message)
}

// run is the tail's loop. It catches up, starts the follows, then goes live until the
// tail ends. It names first each previous log its probes found the cluster no longer
// serves (nameProbed), and each workload already deleted (sendDeleted). A view that can
// give nothing more once the tail has caught up, its every source already gone or its
// every instance excluded, ends there (end), and so does one whose follow a refusal
// meets, as a revoked claim (end). A caller that stops taking frames delays only its
// own tail: its readers stop walking and nothing else waits for them.
func (t *tail) run(ctx context.Context, out chan<- TailFrame) error {
	// Before any line: an ending below sends lines too (drain).
	if err := t.nameProbed(ctx, out); err != nil {
		return err
	}
	if err := t.sendDeleted(ctx, out); err != nil {
		return err
	}
	if err := t.end(ctx, out, t.catchUp(ctx, out)); err != nil {
		return err
	}
	if err := t.startFollows(ctx); err != nil {
		return t.end(ctx, out, err)
	}
	return t.live(ctx, out)
}

// startFollows holds each reading instance's follow open from its edge
// (logsync.Handle.Follow), or from its log's beginning with none, once catching up has
// stood its reader there: the follow saves the lines past the edge, which the live part
// sends. A follow another tail holds is joined. A previous log the cluster no longer
// serves has none.
func (t *tail) startFollows(ctx context.Context) error {
	for tr := range t.readers() {
		if tr.state != readerReading || tr.r.unserved != nil {
			continue
		}
		f, err := tr.syncer.Follow(ctx, tr.edge)
		if err != nil {
			return err
		}
		tr.following = f
	}
	return nil
}

// readers is every reader of the tail, in no order.
func (t *tail) readers() iter.Seq[*tailReader] {
	return maps.Values(t.byKey)
}

// sortedReaders is every reader of the tail by its instance's key. A step that sends
// for several readers, or ends the tail by one of them, walks them so: what the tail
// sends and how it ends are then the same on every run.
func (t *tail) sortedReaders() []*tailReader {
	return slices.SortedFunc(t.readers(), func(a, b *tailReader) int {
		return compareInstances(keyOf(a.r.st), keyOf(b.r.st))
	})
}

// probe finds tr's edge (logsync.Handle.ProbeEdge) over the tail's claim, and leaves
// it nil for an empty log. A probe that failed after its tries is a failed read
// (failureOf). A fatal failure, ctx's end or the registry's is the error. A previous
// log the cluster no longer serves is no failure (markUnserved). Neither is a pod the
// cluster says is gone, or an instance the mirror shows no more: its reader reads on
// with no edge, as an empty log's does, and the view's next resolve sends what the
// file holds of it.
// Nor is a status that does not answer for the instance, as the node's that a
// container waits to start: its reader has no edge either, so the live part reads it
// from the tail's start. Any other failure excludes the instance.
func (t *tail) probe(ctx context.Context, tr *tailReader) error {
	e, ok, err := tr.syncer.ProbeEdge(ctx, t.claim.Get)
	if err == nil {
		if ok {
			tr.edge = &e
		}
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if t.reg.Cause() != nil {
		// A cleared cache or a closing service cut the probe: the instance's log is
		// not at fault, so it is not excluded.
		return err
	}
	switch failureOf(err) {
	case failureFatal:
		return kubelet.FatalError(err)
	case failureUnserved:
		return t.markUnserved(ctx, tr, err)
	case failureExcludes, failureRetryable:
		st := tr.r.st
		excluded := readExclusion(st, err)
		t.excluded = mergeExclusions(t.excluded, []Exclusion{excluded})
		tr.exclude(excluded, t.start.startOf(st).hole)
	}
	return nil
}

// markUnserved takes cause, a probe's answer that the cluster no longer serves tr's
// previous log: a retry would not bring it back, and the file's lines are all there is
// of it (G22). The edge is the newest line the file holds of it, nil with none, so
// catching up sends them.
func (t *tail) markUnserved(ctx context.Context, tr *tailReader, cause error) error {
	tr.r.unserved = &unservedLog{at: logstore.Oldest, cause: cause}
	return t.reg.File().Read(ctx, func(rd logstore.Reader) error {
		return rd.Lines(tr.r.row, logstore.Newest, logstore.Oldest, func(l logstore.Line) bool {
			tr.edge, tr.r.unserved.at = &logsync.Edge{At: l.Pos, Message: l.Message}, l.Pos
			return false
		})
	})
}

// sendHole sends the hole tr passed that no line of it will carry, as a
// stream-skipped notice.
func (t *tail) sendHole(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	h := tr.r.hole
	if h == nil {
		return nil
	}
	tr.r.hole = nil
	notice := holeNotice(tr.r.st.lineKey(), *h)
	return sendTailFrame(ctx, out, TailFrame{Notice: &notice})
}

// nameProbed names each previous log the tail's probes found the cluster no longer
// serves, in G11's order of instances.
func (t *tail) nameProbed(ctx context.Context, out chan<- TailFrame) error {
	byStream := func(a, b *tailReader) int { return compareStreams(a.r.st, b.r.st) }
	for _, tr := range slices.SortedFunc(t.readers(), byStream) {
		if err := t.nameUnserved(ctx, out, tr); err != nil {
			return err
		}
	}
	return nil
}

// nameUnserved names tr's previous log, which the cluster no longer serves, in a
// stream-skipped notice, once. The tail names it as soon as it finds out, so no way a
// reader ends can leave it unnamed; what the file holds of the log is still sent (G22).
func (t *tail) nameUnserved(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	if tr.r.unserved == nil || tr.named {
		return nil
	}
	tr.named = true
	notice := unservedNotice(tr.r.st, tr.r.unserved)
	return sendTailFrame(ctx, out, TailFrame{Notice: &notice})
}

// sendRecords sends records, each message capped as a page's.
func (t *tail) sendRecords(ctx context.Context, out chan<- TailFrame, records []logline.Record) error {
	for _, rec := range records {
		rec = capMessage(rec, t.req.MaxMessageBytes, t.req.ForModel)
		if err := sendTailFrame(ctx, out, TailFrame{Record: &rec}); err != nil {
			return err
		}
	}
	return nil
}

// liveBatch and liveBatchBytes are a tail's batch (tail.batch, tail.batchBytes).
const (
	liveBatch      = DefaultPageSize
	liveBatchBytes = 1 << 20
)

// sendTailFrame sends f, or answers ctx's error where ctx ends first.
func sendTailFrame(ctx context.Context, out chan<- TailFrame, f TailFrame) error {
	select {
	case out <- f:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// release gives back a reader's follow, then its handle, either nil, on a goroutine
// of the tail's: a follow's last release waits for its close, and for any start of
// the instance's follow, which can wait behind another caller's demand. It is the one
// way the loop gives a follow back; close and a joiner's goroutine, outside the loop,
// use releaseNow. It keeps the follow's fatal failure for the tail first (tail.fatal):
// a reader's last turn, or one that left before its follow was taken, can beat the
// follow's change to the loop. A refusal that ended the follow of a reader that left
// is its instance's exclusion (excludeLeft).
func (t *tail) release(following *logsync.Following, syncer *logsync.Handle) {
	t.keepFatal(followFailure(following))
	if following != nil || syncer != nil {
		t.running.Go(func() { t.releaseNow(following, syncer) })
	}
}

// releaseNow is release on the caller's goroutine. It notes another server the follow
// ended on: a joiner's follow the loop never took has no other reader.
func (t *tail) releaseNow(following *logsync.Following, syncer *logsync.Handle) {
	t.claim.Move.Note(followFailure(following))
	if following != nil {
		following.Release()
	}
	if syncer != nil {
		t.releaseHandle(syncer)
	}
}

// close releases what the tail holds: its follows, its syncers, its watches and the
// claim.
func (t *tail) close() {
	for tr := range t.readers() {
		t.releaseNow(tr.following, tr.syncer)
	}
	if t.view != nil {
		t.view.stop()
	}
	t.claim.Close()
}
