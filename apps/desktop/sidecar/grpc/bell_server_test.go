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

package grpcserver_test

import (
	"context"
	"io"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	grpcserver "github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc/bellpb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/bell"
)

// oneSource is a bell source with one item of a severity at bell position 1, new
// past a mark below it, or a failed read.
type oneSource struct {
	mu       sync.Mutex
	severity bell.Severity
	err      error
}

func (s *oneSource) GetBellSection(_ context.Context, mark bell.Position) (bell.Section, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mark >= 1 {
		return bell.Section{}, s.err
	}
	return bell.Section{NewSeverity: s.severity}, s.err
}

func (s *oneSource) ListenForBellSectionChanges(context.Context) <-chan struct{} { return nil }

func watchBell(t *testing.T, srv *grpc.Server) bellpb.BellService_WatchBellStateClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	t.Cleanup(cancel)
	w, err := bellpb.NewBellServiceClient(newGRPCTestConn(t, srv)).WatchBellState(ctx, &bellpb.WatchBellStateRequest{})
	require.NoError(t, err)
	return w
}

// A subscriber gets the bell state at once, and again once the bell is marked
// seen; the watch ends cleanly at shutdown and at once with no bell, Internal
// on a source's failed read, and Unavailable from a bell that is stopping.
func TestTheBellWatchSendsTheStateAndEndsAsItsBellDoes(t *testing.T) {
	src := &oneSource{severity: bell.SeverityCritical}
	db := appdbtest.Open(t)
	_, err := db.Write.Exec(bell.TakeSeqSQL)
	require.NoError(t, err, "the item's position")
	b, err := bell.New(db, map[string]bell.Source{"incidents": src})
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	streams, endStreams := context.WithCancel(context.Background())
	srv := grpcserver.NewServer(streams, grpcserver.Services{Bell: b})
	t.Cleanup(srv.Stop)

	w := watchBell(t, srv)
	state, err := w.Recv()
	require.NoError(t, err)
	assert.Equal(t, "critical", state.GetNewSeverity())
	_, err = b.MarkSeen(t.Context())
	require.NoError(t, err)
	state, err = w.Recv()
	require.NoError(t, err)
	assert.Equal(t, "", state.GetNewSeverity())
	endStreams()
	_, err = w.Recv()
	assert.ErrorIs(t, err, io.EOF, "shutdown ends the watch cleanly")

	none := grpcserver.NewServer(context.Background(), grpcserver.Services{})
	t.Cleanup(none.Stop)
	_, err = watchBell(t, none).Recv()
	assert.ErrorIs(t, err, io.EOF)

	live := grpcserver.NewServer(context.Background(), grpcserver.Services{Bell: b})
	t.Cleanup(live.Stop)
	src.mu.Lock()
	src.err = assert.AnError
	src.mu.Unlock()
	_, err = watchBell(t, live).Recv()
	assert.Equal(t, codes.Internal, status.Code(err))

	require.NoError(t, b.Close())
	_, err = watchBell(t, live).Recv()
	assert.Equal(t, codes.Unavailable, status.Code(err))
}
