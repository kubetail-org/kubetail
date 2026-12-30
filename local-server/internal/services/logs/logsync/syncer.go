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

// Package logsync reads container instances' logs from the kubelet into a log file.
// Each instance has one syncer: the only code that asks the kubelet for the instance's
// log, and the only code that writes its lines and chunks. A reader in logs walks the
// file and, at a gap, sends the syncer a Demand through its Handle.
package logsync

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// Instance names one container instance: one start of one container of one pod. It
// never changes, so every caller of a row brings the same one.
type Instance struct {
	Namespace     string
	PodName       string
	PodUID        string
	ContainerName string
	ContainerID   string
}

// Locate finds in the mirror how the kubelet serves inst now: its log, with Previous
// set once the container has restarted, or false when no request serves it. The
// kubelet names no instance, so a syncer locates before each GET and again before each
// write. A read whose log moved between the two writes nothing and ends Replaced. A
// backward read sends several GETs, and locates before each.
type Locate func(ctx context.Context, inst Instance) (kubelet.Log, bool, error)

// Caller is who a Handle's demands read for: a page or a tail.
type Caller struct {
	// Backend reads over the caller's claim on the cluster.
	Backend kubelet.Backend
	// Limits are what the caller's reads spend. A demand that finds its gap filled
	// spends nothing.
	Limits *kubelet.Limits
	// Tries is how a failed read is tried again.
	Tries Tries
}

// syncer reads one container instance's log into its row of the file. It serves its
// demands one at a time, and looks at the file again before each read, so a demand
// that waited behind another often ends Covered with no request. The follow is the one
// read that runs beside the queue.
type syncer struct {
	// reg is the syncer's registry: its file, its Locate, its OpenBackend and its
	// timing.
	reg  *Registry
	row  int64
	inst Instance
	// handles counts the handles and Followings not yet released, under reg.mu. A
	// syncer with none removes itself from the registry under reg.mu, so no caller
	// takes it as it ends, and one that a caller took meanwhile goes on.
	handles int
	queue   chan request
	// turns are run on the loop, each between two requests.
	turns chan func()
	// idle is told when the last handle is released: run then ends unless a caller
	// has taken another.
	idle chan struct{}
	// follow is the instance's live read, nil with none. It is stored under reg.mu,
	// beside handles, and read with no lock. followTurn, held while it holds a value,
	// makes its starts and its last release one at a time: a caller that comes during
	// a start joins it, and one that comes as it ends starts another once its chunk
	// has closed. A start waits for it under its ctx.
	follow     atomic.Pointer[follow]
	followTurn chan struct{}
	// done closes once run has returned.
	done chan struct{}
}

// errTailed is a demand the queue met in a follow's stretch. Cover answers it at the
// follow: no walk sees it, since a walk's second Covered demand at one place is its
// last.
var errTailed = errors.New("logsync: the demand stands in a follow's stretch")

// errSpent is the cause of a demand cut because its caller's limits are spent.
var errSpent = errors.New("logsync: the caller's limits are spent")

// request is one Cover call waiting for the loop. Its ctx ends its read. It names its
// handle, so what the read wrote held is the handle's even when its caller has left.
type request struct {
	ctx    context.Context
	h      *Handle
	d      Demand
	answer chan<- answer
}

// answer is how a request ended. panicked is what its read panicked with, which Cover
// raises again on its caller's goroutine.
type answer struct {
	o        Outcome
	err      error
	panicked any
}

func newSyncer(reg *Registry, row int64, inst Instance) *syncer {
	return &syncer{reg: reg, row: row, inst: inst, queue: make(chan request), turns: make(chan func()), followTurn: make(chan struct{}, 1), idle: make(chan struct{}, 1), done: make(chan struct{})}
}

// run serves one request at a time, until ctx ends or the syncer has no request, no
// follow and no handle. It holds the row (Store.Hold) for as long as it runs. For each
// request it finds the live gap the demand stands in as the file holds it now, and
// reads it forward or backward; a gap filled while the demand waited ends Covered with
// no request. A read that fails is tried again under the caller's Tries (tried). A
// failure of the file is the request's error.
func (s *syncer) run(ctx context.Context) {
	defer close(s.done)
	defer s.reg.file.Hold(s.row)()
	for {
		select {
		case req := <-s.queue:
			req.answer <- s.serve(ctx, req)
		case turn := <-s.turns:
			turn()
		case <-s.idle:
			if s.reg.removeIdle(s) {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// turn runs fn on the syncer's loop, between two requests, and returns once it has.
func (s *syncer) turn(ctx context.Context, fn func()) error {
	ran := make(chan struct{})
	select {
	case s.turns <- func() { defer close(ran); fn() }:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done: // coverage:ignore the loop takes the turn or ends, whichever its select picks as the registry closes
		return errSyncerEnded
	}
	<-ran
	return nil
}

// serve answers req. Its read ends with req's context or ctx, the registry's.
func (s *syncer) serve(ctx context.Context, req request) (a answer) {
	// A panic here would end the process: it goes on from the caller's goroutine.
	defer func() {
		if p := recover(); p != nil {
			a = answer{panicked: p}
		}
	}()
	readCtx, cancel := context.WithCancel(req.ctx)
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	a.o, a.err = s.tried(readCtx, req.h, req.d)
	return a
}

// cover reads what d asks for of the gap it stands in, as the file holds it now. A
// caller that has sent its GETs or spent its stream's bytes (kubelet.Limits.UsedUp)
// reads no gap: the demand ends Cut where it stands, at d.At, or where d.At is no line
// it read, the nearest cut place back from it (cutPlace).
//
// retry is whether a try of d has failed. A retry reads its gap all the same, and its
// limits cut the read past the line or the window they leave every read (G24). A
// retry cut where it stands could stand where its reader began, and the page would
// not move.
func (s *syncer) cover(ctx context.Context, h *Handle, d Demand, retry bool) (Outcome, error) {
	// next is the first place past d.At the demand's way.
	next := d.At.Next()
	if d.Dir == logline.Older {
		next = d.At.Prev()
	}
	held := false
	for {
		var chunks []logstore.Chunk
		var cov logstore.Coverage
		var gap logstore.Gap
		var inGap bool
		var e edges
		// Read before the file, so the file holds every line the follow saved up to it,
		// and no fill reads into its stretch.
		since := s.followSince()
		// One read of the file, so the gap and the lines at its edges are of one state.
		err := s.reg.file.Read(ctx, func(rd logstore.Reader) error {
			var err error
			chunks, err = rd.Chunks(s.row)
			cov = logstore.CoverageOf(chunks, true, since)
			gap, inGap = cov.GapAt(next)
			if err == nil && inGap && gap.Live() {
				e, err = edgesOf(rd, s.row, d, gap)
			}
			return err
		})
		if err != nil {
			return Outcome{}, err
		}
		// reaches is where the caller's walk goes on in a span.
		reaches := next
		out := Outcome{Ending: Covered}
		switch {
		case inGap && gap.BeforeBeginning && d.Dir == logline.Older:
			// Nothing to read, and no span to hold: the walk ends at the gap. The proof
			// ends it there though the janitor evicts the chunk marked at-beginning.
			out.prove(logstore.Oldest, next)
			return out, nil
		case inGap && gap.BeforeBeginning:
			// Nothing to read: the walk crosses to the span past the gap. The proof
			// carries it there though the janitor evicts the chunk marked at-beginning,
			// which can be another span's.
			reaches = *gap.Before
			out.prove(next, gap.Before.Prev())
		case inGap && gap.Lost:
			// Nothing to read, and no span to hold: another read found the gap lost, past
			// an instance's end or below a log's beginning, while the demand waited. The
			// walk crosses it, or ends at it, as the file now says.
			return out, nil
		case inGap && gap.Tailed:
			// A follow started past the demand's place after Cover looked.
			return Outcome{}, errTailed
		case inGap && !retry && h.caller.Limits.UsedUp():
			edge := d.At
			if e.from == nil {
				edge = cutPlace(d.At, d.Dir)
			}
			return Outcome{Ending: Cut, Edge: &edge, Cause: errSpent}, nil
		case inGap && d.Dir == logline.Older:
			return s.backward(ctx, h, d, e)
		case inGap:
			if gap.Tail != nil && (d.Far == nil || gap.Tail.Compare(*d.Far) < 0) {
				// The gap lies below a follow's start, which reads on past it.
				d.Far = gap.Tail
			}
			return s.forward(ctx, h, d, e)
		}
		if held {
			return out, nil
		}
		// The span is another read's, whose hold ends with its own caller's walk, so h
		// holds the span until its caller walks. The janitor may evict a chunk before
		// the hold: the file is read again under it.
		if s.reg.beforeHold != nil {
			s.reg.beforeHold()
		}
		h.hold(s.reg.file.HoldChunks(spanChunks(chunks, cov, reaches)...))
		held = true
	}
}

// cutPlace is the nearest place to p, back the way dir reads, that a cut which is no
// line can stand at: ordinal 0 or math.MaxInt of a timestamp, which a page cursor
// takes (position.atCut). A reader that stands at p has read every line up to it, so
// the lines between the two lie past the cut, and the next page gives them. Before the
// first moment a line can be stamped at, p is itself a cut place (beforeMoment).
func cutPlace(p logstore.Pos, dir logline.Direction) logstore.Pos {
	switch {
	case p.Ord == 0, p.Ord == math.MaxInt, p.TS == math.MinInt64 && p.Ord < 0:
		return p
	case dir == logline.Older && p.Ord < 0:
		return logstore.Pos{TS: p.TS}
	case dir == logline.Older:
		return logstore.Pos{TS: p.TS, Ord: math.MaxInt}
	case p.Ord < 0:
		return logstore.Pos{TS: p.TS - 1, Ord: math.MaxInt}
	}
	return logstore.Pos{TS: p.TS}
}

// spanChunks is the ids of the chunks that make the span of cov holding p. A place
// between two linked chunks is in neither, and the span holds it only while both stay.
func spanChunks(chunks []logstore.Chunk, cov logstore.Coverage, p logstore.Pos) []int64 {
	var ids []int64
	for _, sp := range cov.Spans {
		if sp.From.Compare(p) > 0 || p.Compare(sp.To) > 0 {
			continue
		}
		for _, c := range chunks {
			if c.From.Compare(sp.To) <= 0 && sp.From.Compare(c.To) <= 0 {
				ids = append(ids, c.ID)
			}
		}
	}
	return ids
}

// Handle is one caller's hold on an instance's syncer. Two callers of one instance
// share the syncer, and so its queue and its follow. The caller owes Release. A handle
// sends one demand at a time.
type Handle struct {
	s      *syncer
	caller Caller
	// mu guards held, released and follows.
	mu sync.Mutex
	// held lets go of the chunks the handle's demands wrote, nil with none.
	held     func()
	released bool
	// follows counts the handle's Followings not yet released, by follow: a hold on a
	// follow that ended is none on the one that took its place.
	follows map[*follow]int
}

// holds is whether the handle holds f.
func (h *Handle) holds(f *follow) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.follows[f] > 0
}

// holdFollow adds n to the handle's holds on f.
func (h *Handle) holdFollow(f *follow, n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.follows == nil {
		h.follows = map[*follow]int{}
	}
	if h.follows[f] += n; h.follows[f] == 0 {
		delete(h.follows, f)
	}
}

// Cover reads what d asks for and answers how it ended. Only a failure of the file, a
// fatal answer or ctx's end is an error. A demand whose ctx ends stops its read at the
// line it is on, and what it read is written. A read is never handed from one demand
// to the next.
//
// Every write is held (Store.WriteHeld) from its commit until the caller's Walked, so
// the janitor leaves lines no walk has read yet. Each write's hold goes to the handle
// as it commits (hold), a write before a failure included.
//
// A demand that stands in the follow's stretch, past what the follow has committed,
// sends no request and waits in no queue:
//
//   - The follow saves past the demand's place meanwhile: the queue serves it, as it
//     serves a demand below the follow's stretch. One the queue meets in the stretch,
//     a follow having started since Cover looked, is answered here in turn.
//   - The follow holds lines it has not saved that the demand reads toward: going
//     newer, past the demand's place. The demand waits once, until the follow has saved
//     what it had received when the demand came, then looks again as below. A line held
//     for two Timing.Flush intervals ends it Failed.
//   - Going older, the demand waits for the last line the follow held when it first
//     looked, whatever that line's place, then answers. A line received during the wait
//     is not waited for, one below the demand's place included.
//   - The follow is connected, and holds none the demand waits for: it ends Live at
//     once. Going older there is no live end, and it ends Covered instead, with the
//     stretch between the follow's last commit and the demand proved.
//   - The follow is not connected, and holds none the demand waits for: it proves
//     nothing past its last commit. The demand waits for it as long as the caller's
//     tries wait together, then ends Failed. A handle that holds that follow (Follow)
//     and goes newer ends Live at once instead: its tail judges the outage itself
//     (Following.State).
//
// A demand that waits looks again whenever the follow changes or commits. One whose
// follow reads from a new place waits afresh, on what that read holds; one whose
// follow has ended is answered at the next, or by the queue.
func (h *Handle) Cover(ctx context.Context, d Demand) (Outcome, error) {
	for {
		if o, ok, err := h.atFollow(ctx, d); ok {
			return o, err
		}
		answers := make(chan answer, 1)
		select {
		case h.s.queue <- request{ctx: ctx, h: h, d: d, answer: answers}:
		case <-ctx.Done():
			return Outcome{}, ctx.Err()
		case <-h.s.done:
			return Outcome{}, errSyncerEnded
		}
		// A request the loop has taken is always answered, and its read ends with ctx.
		a := <-answers
		if a.panicked != nil {
			panic(a.panicked)
		}
		if !errors.Is(a.err, errTailed) {
			return a.o, a.err
		}
	}
}

// errSyncerEnded is a demand that its syncer ended under: the registry closed.
var errSyncerEnded = fmt.Errorf("logsync: the syncer ended: %w", logstore.ErrClosed)

// hold takes over release, which lets go of what one write of the handle's demand
// holds. A write that commits after Release is let go at once: no walk will come.
func (h *Handle) hold(release func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.released {
		release()
		return
	}
	held := h.held
	h.held = func() {
		if held != nil {
			held()
		}
		release()
	}
}

// Walked tells the syncer the caller has walked the file since its last demand ended:
// what the handle's demands wrote is let go.
func (h *Handle) Walked() {
	h.mu.Lock()
	held := h.held
	h.held = nil
	h.mu.Unlock()
	if held != nil {
		held()
	}
}

// Release gives the handle back, and lets go of what it still holds. A second release
// does nothing.
func (h *Handle) Release() {
	h.mu.Lock()
	if h.released {
		h.mu.Unlock()
		return
	}
	h.released = true
	h.mu.Unlock()
	h.Walked()
	h.s.letGo()
}

// letGo gives back one hold of the syncer's, a handle's or a follow's.
func (s *syncer) letGo() {
	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	s.handles--
	if s.handles == 0 {
		select {
		case s.idle <- struct{}{}:
		default:
		}
	}
}

// Edge is where a tail's catching up ends on one instance, found when the tail opens:
// the newest finished line the instance's log held, or with Moment, the moment of
// that line alone, when the read that numbers it returned no line. Catching up reads
// up to At, At included; a Moment edge's At is the last place before the moment, so
// catching up takes every line before it and the live part every line from it on.
type Edge struct {
	At      logstore.Pos
	Message string
	Moment  bool
}

// ProbeEdge asks the kubelet for the newest finished line the instance's log holds
// now: the tail's edge. tailLines=1 gives its moment T; a read from the second before
// T's, cut at T, numbers T's lines, and the edge is the last line it returns, or the
// moment T alone when it returns none. A message still being written is live, and not
// the edge. False is an empty log, which has no edge. A failure of any GET fails the
// probe: none reads as an empty log or an older edge. It locates the instance as a
// read does. It sends its GETs through get, since it needs the raw body: a backend's
// reads drop an unfinished message and choose their own windows.
func (h *Handle) ProbeEdge(ctx context.Context, get kubelet.Getter) (Edge, bool, error) {
	panic("not implemented: step 13")
}
