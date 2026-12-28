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
// the first page's ResolvedAt.
func (s *Service) Fetch(ctx context.Context, id cluster.ClusterID, req FetchRequest) (resp FetchResponse, err error) {
	defer recoverUnbuilt(&err)

	// 1. Check the request.
	req, err = normalizeRequest(req)
	if err != nil {
		return FetchResponse{}, err
	}
	// 2. Decode or build the cursor.
	now := s.set.now()
	spec, err := pageSpecOf(req, now)
	if err != nil {
		return FetchResponse{}, err
	}
	// 3 to 5. Resolve the scope, claim the cluster and take the syncers.
	pq, done, err := s.acquirePageQuery(ctx, id, spec)
	if err != nil {
		return FetchResponse{}, err
	}
	defer done()
	// 6. Run one reader per stream, side by side, each from its own place in the cursor.
	if err := pq.collectLines(ctx); err != nil {
		return FetchResponse{}, err
	}
	// Resolve again, to see whether the view moved under the reads.
	current, viewMoved, err := s.viewMoved(ctx, id, spec, pq.resolved)
	if err != nil {
		return FetchResponse{}, err
	}
	// 7. Merge the readers' lines by time and cut the page.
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
	// 8. Work out the next cursors from where each reader stopped, within the cut. They
	// and the answer carry only the exclusions of instances still in the view (G31).
	handedOn := exclusionsIn(pq.cursor.excluded, current)
	place := pq.nextCursors(records, cutAt, viewMoved, handedOn, now)
	// 9. Answer.
	return pq.answer(records, place, notices, handedOn), nil
}

// acquirePageQuery resolves spec's scope, claims the cluster and takes each stream's
// syncer: steps 3 to 5 of Fetch. done gives back what the query holds. An error or a
// panic gives it back too.
func (s *Service) acquirePageQuery(ctx context.Context, id cluster.ClusterID, spec pageSpec) (*pageQuery, func(), error) {
	// 3. Resolve the scope inside one reading of the mirror. This gives the streams.
	resolved, err := resolveScope(ctx, s.clusters, id, spec.req.ServerUID, spec.cursor.scope, false)
	if err != nil {
		return nil, nil, err
	}
	if resolved.noNodes != nil {
		return nil, nil, resolved.noNodes
	}
	// 4. Take a claim on the cluster, pinned to the page's server.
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
	// 5. File the streams' rows and take each one's syncer.
	reg, err := s.registry(id, resolved.cacheID, resolved.serverUID)
	if err != nil {
		return nil, nil, err
	}
	budget := &walkBudget{}
	budget.left.Store(s.set.walkBudget)
	// The page answers and hands on only the exclusions still in effect (G31).
	spec.cursor.excluded = exclusionsIn(spec.cursor.excluded, resolved.streams)
	pq = &pageQuery{pageSpec: spec, resolved: resolved, reg: reg, keep: spec.keepLine, budget: budget, lookBytes: s.set.lookBytes}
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
	// grep is the scope's Grep compiled, nil for none.
	grep *regexp.Regexp
}

// pageSpecOf is req, as normalizeRequest answered it, as it runs at now: its cursor is
// req's Cursor decoded, or a first page's, either with Seen merged in and with req's
// exclusions merged with its own. A grep that does not compile is bad-grep.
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
	if len(req.Seen) > 0 {
		if c, err = c.withSeen(req.Seen); err != nil { // coverage:ignore step 10 builds Seen
			return pageSpec{}, err
		}
	}
	excluded := make([]Exclusion, len(req.Excluded))
	for i, s := range req.Excluded {
		if excluded[i], err = decodeExclusion(s); err != nil {
			return pageSpec{}, err
		}
	}
	c.excluded = mergeExclusions(c.excluded, excluded)
	grep, err := logline.CompileGrep(c.scope.Grep)
	if err != nil {
		return pageSpec{}, err
	}
	req.Scope, req.Window = c.scope, c.window.Window
	return pageSpec{req: req, cursor: c, grep: grep}, nil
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
// (tail.catchUp).
type pageQuery struct {
	pageSpec
	resolved resolvedScope
	// reg is the log file's registry: the readers' file, and what stamps the chunks
	// the page read.
	reg *logsync.Registry
	// streams is one per stream of resolved, in G11's order of instances
	// (compareStreams), once takeSyncers returns. The readers, the merge and the cursor
	// read that one order.
	streams []pageStream
	// keep is the page's test of a line. It decides what fills the page; every line a
	// read returns is written.
	keep      func(ts int64, message string) bool
	budget    *walkBudget
	lookBytes int64
	// readerResults is how each stream's reader went, in the streams' order, once
	// collectLines returns.
	readerResults []readerResult
}

// pageStream is one instance a page reads: resolveScope's stream, its row in the file,
// the page's handle on its syncer, its share of the query's limits, which the handle's
// demands spend, and its far bound, nil for none.
type pageStream struct {
	stream
	row    int64
	syncer *logsync.Handle
	limits *kubelet.Limits
	far    *logstore.Pos
}

// keepLine is the page's test of a line: the grep inside the range, and every line in
// the padding.
func (spec pageSpec) keepLine(ts int64, message string) bool {
	w := spec.cursor.window
	if (w.Before != Padding{} || w.After != Padding{}) && w.side(ts) != sideRange {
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
	limits := kubelet.QueryLimits(quota, read)
	far := pq.cursor.far()
	for i, st := range streams {
		if pq.cursor.excludes(st) {
			continue
		}
		l := limits[len(pq.streams)]
		h, err := pq.reg.Syncer(ids[i], st.syncerInstance(), logsync.Caller{Backend: backend, Limits: l, Tries: tries})
		if err != nil {
			return err
		}
		pq.streams = append(pq.streams, pageStream{stream: st, row: ids[i], syncer: h, limits: l, far: far})
	}
	return nil
}

// release gives back each stream's syncer.
func (pq *pageQuery) release() {
	for _, ps := range pq.streams {
		ps.syncer.Release()
	}
}

// readers is one reader per stream, each from its own place in the cursor. Each gives
// back its stream's share of the query's limits once it returns (sharingReader).
func (pq *pageQuery) readers() []lineReader {
	out := make([]lineReader, len(pq.streams))
	for i, ps := range pq.streams {
		start := pq.cursor.startOf(ps.stream)
		out[i] = sharingReader{limits: ps.limits, lineReader: &reader{
			file:      pq.reg.File(),
			syncer:    ps.syncer,
			st:        ps.stream,
			row:       ps.row,
			at:        start.at,
			from:      start.from,
			hole:      start.hole,
			dir:       pq.cursor.dir,
			far:       ps.far,
			keep:      pq.keep,
			budget:    pq.budget,
			lookBytes: pq.lookBytes,
		}}
	}
	return out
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
// cluster.
func (pq *pageQuery) collectLines(ctx context.Context) error {
	readerResults, err := pq.readAll(ctx, pq.readers())
	if err != nil {
		return err
	}
	pq.readerResults = readerResults
	return nil
}

// readAll runs readers side by side, each until it has the page's lines plus one, and
// answers how each went, in the readers' order. A merge that has its lines cancels the
// readers still going. A fatal answer, a failure of the file or ctx's end fails the
// page and cancels the other readers. It takes its readers so a test scripts them.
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
			// A panic on a reader's goroutine would end the process: it goes on from the
			// caller's, which recoverUnbuilt guards.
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
	// A panic of code that is built goes first: recoverUnbuilt turns the other kind
	// into an error, which would hide it.
	for _, p := range panics {
		if p != nil && !isUnbuilt(p) {
			panic(p)
		}
	}
	for _, p := range panics {
		if p != nil {
			panic(p)
		}
	}
	// The caller's context ending is the page's error, whatever a reader answered as
	// it stopped.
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
// log the node removed, a first line over the page's byte cap, and on the window's
// last page a hole no line carried. excludeStopped adds the instances the page
// excludes.
func (pq *pageQuery) cut() (records []logline.Record, at *mergePlace, notices []Notice) {
	for _, rr := range pq.readerResults {
		if rr.hole != nil {
			panic("not implemented: step 11") // coverage:ignore step 11 builds holes
		}
	}
	dir := pq.cursor.dir
	runs := make([][]logline.Record, len(pq.readerResults))
	for i, rr := range pq.readerResults {
		runs[i] = rr.records
	}
	records = mergeLines(runs, dir, pq.req.PageSize+1)
	records, at = cutAtStops(records, pq.readerResults, dir)
	ranks := ranksOf(pq.readerResults)
	if len(records) > pq.req.PageSize {
		records = records[:pq.req.PageSize]
		at = new(mergePlaceOf(ranks, records[len(records)-1]))
	}
	kept, notices := capPage(records, pq.req.MaxMessageBytes, pq.req.MaxPageBytes, pq.req.ForModel)
	if len(kept) < len(records) {
		at = new(mergePlaceOf(ranks, kept[len(kept)-1]))
	}
	return kept, at, append(pq.tooLoud(at), notices...)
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
			notices = append(notices, Notice{Code: refusal.CodeStreamSkipped, Message: loud.Error(), Stream: new(rr.st.lineKey()), Reason: refusal.CodeTooLoud})
		}
	}
	return notices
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
// cursor to an instance that joined the view during the reads (G35).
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
		if err := pq.viewExcluded(streams); err != nil {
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
	return pq.cursor.nextCursors(pq.readerResults, records, cut, viewMoved, handedOn, now)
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
	return FetchResponse{Request: pq.req, ResolvedAt: pq.cursor.window.resolvedAt, Page: place, Records: records, Notices: notices, Excluded: excluded}
}
