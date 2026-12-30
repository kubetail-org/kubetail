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
	"errors"
	"iter"
	"maps"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amorey/gobus/conflate"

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
// each line past its instance's edge as it is saved, each container's in log order and
// its instances in restart order. A line is sent once. A failing instance is tried,
// then excluded, and the tail goes on. An ending the user can read is an Ended frame;
// a cancel ends it with no frame and no error.
func (s *Service) TailFromCursor(ctx context.Context, id cluster.ClusterID, req TailRequest) (resp TailResponse, err error) {
	// Deferred before the recover, so it runs after it and sees an unbuilt panic's
	// error: a tail that does not open gives back what it holds.
	var tl *tail
	defer func() {
		if err != nil && tl != nil {
			tl.close()
		}
	}()
	defer recoverUnbuilt(&err)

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
		return TailResponse{}, err
	}
	frames := cluster.NewStream(ctx, func(ctx context.Context, out chan<- TailFrame) (err error) {
		defer recoverUnbuilt(&err)
		return endWith(ctx, out, tl.runWhileOpen(ctx, out))
	})
	return TailResponse{Request: tl.req, ResolvedAt: c.window.resolvedAt, Frames: frames}, nil
}

// endWith ends a tail whose loop ended with err. A refusal is the Ended frame the
// user reads, and no error of the tail's. So is a cluster that answers as another
// server than the tail's, wherever the tail met it: revoked. Any other err is the
// tail's.
func endWith(ctx context.Context, out chan<- TailFrame, err error) error {
	if errors.Is(err, cluster.ErrIdentityMismatch) {
		err = errIdentityMoved
	}
	r, ok := refusal.As(err)
	if !ok {
		return err
	}
	return sendTailFrame(ctx, out, TailFrame{Ended: &r})
}

// runWhileOpen runs the tail for as long as its log file is open. The file's close, as a
// cache's clear or removal or the service's close makes it, ends every wait of the
// tail, whatever it was doing, and the tail ends with the close's cause (ending). It
// gives back what the tail holds before it answers, so a caller slow to take the
// tail's ending holds no claim and no watch meanwhile.
func (t *tail) runWhileOpen(ctx context.Context, out chan<- TailFrame) error {
	defer t.close()
	open, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(t.reg.Context(), cancel)
	defer stop()
	return t.ending(ctx, t.run(open, out))
}

// ending is err, how the tail's loop ended under ctx, or the cause of its log file's
// close once the file has closed: the loop then met the close as whichever error came
// first. An ending the tail had reached before the close stands: a refusal, one whose
// drain the close cut short too (tail.refused), and a cluster that answers as another
// server, which the caller must not resume on. So does the tail's own cancel.
func (t *tail) ending(ctx context.Context, err error) error {
	file := t.reg.Context()
	if ctx.Err() != nil || file.Err() == nil || errors.Is(err, cluster.ErrIdentityMismatch) {
		return err
	}
	if _, ok := refusal.As(err); ok {
		return err
	}
	if t.refused != nil {
		return t.refused
	}
	return context.Cause(file)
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
	// outlooks is what can still come from each source of the view, and deleted whether
	// its object is deleted, by its index in the start's scope, and deletedPods each
	// pod read whose deletion the mirror records, as of the last resolve (noteSources).
	// told is each source whose deletion a notice has named (sendDeleted).
	outlooks      []outlook
	deleted, told []bool
	deletedPods   map[string]bool
	// unread is the hole the start cursor owes each instance the tail has had no
	// reader of. A reader takes its instance's (newReader); end names the rest.
	unread map[InstanceKey]logline.Gap
	// containers are each container's readers, in restart order.
	containers map[podContainer]*instances
	// outages are the clocks of the instances whose follow fails.
	outages map[InstanceKey]*outage
	// excluded is the exclusions the probes made, and once the tail has caught up,
	// every exclusion in effect: the start cursor's and catching up's too.
	excluded []Exclusion
	// batch is the most lines a reader sends in one turn, and batchBytes the most bytes
	// of the file its turn reads, kept or not, so a stream with a long backlog holds
	// up no other, whatever its grep.
	batch      int
	batchBytes int64
	// heldWait is how often the live part wakes the readers that hold others up
	// (wakeTurns).
	heldWait time.Duration
	// refused is the refusal the tail ends with, once a reconcile has answered one (end).
	refused error
	// fatal is the fatal failure of a follow the tail gave back before the loop heard
	// of it (release), which ends the tail at its next step (end).
	fatal error
	// retry is the wait to resolve the view again after a resolve the mirror could not
	// answer (retryResolve), nil once the view resolves. While it is set, no reader takes
	// a turn.
	retry <-chan time.Time
	// ready is the live readers with a walk to make, in the order of their turns.
	ready []*tailReader
	// answers carries each demand's answer back to the loop, and woke each reader with
	// a reason to walk again. follows carries the follow each joiner asked for. moved
	// holds one ping for every mirror frame that can move the view since the loop last
	// took it. changed carries each reader whose follow's state changed.
	answers chan demandAnswer
	follows chan followAnswer
	moved   chan struct{}
	woke    chan *tailReader
	changed chan *tailReader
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

// demandAnswer is how one demand of a tail's reader ended.
type demandAnswer struct {
	reader *tailReader
	// demand is the demand answered, which the reader no longer waits on once it has
	// left the view.
	demand  *logsync.Demand
	outcome logsync.Outcome
	err     error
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
	return &tail{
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
		containers: map[podContainer]*instances{},
		outages:    map[InstanceKey]*outage{},
		batch:      liveBatch,
		batchBytes: liveBatchBytes,
		heldWait:   liveHeldWait,
		answers:    make(chan demandAnswer),
		follows:    make(chan followAnswer),
		moved:      make(chan struct{}, 1),
		woke:       make(chan *tailReader),
		changed:    make(chan *tailReader),

		releaseHandle: (*logsync.Handle).Release,
	}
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
	h, err := t.reg.Handle(tr.r.row, tr.r.st.syncerInstance(), logsync.Caller{Backend: t.backend, DemandLimits: func() *kubelet.Limits { return t.demandLimits(tr) }, Tries: t.s.set.pageTries})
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

// startFollows holds each reading instance's startFollows open from its edge
// (logsync.Handle.Follow), or from its log's beginning with none, once catching up has
// stood its reader there: the startFollows saves the lines past the edge, which the live part
// sends. A startFollows another tail holds is joined. A previous log the cluster no longer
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

// catchUp sends each instance's lines up to its edge, in time order, as pages of the
// tail's start cursor, and then stands each reader at its edge for the live part
// (standAtEdge). It names first each instance the tail's probes excluded. It ends
// once every instance has reached its edge or its log's end, or is excluded: a short
// page proves nothing. An instance with no edge, an empty log, has nothing to catch
// up on, and neither has a tail from now: its readers stand at their edges, which
// are in their nodes' own time, so a node's clock behind the desktop's holds back no
// line, and with no edge past the newest line the file held of the instance. A page
// that fails leaves each reader at its place in the pages sent (stand), so a tail
// that a refusal ends sends what the file holds past them (G42). It stamps nothing.
//
// An instance whose follow, another tail's, goes quiet short of its edge is waited for
// no longer than the edge wait: its reader then stands where the follow does, and the
// live part sends what the follow saves later (tailReader.short).
func (t *tail) catchUp(ctx context.Context, out chan<- TailFrame) error {
	for _, e := range t.excluded {
		if !send(ctx, out, TailFrame{Notice: new(excludedNotice(e))}) {
			return ctx.Err()
		}
	}
	c := t.start
	c.excluded = mergeExclusions(c.excluded, t.excluded)
	fromNow := t.fromNow()
	var streams []stream
	var behind []*tailReader
	for tr := range t.readers() {
		streams = append(streams, tr.r.st)
		if tr.edge != nil && tr.state == readerReading && !c.excludes(tr.r.st) && !fromNow {
			behind = append(behind, tr)
		}
	}
	// A page reads its streams in G11's order of instances.
	slices.SortFunc(behind, func(a, b *tailReader) int { return compareStreams(a.r.st, b.r.st) })
	if len(behind) > 0 {
		rows := make([]int64, len(behind))
		for i, tr := range behind {
			rows[i] = tr.r.row
		}
		// One receiver for every page, opened before the first walk, so no commit's
		// ping is missed between two reads.
		rx, err := t.reg.File().ListenForStreamChanges(rows...)
		if err != nil {
			t.stand(c, streams, false)
			return err
		}
		defer rx.Close()
		kept := map[*tailReader]readerResult{}
		for len(behind) > 0 {
			next, still, err := t.catchUpPage(ctx, out, c, streams, behind, rx, kept)
			if err != nil {
				t.stand(c, streams, false)
				return err
			}
			c, behind = next, still
		}
	}
	t.stand(c, streams, true)
	return nil
}

// stand ends catching up at c, the cursor past the pages sent, over streams, the
// tail's instances. The tail keeps c's exclusions, and each reader stands where c
// leaves its instance: at its edge once caughtUp, for the live part (standAtEdge), or
// else at its place in c, short of its edge, for the drain of a tail that ends there
// (standAt). Either way it owes the hole a page left it with no position to carry
// (tailReader.owed), and so does a reader c excludes. An instance the tail is past
// stays skipped, though c excludes it.
func (t *tail) stand(c pageCursor, streams []stream, caughtUp bool) {
	t.excluded = exclusionsIn(c.excluded, streams)
	for tr := range t.readers() {
		start := c.startOf(tr.r.st)
		start.hole = joinHoles(start.hole, tr.owed)
		e, excluded := c.exclusionOf(tr.r.st)
		switch {
		case tr.state != readerReading && tr.state != readerExcluded:
		case excluded:
			tr.exclude(e, start.hole)
		case t.fromNow():
			tr.standAtEdge(tr.saved)
		case caughtUp:
			tr.standAtEdge(start)
		default:
			tr.standAt(start)
		}
	}
}

// catchUpPage reads one page of behind, the instances not yet caught up, from c, and
// sends it. It answers the cursor the next page reads from, with the exclusions the
// page made, and those of behind still short of their edges. An instance is caught up
// once its reader stopped at its edge or its log's end and the page holds every line
// it read; it then owes every hole its reader passed, one past the page's cut too,
// since no later page walks it. So does an instance the page excludes. streams is every
// instance of the tail, and rx hears
// each commit on a row of catching up.
//
// A reader that stopped at the follow's live end is short of its edge, and the lines
// the follow has yet to save may sort before another instance's: the page sends
// nothing, and is read again once that reader's row has a commit. kept holds, for that
// read, the result of each reader whose stop excludes its instance, so a failure is
// asked once (G27). A reader whose follow saves nothing for the edge wait is caught up
// where the follow stands (tailReader.short). The wait runs from the last line the
// follow had saved before the page's walks (followSaved), so a slow read of another
// instance does not lengthen it.
//
// A reader stopped Replaced reads on from the page's cut, or with nothing read, from
// its place in the live part. The page's lines go before the notice of an instance
// the page excludes (G32), and after that of a previous log the cluster no longer
// serves, which the page names before any wait; the reader keeps the finding, so no
// later read asks for the log again (G41).
func (t *tail) catchUpPage(ctx context.Context, out chan<- TailFrame, c pageCursor, streams []stream, behind []*tailReader, rx *conflate.Receiver[int64, struct{}], kept map[*tailReader]readerResult) (pageCursor, []*tailReader, error) {
	pq := t.catchUpQuery(c, streams, behind)
	// Read before the walks, so a line a follow saves after its walk shows as progress.
	began := time.Now()
	saved := make([]*logstore.Pos, len(behind))
	for i, tr := range behind {
		saved[i] = t.followSaved(tr)
	}
	readers := pq.readers()
	for i, tr := range behind {
		if rr, ok := kept[tr]; ok {
			readers[i] = keptReader{rr}
		}
	}
	// A kept reader demands nothing, so the page's bytes are shared among the rest.
	for _, tr := range behind {
		tr.pageLimits.Store(kubelet.FollowLimits(t.s.set.quota, len(behind)-len(kept)))
	}
	var err error
	if pq.readerResults, err = pq.readAll(ctx, readers); err != nil {
		return pageCursor{}, nil, err
	}
	// Named before any wait for another reader's follow.
	for i, rr := range pq.readerResults {
		if rr.unserved == nil {
			continue
		}
		behind[i].r.unserved = rr.unserved
		if err := t.nameUnserved(ctx, out, behind[i]); err != nil { // coverage:ignore only a cancel between a page's reads and its notice
			return pageCursor{}, nil, err
		}
	}
	waiting := map[int64]*tailReader{}
	for i, rr := range pq.readerResults {
		tr := behind[i]
		if rr.stop.kind != stopLive {
			tr.waitUntil = time.Time{}
			continue
		}
		if tr.short {
			continue
		}
		if tr.waitUntil.IsZero() || savedSince(tr.waitAt, saved[i]) {
			tr.waitAt, tr.waitUntil = saved[i], began.Add(t.s.set.edgeWait)
		}
		waiting[tr.r.row] = tr
	}
	if len(waiting) > 0 {
		if err := t.awaitCommit(ctx, rx, waiting); err != nil { // coverage:ignore only a cancel between the page's reads and the follow's next commit
			return pageCursor{}, nil, err
		}
		stillWaiting := func(tr *tailReader) bool { return !tr.short }
		if slices.ContainsFunc(slices.Collect(maps.Values(waiting)), stillWaiting) {
			for i, rr := range pq.readerResults {
				if _, ok := rr.exclusion(); ok {
					kept[behind[i]] = rr
				}
			}
			return c, behind, nil
		}
	}
	// A page that is sent moves the cursor, which a kept result was read from.
	clear(kept)
	records, cutAt, notices, capped := pq.cutLines()
	notices = append(notices, capped...)
	shown := countByInstance(records)
	excluded, err := pq.excludeStopped(records, nil)
	if err != nil { // coverage:ignore with no view to check, excludeStopped does not fail
		return pageCursor{}, nil, err
	}
	next := pq.cursor
	// An instance the page did not read keeps its place.
	next.positions = map[InstanceKey]position{}
	maps.Copy(next.positions, c.positions)
	positions, _ := pq.cursor.positionsAhead(pq.readerResults, records, cutAt)
	maps.Copy(next.positions, positions)
	// owe leaves tr owing hole, the one its reader passed that no line of the page
	// carried. A page that passed no line of the instance within its cut makes it no
	// position to carry the hole.
	owe := func(tr *tailReader, key InstanceKey, hole *logline.Gap) {
		if p, ok := next.positions[key]; ok {
			p.hole = hole
			next.positions[key] = p
		} else {
			tr.owed = hole
		}
	}
	var still []*tailReader
	for i, rr := range pq.readerResults {
		tr, key := behind[i], keyOf(rr.st)
		sentAll := shown[key] == len(rr.records)
		switch {
		case rr.stop.kind == stopReplaced && rr.last == nil:
			// No request serves the instance as the page asked, and the read moved
			// nowhere: the live part reads on from its place, under the view as it
			// resolves then.
			tr.edge = nil
		case next.excludes(rr.st):
			// The page sent every line the reader read, and no later one walks it.
			owe(tr, key, rr.hole)
		case rr.stop.kind == stopLive && tr.short && sentAll:
		case (rr.stop.kind == stopFar || rr.stop.kind == stopEnd) && sentAll:
			tr.short = false
			owe(tr, key, rr.hole)
		default:
			still = append(still, tr)
		}
	}
	frames := make([]TailFrame, 0, len(notices)+len(records)+len(excluded))
	notify := func(notices ...Notice) {
		for _, n := range notices {
			frames = append(frames, TailFrame{Notice: &n})
		}
	}
	notify(notices...)
	for i := range records {
		frames = append(frames, TailFrame{Record: &records[i]})
	}
	// A caller drops an excluded instance's lines from its notice on (G32).
	notify(excluded...)
	for _, f := range frames {
		if !send(ctx, out, f) {
			return pageCursor{}, nil, ctx.Err()
		}
	}
	return next, still, nil
}

// keptReader gives again the result of a reader whose page catching up did not send,
// and reads nothing.
type keptReader struct {
	res readerResult
}

func (r keptReader) next(context.Context, int) (readerResult, error) {
	return r.res, nil
}

// awaitCommit waits until the follow of a reader of waiting, those a page's follows
// hold short of their edges, has saved a line, or the first of their waits has
// passed. rx wakes it at each commit on a row. It marks short each reader whose wait
// has passed with no line its follow saved since the wait began.
func (t *tail) awaitCommit(ctx context.Context, rx *conflate.Receiver[int64, struct{}], waiting map[int64]*tailReader) error {
	var first time.Time
	for _, tr := range waiting {
		if first.IsZero() || tr.waitUntil.Before(first) {
			first = tr.waitUntil
		}
	}
	wctx, cancel := context.WithDeadline(ctx, first)
	defer cancel()
	saved := func(tr *tailReader) bool { return savedSince(tr.waitAt, t.followSaved(tr)) }
	for {
		e, err := rx.RecvContext(wctx)
		if err != nil && wctx.Err() == nil {
			// The file closed, which ends the receiver, and the next read says so.
			return nil
		}
		if tr := waiting[e.Key]; err != nil || tr != nil && saved(tr) {
			break
		}
	}
	if err := ctx.Err(); err != nil { // coverage:ignore only a cancel between the page's reads and the follow's next commit
		return err
	}
	now := time.Now()
	for _, tr := range waiting {
		if !tr.waitUntil.After(now) && !saved(tr) {
			tr.short = true
		}
	}
	return nil
}

// followSaved is the last line tr's follow has saved, nil with none.
func (t *tail) followSaved(tr *tailReader) *logstore.Pos {
	var c coverer = tr.syncer
	if t.s.covering != nil {
		c = t.s.covering(tr.r.row, c)
	}
	return c.FollowSaved()
}

// savedSince is whether a follow whose last saved line was was, nil with none, has
// saved a line since: now is its last saved line. A follow that started again has
// saved none.
func savedSince(was, now *logstore.Pos) bool {
	return now != nil && (was == nil || *now != *was)
}

// catchUpQuery is a page of the tail from c that reads behind, in G11's order of
// instances, each up to its edge, at a page's caps of lines and bytes. Its keep is
// the grep alone, so in the padding too. Each instance reads over the tail's own
// handle, under a page's tries and the instance's limits for the page (demandLimits),
// which read every second whole, so a loud second is not skipped (G38). A reader
// starts with what the tail knows of its previous log (reader.unserved). The page holds
// no handle of its own: the tail gives back its handles when it closes.
func (t *tail) catchUpQuery(c pageCursor, streams []stream, behind []*tailReader) *pageQuery {
	budget := &walkBudget{}
	budget.left.Store(t.s.set.walkBudget)
	pq := &pageQuery{
		req:       FetchRequest{PageSize: MaxPageSize, MaxMessageBytes: t.req.MaxMessageBytes, MaxPageBytes: MaxPageBytesCap, ForModel: t.req.ForModel},
		cursor:    c,
		grep:      t.grep,
		resolved:  resolvedScope{streams: streams},
		reg:       t.reg,
		keep:      t.keep,
		budget:    budget,
		lookBytes: t.s.set.lookBytes,
		covering:  t.s.covering,
	}
	for _, tr := range behind {
		pq.streams = append(pq.streams, pageStream{stream: tr.r.st, row: tr.r.row, syncer: tr.syncer, far: &tr.edge.At, unserved: tr.r.unserved})
	}
	return pq
}

// readers is every reader of the tail.
func (t *tail) readers() iter.Seq[*tailReader] {
	return func(yield func(*tailReader) bool) {
		for _, in := range t.containers {
			for _, tr := range in.readers {
				if !yield(tr) {
					return
				}
			}
		}
	}
}

// probe finds tr's edge (logsync.Handle.ProbeEdge) over the tail's claim, and leaves
// it nil for an empty log. A probe that failed after its tries is a failed read
// (failureOf). A fatal failure, or ctx's end, is the error. A previous log the cluster
// no longer serves is no failure (markUnserved). Neither is a pod the cluster says is
// gone, or an instance the mirror shows no more: its reader reads on with no edge, as
// an empty log's does, and the view's next resolve sends what the file holds of it.
// Any other failure excludes the instance.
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
	switch failureOf(err) {
	case failureFatal:
		return kubelet.FatalError(err)
	case failureUnserved:
		return t.markUnserved(ctx, tr, err)
	case failureMoved:
		return nil
	}
	st := tr.r.st
	excluded := readExclusion(st, err)
	t.excluded = mergeExclusions(t.excluded, []Exclusion{excluded})
	tr.exclude(excluded, t.start.startOf(st).hole)
	return nil
}

// markUnserved takes cause, a probe's answer that the cluster no longer serves tr's previous
// log: a retry would not bring it back, and the file's lines are all there is of it
// (G22). The edge is the newest line the file holds of it, nil with none, so catching
// up sends them.
func (t *tail) markUnserved(ctx context.Context, tr *tailReader, cause error) error {
	tr.r.unserved = &unservedLog{at: logstore.Oldest, cause: cause}
	return t.reg.File().Read(ctx, func(rd logstore.Reader) error {
		return rd.Lines(tr.r.row, logstore.Newest, logstore.Oldest, func(l logstore.Line) bool {
			tr.edge, tr.r.unserved.at = &logsync.Edge{At: l.Pos, Message: l.Message}, l.Pos
			return false
		})
	})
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

// walkAndSend walks tr one batch on past the lines it has sent and sends them, each message
// capped as a page's. The walk stops Cut once it has read the turn's bytes, and the
// reader walks on at its next turn. A gap is demanded on a goroutine of its own, whose
// answer comes back to the loop, so a slow demand holds up no other stream. A reader
// that comes to the end of its instance's lines is done (stop), and a hole no line will
// carry is a stream-skipped notice.
func (t *tail) walkAndSend(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	res, d, err := t.walkBatch(ctx, tr)
	if err != nil {
		return err
	}
	if err := t.sendRecords(ctx, out, res.records); err != nil {
		return err
	}
	switch {
	case d != nil:
		return t.demand(ctx, tr, *d)
	case res.stop.kind == stopFull, res.stop.kind == stopCut:
		return nil
	}
	t.stop(tr, readerEnded)
	return t.sendHole(ctx, out, tr)
}

// walkBatch walks tr one batch on, within a turn's bytes of its own.
func (t *tail) walkBatch(ctx context.Context, tr *tailReader) (readerResult, *logsync.Demand, error) {
	tr.r.budget = &walkBudget{}
	tr.r.budget.left.Store(t.batchBytes)
	return tr.r.walkOn(ctx, t.batch)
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
// reader ends can leave it unnamed; what the file holds of the log is still sent (G41).
func (t *tail) nameUnserved(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	if tr.r.unserved == nil || tr.named {
		return nil
	}
	tr.named = true
	notice := unservedNotice(tr.r.st, tr.r.unserved)
	return sendTailFrame(ctx, out, TailFrame{Notice: &notice})
}

// takeTurn has tr, a reader with a walk to make, walk and send (walkAndSend) when its
// container's turn is its own (instances.turn), and holds it when the turn is an
// earlier instance's, until that one stops reading (stop).
func (t *tail) takeTurn(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	if t.instancesOf(tr).turn() != tr {
		tr.held = true
		return nil
	}
	return t.walkAndSend(ctx, out, tr)
}

// wake has tr walk again where it waits with no demand out.
func (t *tail) wake(tr *tailReader) {
	if tr.idle {
		tr.idle = false
		t.ready = append(t.ready, tr)
	}
}

// holding is whether a reader is held for an earlier instance of its container.
func (t *tail) holding() bool {
	for tr := range t.readers() {
		if tr.held {
			return true
		}
	}
	return false
}

// wakeTurns wakes the reader each held reader waits for. It asks for its instance's
// lines again, so no wake that failed to come holds a later instance for good. It
// drops no line and stops no reader.
func (t *tail) wakeTurns() {
	for _, in := range t.containers {
		if tr := in.turn(); tr != nil && tr.state == readerReading && in.holds() {
			t.wake(tr)
		}
	}
}

// instancesOf is the readers of tr's container.
func (t *tail) instancesOf(tr *tailReader) *instances {
	st := tr.r.st
	return t.containers[podContainer{podUID: st.gen.uid, container: st.key.ContainerName}]
}

// stop has tr, which reads live or is joining, read no more, as state: read to its
// end, or left the view. It is the one way a reader stops once the tail is live. It cancels the
// reader's demand, whose answer is dropped, takes it from the queue of turns, stops
// listening, and gives back its follow and its handle. A joining reader cancels the
// ask for its follow, whose answer then owns the handle (followed). The reader keeps
// its place and waits for nothing: a commit's ping still on its way wakes it to no
// walk. Then the instances still read share a query anew (share), and the held reader
// of its container whose turn has come walks next.
func (t *tail) stop(tr *tailReader, state readerState) {
	if tr.state == readerJoining {
		tr.stopJoin()
	} else {
		if tr.stopDemand != nil {
			tr.stopDemand()
		}
		tr.unlisten()
		t.release(tr.following, tr.syncer)
	}
	t.ready = slices.DeleteFunc(t.ready, func(r *tailReader) bool { return r == tr })
	tr.state, tr.stopJoin, tr.r.syncer = state, nil, nil
	tr.liveState = liveState{}
	t.share()
	if next := t.instancesOf(tr).release(); next != nil {
		t.ready = append(t.ready, next)
	}
}

// share counts the instances the live part reads, whose demands share one query's
// bytes (demandLimits).
func (t *tail) share() {
	reading := int64(0)
	for tr := range t.readers() {
		if tr.state == readerReading {
			reading++
		}
	}
	t.sharing.Store(reading)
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

// liveHeldWait is a tail's heldWait.
const liveHeldWait = 10 * time.Second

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

// live is the tail's live part. Every reading reader listens to its row's commits,
// then the loop takes one thing at a time: a reader's wake, a demand's answer, a
// joiner's follow, a follow's change, a ping of the view's watches, the end of a
// settle, a watch's end, the retry of a view that did not resolve, or the turn of the
// first reader with a walk to make. A reader at the live end waits for its wake, and one at a gap for its
// demand's answer. The watches' pings settle: the first of a burst arms one wait of
// settings.settle, those after it share it, and one reconcile follows. While the view
// is unresolved, no reader takes a turn.
//
// A container's readers take their turns in restart order (takeTurn): a later
// instance's is held until the earlier ones stop reading.
//
// A turn, an answer, a joiner's follow or a reconcile can leave the view with nothing
// more to give, and the tail ends after it (end). So does a revoked claim, its cluster
// disabled or deleted, and a follow a fatal failure ended (followFailure). The live part ends with ctx or with the error that stops the
// tail, once the goroutines it started have ended and its listens are closed.
func (t *tail) live(ctx context.Context, out chan<- TailFrame) error {
	ctx, cancel := context.WithCancel(ctx)
	defer t.running.Wait()
	defer cancel()
	defer func() {
		for tr := range t.readers() {
			tr.unlisten()
		}
	}()
	// Lines of different containers are not sorted against each other, so the readers
	// start in any order. Every reading reader listens, whether it walks now or not, so
	// none is left with nothing to wake it.
	for tr := range t.readers() {
		if tr.state != readerReading {
			continue
		}
		if err := t.listen(ctx, tr); err != nil {
			return err
		}
		tr.pageLimits.Store(nil)
		if tr.ready() {
			t.ready = append(t.ready, tr)
		}
	}
	t.share()
	// settled is the settle in wait, nil with none.
	var settled <-chan time.Time
	// turn is always ready, and taken only while a reader has a walk to make, so
	// turns and events share one select and neither starves the other.
	turn := make(chan struct{})
	close(turn)
	// recheck is the wait to wake the readers that hold others up (wakeTurns), nil
	// while none is held.
	var recheck <-chan time.Time
	for {
		if recheck == nil && t.holding() {
			recheck = time.After(t.heldWait)
		}
		var turns <-chan struct{}
		if len(t.ready) > 0 && t.retry == nil {
			turns = turn
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case tr := <-t.woke:
			switch {
			case tr.demand != nil:
				tr.woken = true
			default:
				t.wake(tr)
			}
		case a := <-t.answers:
			// A cancel ends a demand any way, and the tail takes none of them.
			if ctx.Err() != nil { // coverage:ignore a cancel and the answer it forced come together, and the select takes either
				return ctx.Err()
			}
			if err := t.end(ctx, out, t.takeAnswer(ctx, out, a)); err != nil {
				return err
			}
		case a := <-t.follows:
			if err := t.end(ctx, out, t.followed(ctx, a)); err != nil {
				return err
			}
			if err := t.nameUnserved(ctx, out, a.reader); err != nil { // coverage:ignore only a cancel as a joiner's notice is sent
				return err
			}
		case tr := <-t.changed:
			if err := t.end(ctx, out, followFailure(tr.following)); err != nil {
				return err
			}
		case <-t.claim.Revoked:
			return t.end(ctx, out, kubelet.ErrRevoked)
		case <-t.moved:
			if settled == nil {
				settled = time.After(t.s.set.settle)
			}
		case <-settled:
			settled = nil
			if err := t.end(ctx, out, t.reconcile(ctx, out)); err != nil {
				return err
			}
		case <-t.retry:
			if err := t.end(ctx, out, t.reconcile(ctx, out)); err != nil {
				return err
			}
		case <-recheck:
			recheck = nil
			t.wakeTurns()
		case w := <-t.view.ended:
			return watchEnd(ctx, w)
		case <-turns:
			tr := t.ready[0]
			t.ready = t.ready[1:]
			if err := t.end(ctx, out, t.takeTurn(ctx, out, tr)); err != nil {
				return err
			}
			// A reader with more to send goes to the back of the queue.
			if tr.ready() && !tr.held {
				t.ready = append(t.ready, tr)
			}
		}
	}
}

// listen opens tr's listen on its row's commits before its first live walk, so a
// commit between the two costs one more walk and never a lost line. Each commit wakes
// the reader, until ctx ends or the listen closes, which the loop is told. So does its
// follow reading from a new place: the follow leaves the lines before it to a demand,
// and may commit nothing to say so. A change of its follow's state is told to the loop
// apart (tail.changed), one that came before the listen too: a follow that has ended
// hands out a channel already closed.
func (t *tail) listen(ctx context.Context, tr *tailReader) error {
	rx, err := tr.r.file.ListenForStreamChanges(tr.r.row)
	if err != nil {
		return err
	}
	tr.changes = rx
	following := tr.following
	replaced := func() <-chan struct{} {
		if following == nil {
			return nil
		}
		return following.ReadReplaced()
	}
	// Taken before the first walk, so a swap after it is not missed.
	next := replaced()
	var change <-chan struct{}
	if following != nil {
		change = following.Changed()
	}
	t.running.Go(func() {
		for {
			to := t.woke
			select {
			case _, ok := <-rx.Chan():
				if !ok {
					return
				}
			case <-next:
				// Taken before the wake, so a swap after the wake's walk is not missed.
				next = replaced()
			case <-change:
				// Taken before the loop reads the state, so no change between the two
				// is missed. An ended follow changes no more, and its channel is closed.
				change, to = following.Changed(), t.changed
				if following.State().Ended {
					change = nil
				}
			case <-ctx.Done():
				return
			}
			select {
			case to <- tr:
			case <-ctx.Done():
				return
			}
		}
	})
	return nil
}

// followFailure is the fatal failure that ended following, for every
// tail that holds it, nil with none: a 401, a revoked claim or a cluster that answers
// as another server. Any other failure is the follow's to try again.
func followFailure(following *logsync.Following) error {
	if following == nil {
		return nil
	}
	if s := following.State(); s.Fatal {
		return s.Failure
	}
	return nil
}

// followsFailure is the fatal failure of a follow the tail holds or held (release),
// nil with none.
func (t *tail) followsFailure() error {
	if t.fatal != nil {
		return t.fatal
	}
	for tr := range t.readers() {
		if err := followFailure(tr.following); err != nil {
			return err
		}
	}
	return nil
}

// demand sends d, tr's demand, on a goroutine of its own, whose answer comes back to
// the loop. A demand at the place where the one before it ended Covered or Cut is sent
// once more, as a page's is, and a third fails the tail: the reader would never leave
// the gap. Each demand reads under limits of its own (demandLimits). A reader that
// leaves the view cancels it (tailReader.stopDemand).
func (t *tail) demand(ctx context.Context, tr *tailReader, d logsync.Demand) error {
	repeat := tr.covered != nil && *tr.covered == d.At
	if repeat && tr.resent {
		return errNoProgress
	}
	demandCtx, stop := context.WithCancel(ctx)
	tr.resent, tr.demand, tr.stopDemand, tr.asked = repeat, &d, stop, tr.r.st.ask()
	syncer := tr.r.syncer
	t.running.Go(func() {
		defer stop()
		o, err := syncer.Cover(demandCtx, d)
		select {
		case t.answers <- demandAnswer{reader: tr, demand: &d, outcome: o, err: err}:
		case <-ctx.Done():
		}
	})
	return nil
}

// takeAnswer takes a (answered), and queues its reader when it walks again now. An
// answer that the cluster no longer serves the reader's previous log is named at once
// (nameUnserved).
func (t *tail) takeAnswer(ctx context.Context, out chan<- TailFrame, a demandAnswer) error {
	walk, err := t.answered(a)
	if err != nil {
		return err
	}
	if err := t.nameUnserved(ctx, out, a.reader); err != nil {
		return err
	}
	if walk {
		t.ready = append(t.ready, a.reader)
	}
	return nil
}

// answered takes a, how a reader's demand ended, and answers whether the reader walks
// again now. Covered and Cut walk again, across what the read proved. Live waits for
// the reader's next wake, unless one came while the demand ran. A previous log the
// cluster no longer serves walks again over what the file holds of it (G22). Replaced,
// as a deleted pod's demand ends, waits for the view's next resolve, whatever it saved
// (awaitView). So does an instance whose pod the cluster says is gone, across what its
// read proved: the resolve that shows the pod no more sends what the file holds of it,
// and the tail goes on with the others. An answer to a demand the reader no longer
// waits on, since it left the view, is dropped. A demand Replaced because its
// instance's container restarted is asked again as the previous log, at once where a
// resolve has shown the restart, else once one does. Either way the reader keeps what
// the read proved for its next walk.
func (t *tail) answered(a demandAnswer) (walk bool, err error) {
	tr, o := a.reader, a.outcome
	if a.demand != tr.demand {
		return false, nil
	}
	at, woken := tr.demand.At, tr.woken
	tr.demand, tr.woken, tr.stopDemand = nil, false, nil
	if a.err != nil {
		return false, a.err
	}
	switch o.Ending {
	case logsync.Covered, logsync.Cut:
		if o.Ending == logsync.Cut && o.Edge == nil {
			return false, errCutWithNoEdge
		}
		tr.r.proved, tr.covered = o.Proved, &at
		return true, nil
	case logsync.Live:
		tr.covered, tr.idle = nil, !woken
		return woken, nil
	case logsync.Ended:
		switch failureOf(o.Cause) {
		case failureUnserved:
			tr.r.unserved, tr.r.proved, tr.covered = unservedBy(o, at), o.Proved, nil
			// Its follow would ask for the log again.
			t.release(tr.following, nil)
			tr.following = nil
			// The gap its first look stopped at is lost now, and its first line carries
			// the hole.
			tr.r.lookAgain()
			return true, nil
		case failureMoved:
			tr.r.proved, tr.covered = o.Proved, nil
			return t.awaitView(tr, woken), nil
		}
	case logsync.Replaced:
		tr.covered = nil
		// The read proved the stretch up to the lines it saved.
		tr.r.proved = o.Proved
		if tr.r.st.ask() != tr.asked {
			// A resolve has shown the instance served another way since the demand was
			// sent: the reader asks again.
			return true, nil
		}
		// No request serves the instance as the read asked. The reader waits for the
		// view's next resolve (stay), which a commit may beat: a deleted pod's then
		// sends what the read saved (drain).
		return t.awaitView(tr, woken), nil
	}
	panic("not implemented: step 16") // coverage:ignore step 16 builds a live demand that fails or ends
}

// awaitView has tr wait for the view's next resolve (stay), which it asks for, and
// answers whether tr walks again now: a commit that came while its demand ran, woken,
// beats the resolve.
func (t *tail) awaitView(tr *tailReader, woken bool) bool {
	tr.replaced, tr.idle = true, !woken
	select {
	case t.moved <- struct{}{}:
	default:
	}
	return woken
}

// end is the error that ends the tail after a step of its loop that answered err, nil
// when the tail goes on. With no err, a follow's fatal failure ends the tail
// (followsFailure), ahead of a view from which nothing more can come (viewEnding): a
// reader's last turn can come before its follow's change. A refusal, as a view past MaxStreams, a 401, a revoked claim or a
// cluster that answers as another server, wherever a step met it, ends the tail as the
// user reads it (endWith). Either way the tail first sends what
// it holds: what the file holds of each instance it still reads or is joining (drain).
// A reconcile stops a deleted pod's reader itself, but one that waits for the retry
// stops none. A hole no line will carry is a stream-skipped notice first: one a
// reader kept for its next line, and one the start cursor owes an instance the tail
// never read (unread). Any other err ends the tail as it is.
func (t *tail) end(ctx context.Context, out chan<- TailFrame, err error) error {
	if err == nil {
		err = t.followsFailure()
	}
	if err == nil {
		err = t.viewEnding()
	}
	if errors.Is(err, cluster.ErrIdentityMismatch) {
		err = errIdentityMoved
	}
	if _, ok := refusal.As(err); !ok {
		return err
	}
	t.refused = err
	var active []*tailReader
	for tr := range t.readers() {
		if tr.active() {
			active = append(active, tr)
		}
	}
	if err := t.drain(ctx, out, active); err != nil {
		return err
	}
	for tr := range t.readers() {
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
	return err
}

// drain sends the lines the file holds of each of readers past its place, as its
// source goes or the tail ends: a batch a walk, past every gap, each crossed as a lost
// one, so the next line sent carries its hole (G21), and no further than the newest
// line the file held of it when drain began. A follow still
// saves, and a tailer another tail shares outlives this one, so a busy stream would
// otherwise keep its drain going for good. No request serves a deleted pod, and a tail
// that ends waits for none, so no gap is demanded, and a demand in flight is
// cancelled, its answer dropped; what it saved is sent. A joining reader sends what
// the file holds of it too, in its turn. A reader neither reading nor joining sends
// nothing.
func (t *tail) drain(ctx context.Context, out chan<- TailFrame, readers []*tailReader) error {
	readers = slices.DeleteFunc(slices.Clone(readers), func(tr *tailReader) bool {
		return !tr.active()
	})
	held := make([]logstore.Pos, len(readers))
	for i, tr := range readers {
		saved, err := t.newestSaved(ctx, tr)
		if err != nil {
			return err
		}
		held[i] = saved.at
	}
	for i, tr := range readers {
		if err := t.drainTo(ctx, out, tr, held[i]); err != nil {
			return err
		}
	}
	return nil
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

// release gives back a reader's follow, then its handle, either nil, on a goroutine
// of the tail's: a follow's last release waits for its close, and for any start of
// the instance's follow, which can wait behind another caller's demand. It is the one
// way the loop gives a follow back, and it keeps the follow's fatal failure for the
// tail first (tail.fatal): a reader's last turn, or one that left before its follow
// was taken, can beat the follow's change to the loop.
func (t *tail) release(following *logsync.Following, syncer *logsync.Handle) {
	if err := followFailure(following); err != nil && t.fatal == nil {
		t.fatal = err
	}
	if following != nil || syncer != nil {
		t.running.Go(func() { t.releaseNow(following, syncer) })
	}
}

// releaseNow is release on the caller's goroutine.
func (t *tail) releaseNow(following *logsync.Following, syncer *logsync.Handle) {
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
