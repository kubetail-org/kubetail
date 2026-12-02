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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc/bellpb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/bell"
)

// BellReads is what the host reads of the bell: its state.
type BellReads interface {
	WatchState(ctx context.Context) (*bell.Stream[bell.State], error)
}

// bellServer implements bellpb.BellServiceServer; a nil bell ends each stream
// at once.
type bellServer struct {
	bellpb.UnimplementedBellServiceServer
	bell BellReads
	// streamsCtx ends at shutdown, ending every watch cleanly.
	streamsCtx context.Context
}

// WatchBellState relays the bell state until the client cancels, the sidecar
// shuts down or the watch ends, as relay does.
func (s *bellServer) WatchBellState(_ *bellpb.WatchBellStateRequest, out bellpb.BellService_WatchBellStateServer) error {
	if s.bell == nil {
		return nil // clean OK
	}
	open := func(ctx context.Context) (<-chan bell.State, func() error, error) {
		st, err := s.bell.WatchState(ctx)
		if err != nil {
			return nil, nil, err
		}
		return st.Frames, st.Err, nil
	}
	return relay(out.Context(), s.streamsCtx, open, toBellState, out.Send)
}

// toBellState projects the state to the wire: "" when nothing is new.
func toBellState(s bell.State) *bellpb.BellState {
	return &bellpb.BellState{NewSeverity: string(s.NewSeverity)}
}
