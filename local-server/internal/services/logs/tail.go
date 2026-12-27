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
	"regexp"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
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
		defer tl.close()
		return tl.run(ctx, out)
	})
	return TailResponse{Request: tl.req, ResolvedAt: c.window.resolvedAt, Frames: frames}, nil
}

// tailStartCursor is req as it runs, its cap filled and its scope the cursor's on a
// start from one; its start as one page cursor; and its scope's grep. The cursor is a
// first page's from Since or now, or req's Cursor, a page's Next or Follow, with its
// Until and After cleared, since a tail does not stop, and Seen merged in, the newer
// line of an instance standing. Seen alone, a Prev cursor, and a grep that does not
// compile are refused.
func tailStartCursor(req TailRequest, now time.Time) (TailRequest, pageCursor, *regexp.Regexp, error) {
	panic("not implemented: step 13")
}

// tail is one tail's loop and what it holds. The loop takes one thing at a time, a
// commit's ping, a demand's answer, a mirror frame or a timer, and shares no state with
// another goroutine.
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
	// containers are each container's readers, in restart order.
	containers map[podContainer]*instances
	// outages are the clocks of the instances whose follow fails.
	outages  map[instanceKey]*outage
	excluded []Exclusion
	// answers carries each demand's answer back to the loop, and moved each mirror
	// frame.
	answers chan demandAnswer
	moved   chan struct{}
}

// demandAnswer is how one demand of a tail's reader ended.
type demandAnswer struct {
	reader  *tailReader
	outcome logsync.Outcome
	err     error
}

// newTail is the tail of req from start, over claim, which it owes back, and reg, the
// log file's registry.
func newTail(s *Service, id cluster.ClusterID, claim *kubelet.Claim, reg *logsync.Registry, start pageCursor, grep *regexp.Regexp, req TailRequest) *tail {
	return &tail{
		s:          s,
		id:         id,
		claim:      claim,
		backend:    kubelet.New(claim.Get),
		reg:        reg,
		start:      start,
		grep:       grep,
		req:        req,
		containers: map[podContainer]*instances{},
		outages:    map[instanceKey]*outage{},
		answers:    make(chan demandAnswer),
		moved:      make(chan struct{}),
	}
}

// open readies the tail over resolved, its view: it refuses a view over MaxStreams
// containers or one a label filter cannot apply to, opens the mirror's watches, probes
// each instance's edge and starts each reader. A failed probe is a failed read: tried,
// then the instance is excluded.
func (t *tail) open(ctx context.Context, resolved resolvedScope) error {
	panic("not implemented: step 13")
}

// run is the tail's loop. It catches up, then goes live until the tail ends. A caller
// that stops taking frames delays only its own tail: its readers stop walking and
// nothing else waits for them.
func (t *tail) run(ctx context.Context, out chan<- TailFrame) error {
	panic("not implemented: step 13")
}

// catchUp sends each instance's lines up to its edge, in time order, as pages of the
// tail's start cursor. It ends once every instance reached its edge or its log's end,
// or was excluded: a short page proves nothing.
//
// It builds each page its own way. A stream's far bound is its edge. Its syncer reads
// under a page's tries and kubelet.FollowLimits, which read every second whole, so a
// loud second is not skipped (G38). Its keep holds the grep in the padding too. It
// stamps nothing.
func (t *tail) catchUp(ctx context.Context, out chan<- TailFrame) error {
	panic("not implemented: step 13")
}

// send walks tr on past the lines it has sent and sends them, each message capped as a
// page's. A gap is demanded on a goroutine of its own, whose answer comes back to the
// loop, so a slow demand holds up no other stream.
func (t *tail) send(ctx context.Context, out chan<- TailFrame, tr *tailReader) error {
	panic("not implemented: step 13")
}

// end is the frame that ends the tail, nil when it goes on: every instance excluded
// and no source that can get a new pod (read-failed, or unauthorized when all are
// denied), every source finished or gone (finished), or the view grown past MaxStreams
// (too-many). It sends what the tail holds first.
func (t *tail) end(ctx context.Context, out chan<- TailFrame) (*TailFrame, error) {
	panic("not implemented: step 14")
}

// close releases what the tail holds: its follows, its syncers, its watches and the
// claim.
func (t *tail) close() {
	panic("not implemented: step 13")
}
