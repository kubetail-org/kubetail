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
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// A tail of 100 containers, each writing 10 lines a second: the delay from a line's
// write to its frame. The lines of the warm-up are left out. A tail that ends before
// the run does, or a measured line that reaches no frame, reaches one twice or was
// never written, fails the run, whose sample would then leave out the slowest frames.
func TestMeasureTailDelay(t *testing.T) {
	const (
		warmUp  = 5 * time.Second
		measure = 30 * time.Second
		every   = 100 * time.Millisecond
	)
	s := newLogServer()
	svc := New(measuredView(t, s), t.TempDir(), logstore.DefaultRetention)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })

	since := time.Now()
	ctx, cancel := context.WithCancel(t.Context())
	tl, err := svc.TailFromCursor(ctx, "7", TailRequest{Scope: webScope, Since: &since})
	require.NoError(t, err)

	// The writers start once the tail is open, so no write waits on its opening.
	start := time.Now()
	// On the wall clock alone, as the reader reads a write's clock from its message,
	// so the writer and the reader agree on which lines are measured.
	measured := start.Add(warmUp).Round(0)
	stop := measured.Add(measure)

	var mu sync.Mutex
	var delays []time.Duration
	// pending holds the id of each measured line written that has reached no frame.
	pending := map[string]bool{}

	// Each message is its write's clock, which its frame is timed against, then its
	// id: the container's key and the line's number within it.
	var writers sync.WaitGroup
	for i, key := range measuredKeys() {
		writers.Go(func() {
			// Staggered, as containers write independently of each other.
			next := start.Add(time.Duration(i) * every / measuredContainers)
			for n := 0; ; n++ {
				time.Sleep(time.Until(next)) // paces the writer; nothing waits on it
				now := time.Now()
				if now.After(stop) {
					return
				}
				id := fmt.Sprintf("%s#%d", key, n)
				// Held before the write, so its frame never comes first.
				if now.After(measured) {
					mu.Lock()
					pending[id] = true
					mu.Unlock()
				}
				s.Add(key, measuredLine(now, fmt.Sprintf("%d %s", now.UnixNano(), id)))
				next = next.Add(every)
			}
		})
	}

	var notices int
	// arrived has a value once a measured line has reached its frame since the last read.
	arrived := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for frame := range tl.Frames.Frames {
			at := time.Now()
			switch {
			case frame.Ended != nil:
				t.Errorf("the tail ended: %v", frame.Ended)
				continue
			case frame.Record == nil:
				notices++
				continue
			}
			clock, id, _ := strings.Cut(frame.Record.Message, " ")
			id, _, _ = strings.Cut(id, " ")
			ns, err := strconv.ParseInt(clock, 10, 64)
			if err != nil {
				t.Errorf("a frame's message carries no clock: %q", frame.Record.Message)
				continue
			}
			wrote := time.Unix(0, ns)
			if !wrote.After(measured) {
				continue
			}
			mu.Lock()
			if pending[id] {
				delete(pending, id)
				delays = append(delays, at.Sub(wrote))
			} else {
				t.Errorf("a frame of a measured line already sent or never written: %q", frame.Record.Message)
			}
			mu.Unlock()
			select {
			case arrived <- struct{}{}:
			default:
			}
		}
	}()
	// Runs on a failed run too, so the reader is done before the test ends.
	t.Cleanup(func() {
		cancel()
		testutil.Wait(t, done, "the tail's frames to close")
	})

	writers.Wait()
	remaining := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(pending)
	}
	drain := time.After(testutil.Timeout)
	for remaining() > 0 {
		select {
		case <-arrived:
		case <-done:
			t.Fatalf("the tail ended before the run did: %v", tl.Frames.Err())
		case <-drain: // coverage:ignore the failsafe arm: reaching it waits out Timeout
			t.Fatalf("%d measured lines reached no frame", remaining())
		}
	}
	select {
	case <-done:
		t.Fatalf("the tail ended before the run did: %v", tl.Frames.Err())
	default:
	}
	cancel()
	testutil.Wait(t, done, "the tail's frames to close")
	// A cancel ends the tail with no error.
	require.NoError(t, tl.Frames.Err())

	t.Logf("tail delay: %s; notices %d", spread(delays), notices)
}
