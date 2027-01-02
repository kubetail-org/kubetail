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

// The measurements of the logging refactor's audit (step 18, §4), against the fake
// kubelet. They print their numbers and judge none of them, failing only a run
// whose sample is incomplete. From local-server/:
//
//	go test -tags measure -count=1 -v -run '^TestMeasure' ./internal/services/logs

package logs

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// measuredContainers is the view's size, web-1 and web-2 with the pods addPods adds.
const measuredContainers = 100

// measuredView is a cluster whose webScope is 100 app containers, their logs served
// by s.
func measuredView(t *testing.T, s *logstest.Server) *fakeService {
	t.Helper()
	f := webMirror(t)
	addPods(t, f, measuredContainers-2)
	f.lease = serving(t, s).lease
	return f
}

// measuredKeys is the log key of each of measuredView's containers.
func measuredKeys() []string {
	keys := []string{"prod/web-1/app", "prod/web-2/app"}
	for i := range measuredContainers - 2 {
		keys = append(keys, fmt.Sprintf("prod/many-%d/app", i))
	}
	return keys
}

// measuredLine is a kubelet line stamped ts whose message begins with msg and is
// padded to about 100 bytes, as an application's line is.
func measuredLine(ts time.Time, msg string) string {
	return ts.Format(logline.KubeletTimeFormat) + " " + msg + " " + strings.Repeat("x", max(0, 100-len(msg)))
}

// spread is the median, 95th percentile and maximum of ds, and how many it holds.
func spread(ds []time.Duration) string {
	if len(ds) == 0 {
		return "none"
	}
	ds = slices.Sorted(slices.Values(ds))
	at := func(p float64) time.Duration { return ds[min(len(ds)-1, int(p*float64(len(ds))))] }
	return fmt.Sprintf("p50 %v, p95 %v, max %v (n=%d)", at(0.50), at(0.95), at(1), len(ds))
}

// A first page of 100 containers on an empty file, and the same page again on the
// file the first one filled. Each container holds ten minutes of a line a second. The
// window ends past each container's last line, as a view up to the present does, or
// a minute before it.
func TestMeasureFirstPage(t *testing.T) {
	const (
		runs  = 10
		lines = 600
	)
	end := time.Now().Truncate(time.Second)
	s := newLogServer()
	for i, key := range measuredKeys() {
		// Each container a millisecond off the last, so no two lines share a stamp.
		first := end.Add(-lines*time.Second + time.Duration(i)*time.Millisecond)
		for n := range lines {
			s.Add(key, measuredLine(first.Add(time.Duration(n)*time.Second), fmt.Sprintf("%s %d", key, n)))
		}
	}
	f := measuredView(t, s)

	for _, tc := range []struct {
		name  string
		until time.Time
	}{
		{"until past the last line", end},
		{"until a minute before it", end.Add(-time.Minute)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := FetchRequest{Scope: webScope, Until: &tc.until, PageFrom: PageFromLast}
			// fetch is how long svc takes to answer req, and the GETs it sends.
			fetch := func(svc *Service) (time.Duration, int) {
				before := len(s.Requests())
				start := time.Now()
				page, err := svc.Fetch(t.Context(), "7", req)
				took := time.Since(start)
				require.NoError(t, err)
				require.Len(t, page.Records, DefaultPageSize)
				// Each container's newest line is in the page's last second, so a page
				// that read them all holds every container.
				require.Empty(t, page.Excluded)
				containers := map[logline.StreamKey]bool{}
				for _, r := range page.Records {
					containers[r.Stream] = true
				}
				require.Len(t, containers, measuredContainers)
				return took, len(s.Requests()) - before
			}
			var first, again []time.Duration
			var firstGets, againGets []int
			for range runs {
				// Each run a Service of its own, on an empty file, closed before the next.
				func() {
					svc := New(f, t.TempDir(), logstore.DefaultRetention)
					defer func() { require.NoError(t, svc.Close()) }()
					took, gets := fetch(svc)
					first, firstGets = append(first, took), append(firstGets, gets)
					took, gets = fetch(svc)
					again, againGets = append(again, took), append(againGets, gets)
				}()
			}
			t.Logf("first page: %s; GETs %v", spread(first), firstGets)
			t.Logf("same page again: %s; GETs %v", spread(again), againGets)
		})
	}
}
