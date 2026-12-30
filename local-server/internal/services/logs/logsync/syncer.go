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
// kubelet names no instance, so a syncer locates its own where a read starts, then
// asks Serves before each write, and a backward read before each GET. A read whose log
// moved meanwhile writes nothing more and ends Replaced.
type Locate func(ctx context.Context, inst Instance) (kubelet.Log, bool, error)

// Serves is whether Locate would still find inst where it did for read: under read's
// key, and as the previous log or not. finishedAt is then the FinishedAt Locate would
// give. A syncer asks before every write, so it is to cost far less than a Locate.
type Serves func(ctx context.Context, inst Instance, read kubelet.Log) (finishedAt int64, ok bool, err error)

// Caller is who a Handle's demands read for: a page or a tail.
type Caller struct {
	// Backend reads over the caller's claim on the cluster.
	Backend kubelet.Backend
	// Limits are what the caller's reads spend, all its demands together. A demand
	// that finds its gap filled spends nothing.
	Limits *kubelet.Limits
	// DemandLimits, where set, builds each demand's limits in place of Limits. A tail
	// sets it: it demands for as long as it runs, and limits its demands shared would
	// be spent after the first of them.
	DemandLimits func() *kubelet.Limits
	// Tries is how a failed read is tried again.
	Tries Tries
	// Move is where a locate for the caller's demand or probe notes that the cluster
	// is on another server (syncer.locate), and a demand that waits on a follow notes
	// the follow's (atFollow), nil to note nowhere.
	Move *kubelet.ServerMove
}

// demandLimits is the limits one demand of c reads under.
func (c Caller) demandLimits() *kubelet.Limits {
	if c.DemandLimits != nil {
		return c.DemandLimits()
	}
	return c.Limits
}

// syncer reads one container instance's log into its row of the file. It serves its
// demands one at a time, and looks at the file again before each read, so a demand
// that waited behind another often ends Covered with no request. The follow is the one
// read that runs beside the queue.
type syncer struct {
	// reg is the syncer's registry: its file, its Locate and Serves, its OpenBackend
	// and its timing.
	reg  *Registry
	row  int64
	inst Instance
	// holds counts the handles not yet released, and the follow until it ends, under
	// reg.mu. A syncer with none removes itself from the registry under reg.mu, so no
	// caller takes it as it ends, and one that a caller took meanwhile goes on.
	holds int
	queue chan request
	// turns are run on the loop, each between two requests.
	turns chan func()
	// idle is told when the last hold is let go: run then ends unless a caller has
	// taken another.
	idle chan struct{}
	// follow is the instance's live read, nil with none. It is stored under reg.mu,
	// beside holds, and read with no lock. followTurn, held while it holds a value,
	// makes its starts and its end for want of a holder one at a time: a caller that
	// comes during a start joins it, and one that comes as it ends starts another once
	// its chunk has closed. A start waits for it under its ctx, then for a follow
	// whose stop is decided (follow.ending).
	follow     atomic.Pointer[follow]
	followTurn chan struct{}
	// done closes once run has returned.
	done chan struct{}
}

// errTailed is a demand the queue met in a follow's stretch. Cover answers it at the
// follow: no walk sees it, since a walk's second Covered demand at one place is its
// last.
var errTailed = errors.New("logsync: the demand stands in a follow's stretch")

// errFollowReplaced is a demand at the follow whose follow left the stretch while it
// looked.
var errFollowReplaced = errors.New("logsync: the follow left the stretch")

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
		return s.reg.callerEnded(ctx)
	case <-s.done: // coverage:ignore the loop takes the turn or ends, whichever its select picks as the registry closes
		return s.reg.endedBy(nil)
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
	if a.err != nil && s.reg.Cause() != nil {
		// The registry's close or the file's cut the read, whatever its caller did.
		a.err = s.reg.endedBy(a.err)
	}
	return a
}

// cover reads what d asks for of the gap it stands in, as the file holds it now, under
// l, the demand's limits. Limits that have sent their GETs or spent their stream's
// bytes (kubelet.Limits.UsedUp) read no gap: the demand ends Cut where it stands, at
// d.At, or where d.At is no line it read, the nearest cut place back from it
// (nearestCutPlace).
//
// retry is whether a try of d has failed. A retry reads its gap all the same, and its
// limits cut the read past the line or the window they leave every read (G24). A
// retry cut where it stands could stand where its reader began, and the page would
// not move.
func (s *syncer) cover(ctx context.Context, h *Handle, d Demand, l *kubelet.Limits, retry bool) (Outcome, error) {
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
		case inGap && !retry && l.UsedUp():
			edge := d.At
			if e.from == nil {
				edge = nearestCutPlace(d.At, d.Dir)
			}
			return cutAt(edge, errSpent), nil
		case inGap && d.Dir == logline.Older:
			return s.backward(ctx, h, d, e, l)
		case inGap:
			if gap.Tail != nil && (d.Far == nil || gap.Tail.Compare(*d.Far) < 0) {
				// The gap lies below a follow's start, which reads on past it.
				d.Far = gap.Tail
			}
			return s.forward(ctx, h, d, e, l)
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

// nearestCutPlace is the nearest place to p, back the way dir reads, that a cut which is no
// line can stand at: the place before or past every line of a timestamp, which a page cursor
// takes (position.atCut). A reader that stands at p has read every line up to it, so
// the lines between the two lie past the cut, and the next page gives them. Before the
// first moment a line can be stamped at, p is itself a cut place (logstore.StartOf).
func nearestCutPlace(p logstore.Pos, dir logline.Direction) logstore.Pos {
	switch {
	case p.Ord == 0, p == logstore.EndOf(p.TS), p.TS == math.MinInt64 && p.Ord < 0:
		return p
	case dir == logline.Older && p.Ord < 0:
		return logstore.Pos{TS: p.TS}
	case dir == logline.Older:
		return logstore.EndOf(p.TS)
	case p.Ord < 0:
		return logstore.StartOf(p.TS)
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
// sends no request and waits in no queue (atFollow, demandLook.step). It waits for the
// follow to save what it held when the demand came, at most two Timing.Flush
// intervals, and for a follow that is not connected as long as the caller's tries wait
// together. A connected follow ends it Live, or going older, where there is no live
// end, Covered. A handle that holds the follow and goes newer ends Live at once though
// the follow is not connected: its tail judges the outage itself (Following.State).
func (h *Handle) Cover(ctx context.Context, d Demand) (Outcome, error) {
	for {
		o, ok, err := h.atFollow(ctx, d)
		if errors.Is(err, errFollowReplaced) {
			// The follow that took the stretch answers before the queue does.
			continue
		}
		if ok {
			return o, err
		}
		answers := make(chan answer, 1)
		select {
		case h.s.queue <- request{ctx: ctx, h: h, d: d, answer: answers}:
		case <-ctx.Done():
			return Outcome{}, h.s.reg.callerEnded(ctx)
		case <-h.s.done:
			// The registry ended the syncer: its close, or the file's.
			return Outcome{}, h.s.reg.endedBy(nil)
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

// errSyncerEnded is a demand that its syncer ended under, where the registry names no
// cause (Registry.endedBy).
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
	s.holds--
	if s.holds == 0 {
		select {
		case s.idle <- struct{}{}:
		default:
		}
	}
}
