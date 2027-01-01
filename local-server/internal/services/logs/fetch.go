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
	"log/slog"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// Fetch answers one page of req's lines on cluster id: a first page, or the
// continuation req's cursor names. It resolves the scope again on every page, runs one
// reader per container instance from the instance's own place, merges their lines by
// time and cuts the page to its size and byte caps. Every page of one window reports
// the first page's ResolvedAt. A page the service's Close cuts fails with
// errServiceClosed. A page fails with cluster.ErrIdentityMismatch once any read of it
// met another server than its own (kubelet.ServerMove), though the page was cancelled
// in the same moment or went on to an answer.
func (s *Service) Fetch(ctx context.Context, id cluster.ClusterID, req FetchRequest) (resp FetchResponse, err error) {
	ctx, leave, err := s.admit(ctx)
	if err != nil {
		return FetchResponse{}, err
	}
	defer leave()
	// move is the claim's, nil until the page has one.
	var move *kubelet.ServerMove
	defer func() {
		if moved := move.Err(); moved != nil {
			// The read that met the move may have answered a cancel instead, or been
			// taken as a stale status and read past.
			resp, err = FetchResponse{}, moved
			return
		}
		err = endedByClose(ctx, err)
	}()

	req, err = normalizeRequest(req)
	if err != nil {
		return FetchResponse{}, err
	}
	now := s.set.now()
	spec, err := pageSpecOf(req, now)
	if err != nil {
		return FetchResponse{}, err
	}
	pq, done, err := s.acquirePageQuery(ctx, id, spec)
	if err != nil {
		return FetchResponse{}, err
	}
	defer done()
	move = pq.move
	// One reader per stream, side by side, each from its own place in the cursor.
	if err := pq.collectLines(ctx); err != nil {
		return FetchResponse{}, err
	}
	// Resolve again, to see whether the view moved under the reads.
	current, viewMoved, err := s.viewMoved(ctx, id, spec, pq.resolved)
	if err != nil {
		return FetchResponse{}, err
	}
	records, cutAt, notices := pq.cut()
	notices = append(spec.emptyPadding(), notices...)
	// Exclude each instance whose reader failed, or that the cluster denied.
	excluded, err := pq.excludeStopped(records, current)
	if err != nil {
		return FetchResponse{}, err
	}
	notices = append(excluded, notices...)
	// Stamp the chunks the page's lines came from, so the janitor leaves them.
	pq.stamp(ctx, records)
	// The cursors and the answer carry only the exclusions of instances still in the
	// view (G31). A page names each hole no line carried that no cursor it hands on
	// owes (G21).
	handedOn := exclusionsIn(pq.cursor.excluded, current)
	place := pq.nextCursors(records, cutAt, viewMoved, handedOn, now)
	notices = append(notices, pq.holesLeft(place)...)
	return pq.answer(records, place, notices, handedOn), nil
}

// endedByClose is err, a page's error under ctx, or errServiceClosed where the
// service's close cut the page: its read may end with its cancel or with its
// registry's cause, whichever it saw first. A fatal failure the page met first stays
// its answer.
func endedByClose(ctx context.Context, err error) error {
	if err == nil || fatalOf(err) != nil || !errors.Is(context.Cause(ctx), errServiceClosed) {
		return err
	}
	return errServiceClosed
}

// acquirePageQuery resolves spec's scope, claims the cluster and takes each stream's
// syncer. done gives back what the query holds. An error or a
// panic gives it back too.
func (s *Service) acquirePageQuery(ctx context.Context, id cluster.ClusterID, spec pageSpec) (*pageQuery, func(), error) {
	// The scope resolves inside one reading of the mirror.
	resolved, err := resolveScope(ctx, s.clusters, id, spec.req.ServerUID, spec.cursor.scope, false)
	if err != nil {
		return nil, nil, err
	}
	if resolved.noNodes != nil {
		return nil, nil, resolved.noNodes
	}
	// The claim is pinned to the page's server.
	claim, err := kubelet.Acquire(ctx, s.clusters, id, resolved.serverUID)
	if err != nil {
		return nil, nil, err
	}
	var pq *pageQuery
	done := func() {
		if pq != nil {
			pq.release()
		}
		claim.Close()
	}
	// Keyed on handing over, not on err, so a panic gives back too.
	handed := false
	defer func() {
		if !handed {
			done()
		}
	}()
	// File the streams' rows and take each one's syncer.
	reg, err := s.registry(id, resolved.cacheID, resolved.serverUID)
	if err != nil {
		return nil, nil, err
	}
	budget := &walkBudget{}
	budget.left.Store(s.set.walkBudget)
	// The page answers and hands on only the exclusions still in effect (G31).
	spec.cursor.excluded = exclusionsIn(spec.cursor.excluded, resolved.streams)
	// Only a first page reads its counted padding behind: where it ends is the window's
	// edge from then on (G3).
	bothWays := spec.req.Cursor == nil && spec.cursor.readsBothWays()
	// The streams order a Seen line at a padding edge's moment.
	spec.cursor = spec.cursor.withSeen(spec.seen, resolved.streams)
	pq = &pageQuery{pageSpec: spec, resolved: resolved, reg: reg, move: &claim.Move, keep: spec.keepLine, budget: budget, lookBytes: s.set.lookBytes, bothWays: bothWays, covering: s.covering}
	if bothWays {
		pq.padBudget = &walkBudget{}
		pq.padBudget.left.Store(s.set.walkBudget)
	}
	if err := pq.takeSyncers(ctx, kubelet.New(claim.Get), s.set.pageTries, s.set.quota); err != nil {
		return nil, nil, err
	}
	handed = true
	return pq, done, nil
}

// viewMoved is the streams of spec's scope now, and whether their instances are no
// longer resolved's: it resolves again, after the page's reads. A syncer locates its
// instance at each GET, so it reads a restarted instance's log to its end without a
// word, while the instance that took its place has no reader. The page then hands on
// a cursor, and the next page reads it.
func (s *Service) viewMoved(ctx context.Context, id cluster.ClusterID, spec pageSpec, resolved resolvedScope) ([]stream, bool, error) {
	again, err := resolveScope(ctx, s.clusters, id, resolved.serverUID, spec.cursor.scope, false)
	if err != nil {
		return nil, false, err
	}
	if again.noNodes != nil {
		return nil, false, again.noNodes
	}
	return again.streams, !slices.Equal(resolved.instances(), again.instances()), nil
}

// normalizeRequest is req as it runs, defaults filled and caps applied. A first page
// and a cursor together, or neither, are conflicting-parameters; so is a cursor beside
// a scope or a window. PageSize over MaxPageSize or a negative cap is bad-page.
func normalizeRequest(req FetchRequest) (FetchRequest, error) {
	switch {
	case req.PageFrom == "" && req.Cursor == nil:
		return FetchRequest{}, refusal.New(refusal.CodeConflictingParameters, "a request is a first page from first or last, or a page cursor")
	case req.PageFrom != "" && req.Cursor != nil:
		return FetchRequest{}, refusal.New(refusal.CodeConflictingParameters, "a request is a first page or a page cursor, not both")
	case req.PageFrom != "" && req.PageFrom != PageFromFirst && req.PageFrom != PageFromLast:
		return FetchRequest{}, refusal.New(refusal.CodeConflictingParameters, fmt.Sprintf("a first page comes from first or last, not %q", req.PageFrom))
	case req.Cursor != nil && (!req.Scope.isZero() || req.Window != (Window{})):
		return FetchRequest{}, refusal.New(refusal.CodeConflictingParameters, "a page cursor holds its scope and window, so a continuation sends neither")
	case len(req.Seen) > 0 && (req.Before != (Padding{}) || req.After != (Padding{})):
		return FetchRequest{}, refusal.New(refusal.CodeConflictingParameters, "seen goes with a first page with no padding")
	case req.PageSize < 0 || req.PageSize > MaxPageSize:
		return FetchRequest{}, refusal.New(refusal.CodeBadPage, fmt.Sprintf("a page holds 1 to %d lines", MaxPageSize))
	case req.MaxMessageBytes < 0, req.MaxPageBytes < 0:
		return FetchRequest{}, refusal.New(refusal.CodeBadPage, "a byte cap is not negative")
	}
	if req.PageSize == 0 {
		req.PageSize = DefaultPageSize
	}
	if req.MaxMessageBytes == 0 || req.MaxMessageBytes > MaxMessageBytesCap {
		req.MaxMessageBytes = MaxMessageBytesCap
	}
	if req.MaxPageBytes == 0 || req.MaxPageBytes > MaxPageBytesCap {
		req.MaxPageBytes = MaxPageBytesCap
	}
	return req, nil
}

// pageSpec is one page as it runs. A continuation's scope and window are its cursor's,
// so nothing past pageSpecOf reads them off the request the caller sent.
type pageSpec struct {
	// req is the request as it ran: normalized, its Scope and Window the cursor's.
	req    FetchRequest
	cursor pageCursor
	// seen is req's Seen decoded, which the cursor takes once the scope is resolved
	// (pageCursor.withSeen).
	seen []logline.Cursor
	// grep is the scope's Grep compiled, nil for none.
	grep *regexp.Regexp
}

// pageSpecOf is req, as normalizeRequest answered it, as it runs at now: its cursor is
// req's Cursor decoded, or a first page's, with req's exclusions merged with its own.
// Seen is decoded and checked here, before anything is read. A grep that does not
// compile is bad-grep.
func pageSpecOf(req FetchRequest, now time.Time) (pageSpec, error) {
	var c pageCursor
	var err error
	if req.Cursor != nil {
		c, err = decodeCursor(*req.Cursor)
	} else {
		c, err = firstCursor(req, now)
	}
	if err != nil {
		return pageSpec{}, err
	}
	if len(req.Seen) > 0 && req.Cursor != nil {
		if err := checkSeenBeside(c); err != nil {
			return pageSpec{}, err
		}
	}
	seen, err := decodeSeen(req.Seen)
	if err != nil {
		return pageSpec{}, err
	}
	excluded, err := decodeExclusions(req.Excluded)
	if err != nil {
		return pageSpec{}, err
	}
	c.excluded = mergeExclusions(c.excluded, excluded)
	grep, err := logline.CompileGrep(c.scope.Grep)
	if err != nil {
		return pageSpec{}, err
	}
	req.Scope, req.Window = c.scope, c.window.Window
	return pageSpec{req: req, cursor: c, seen: seen, grep: grep}, nil
}

// checkSeenBeside refuses Seen beside c, a cursor the caller sent, as
// conflicting-parameters where it cannot go (G33, G34). Seen goes beside no Prev, and
// no cursor whose After is a count, which its pages share. normalizeRequest refuses
// Seen on a first page with padding.
func checkSeenBeside(c pageCursor) error {
	switch {
	case c.dir == logline.Older:
		return refusal.New(refusal.CodeConflictingParameters, "seen goes beside a next or a follow, not a prev")
	case c.window.After.Lines != 0:
		return refusal.New(refusal.CodeConflictingParameters, "seen goes beside no cursor whose after is a number of lines")
	}
	return nil
}

// emptyPadding is the empty-padding notice of a first page that asks for Before past an
// open Since, which has no padding before it (G4), and none for any other page.
func (spec pageSpec) emptyPadding() []Notice {
	if spec.req.Cursor != nil || spec.req.Since != nil || spec.req.Before == (Padding{}) {
		return nil
	}
	return []Notice{{Code: refusal.CodeEmptyPadding, Message: "an open since has no padding before it"}}
}

// pageQuery is one page being read: its spec, its scope as resolved, and each stream
// it reads. A tail's catch-up is one too, which the tail builds its own way
// (tail.catchUpQuery).
type pageQuery struct {
	pageSpec
	resolved resolvedScope
	// reg is the log file's registry: the readers' file, and what stamps the chunks
	// the page read.
	reg *logsync.Registry
	// move is the claim's: it records a read of the page that met another server.
	move *kubelet.ServerMove
	// streams is one per stream of resolved, in G11's order of instances
	// (compareStreams), once takeSyncers returns. The readers, the merge and the cursor
	// read that one order.
	streams []pageStream
	// keep is the page's test of a line. It decides what fills the page; every line a
	// read returns is written.
	keep func(ts int64, message string) bool
	// budget is what the page's walks may read from the file. padBudget is as much
	// again for the walks of a first page's counted padding behind, nil for any other
	// page: the range's walks cannot spend it.
	budget    *walkBudget
	padBudget *walkBudget
	lookBytes int64
	// covering is the service's: nil outside tests.
	covering func(row int64, c coverer) coverer
	// readerResults is how each stream's reader went, in the streams' order, once
	// collectLines returns.
	readerResults []readerResult
	// padResults is how each stream's read of a first page's counted padding behind it
	// went, in the streams' order, nil for any other page (readBothWays).
	padResults []readerResult
	// bothWays is whether the page reads both ways: a first page with a counted padding
	// behind it (pageCursor.readsBothWays).
	bothWays bool
	// padNotices say why that padding is short of its count, once joinPadding has put
	// its lines in front of readerResults'.
	padNotices []Notice
}

// pageStream is one instance a page reads: resolveScope's stream, its row in the file,
// the page's handle on its syncer, its share of the query's limits, which the handle's
// demands spend, and its far bound, nil for none. padSyncer and padLimits are the same
// for the read of a first page's counted padding behind, nil on any other page.
type pageStream struct {
	stream
	row    int64
	syncer *logsync.Handle
	limits *kubelet.Limits
	far    *logstore.Pos
	// unserved is what the caller already knows of the stream's previous log
	// (reader.unserved), nil on a page of Fetch.
	unserved *unservedLog
	// catchingUp is a stream of a tail's catch-up page (reader.catchingUp).
	catchingUp bool

	padSyncer *logsync.Handle
	padLimits *kubelet.Limits
}

// keepLine is the page's test of a line: the grep inside the range, and every line in
// the padding.
func (spec pageSpec) keepLine(ts int64, message string) bool {
	w := spec.cursor.window
	if (w.Before != Padding{} || w.After != Padding{}) && w.sideOf(ts) != sideRange {
		return true
	}
	return logline.Matches(spec.grep, message)
}

// takeSyncers files the streams' rows through the registry and takes each one's syncer
// for a caller of its own: backend, tries, and a share of one query's limits, quota
// divided among the instances it reads. It takes none for an instance the cursor
// excludes, which the page then never reads (G29), but files its row all the same: the
// store trims a restart's lines by both instances' rows, so a mirror's lines of an
// excluded instance filed under the one before it are still dropped. A view whose every
// instance it excludes is an error (viewExcluded). Each stream's far bound is the
// cursor's. It keeps what it took in streams, in G11's order of instances, as it goes,
// so release gives back a failed call's too. The scope's reading of the mirror has
// ended: a reading holds one of the mirror's connections.
//
// A first page that reads both ways takes a second handle on each syncer for its
// padding's read, with limits of its own: padQuotaShare of quota, which the range's
// read cannot spend (G3, G24).
func (pq *pageQuery) takeSyncers(ctx context.Context, backend kubelet.Backend, tries logsync.Tries, quota kubelet.Quota) error {
	if len(pq.resolved.streams) == 0 {
		return nil
	}
	streams := slices.SortedFunc(slices.Values(pq.resolved.streams), compareStreams)
	read := 0
	for _, st := range streams {
		if !pq.cursor.excludes(st) {
			read++
		}
	}
	if read == 0 {
		return pq.viewExcluded(streams)
	}
	rows := make([]logstore.Stream, len(streams))
	for i, st := range streams {
		rows[i] = st.fileRow()
	}
	ids, err := pq.reg.PutStreams(ctx, rows)
	if err != nil {
		return err
	}
	var padLimits []*kubelet.Limits
	if pq.bothWays {
		padQuota := quota
		padQuota.Query = quota.Query / padQuotaShare
		quota.Query -= padQuota.Query
		padLimits = kubelet.QueryLimits(padQuota, read)
	}
	limits := kubelet.QueryLimits(quota, read)
	far := pq.cursor.far()
	for i, st := range streams {
		if pq.cursor.excludes(st) {
			continue
		}
		l := limits[len(pq.streams)]
		h, err := pq.reg.Handle(ids[i], st.syncerInstance(), logsync.Caller{Backend: backend, Limits: l, Tries: tries, Move: pq.move})
		if err != nil {
			return err
		}
		// Kept before the second handle is taken, so release gives back the first.
		pq.streams = append(pq.streams, pageStream{stream: st, row: ids[i], syncer: h, limits: l, far: far})
		if padLimits == nil {
			continue
		}
		ps := &pq.streams[len(pq.streams)-1]
		ps.padLimits = padLimits[len(pq.streams)-1]
		if ps.padSyncer, err = pq.reg.Handle(ids[i], st.syncerInstance(), logsync.Caller{Backend: backend, Limits: ps.padLimits, Tries: tries, Move: pq.move}); err != nil { // coverage:ignore the registry closes between a stream's two handles only in a race
			return err
		}
	}
	return nil
}

// padQuotaShare is the part of a page's download budget kept for the read of a first
// page's counted padding behind: one in padQuotaShare.
const padQuotaShare = 4

// release gives back each stream's syncers.
func (pq *pageQuery) release() {
	for _, ps := range pq.streams {
		ps.syncer.Release()
		if ps.padSyncer != nil {
			ps.padSyncer.Release()
		}
	}
}

// readers is one reader per stream, each from its own place in the cursor. Each gives
// back its stream's share of the query's limits once it returns (sharingReader).
func (pq *pageQuery) readers() []lineReader {
	out := make([]lineReader, len(pq.streams))
	for i, ps := range pq.streams {
		out[i] = sharingReader{limits: ps.limits, lineReader: pq.reader(ps, pq.cursor.dir)}
	}
	return out
}

// reader is ps's reader going dir from its place in the cursor. Going the page's way
// it stops at the stream's far bound, or takes the counted padding ahead (padCount).
// Going the other way it reads a first page's counted padding behind (readBothWays),
// from the range's bound, over the padding's own handle and walk budget, which the
// range's reads cannot spend. A reader going newer looks back
// for the hole before its first line, from a position too (readerStart.lookFrom): a
// page turned back gives again a line whose hole its own walk may not have crossed.
func (pq *pageQuery) reader(ps pageStream, dir logline.Direction) *reader {
	start := pq.cursor.startOf(ps.stream)
	if dir != pq.cursor.dir {
		start = readerStart{at: logline.StreamPos(pq.cursor.start, ps.instanceCursor(), pq.cursor.dir)}
	}
	r := &reader{
		file:       pq.reg.File(),
		syncer:     ps.syncer,
		st:         ps.stream,
		row:        ps.row,
		at:         start.at,
		from:       start.from,
		hole:       start.hole,
		dir:        dir,
		keep:       pq.keep,
		budget:     pq.budget,
		lookBytes:  pq.lookBytes,
		unserved:   ps.unserved,
		catchingUp: ps.catchingUp,
	}
	if dir == logline.Newer {
		r.lookFrom = start.lookFrom()
	}
	w := pq.cursor.window
	if dir != pq.cursor.dir {
		r.syncer, r.far, r.budget = ps.padSyncer, pq.cursor.farIn(dir, w.counted(dir)), pq.padBudget
	} else {
		r.far = ps.far
		if owed := pq.cursor.owedIn(dir); owed > 0 {
			r.pad = &padCount{beyond: func(ts int64) bool { return w.sideOf(ts) == sideIn(dir) }, left: owed}
		}
	}
	if pq.covering != nil {
		r.syncer = pq.covering(ps.row, r.syncer)
	}
	r.past = pq.past(r)
	return r
}

// past is whether the instance r reads has nothing for the page: a previous one that
// finished before the stretch r reads. Going newer, that is before r's start, or a
// place its pages passed (pageCursor.pastNewer). Going older, it is before r's far
// bound. A tail catches up no instance it is past (tail.past), so none of a catch-up
// page's is.
func (pq *pageQuery) past(r *reader) bool {
	if r.catchingUp {
		return false
	}
	if r.dir == logline.Newer {
		return pq.cursor.pastNewer(r.st, r.at, pq.resolved.streams, len(pq.req.Seen) > 0)
	}
	end, ok := finishedBy(r.st)
	return ok && r.far != nil && r.far.TS >= end
}

// finishedBy is the moment st, a previous instance, had finished by: the end of the
// second its container finished in, where the store's trim cuts it (G22). It is false
// for any other instance, and where the pod's status does not say.
func finishedBy(st stream) (int64, bool) {
	if st.ask() != askPrevious || st.finishedAt == 0 {
		return 0, false
	}
	return logstore.FinishedBy(st.finishedAt), true
}

// pastNewer is whether a read of st going newer from at has nothing to read: st is a
// previous instance that finished before at, or before a line the pages passed of a
// later instance of its container among streams.
//
// A line the caller holds of a later instance is no such proof: a live tail sends a
// later instance's lines while an earlier one's are to come (G15). So no later instance
// counts where the request has Seen (seen), and a position an earlier request's Seen
// left in c, one with neither a sum nor a cut, counts in none.
func (c pageCursor) pastNewer(st stream, at logstore.Pos, streams []stream, seen bool) bool {
	end, ok := finishedBy(st)
	if !ok {
		return false
	}
	if at.TS >= end {
		return true
	}
	return !seen && slices.ContainsFunc(streams, func(later stream) bool {
		p, ok := c.positions[keyOf(later)]
		passed := ok && (p.hasSum || p.atCut)
		return passed && keyOf(later).ContainerKey == keyOf(st).ContainerKey && later.age() > st.age() && p.Pos().TS >= end
	})
}

// sharingReader is a page's reader of one stream, which reads no more for the page once
// next returns: it then gives back to the query's pool what the stream's limits hold,
// so the streams still reading may spend it.
type sharingReader struct {
	lineReader
	limits *kubelet.Limits
}

func (r sharingReader) next(ctx context.Context, n int) (readerResult, error) {
	defer r.limits.Ended()
	return r.lineReader.next(ctx, n)
}

// collectLines runs one reader per stream and keeps how each went (readerResults). A
// reader walks the file's saved lines and has its syncer read each gap from the
// cluster. A first page whose counted padding lies behind it reads both ways
// (readBothWays).
func (pq *pageQuery) collectLines(ctx context.Context) error {
	if pq.bothWays {
		return pq.readBothWays(ctx)
	}
	readerResults, err := pq.readAll(ctx, pq.readers())
	if err != nil {
		return err
	}
	pq.readerResults = readerResults
	return nil
}

// readBothWays reads a first page whose counted padding lies behind it both ways from
// the range's bound it starts at, one reader per stream each way (G3): the range the
// page's way, as readers does, and the padding the other, each stream's reader taking
// the padding's count. Both share the page's resolve of the scope, so they read the
// same streams. Each has limits of its own (takeSyncers), which its readers share as
// they end. The reads going newer run first, so each read going older sizes its windows
// from the lines they saved, and links up to the first line the one going newer found
// of its instance (reader.up): the file then holds one span across the bound. An
// instance whose first read excludes it is read no more. It keeps the range's reads as
// readerResults, with the padding's lines in front (joinPadding).
func (pq *pageQuery) readBothWays(ctx context.Context) error {
	dir := pq.cursor.dir
	count := pq.cursor.window.counted(dir.Back())
	// read reads every stream going way. before is the results of the read that ran
	// first, nil for that read itself.
	read := func(way logline.Direction, before []readerResult) ([]readerResult, error) {
		lineReaders := make([]lineReader, len(pq.streams))
		for i, ps := range pq.streams {
			r := pq.reader(ps, way)
			var lr lineReader = r
			limits := ps.limits
			if way != dir {
				lr, limits = countReader{lineReader: r, n: count}, ps.padLimits
			}
			if before != nil {
				if before[i].first != nil {
					r.up = &before[i].first.Pos
				}
				if _, excluded := before[i].exclusion(); excluded {
					lr = endedReader{st: r.st, stop: stop{kind: before[i].stop.kind, cause: before[i].stop.cause}}
				}
			}
			lineReaders[i] = sharingReader{limits: limits, lineReader: lr}
		}
		return pq.readAll(ctx, lineReaders)
	}
	newer, err := read(logline.Newer, nil)
	if err != nil {
		return err
	}
	older, err := read(logline.Older, newer)
	if err != nil {
		return err
	}
	pq.readerResults, pq.padResults = newer, older
	if dir == logline.Older {
		pq.readerResults, pq.padResults = older, newer
	}
	pq.joinPadding()
	return nil
}

// countReader is a reader that takes n lines whatever its caller asks: a first page's
// padding behind takes its count.
type countReader struct {
	lineReader
	n int
}

func (r countReader) next(ctx context.Context, _ int) (readerResult, error) {
	return r.lineReader.next(ctx, r.n)
}

// endedReader is the reader of an instance a page reads no more: it gives no line, and
// stops as the read that excluded the instance did, at no edge of its own.
type endedReader struct {
	st   stream
	stop stop
}

func (r endedReader) next(context.Context, int) (readerResult, error) {
	return readerResult{st: r.st, stop: r.stop}, nil
}

// readAll runs readers side by side, each until it has the page's lines plus one, and
// answers how each went, in the readers' order. A reader's error or panic fails the
// page and cancels the readers still going, as ctx's end does; a reader that has its
// lines cancels none. The page's error is the first reader's to fail where that is
// fatal (fatalOf), else ctx's where ctx has ended, else the first reader's to fail. It takes its readers so a test scripts them.
func (pq *pageQuery) readAll(ctx context.Context, readers []lineReader) ([]readerResult, error) {
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([]readerResult, len(readers))
	panics := make([]any, len(readers))
	var (
		firstErr error
		failed   sync.Once
	)
	var wg sync.WaitGroup
	for i, r := range readers {
		wg.Go(func() {
			// A panic on a reader's goroutine is raised again on the caller's, as the
			// call's own would be.
			defer func() {
				if p := recover(); p != nil {
					panics[i] = p
					cancel()
				}
			}()
			res, err := r.next(readCtx, pq.req.PageSize+1)
			if err != nil {
				// The first error is the page's: the readers it cancelled answer readCtx's.
				failed.Do(func() { firstErr = err })
				cancel()
				return
			}
			results[i] = res
		})
	}
	wg.Wait()
	for _, p := range panics {
		if p != nil {
			panic(p)
		}
	}
	// A fatal failure a reader met first is the page's error though ctx has ended
	// since, as it is a demand's.
	if fatalOf(firstErr) != nil {
		return nil, firstErr
	}
	// The caller's context ending is the page's error, whatever else a reader answered
	// as it stopped.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return results, nil
}

// cut is the page's lines: the readers' lines merged by time, cut at the nearest Cut
// or Replaced stop, to the page size and to the byte caps, each message capped. at is
// where the page ends in the merge, the farthest place any reader may go on from, nil
// when no stop, size or cap cut it. A Failed stop does not cut the page (G30). Its
// notices name what is new on the page: a container cut by a loud second, a previous
// log the node removed and a first line over the page's byte cap. excludeStopped adds
// the instances the page excludes, and holesLeft a hole no line carried.
//
// The page ends at the last line its counted padding ahead owes, or at the edge a first
// page found of the padding ahead (cutAtEdge): either is the window's end. On a first
// page its counted padding behind comes first, with its notices (joinPadding). A
// counted Before that the page finds short says padding-short (G3, G4).
func (pq *pageQuery) cut() (records []logline.Record, at *mergePlace, notices []Notice) {
	records, at, notices, capped := pq.cutLines()
	return records, at, slices.Concat(notices, pq.unserved(records), capped)
}

// cutLines is cut with the notices that name a previous log (unserved) left out: a
// tail names such a log itself, once. capped is the notices of first lines over the
// byte cap, which a page gives last.
func (pq *pageQuery) cutLines() (records []logline.Record, at *mergePlace, notices, capped []Notice) {
	dir := pq.cursor.dir
	runs := make([][]logline.Record, len(pq.readerResults))
	for i, rr := range pq.readerResults {
		runs[i] = rr.records
	}
	records = mergeLines(runs, dir, pq.req.PageSize+1)
	records, at = cutAtStops(records, pq.readerResults, dir)
	records = pq.cursor.cutAtCount(records)
	records, pastEdge := pq.cursor.cutAtEdge(records, pq.readerResults, pq.resolved.streams)
	ranks := ranksOf(pq.readerResults)
	if len(records) > pq.req.PageSize {
		records = records[:pq.req.PageSize]
		at = new(mergePlaceOf(ranks, records[len(records)-1]))
	}
	kept, capped := capPage(records, pq.req.MaxMessageBytes, pq.req.MaxPageBytes, pq.req.ForModel)
	if len(kept) < len(records) {
		at = new(mergePlaceOf(ranks, kept[len(kept)-1]))
	}
	padNotices := pq.padNotices
	owed := pq.cursor.owedIn(dir)
	ahead, _ := pq.cursor.paddingIn(kept)
	endsWindow := pastEdge && len(kept) == len(records) || owed > 0 && ahead == owed
	if endsWindow {
		// What a reader read past the window's end is past it.
		at = nil
	} else if owed > 0 && at == nil && dir == logline.Older && pq.readToEnd() {
		padNotices = append(slices.Clone(padNotices), paddingShort())
	}
	return kept, at, slices.Concat(padNotices, pq.tooLoud(at)), capped
}

// unserved is the stream-skipped notice of each previous log a reader found the
// cluster no longer serves, its message the reader's cause, on the page that reaches
// where the log broke off (G22): records, the page's lines, hold a line the reader read
// past that place, or every line it read where it read to the log's end or its far
// bound. A page that stops short of the place names none: the next page's reader meets
// it again. A first page's read of its counted padding behind names the log on its own
// (joinPadding), where the page is not past the instance that way.
func (pq *pageQuery) unserved(records []logline.Record) []Notice {
	shown := countByInstance(records)
	var notices []Notice
	for i, rr := range pq.readerResults {
		if rr.unserved == nil || rr.past || pq.padResults != nil && pq.padResults[i].unserved != nil && !pq.padResults[i].past {
			continue
		}
		n := shown[keyOf(rr.st)]
		crossed := n > 0 && comparePosIn(pq.cursor.dir, rr.passed[n-1].Pos, rr.unserved.at) > 0
		ended := n == len(rr.records) && (rr.stop.kind == stopEnd || rr.stop.kind == stopFar)
		if crossed || ended {
			notices = append(notices, unservedNotice(rr.st, rr.unserved))
		}
	}
	return notices
}

// unservedNotice is the stream-skipped notice of u, st's previous log, which the
// cluster no longer serves.
func unservedNotice(st stream, u *unservedLog) Notice {
	key := st.lineKey()
	// Only a previous log's request ends so, and a restart can outrun the resolve st
	// is from.
	key.Previous = true
	return Notice{Code: refusal.CodeStreamSkipped, Message: u.cause.Error(), Stream: &key}
}

// readToEnd is whether every reader reached the end of its window or its instance's
// lines, or stopped in a way that excludes it.
func (pq *pageQuery) readToEnd() bool {
	return !slices.ContainsFunc(pq.readerResults, func(rr readerResult) bool {
		_, excluded := rr.exclusion()
		return rr.stop.kind != stopFar && rr.stop.kind != stopEnd && !excluded
	})
}

// paddingShort is the notice of a counted Before that found fewer lines than it asked
// for: the window starts at the oldest line the view can read (G4).
func paddingShort() Notice {
	return Notice{Code: refusal.CodePaddingShort, Message: "the view holds fewer lines before since than the padding asks for"}
}

// joinPadding puts a first page's counted padding behind in front of each stream's
// range (readBothWays), and gives the cursor what it found of it. The padding is the
// count's lines nearest the bound across the streams (G3). Its farthest line is the
// window's edge that way, or the range's bound where it holds none. A Before that comes
// up short of its count with no cut says padding-short (G4); an After owes the rest,
// has no edge yet, and the page stands behind the lines it found (passedIn, G5).
//
// A read that stopped short of the count, for any reason but its log's end, ends the
// padding there, and no page reads past it (paddingStop). The padding ends at the stop
// nearest the bound, and the page says why of that one alone (paddingCut: G20, G23,
// G24, G26). A previous log the cluster no longer serves is named too (G22).
func (pq *pageQuery) joinPadding() {
	back := pq.cursor.dir.Back()
	count := pq.cursor.window.counted(back)
	pads := slices.Clone(pq.padResults)
	runs := make([][]logline.Record, len(pads))
	for i, pr := range pads {
		runs[i] = pr.records
		pads[i].stop = pq.paddingStop(pr, pq.readerResults[i])
	}
	padding, cut := cutAtStops(mergeLines(runs, back, count), pads, back)
	owes := false
	switch {
	// A cut past the count's last line leaves out none of the padding.
	case len(padding) == count:
	case cut != nil:
		pq.padNotices = []Notice{paddingCut(pq.padResults[cut.rank])}
	case back == logline.Older:
		pq.padNotices = []Notice{paddingShort()}
	default:
		owes = true
	}
	if owes {
		pq.cursor = pq.cursor.withPassed(back, len(padding))
	} else {
		pq.cursor.padEdge = &paddingEdge{after: back == logline.Newer}
		if len(padding) > 0 {
			pq.cursor.padEdge.line = new(logline.CursorOf(padding[len(padding)-1]))
		}
	}
	taken := countByInstance(padding)
	for i, pr := range pq.padResults {
		if pr.unserved != nil && !pr.past {
			pq.padNotices = append(pq.padNotices, unservedNotice(pr.st, pr.unserved))
		}
		pq.readerResults[i] = joinedResult(pr, pq.readerResults[i], taken[keyOf(pr.st)], back)
	}
}

// paddingStop is how pr, one stream's read of a first page's counted padding behind,
// stops the padding, rr being the stream's read of the range. A read that failed, or
// that the cluster denied, cuts the padding where it stopped, or at the range's bound
// where it proved nothing: the page may not exclude its instance, and the next page
// reads away from the failure, so nothing else would say the padding lacks its lines.
// An instance neither read found a line of is excluded by this page, and cuts nothing
// (G26).
func (pq *pageQuery) paddingStop(pr, rr readerResult) stop {
	if _, excluded := pr.exclusion(); !excluded {
		return pr.stop
	}
	if len(pr.records) == 0 && len(rr.records) == 0 {
		return stop{kind: stopEnd}
	}
	edge := pr.stop.edge
	if edge == nil {
		edge = new(pq.cursor.startOf(pr.st).at)
	}
	return stop{kind: stopCut, edge: edge, cause: pr.stop.cause}
}

// paddingCut is the notice of a counted padding that pr's read ended short of its
// count: the padding ends there (G3). A loud second is named as on any page (G23). A
// read that failed is padding-short with the failure's reason and its container (G26),
// a restart padding-short with its container (G20), and a limit padding-short with the
// reason read-limit (G24).
func paddingCut(pr readerResult) Notice {
	if l, loud := errors.AsType[kubelet.LoudSecond](pr.stop.cause); loud {
		return loudSecondNotice(pr.st, l)
	}
	if pr.stop.kind == stopReplaced {
		return Notice{Code: refusal.CodePaddingShort, Message: "the padding ends where this container restarted", Stream: new(pr.st.lineKey())}
	}
	if e, excluded := pr.exclusion(); excluded {
		return Notice{Code: refusal.CodePaddingShort, Message: "the padding ends where this container's read failed: " + e.Message, Stream: new(e.Stream), Reason: e.Reason}
	}
	return Notice{Code: refusal.CodePaddingShort, Message: "the page's read limits ended the padding before its count", Reason: refusal.CodeReadLimit}
}

// joinedResult is rr, a first page's read of one stream's range, with the take lines
// nearest the bound of pr, its read of the padding behind going back, in front: as if
// one reader had read the stream from the padding's edge. An instance pr's read alone
// excludes stops as pr did. The page is past the instance only where both reads are.
func joinedResult(pr, rr readerResult, take int, back logline.Direction) readerResult {
	out := rr
	out.past = rr.past && pr.past
	_, rangeExcluded := rr.exclusion()
	if _, excluded := pr.exclusion(); excluded && !rangeExcluded {
		out.stop = pr.stop
	}
	if take == 0 {
		return out
	}
	records, passed := slices.Clone(pr.records[:take]), slices.Clone(pr.passed[:take])
	slices.Reverse(records)
	slices.Reverse(passed)
	out.records, out.passed = append(records, rr.records...), append(passed, rr.passed...)
	out.first = &pr.passed[take-1]
	if out.last == nil {
		out.last = &pr.passed[0]
	}
	// Oldest first: the padding lies older than the range when its read went older.
	older, newer := pr.chunks, rr.chunks
	if back == logline.Newer {
		older, newer = newer, older
	}
	out.chunks = slices.Concat(older, newer)
	return out
}

// tooLoud is the stream-skipped notice of each instance the page leaves a loud second
// of, its message the stop's cause, and none for a page that ends anywhere else (G23):
//
//   - the instance whose loud second is the page's cut at;
//   - going older, an instance whose loud second holds at, another reader's. It goes on
//     from at, inside the second, and a read that ends there counts only the bytes
//     below, so it may not meet the limit again.
//
// A loud second past the cut is named by the page that reaches it, where its reader
// meets the stop again, so no notice repeats.
func (pq *pageQuery) tooLoud(at *mergePlace) []Notice {
	if at == nil {
		return nil
	}
	var notices []Notice
	for rank, rr := range pq.readerResults {
		loud, ok := errors.AsType[kubelet.LoudSecond](rr.stop.cause)
		if !ok || rr.stop.kind != stopCut {
			continue
		}
		second := loud.At.UnixNano()
		inside := pq.cursor.dir == logline.Older && second <= at.pos.TS && at.pos.TS < second+int64(time.Second)
		if rank == at.rank && *rr.stop.edge == at.pos || rank != at.rank && inside {
			notices = append(notices, loudSecondNotice(rr.st, loud))
		}
	}
	return notices
}

// loudSecondNotice is the stream-skipped notice of st's instance, which a page leaves the
// loud second of.
func loudSecondNotice(st stream, loud kubelet.LoudSecond) Notice {
	return Notice{Code: refusal.CodeStreamSkipped, Message: loud.Error(), Stream: new(st.lineKey()), Reason: refusal.CodeTooLoud}
}

// excludeStopped excludes the instance of each reader that stopped Failed, as
// read-failed, or that the cluster denied, as denied (G27). It adds each to the
// cursor's exclusions and answers its stream-excluded notice, in the readers' order.
// A reader that ended for another reason, the pod gone or the container not started,
// excludes nothing.
//
// records is the page's lines. An instance with a line the page left out is not
// excluded, or that line would never be shown: the next page gives it and meets the
// failure (G26).
//
// A view whose every instance now, streams as the page resolved them again after its
// reads, is then excluded is an error (viewExcluded), which records no exclusion, only
// where the page shows no line: a page with lines is a useful answer, and so is the
// cursor to an instance that joined the view during the reads (G35). An instance the
// page is past counts for neither side: a view of past instances alone is an empty
// page.
func (pq *pageQuery) excludeStopped(records []logline.Record, streams []stream) ([]Notice, error) {
	shown := countByInstance(records)
	var made []Exclusion
	var notices []Notice
	for _, rr := range pq.readerResults {
		if shown[keyOf(rr.st)] < len(rr.records) {
			continue
		}
		if e, ok := rr.exclusion(); ok {
			made = append(made, e)
			notices = append(notices, excludedNotice(e))
		}
	}
	pq.cursor.excluded = mergeExclusions(pq.cursor.excluded, made)
	if len(records) == 0 {
		past := func(st stream) bool {
			return slices.ContainsFunc(pq.readerResults, func(rr readerResult) bool { return rr.past && keyOf(rr.st) == keyOf(st) })
		}
		if err := pq.viewExcluded(slices.DeleteFunc(slices.Clone(streams), past)); err != nil {
			return nil, err
		}
	}
	return notices, nil
}

// viewExcluded is the error of a view, streams its instances, whose every instance the
// cursor excludes, nil while it reads one, or holds none: unauthorized where the
// cluster denied each, else read-failed, naming each. An exclusion does not carry
// previous, so each is named as streams resolve it, in G11's order (G35).
func (pq *pageQuery) viewExcluded(streams []stream) error {
	reads := func(st stream) bool { return !pq.cursor.excludes(st) }
	if len(streams) == 0 || slices.ContainsFunc(streams, reads) {
		return nil
	}
	failed := func(e Exclusion) bool { return e.Reason != refusal.CodeDenied }
	if !slices.ContainsFunc(exclusionsIn(pq.cursor.excluded, streams), failed) {
		return refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view")
	}
	sorted := slices.SortedFunc(slices.Values(streams), compareStreams)
	names := make([]refusal.Stream, len(sorted))
	for i, st := range sorted {
		names[i] = st.lineKey()
	}
	return refusal.ReadFailed{
		Refusal: refusal.New(refusal.CodeReadFailed, "no container of this view could be read"),
		Streams: names,
	}
}

// stamp stamps, through the registry, the chunks records came from, and none a reader
// read past the page's cut: what one read beyond it is the next page's. A stamp the
// file refuses is logged and does not fail the page.
func (pq *pageQuery) stamp(ctx context.Context, records []logline.Record) {
	shown := countByInstance(records)
	var chunks []logstore.Chunk
	for _, rr := range pq.readerResults {
		passed := rr.passed[:shown[keyOf(rr.st)]]
		for _, c := range rr.chunks {
			if slices.ContainsFunc(passed, func(l logsync.PassedLine) bool {
				return c.From.Compare(l.Pos) <= 0 && l.Pos.Compare(c.To) <= 0
			}) {
				chunks = append(chunks, c)
			}
		}
	}
	if len(chunks) == 0 {
		return
	}
	if err := pq.reg.Stamp(ctx, chunks); err != nil {
		slog.Warn("logs: a page's chunks could not be stamped", "cacheID", pq.resolved.cacheID, "err", err)
	}
}

// nextCursors is the page's place after its readers' results and records, the lines
// the page shows, its cursors carrying handedOn (pageCursor.nextCursors).
func (pq *pageQuery) nextCursors(records []logline.Record, cut *mergePlace, viewMoved bool, handedOn []Exclusion, now time.Time) Page {
	return pq.cursor.nextCursors(pq.readerResults, records, cut, pq.req.Cursor == nil, viewMoved, handedOn, now)
}

// answer is the response: the request as it ran, the first page's clock, the page's
// place, its lines oldest first, its notices, never nil, and excluded, the exclusions
// in effect.
func (pq *pageQuery) answer(records []logline.Record, place Page, notices []Notice, excluded []Exclusion) FetchResponse {
	if pq.cursor.dir == logline.Older {
		slices.Reverse(records)
	}
	if notices == nil {
		notices = []Notice{}
	}
	return FetchResponse{Request: pq.req, ResolvedAt: pq.cursor.window.resolvedAt, Dir: pq.cursor.dir, Page: place, Records: records, Notices: notices, Excluded: excluded}
}
