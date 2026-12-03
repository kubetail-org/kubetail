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

package grpcserver

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc/monitorpb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor/kubesignals"
)

// MonitorReads is what the host reads of the monitor: its alert feed and the
// open incidents' state.
type MonitorReads interface {
	SubscribeAlertEventFeed(ctx context.Context) (*monitor.Stream[monitor.AlertEventFeedFrame], error)
	WatchOpenIncidentsState(ctx context.Context) (*monitor.Stream[monitor.OpenIncidentsState], error)
}

// monitorServer implements monitorpb.MonitorServiceServer; a nil monitor ends
// each stream at once.
type monitorServer struct {
	monitorpb.UnimplementedMonitorServiceServer
	monitor MonitorReads
	// streamsCtx ends at shutdown, ending every feed cleanly.
	streamsCtx context.Context
}

// SubscribeAlertEventFeed relays the monitor's alert feed until the client
// cancels, the sidecar shuts down or the feed ends. A monitor that is stopping
// refuses it Unavailable; a feed that fails ends it Internal.
func (s *monitorServer) SubscribeAlertEventFeed(_ *monitorpb.SubscribeAlertEventFeedRequest, out monitorpb.MonitorService_SubscribeAlertEventFeedServer) error {
	if s.monitor == nil {
		return nil // clean OK
	}
	return relay(out.Context(), s.streamsCtx, monitorStream(s.monitor.SubscribeAlertEventFeed), toAlertFrame, out.Send)
}

// WatchOpenIncidentsState relays the open incidents' state until the client
// cancels, the sidecar shuts down or the watch ends, as SubscribeAlertEventFeed
// relays its feed.
func (s *monitorServer) WatchOpenIncidentsState(_ *monitorpb.WatchOpenIncidentsStateRequest, out monitorpb.MonitorService_WatchOpenIncidentsStateServer) error {
	if s.monitor == nil {
		return nil // clean OK
	}
	return relay(out.Context(), s.streamsCtx, monitorStream(s.monitor.WatchOpenIncidentsState), toOpenIncidentsState, out.Send)
}

// openStream opens a service's stream as relay takes it: its frames, and the
// error read once they close.
type openStream[T any] func(context.Context) (<-chan T, func() error, error)

// monitorStream is a monitor read as an openStream.
func monitorStream[T any](open func(context.Context) (*monitor.Stream[T], error)) openStream[T] {
	return func(ctx context.Context) (<-chan T, func() error, error) {
		st, err := open(ctx)
		if err != nil {
			return nil, nil, err
		}
		return st.Frames, st.Err, nil
	}
}

// relay opens a stream and sends each of its frames, projected, until the
// client's ctx or streamsCtx ends. A stream refused is Unavailable; one that
// fails ends Internal.
func relay[T, P any](ctx, streamsCtx context.Context, open openStream[T], project func(T) P, send func(P) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(streamsCtx, cancel)()

	frames, streamErr, err := open(ctx)
	if err != nil {
		return status.Error(codes.Unavailable, err.Error())
	}
	for f := range frames {
		if err := send(project(f)); err != nil { // coverage:ignore a send fails once the client is gone, whose cancel ends the stream first
			return err
		}
	}
	if err := streamErr(); err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	return nil
}

// toOpenIncidentsState projects the state to the wire.
func toOpenIncidentsState(s monitor.OpenIncidentsState) *monitorpb.OpenIncidentsState {
	return &monitorpb.OpenIncidentsState{Count: int32(s.Count), HighestSeverity: string(s.HighestSeverity)}
}

// toAlertFrame projects a frame to the wire, naming a Kubernetes target's cluster.
func toAlertFrame(f monitor.AlertEventFeedFrame) *monitorpb.AlertEventFeedFrame {
	if f.Alert == nil {
		return &monitorpb.AlertEventFeedFrame{Type: monitorpb.AlertEventFeedFrame_BOOKMARK}
	}
	a := f.Alert
	alert := &monitorpb.Alert{
		IncidentId:      string(a.IncidentID),
		TargetId:        string(a.TargetID),
		Integration:     a.Integration,
		TargetLabel:     a.TargetLabel,
		SubjectLabel:    a.SubjectLabel,
		SignalLabel:     a.SignalLabel,
		Severity:        string(a.Severity),
		AlertedAtUnixMs: a.AlertedAt.UnixMilli(),
		AlertSeq:        a.Seq,
	}
	if id, ok := kubesignals.ClusterID(a.Integration, a.TargetKey); ok {
		alert.ClusterId = &id
	}
	return &monitorpb.AlertEventFeedFrame{Type: monitorpb.AlertEventFeedFrame_ALERT, Alert: alert}
}
