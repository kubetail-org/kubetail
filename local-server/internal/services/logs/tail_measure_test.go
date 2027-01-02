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

//go:build measure

package logs

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// A tail of 100 containers, each writing 10 lines a second: the delay from a line's
// write to its frame. The lines of the warm-up are left out.
func TestMeasureTailDelay(t *testing.T) {
	const (
		warmUp  = 5 * time.Second
		measure = 30 * time.Second
		every   = 100 * time.Millisecond
		// How long a line written last has to reach its frame and be counted.
		grace = 2 * time.Second
	)
	s := newLogServer()
	svc := New(measuredView(t, s), t.TempDir(), logstore.DefaultRetention)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tl, err := svc.TailFromCursor(ctx, "7", TailRequest{Scope: webScope})
	require.NoError(t, err)

	start := time.Now()
	measured := start.Add(warmUp)
	stop := measured.Add(measure)

	// Each message begins with its write's clock, which its frame is timed against.
	var written atomic.Int64
	var writers sync.WaitGroup
	for i, key := range measuredKeys() {
		writers.Go(func() {
			// Staggered, as containers write independently of each other.
			next := start.Add(time.Duration(i) * every / measuredContainers)
			for {
				time.Sleep(time.Until(next)) // paces the writer; nothing waits on it
				now := time.Now()
				if now.After(stop) {
					return
				}
				s.Add(key, measuredLine(now, strconv.FormatInt(now.UnixNano(), 10)))
				if now.After(measured) {
					written.Add(1)
				}
				next = next.Add(every)
			}
		})
	}

	var delays []time.Duration
	var notices int
	done := make(chan struct{})
	go func() {
		defer close(done)
		for frame := range tl.Frames.Frames {
			got := time.Now()
			if frame.Record == nil {
				notices++
				continue
			}
			clock, _, _ := strings.Cut(frame.Record.Message, " ")
			ns, err := strconv.ParseInt(clock, 10, 64)
			if err != nil {
				t.Errorf("a frame's message carries no clock: %q", frame.Record.Message)
				continue
			}
			if wrote := time.Unix(0, ns); wrote.After(measured) {
				delays = append(delays, got.Sub(wrote))
			}
		}
	}()
	writers.Wait()
	time.Sleep(grace) // a bounded wait for the last frames, which no signal ends
	cancel()
	<-done

	t.Logf("tail delay: %s; lines written %d, notices %d", spread(delays), written.Load(), notices)
}
