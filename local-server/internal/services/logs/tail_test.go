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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A tail that reaches code not built yet is an error that names the step, and the
// process goes on. It gives back its claim.
func TestATailThatReachesUnbuiltCodeIsAnError(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), newLogServer())

	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope})

	assert.EqualError(t, err, "logs: not implemented: step 13")
	assert.Equal(t, int32(1), f.lease.released.Load())
}

// followCursor is a page's Follow over web-1's app: a live window from 10:00:00 to
// 11:00:00 with a span of padding each side, first read at 10:30:00, that passed
// web-1's line at 10:00:30.
func followCursor(t *testing.T) pageCursor {
	t.Helper()
	c := pageCursor{
		scope: web1Scope,
		window: resolvedWindow{
			Window:     Window{Since: timeAt(0), Until: timeAt(time.Hour), Before: Padding{Span: time.Second}, After: Padding{Span: time.Second}},
			resolvedAt: at(30 * time.Minute),
		},
		dir:       logline.Newer,
		positions: map[instanceKey]position{keyOf(webStream): {Cursor: lineAt(webStream.key, 30*time.Second, 0)}},
		follow:    true,
	}
	c.start = c.window.start()
	_, err := decodeCursor(c.encode())
	require.NoError(t, err, "a cursor a page writes")
	return c
}

// A tail that cannot be served is refused with its code, before anything is read: Seen
// with no start, a Prev cursor and more than MaxStreams containers among them. (G34,
// G36)
func TestATailThatCannotBeServedIsRefused(t *testing.T) {
	t.Parallel()
	entry := logline.Encode(lineAt(webStream.key, 0, 0))
	prev := followCursor(t)
	prev.dir, prev.follow = logline.Older, false
	prev.start = prev.window.end()
	tooMany := func(t *testing.T) *fakeService {
		f := webMirror(t)
		addPods(t, f, MaxStreams-1) // with web-1 and web-2, one container over
		return f
	}
	noNodes := func(t *testing.T) *fakeService {
		return newMirror(t, webObjects()...)
	}
	for _, tc := range []struct {
		name string
		req  TailRequest
		code refusal.Code
		// mirror builds the cluster the tail reads, sharedMirror's when nil.
		mirror func(t *testing.T) *fakeService
	}{
		{name: "seen with no start", req: TailRequest{Scope: web1Scope, Seen: []string{entry}}, code: refusal.CodeConflictingParameters},
		{name: "a cursor and since", req: TailRequest{Cursor: new(followCursor(t).encode()), Since: timeAt(0)}, code: refusal.CodeConflictingParameters},
		{name: "a cursor with a scope", req: TailRequest{Scope: web1Scope, Cursor: new(followCursor(t).encode())}, code: refusal.CodeConflictingParameters},
		{name: "a prev cursor", req: TailRequest{Cursor: new(prev.encode())}, code: refusal.CodeCursorInvalid},
		{name: "a prev cursor with seen", req: TailRequest{Cursor: new(prev.encode()), Seen: []string{entry}}, code: refusal.CodeCursorInvalid},
		{name: "a cursor no page wrote", req: TailRequest{Cursor: new("token")}, code: refusal.CodeCursorInvalid},
		{name: "a seen entry no page wrote", req: TailRequest{Scope: web1Scope, Since: timeAt(0), Seen: []string{"token"}}, code: refusal.CodeCursorInvalid},
		{name: "an exclusion no page wrote", req: TailRequest{Scope: web1Scope, Excluded: []string{"token"}}, code: refusal.CodeCursorInvalid},
		{name: "a negative message cap", req: TailRequest{Scope: web1Scope, MaxMessageBytes: -1}, code: refusal.CodeBadPage},
		{name: "a grep that does not compile", req: TailRequest{Scope: Scope{Sources: web1Scope.Sources, Grep: "("}}, code: refusal.CodeBadGrep},
		{name: "a grep too long", req: TailRequest{Scope: Scope{Sources: web1Scope.Sources, Grep: strings.Repeat("a", logline.MaxGrep+1)}}, code: refusal.CodeBadGrep},
		{name: "a scope too large for a cursor", req: TailRequest{Scope: scopeOfSize(maxScopeBytes + 1)}, code: refusal.CodeBadScope},
		{name: "too many containers", req: TailRequest{Scope: webScope}, code: refusal.CodeTooMany, mirror: tooMany},
		{name: "a node label with no nodes", req: TailRequest{Scope: Scope{Sources: web1Scope.Sources, Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}}}, code: refusal.CodeNoNodes, mirror: noNodes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mirror := sharedMirror(t)
			if tc.mirror != nil {
				mirror = tc.mirror(t)
			}
			server := newLogServer()
			svc, _ := serviceOver(t, mirror, server)

			resp, err := svc.TailFromCursor(t.Context(), "7", tc.req)
			r, ok := refusal.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.code, r.Code)
			assert.Zero(t, resp)
			assert.Empty(t, server.Requests())
		})
	}
}

// A tail over a service whose log files are closed is the file's error, before
// anything is read.
func TestATailOverClosedLogFilesIsRefused(t *testing.T) {
	t.Parallel()
	server := newLogServer()
	svc, _ := serviceOver(t, sharedMirror(t), server)
	require.NoError(t, svc.Close())

	resp, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: web1Scope})

	assert.ErrorIs(t, err, logstore.ErrClosed)
	assert.Zero(t, resp)
	assert.Empty(t, server.Requests())
}

// A tail from a page's Follow takes the cursor's scope and positions, and drops its
// Until and its padding: an instance with no position starts at the window's Since. It
// runs as the request echoes it, its message cap filled, with the cursor's ResolvedAt.
// (G36, G39)
func TestATailFromAFollowTakesItsScopeAndPositions(t *testing.T) {
	t.Parallel()
	follow := followCursor(t)
	token := follow.encode()

	req, c, grep, err := tailStartCursor(TailRequest{Cursor: &token}, at(2*time.Hour))
	require.NoError(t, err)

	assert.Equal(t, TailRequest{Scope: web1Scope, Cursor: &token, MaxMessageBytes: MaxMessageBytesCap}, req)
	assert.Nil(t, grep)
	assert.Equal(t, web1Scope, c.scope)
	assert.Equal(t, logline.Newer, c.dir)
	assert.Equal(t, follow.positions, c.positions)
	assert.Equal(t, resolvedWindow{Since: timeAt(0), resolvedAt: at(30 * time.Minute)}, c.window)
	assert.Equal(t, logline.Bound{At: logline.MomentAt(at(0)), Inclusive: true}, c.start)
}

// A tail from now or from Since starts as a first page from that moment would, and
// its ResolvedAt is now. A tail from now echoes no Since: it has none. (G36)
func TestATailFromAMomentStartsAsAFirstPage(t *testing.T) {
	t.Parallel()
	now := at(20 * time.Second)
	for _, tc := range []struct {
		name  string
		since *time.Time
		start time.Time
	}{
		{name: "now", start: now},
		{name: "since", since: timeAt(0), start: at(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sent := TailRequest{Sources: web1Scope.Sources, Grep: "even", Since: tc.since, MaxMessageBytes: 100}

			req, c, grep, err := tailStartCursor(sent, now)
			require.NoError(t, err)

			assert.Equal(t, sent, req)
			assert.Equal(t, "even", grep.String())
			assert.Equal(t, now, c.window.resolvedAt)
			assert.Equal(t, logline.Bound{At: logline.MomentAt(tc.start), Inclusive: true}, c.start)
			assert.Empty(t, c.positions)
		})
	}
}

// A tail from a Since no line can be stamped at starts at the nearest moment one can,
// and echoes that moment. (G1, G36)
func TestATailEchoesSinceAsItRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		since time.Time
		want  time.Time
	}{
		{name: "before the first moment", since: minBound.Add(-time.Hour), want: minBound},
		{name: "after the last moment", since: maxBound.Add(time.Hour), want: maxBound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req, c, _, err := tailStartCursor(TailRequest{Scope: web1Scope, Since: &tc.since}, at(0))
			require.NoError(t, err)

			require.NotNil(t, req.Since)
			assert.Equal(t, tc.want, *req.Since)
			assert.Equal(t, logline.Bound{At: logline.MomentAt(tc.want), Inclusive: true}, c.start)
		})
	}
}

// A tail's message cap is the service's own when the request names none or one past
// it, as a page's.
func TestATailCapsItsMessages(t *testing.T) {
	t.Parallel()
	for _, sent := range []int{0, MaxMessageBytesCap + 1} {
		req, _, _, err := tailStartCursor(TailRequest{Scope: web1Scope, MaxMessageBytes: sent}, at(0))
		require.NoError(t, err)
		assert.Equal(t, MaxMessageBytesCap, req.MaxMessageBytes)
	}
}

// Seen merges into a tail's start, the newer line of an instance standing. An entry
// older than the start still applies, though a page's would not, and so does one
// beside a cursor whose After was counted, which a page refuses. (G33, G36, G43)
func TestATailTakesSeenBesideAnyStart(t *testing.T) {
	t.Parallel()
	follow := followCursor(t)
	countedAfter := follow
	countedAfter.window.After, countedAfter.passedAfter = Padding{Lines: 2}, 1
	_, err := decodeCursor(countedAfter.encode())
	require.NoError(t, err, "a cursor a page writes")

	for _, tc := range []struct {
		name string
		req  TailRequest
		seen []logline.Cursor
		want map[instanceKey]logline.Cursor
	}{
		{
			name: "an older line than the start",
			req:  TailRequest{Scope: webScope, Since: timeAt(time.Minute)},
			seen: []logline.Cursor{lineAt(webStream.key, 10*time.Second, 0)},
			want: map[instanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 10*time.Second, 0)},
		},
		{
			name: "an older line than the cursor's position",
			req:  TailRequest{Cursor: new(follow.encode())},
			seen: []logline.Cursor{lineAt(webStream.key, 10*time.Second, 0), lineAt(web2Stream.key, 5*time.Second, 1)},
			want: map[instanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 30*time.Second, 0), keyOf(web2Stream): lineAt(web2Stream.key, 5*time.Second, 1)},
		},
		{
			name: "a newer line beside a counted after",
			req:  TailRequest{Cursor: new(countedAfter.encode())},
			seen: []logline.Cursor{lineAt(webStream.key, 30*time.Second, 1)},
			want: map[instanceKey]logline.Cursor{keyOf(webStream): lineAt(webStream.key, 30*time.Second, 1)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, line := range tc.seen {
				tc.req.Seen = append(tc.req.Seen, logline.Encode(line))
			}

			_, c, _, err := tailStartCursor(tc.req, at(time.Hour))
			require.NoError(t, err)

			got := map[instanceKey]logline.Cursor{}
			for key, p := range c.positions {
				got[key] = p.Cursor
			}
			assert.Equal(t, tc.want, got)
			assert.Zero(t, c.passedBefore)
			assert.Zero(t, c.passedAfter)
		})
	}
}

// A tail runs with the request's exclusions merged with its cursor's. (G29, G36)
func TestATailTakesTheRequestsExclusions(t *testing.T) {
	t.Parallel()
	web1, web2 := exclusionOf(webStream), exclusionOf(web2Stream)
	follow := followCursor(t)
	follow.excluded = []Exclusion{web1}
	token := follow.encode()

	_, c, _, err := tailStartCursor(TailRequest{Cursor: &token, Excluded: []string{web2.Encode()}}, at(time.Hour))
	require.NoError(t, err)

	assert.Equal(t, []Exclusion{web1, web2}, c.excluded)
}
