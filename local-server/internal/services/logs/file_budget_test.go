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

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// wideLines is web-1's line of 100 bytes at each second from from up to to, excluded.
func wideLines(from, to int) []string {
	out := make([]string, 0, to-from)
	for n := from; n < to; n++ {
		out = append(out, logstest.Stamped(time.Duration(n)*time.Second, strings.Repeat("x", 100)))
	}
	return out
}

// budgetedService is a service over web-1's log in s, its file kept to budget bytes in
// chunks of ten wide lines, and sweep, one sweep of that file. A sweep also runs after
// each batch a demand saves, and once the demand ends, before its caller walks.
func budgetedService(t *testing.T, s *logstest.Server, budget int64) (svc *Service, file *logstore.Store, sweep func()) {
	t.Helper()
	ret := testRetention
	ret.Bytes, ret.StreamShare = budget, budget
	ret.ChunkBytes, ret.WriteBatch = 1000, 10
	svc, f := serviceIn(t, sharedMirror(t), s, t.TempDir(), ret)
	svc.set.now = func() time.Time { return at(time.Hour) }
	file = fileOf(t, svc, f)
	// One sweep at a time, as the janitor runs them.
	var mu sync.Mutex
	sweep = func() {
		mu.Lock()
		defer mu.Unlock()
		// Not the test's context: a tail's demand may end after it.
		assert.NoError(t, file.Sweep(context.Background()))
	}
	svc.covering = func(_ int64, c coverer) coverer { return sweepingCoverer{c, sweep} }
	return svc, file, sweep
}

// sweepingCoverer runs sweep after each batch a demand saves, and once it ends.
type sweepingCoverer struct {
	coverer
	sweep func()
}

func (c sweepingCoverer) Cover(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
	saved := d.Saved
	d.Saved = func() {
		if saved != nil {
			saved()
		}
		c.sweep()
	}
	o, err := c.coverer.Cover(ctx, d)
	c.sweep()
	return o, err
}

// fillFile writes web-2 a line of budget bytes, newer than any of web-1's, so a sweep
// takes web-1's unheld chunks first.
func fillFile(t *testing.T, file *logstore.Store, budget int64) {
	t.Helper()
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{rowOf("web-2", "app")})
	require.NoError(t, err)
	line := logstore.Line{Pos: posAt(2 * time.Hour), Message: strings.Repeat("x", int(budget))}
	_, err = file.Write(t.Context(), []logstore.Fill{{Stream: ids[0], Lines: []logstore.Line{line}}})
	require.NoError(t, err)
}

// A traversal over a file at its budget, smaller than the log, shows every line once
// with no hole, though the janitor sweeps after each batch a read saves, before the
// page walks it, and between pages (G18, G46).
func TestPagesFinishOverAFileAtItsBudget(t *testing.T) {
	t.Parallel()
	const lines = 300
	for name, tc := range map[string]struct {
		from   PageFrom
		budget int64
		filled bool // another stream's newer lines fill the file before each page
	}{
		// What a page has read makes room for what it reads next, hold or no hold.
		"going newer": {from: PageFromFirst, budget: 12_000},
		// The busy stream's lines are newer, so the hold alone keeps what a page is about to read.
		"going newer beside a busy stream": {from: PageFromFirst, budget: 12_000, filled: true},
		// A window is saved whole before its page walks it, and the hold keeps it until then.
		"going older": {from: PageFromLast, budget: 25_000},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web-1/app", wideLines(0, lines)...)
			svc, file, sweep := budgetedService(t, s, tc.budget)
			req := FetchRequest{Scope: web1Scope, PageFrom: tc.from, PageSize: 20, Since: timeAt(0), Until: timeAt(lines * time.Second)}

			var shown []logline.Record
			for {
				if tc.filled {
					fillFile(t, file, tc.budget)
				}
				resp, err := svc.Fetch(t.Context(), "7", req)
				require.NoError(t, err)
				assert.Empty(t, resp.Notices)
				next := resp.Page.Next
				if tc.from == PageFromLast {
					next = resp.Page.Prev
					shown = slices.Concat(resp.Records, shown)
				} else {
					shown = append(shown, resp.Records...)
				}
				sweep()
				if next == nil {
					break
				}
				req = FetchRequest{Cursor: next, PageSize: 20}
			}

			assert.Equal(t, secondsTo(lines), secondsOf(shown))
			assertNoHole(t, shown)
			assertWithinBudget(t, file, tc.budget)
		})
	}
}

// A tail whose caller stops while its follow saves more than the file's budget sends
// every line once, with no hole, when the caller takes frames again: the janitor
// evicted lines the tail had yet to send, so it demands them, and the hold keeps what
// each demand saved until the tail walks it (G46).
func TestATailsDemandsFinishOverAFileAtItsBudget(t *testing.T) {
	t.Parallel()
	const first, lines, part, budget = 20, 620, 50, 12_000
	s := newLogServer()
	s.Add("prod/web-1/app", wideLines(0, first)...)
	svc, file, sweep := budgetedService(t, s, budget)
	tl, drop := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	sent := takeRecords(t, tl.Frames, first)
	require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") > 0 }, testutil.Timeout, time.Millisecond)

	ids, err := file.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	for n := first; n < lines; n += part {
		s.Add("prod/web-1/app", wideLines(n, n+part)...)
		newest := at(time.Duration(n+part-1) * time.Second).UnixNano()
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			chunks, err := file.Chunks(t.Context(), ids[0])
			require.NoError(c, err)
			require.NotEmpty(c, chunks)
			assert.Equal(c, newest, chunks[len(chunks)-1].To.TS)
		}, testutil.Timeout, time.Millisecond, "the follow saves the part")
		sweep()
	}
	asked := len(s.Requests())
	sent = append(sent, takeRecords(t, tl.Frames, lines-first)...)
	drop()

	assert.Equal(t, secondsTo(lines), secondsOf(sent))
	assertNoHole(t, sent)
	assert.Greater(t, len(s.Requests()), asked, "the tail demands the lines the file evicted")
	assertWithinBudget(t, file, budget)
}

func assertNoHole(t *testing.T, records []logline.Record) {
	t.Helper()
	assert.False(t, slices.ContainsFunc(records, func(r logline.Record) bool { return r.Gap != nil }), "a line carries a hole")
}

// assertWithinBudget checks that file, web-1 and web-2 together, keeps to budget once
// swept.
func assertWithinBudget(t *testing.T, file *logstore.Store, budget int64) {
	t.Helper()
	require.NoError(t, file.Sweep(t.Context()))
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app"), rowOf("web-2", "app")})
	require.NoError(t, err)
	var held int64
	for _, id := range ids {
		for _, c := range chunksOf(t, file, id) {
			held += c.Bytes
		}
	}
	assert.LessOrEqual(t, held, budget)
}
