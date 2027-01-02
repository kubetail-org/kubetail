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

package logsync

import (
	"context"
	"errors"
	"fmt"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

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

// ErrStale is a probe that failed on a status under 500 that does not answer for the
// instance (answersInstance), as Outcome.Stale says of a demand.
var ErrStale = errors.New("logsync: the status does not answer for the instance")

// ProbeEdge asks the kubelet for the newest finished line the instance's log holds
// now: the tail's edge (kubelet.ProbeEdge). A message still being written is live, and
// not the edge. False is an empty log, which has no edge. A failure of any GET fails
// the probe: none reads as an empty log or an older edge. A transient failure is tried
// again whole under the caller's Tries; any other, or the tries spent, is the error,
// which kubelet.FailureKind classifies. A previous log the cluster no longer serves
// fails it as a stream-skipped refusal, as it ends a demand (tried), and another status
// under 500 that does not answer for the instance as ErrStale. It locates the instance
// as a read does, before its GETs and after them: one no request serves fails it as
// ErrMoved, tried again as a transient failure is, since the mirror can lose an
// instance for a moment. It sends its GETs through get, since it needs the
// raw body: a backend's reads drop an unfinished message and choose their own windows.
// The registry's close, or its file's, cuts the probe as it cuts a demand's read
// (syncer.serve), and the probe answers the registry's cause (Registry.endedBy).
func (h *Handle) ProbeEdge(ctx context.Context, get kubelet.Getter) (Edge, bool, error) {
	reg := h.s.reg
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(reg.ctx, cancel)()
	e, ok, err := h.probeEdge(ctx, get)
	if err != nil && reg.Cause() != nil {
		// The registry's close or the file's cut the probe, whatever its caller did.
		return Edge{}, false, reg.endedBy(err)
	}
	return e, ok, err
}

// probeEdge is ProbeEdge under ctx, which ends with the registry.
func (h *Handle) probeEdge(ctx context.Context, get kubelet.Getter) (Edge, bool, error) {
	o := kubelet.Options{AnswerWait: h.caller.Tries.AnswerWait, StallWait: h.caller.Tries.StallWait}
	for try := 0; ; try++ {
		e, ok, err := h.s.probe(ctx, h, get, o)
		if err == nil || ctx.Err() != nil || kubelet.FailureKind(err) != kubelet.FailTransient {
			return e, ok, err
		}
		wait, again := h.caller.Tries.wait(ctx, try, err)
		if !again {
			return Edge{}, false, err
		}
		if err := sleep(ctx, wait); err != nil {
			return Edge{}, false, err
		}
	}
}

// probe is one try of ProbeEdge. A restart during its GETs makes the same request
// serve another instance, so it probes again once the instance's log has moved, a 403
// included.
func (s *syncer) probe(ctx context.Context, h *Handle, get kubelet.Getter, o kubelet.Options) (Edge, bool, error) {
	for {
		log, err := s.locateServed(ctx, h)
		if err != nil {
			return Edge{}, false, err
		}
		e, ok, err := kubelet.ProbeEdge(ctx, get, log, o)
		switch {
		case err != nil && log.Previous && kubelet.FailureKind(err) == kubelet.FailEnded:
			// By the request that failed: a restart can move the instance to its
			// previous log between two tries.
			return Edge{}, false, unservedCause(err)
		case err != nil && kubelet.FailureKind(err) == kubelet.FailEnded && !s.answersInstance(ctx, h, log):
			return Edge{}, false, fmt.Errorf("%w: %w", ErrStale, err)
		case err != nil && kubelet.FailureKind(err) == kubelet.FailDenied && !s.deniedInstance(ctx, h, log):
			// The 403 answered for the next instance.
			continue
		case err != nil:
			return Edge{}, false, err
		}
		switch err := s.servesAsRead(ctx, h, log); {
		case errors.Is(err, ErrMoved):
			continue
		case err != nil:
			return Edge{}, false, err
		case !ok:
			return Edge{}, false, nil
		case e.Line == nil:
			return Edge{At: logstore.Pos{TS: e.Moment.UnixNano()}.Prev(), Moment: true}, true, nil
		}
		return Edge{At: logstore.Pos{TS: e.Line.Timestamp.UnixNano(), Ord: e.Line.Ordinal}, Message: e.Line.Message}, true, nil
	}
}
