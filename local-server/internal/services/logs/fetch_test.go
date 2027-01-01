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
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// web1Server is a log server where web-1's app writes a line every second from
// 10:00:00 to 10:00:59, "even N" or "odd N" for its second N.
func web1Server() *logstest.Server {
	s := newLogServer()
	for n := range 60 {
		word := "even"
		if n%2 == 1 {
			word = "odd"
		}
		s.Add("prod/web-1/app", fmt.Sprintf("%s %s %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), word, n))
	}
	return s
}

// firstPageOf is the first page of web-1's app from since to until, seconds past 10:00.
func firstPageOf(t *testing.T, req FetchRequest, since, until time.Duration) FetchResponse {
	t.Helper()
	svc, _ := serviceOver(t, sharedMirror(t), web1Server())
	req.Sources, req.PageFrom = web1Scope.Sources, PageFromFirst
	req.Since, req.Until = timeAt(since), timeAt(until)
	resp, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	return resp
}

// A first page shows its range oldest first, and with nothing past it, no Next (G11).
func TestAFirstPageShowsItsRangeOldestFirst(t *testing.T) {
	t.Parallel()
	resp := firstPageOf(t, FetchRequest{}, 0, 9*time.Second)

	assert.Equal(t, []string{"0s even 0", "1s odd 1", "2s even 2", "3s odd 3", "4s even 4", "5s odd 5", "6s even 6", "7s odd 7", "8s even 8", "9s odd 9"}, stamps(resp.Records))
	assert.Equal(t, Page{}, resp.Page)
	assert.Empty(t, resp.Notices)
}

// A first page cut by its size hands on a Next that goes on from its last line (G18).
func TestAFirstPageCutBySizeHandsOnANext(t *testing.T) {
	t.Parallel()
	resp := firstPageOf(t, FetchRequest{PageSize: 3}, 0, 9*time.Second)

	assert.Equal(t, []string{"0s even 0", "1s odd 1", "2s even 2"}, stamps(resp.Records))
	assert.Nil(t, resp.Page.Prev)
	require.NotNil(t, resp.Page.Next)
	next, err := decodeCursor(*resp.Page.Next)
	require.NoError(t, err)
	last := logline.CursorOf(resp.Records[2])
	require.Len(t, next.positions, 1)
	assert.Equal(t, last, next.positions[keyOfRecord(resp.Records[2])].Cursor)
}

// Since and Until include the lines stamped at them (G1).
func TestAFirstPageIncludesItsBounds(t *testing.T) {
	t.Parallel()
	resp := firstPageOf(t, FetchRequest{}, 3*time.Second, 5*time.Second)

	assert.Equal(t, []string{"3s odd 3", "4s even 4", "5s odd 5"}, stamps(resp.Records))
}

// A Since between two lines starts the page at the first line past it.
func TestAFirstPageStartsBetweenTwoLines(t *testing.T) {
	t.Parallel()
	resp := firstPageOf(t, FetchRequest{}, 3500*time.Millisecond, 5*time.Second)

	assert.Equal(t, []string{"4s even 4", "5s odd 5"}, stamps(resp.Records))
}

// With no Since, a page starts at the log's first line.
func TestAFirstPageWithNoSinceStartsAtTheFirstLine(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), web1Server())

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst, Until: timeAt(2 * time.Second)})
	require.NoError(t, err)

	assert.Equal(t, []string{"0s even 0", "1s odd 1", "2s even 2"}, stamps(resp.Records))
}

// A line at the first moment the file can hold is a page's first line.
func TestAFirstPageStartsAtALineAtTheFirstMoment(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", minBound.Format(logline.KubeletTimeFormat)+" first")
	s.Add("prod/web-1/app", at(0).Format(logline.KubeletTimeFormat)+" second")
	svc, _ := serviceOver(t, sharedMirror(t), s)

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst, Until: timeAt(0)})
	require.NoError(t, err)

	require.Len(t, resp.Records, 2)
	assert.Equal(t, "first", resp.Records[0].Message)
	assert.Equal(t, "second", resp.Records[1].Message)
}

// A page keeps the lines its grep matches (G6).
func TestAFirstPageKeepsTheLinesItsGrepMatches(t *testing.T) {
	t.Parallel()
	resp := firstPageOf(t, FetchRequest{Grep: "even"}, 0, 9*time.Second)

	assert.Equal(t, []string{"0s even 0", "2s even 2", "4s even 4", "6s even 6", "8s even 8"}, stamps(resp.Records))
}

// A page echoes its request as it ran, with the defaults filled.
func TestAFirstPageEchoesItsDefaults(t *testing.T) {
	t.Parallel()
	resp := firstPageOf(t, FetchRequest{}, 0, 9*time.Second)

	assert.Equal(t, DefaultPageSize, resp.Request.PageSize)
	assert.Equal(t, web1Scope, resp.Request.Scope)
	assert.Equal(t, at(0), *resp.Request.Since)
}

// A request that cannot be served is refused with its code, before anything is read:
// each code G34 lists, for a request that earns it (G1, G34). Seen beside a cursor it
// cannot go with is TestSeenBesideACursorItCannotGoWithIsRefused's.
func TestARequestThatCannotBeServedIsRefused(t *testing.T) {
	t.Parallel()
	pageOf := func(req FetchRequest) FetchRequest {
		req.PageFrom = PageFromFirst
		return req
	}
	// Each is a mirror that refuses a scope the shared one reads.
	tooMany := func(t *testing.T) *fakeService {
		f := webMirror(t)
		addPods(t, f, MaxStreams-1) // with web-1 and web-2, one container over
		return f
	}
	noNodes := func(t *testing.T) *fakeService {
		return newMirror(t, webObjects()...)
	}
	noPods := func(t *testing.T) *fakeService {
		return newMirror(t, workload("apps/v1", "Deployment", "web", "dep-web", nil))
	}
	noCache := func(t *testing.T) *fakeService {
		f := sharedMirror(t)
		f.active.Cache = nil
		return f
	}
	syncing := func(t *testing.T) *fakeService {
		f := sharedMirror(t)
		f.health = cluster.ClusterCacheHealth{Reason: "Connecting"}
		return f
	}
	for _, tc := range []struct {
		name string
		req  FetchRequest
		code refusal.Code
		// mirror builds the cluster the request reads, sharedMirror's when nil.
		mirror func(t *testing.T) *fakeService
	}{
		{name: "neither a first page nor a cursor", req: FetchRequest{Scope: web1Scope}, code: refusal.CodeConflictingParameters},
		{name: "a first page and a cursor", req: FetchRequest{PageFrom: PageFromFirst, Cursor: new("token")}, code: refusal.CodeConflictingParameters},
		{name: "a first page from neither end", req: FetchRequest{Scope: web1Scope, PageFrom: "middle"}, code: refusal.CodeConflictingParameters},
		{name: "a cursor with a scope", req: FetchRequest{Scope: web1Scope, Cursor: new("token")}, code: refusal.CodeConflictingParameters},
		{name: "a cursor with a window", req: FetchRequest{Cursor: new("token"), Window: Window{Since: timeAt(0)}}, code: refusal.CodeConflictingParameters},
		{name: "a cursor with a grep", req: FetchRequest{Cursor: new("token"), Scope: Scope{Grep: "a"}}, code: refusal.CodeConflictingParameters},
		{name: "seen with padding", req: pageOf(FetchRequest{Scope: web1Scope, Seen: []string{"line"}, After: Padding{Lines: 1}}), code: refusal.CodeConflictingParameters},
		{name: "padding of lines and a span", req: pageOf(FetchRequest{Scope: web1Scope, Before: Padding{Lines: 1, Span: time.Second}}), code: refusal.CodeConflictingParameters},
		{name: "since after until", req: pageOf(FetchRequest{Scope: web1Scope, Since: timeAt(5 * time.Second), Until: timeAt(3 * time.Second)}), code: refusal.CodeInvalidRange},
		{name: "padding of negative lines", req: pageOf(FetchRequest{Scope: web1Scope, Before: Padding{Lines: -1}}), code: refusal.CodeBadPadding},
		{name: "padding of too many lines", req: pageOf(FetchRequest{Scope: web1Scope, After: Padding{Lines: MaxPageSize + 1}}), code: refusal.CodeBadPadding},
		{name: "padding of a negative span", req: pageOf(FetchRequest{Scope: web1Scope, After: Padding{Span: -time.Second}}), code: refusal.CodeBadPadding},
		{name: "padding of too long a span", req: pageOf(FetchRequest{Scope: web1Scope, Before: Padding{Span: MaxPaddingSpan + time.Nanosecond}}), code: refusal.CodeBadPadding},
		{name: "a page too big", req: pageOf(FetchRequest{Scope: web1Scope, PageSize: MaxPageSize + 1}), code: refusal.CodeBadPage},
		{name: "a negative page", req: pageOf(FetchRequest{Scope: web1Scope, PageSize: -1}), code: refusal.CodeBadPage},
		{name: "a negative message cap", req: pageOf(FetchRequest{Scope: web1Scope, MaxMessageBytes: -1}), code: refusal.CodeBadPage},
		{name: "a negative page cap", req: pageOf(FetchRequest{Scope: web1Scope, MaxPageBytes: -1}), code: refusal.CodeBadPage},
		{name: "a grep that does not compile", req: pageOf(FetchRequest{Sources: web1Scope.Sources, Grep: "("}), code: refusal.CodeBadGrep},
		{name: "a grep too long", req: pageOf(FetchRequest{Sources: web1Scope.Sources, Grep: strings.Repeat("a", logline.MaxGrep+1)}), code: refusal.CodeBadGrep},
		{name: "a filter field Kubetail does not know", req: pageOf(FetchRequest{Sources: web1Scope.Sources, Filters: []ScopeFilter{{Field: "rack", Values: []string{"a"}}}}), code: refusal.CodeBadScope},
		{name: "a source kind Kubetail does not know", req: pageOf(FetchRequest{Sources: []ScopeSource{{Namespace: "prod", Kind: "cronjobs", Name: "web"}}}), code: refusal.CodeBadScope},
		{name: "a scope too large for a cursor", req: pageOf(FetchRequest{Scope: scopeOfSize(maxScopeBytes + 1)}), code: refusal.CodeBadScope},
		{name: "a cursor no page wrote", req: FetchRequest{Cursor: new("token")}, code: refusal.CodeCursorInvalid},
		{name: "a cursor of another version", req: FetchRequest{Cursor: new(deflated(t, `{"schemaVersion":2}`))}, code: refusal.CodeCursorInvalid},
		{name: "a seen entry no page wrote", req: pageOf(FetchRequest{Scope: web1Scope, Seen: []string{"token"}}), code: refusal.CodeCursorInvalid},
		{name: "an exclusion no page wrote", req: pageOf(FetchRequest{Scope: web1Scope, Excluded: []string{"token"}}), code: refusal.CodeCursorInvalid},
		{name: "too many containers", req: pageOf(FetchRequest{Scope: webScope}), code: refusal.CodeTooMany, mirror: tooMany},
		{name: "a node label with no nodes", req: pageOf(FetchRequest{Sources: web1Scope.Sources, Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}}), code: refusal.CodeNoNodes, mirror: noNodes},
		{name: "a kind the cache does not mirror", req: pageOf(FetchRequest{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceJob, Name: "nightly"}}}), code: refusal.CodeNotMirrored},
		{name: "a cache with no pods", req: pageOf(FetchRequest{Scope: web1Scope}), code: refusal.CodeNotMirrored, mirror: noPods},
		{name: "no cache", req: pageOf(FetchRequest{Scope: web1Scope}), code: refusal.CodeNoCache, mirror: noCache},
		{name: "a cache still syncing", req: pageOf(FetchRequest{Scope: web1Scope}), code: refusal.CodeSyncing, mirror: syncing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mirror := sharedMirror(t)
			if tc.mirror != nil {
				mirror = tc.mirror(t)
			}
			server := newLogServer()
			svc, _ := serviceOver(t, mirror, server)

			resp, err := svc.Fetch(t.Context(), "7", tc.req)
			r, ok := refusal.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.code, r.Code)
			assert.Zero(t, resp)
			assert.Empty(t, server.Requests())
		})
	}
}

// A page reads nothing of an instance its request excludes, from the kubelet or the
// file, and lists the exclusion. The page's Next carries it, so the next page sent
// without it reads none either. (G29, G31)
func TestAPageReadsNoInstanceItsRequestExcludes(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := serviceOver(t, sharedMirror(t), s)
	excluded := exclusionOf(webStream)

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{
		Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 1,
		Excluded: []string{excluded.Encode()},
	})
	require.NoError(t, err)
	assert.Equal(t, []int{3}, secondsOf(first.Records))
	assert.Equal(t, []Exclusion{excluded}, first.Excluded)
	require.NotNil(t, first.Page.Next)

	second, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, PageSize: 1})
	require.NoError(t, err)
	assert.Equal(t, []int{12}, secondsOf(second.Records))
	assert.Equal(t, []Exclusion{excluded}, second.Excluded)
	assert.Empty(t, s.RequestsOf("prod/web-1/app"))
}

// A mirror that lags a restart has the first page cache the new instance's lines under
// the old one. Once the mirror catches up, a page that excludes the new instance trims
// them back out and shows the old instance's own line; a page without the exclusion
// reads the new instance again. (G29)
func TestAnExcludedRestartCannotLeakThroughThePreviousInstance(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, "2026-10-08T10:00:05.100000000Z old")
	s.Restart(key, "2026-10-08T10:00:05.800000000Z new", "2026-10-08T10:00:05.900000000Z next")
	svc, f := serviceOver(t, webMirror(t), s)
	req := FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 1}
	lagging, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	require.Len(t, lagging.Records, 1)
	require.Equal(t, "new", lagging.Records[0].Message)
	require.Equal(t, webStream.gen.instance, lagging.Records[0].ContainerID)
	reads := len(s.RequestsOf(key))

	body := restartedWeb1()
	app := appStatus(body)
	app["state"] = map[string]any{"running": map[string]any{"startedAt": "2026-10-08T10:00:05Z"}}
	f.store.Apply(t, body)
	denied := Exclusion{Stream: webStream.key, Instance: app["containerID"].(string), Reason: refusal.CodeDenied}
	req.Excluded = []string{denied.Encode()}
	page, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	assert.Len(t, s.RequestsOf(key), reads)
	assert.NotEmpty(t, s.RequestsOf(key+"/previous"))
	require.Len(t, page.Records, 1)
	assert.Equal(t, "old", page.Records[0].Message)
	assert.Equal(t, webStream.gen.instance, page.Records[0].ContainerID)

	req.Excluded = nil
	req.PageSize = 0
	fresh, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	require.Len(t, fresh.Records, 3)
	assert.Equal(t, "new", fresh.Records[1].Message)
	assert.Equal(t, denied.Instance, fresh.Records[1].ContainerID)
}

// An exclusion of an instance that leaves the view during the page's reads is in effect
// no more: web-1 restarts twice while web-2 is read, so the page lists no exclusion of
// web-1's first instance, and its cursor carries none. (G31)
func TestAnExclusionOfAnInstanceThatLeftDuringThePagesReadsIsDropped(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	s := webServer()
	var restart sync.Once
	s.OnRequest = func(int) { restart.Do(func() { f.store.Apply(t, web1At(2)) }) }
	svc, _ := serviceOver(t, f, s)

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{
		Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 1,
		Excluded: []string{exclusionOf(webStream).Encode()},
	})
	require.NoError(t, err)
	assert.Equal(t, []int{3}, secondsOf(resp.Records))
	assert.Empty(t, resp.Excluded)
	require.NotNil(t, resp.Page.Next)
	next, err := decodeCursor(*resp.Page.Next)
	require.NoError(t, err)
	assert.Empty(t, next.excluded)
}

// A cursor made before an exclusion, sent with it, reads none of the instance, though
// the file holds its lines. Sent without it, it reads them. (G29, G31)
func TestACursorMadeBeforeAnExclusionLeavesItsInstanceOutWhenSentWithIt(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{0}, secondsOf(first.Records))
	second, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{3}, secondsOf(second.Records))
	require.NotNil(t, second.Page.Prev)

	excluded := exclusionOf(webStream)
	with, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: second.Page.Prev, PageSize: 1, Excluded: []string{excluded.Encode()}})
	require.NoError(t, err)
	assert.Empty(t, with.Records)
	assert.Equal(t, []Exclusion{excluded}, with.Excluded)

	without, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: second.Page.Prev, PageSize: 1})
	require.NoError(t, err)
	assert.Equal(t, []int{0}, secondsOf(without.Records))
	assert.Nil(t, without.Excluded)
}

// An exclusion of an instance the view does not read is in effect nowhere: the page
// does not list it, and its cursor does not carry it. (G31)
func TestAnExclusionOfAnInstanceTheViewDoesNotReadIsDropped(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())
	gone := webStream
	gone.key.PodName, gone.gen.instance = "web-0", containerID("uid-web-0", "app", 0)

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{
		Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 1,
		Excluded: []string{exclusionOf(gone).Encode()},
	})
	require.NoError(t, err)
	assert.Equal(t, []int{0}, secondsOf(resp.Records))
	assert.Nil(t, resp.Excluded)
	require.NotNil(t, resp.Page.Next)
	next, err := decodeCursor(*resp.Page.Next)
	require.NoError(t, err)
	assert.Nil(t, next.excluded)
}

// A request runs with each default it left at 0, and each cap over its bound brought
// down to it.
func TestARequestRunsWithItsDefaults(t *testing.T) {
	t.Parallel()
	got, err := normalizeRequest(FetchRequest{PageFrom: PageFromFirst})
	require.NoError(t, err)
	assert.Equal(t, DefaultPageSize, got.PageSize)
	assert.Equal(t, MaxMessageBytesCap, got.MaxMessageBytes)
	assert.Equal(t, MaxPageBytesCap, got.MaxPageBytes)

	got, err = normalizeRequest(FetchRequest{PageFrom: PageFromFirst, PageSize: 3, MaxMessageBytes: 1 << 30, MaxPageBytes: 1 << 30})
	require.NoError(t, err)
	assert.Equal(t, 3, got.PageSize)
	assert.Equal(t, MaxMessageBytesCap, got.MaxMessageBytes)
	assert.Equal(t, MaxPageBytesCap, got.MaxPageBytes)

	got, err = normalizeRequest(FetchRequest{PageFrom: PageFromFirst, MaxMessageBytes: 10, MaxPageBytes: 20})
	require.NoError(t, err)
	assert.Equal(t, 10, got.MaxMessageBytes)
	assert.Equal(t, 20, got.MaxPageBytes)
}

// A first page runs as its cursor says: the scope and the window it holds, on the
// page's clock in UTC.
func TestAFirstPageRunsAsItsCursorSays(t *testing.T) {
	t.Parallel()
	req := FetchRequest{Sources: web1Scope.Sources, Grep: "a+", Since: timeAt(0), PageFrom: PageFromFirst}
	now := at(time.Minute).In(time.FixedZone("east", 3600))

	spec, err := pageSpecOf(req, now)
	require.NoError(t, err)
	assert.Equal(t, req, spec.req)
	assert.Equal(t, logline.Newer, spec.cursor.dir)
	assert.Equal(t, at(time.Minute), spec.cursor.window.resolvedAt)
	assert.Equal(t, time.UTC, spec.cursor.window.resolvedAt.Location())
	assert.Equal(t, "a+", spec.grep.String())
}

// The page's test of a line is its grep, nil passing every line.
func TestAPagesTestOfALineIsItsGrep(t *testing.T) {
	t.Parallel()
	spec, err := pageSpecOf(FetchRequest{Grep: "even", PageFrom: PageFromFirst}, at(0))
	require.NoError(t, err)
	assert.True(t, spec.keepLine(0, "even 2"))
	assert.False(t, spec.keepLine(0, "odd 3"))
	assert.True(t, spec.keepLine(0, "\x1b[31meven\x1b[0m 4"), "the grep reads a line without its colors")

	spec, err = pageSpecOf(FetchRequest{PageFrom: PageFromFirst}, at(0))
	require.NoError(t, err)
	assert.True(t, spec.keepLine(0, "anything"))
}

// scriptedReader answers next with its function.
type scriptedReader func(ctx context.Context, n int) (readerResult, error)

func (r scriptedReader) next(ctx context.Context, n int) (readerResult, error) { return r(ctx, n) }

// readerOf is a reader that answers rr, having been asked for n lines.
func readerOf(t *testing.T, rr readerResult, n int) lineReader {
	return scriptedReader(func(_ context.Context, got int) (readerResult, error) {
		assert.Equal(t, n, got)
		return rr, nil
	})
}

// A page runs one reader per stream, each asked for the page's lines plus one, and
// answers how each went in the readers' order.
func TestAPageRunsEachReaderForItsLinesPlusOne(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 3}}
	first := readerResult{records: []logline.Record{line("web-1", "app", 0, "a")}}
	second := readerResult{records: []logline.Record{line("web-2", "app", 0, "b")}}

	got, err := pq.readAll(t.Context(), []lineReader{readerOf(t, first, 4), readerOf(t, second, 4)})
	require.NoError(t, err)
	assert.Equal(t, []readerResult{first, second}, got)
}

// A reader that fails fails the page with its error, and cancels the others.
func TestAReaderThatFailsFailsThePage(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 3}}
	broken := errors.New("file broke")
	waiting := scriptedReader(func(ctx context.Context, _ int) (readerResult, error) {
		<-ctx.Done()
		return readerResult{}, ctx.Err()
	})
	failing := scriptedReader(func(context.Context, int) (readerResult, error) { return readerResult{}, broken })

	_, err := pq.readAll(t.Context(), []lineReader{waiting, failing})
	assert.ErrorIs(t, err, broken)
}

// A page whose read met another server fails with that, though its own context ended
// in the same moment: the caller hears the server moved, not its cancel.
func TestAPageThatMetAnotherServerSaysSoThoughItsContextEnded(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The connection reaches another server than the mirror's, and the page's context
	// ends before the read hears so.
	f.lease.serverUID, f.lease.asked = "uid-2", cancel

	_, err := svc.Fetch(ctx, "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst})

	assert.ErrorIs(t, err, cluster.ErrIdentityMismatch)
}

// A reader's panic goes on though another reader failed first and its error is the
// context's cause.
func TestAReadersPanicOutlivesAnotherReadersError(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 3}}
	failing := scriptedReader(func(context.Context, int) (readerResult, error) { return readerResult{}, errors.New("file broke") })
	panicking := scriptedReader(func(ctx context.Context, _ int) (readerResult, error) {
		<-ctx.Done()
		panic("a bug")
	})

	assert.PanicsWithValue(t, "a bug", func() {
		_, _ = pq.readAll(t.Context(), []lineReader{failing, panicking})
	})
}

// A page whose caller's context ended fails with the context's error, whatever cause
// the caller gave it and whatever a reader answered as it stopped.
func TestAPageWhoseContextEndedFailsWithItsError(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 3}}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errors.New("custom"))
	stopped := scriptedReader(func(ctx context.Context, _ int) (readerResult, error) {
		<-ctx.Done()
		return readerResult{}, ctx.Err()
	})
	broken := scriptedReader(func(ctx context.Context, _ int) (readerResult, error) {
		<-ctx.Done()
		return readerResult{}, errors.New("file broke")
	})
	done := scriptedReader(func(context.Context, int) (readerResult, error) { return readerResult{}, nil })

	for _, readers := range [][]lineReader{{stopped}, {broken}, {done}} {
		_, err := pq.readAll(ctx, readers)
		assert.ErrorIs(t, err, context.Canceled)
	}
}

// The resolve after a page's reads refuses a label filter the mirror has no nodes to
// apply, as the first does.
func TestAPageWithNoNodesToFilterByIsRefusedAfterItsReads(t *testing.T) {
	t.Parallel()
	f := newMirror(t, webObjects()...)
	svc, _ := serviceOver(t, f, newLogServer())
	scope := Scope{Sources: web1Scope.Sources, Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}}}

	_, _, err := svc.viewMoved(t.Context(), "7", pageSpec{cursor: pageCursor{scope: scope}}, resolvedScope{})
	_, ok := errors.AsType[refusal.NoNodes](err)
	assert.True(t, ok, "%v", err)
}

// webStream is web-1's app as a page reads it.
var webStream = stream{
	key: logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"},
	gen: generation{uid: "uid-web-1", instance: containerID("uid-web-1", "app", 0)},
}

// webLines is web-1's app's lines at each of seconds.
func webLines(seconds ...int) []logline.Record {
	out := make([]logline.Record, len(seconds))
	for i, s := range seconds {
		out[i] = line("web-1", "app", time.Duration(s)*time.Second, fmt.Sprint(s))
	}
	return out
}

// A page is cut to its size, and ends at its last line; one with room for every line
// its reader found is not cut.
func TestAPageIsCutToItsSize(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 3, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap}, cursor: pageCursor{dir: logline.Newer}}
	pq.readerResults = []readerResult{{st: webStream, records: webLines(0, 1, 2, 3), stop: stop{kind: stopFull}}}

	records, at, notices := pq.cut()
	assert.Equal(t, webLines(0, 1, 2), records)
	assert.Equal(t, &mergePlace{rank: 0, pos: passedAt(2).Pos}, at)
	assert.Empty(t, notices)

	pq.readerResults = []readerResult{{st: webStream, records: webLines(0, 1), stop: stop{kind: stopFar}}}
	records, at, _ = pq.cut()
	assert.Equal(t, webLines(0, 1), records)
	assert.Nil(t, at)
}

// A page cut at a reader's stop and by its size ends at the nearer.
func TestAPageCutAtAStopIsCutToItsSizeToo(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 2, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap}, cursor: pageCursor{dir: logline.Newer}}
	pq.readerResults = []readerResult{cutAt(readerRead(webStream, stopCut, 0, 4)), readerRead(web2Stream, stopFull, 1, 2, 3)}

	records, at, _ := pq.cut()
	assert.Equal(t, []int{0, 1}, secondsOf(records))
	assert.Equal(t, &mergePlace{rank: 1, pos: passedAt(1).Pos}, at)

	pq.readerResults = []readerResult{cutAt(readerRead(webStream, stopCut, 0)), readerRead(web2Stream, stopFull, 1, 2, 3)}
	records, at, _ = pq.cut()
	assert.Equal(t, []int{0}, secondsOf(records))
	assert.Equal(t, &mergePlace{rank: 0, pos: passedAt(0).Pos}, at)
}

// A page cut by its byte cap ends at its last line that fit, and the line it dropped
// is where the next page starts (G9).
func TestAPageCutByItsByteCapEndsAtItsLastLine(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 3, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: 100}, cursor: pageCursor{dir: logline.Newer}}
	lines := webLines(0, 3, 5)
	for i := range lines {
		lines[i].Message = strings.Repeat("x", 60)
	}
	pq.readerResults = []readerResult{{st: webStream, records: lines, stop: stop{kind: stopFar}}}

	records, at, notices := pq.cut()
	assert.Equal(t, lines[:1], records)
	assert.Equal(t, &mergePlace{rank: 0, pos: passedAt(0).Pos}, at)
	assert.Empty(t, notices)
}

// A page's message cap applies to each of its lines before its byte cap (G8, G9).
func TestAPageCapsEachMessageBeforeItsBytes(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 3, MaxMessageBytes: 40, MaxPageBytes: 100}, cursor: pageCursor{dir: logline.Newer}}
	lines := webLines(0, 3)
	for i := range lines {
		lines[i].Message = strings.Repeat("x", 60)
	}
	pq.readerResults = []readerResult{{st: webStream, records: lines, stop: stop{kind: stopFar}}}

	records, at, _ := pq.cut()
	require.Len(t, records, 2)
	for _, rec := range records {
		assert.Equal(t, strings.Repeat("x", 40), rec.Message)
		assert.Equal(t, 20, rec.TruncatedBytes)
	}
	assert.Nil(t, at)
}

// A page stamps the chunks its lines came from, and no chunk its reader read past
// the page.
func TestAPageStampsTheChunksOfTheLinesItShows(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	lines := func(seconds ...int) []logstore.Line {
		out := make([]logstore.Line, len(seconds))
		for i, s := range seconds {
			out[i] = logstore.Line{TS: at(time.Duration(s) * time.Second).UnixNano(), Message: fmt.Sprint(s)}
		}
		return out
	}
	row := seedStamped(t, svc, f, rowOf("web-1", "app"), false, logstore.Fill{Lines: lines(0, 1)}, logstore.Fill{Lines: lines(5, 6)})
	reg, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)
	var chunks []logstore.Chunk
	require.NoError(t, reg.File().Read(t.Context(), func(r logstore.Reader) error {
		chunks, err = r.Chunks(row)
		return err
	}))
	require.Len(t, chunks, 2)
	var passed []logsync.PassedLine
	for _, l := range lines(0, 1, 5, 6) {
		passed = append(passed, logsync.PassedLine{Pos: l.Pos})
	}
	pq := &pageQuery{reg: reg, readerResults: []readerResult{{st: webStream, records: webLines(0, 1, 5, 6), passed: passed, chunks: chunks}}}

	pq.stamp(t.Context(), webLines(0, 1))

	require.NoError(t, reg.File().Read(t.Context(), func(r logstore.Reader) error {
		chunks, err = r.Chunks(row)
		return err
	}))
	assert.NotZero(t, chunks[0].ReadAt)
	assert.Zero(t, chunks[1].ReadAt)
}

// A page cut at a reader's stop stamps no chunk another reader read past the cut.
func TestAPageCutAtAStopStampsNoChunkPastItsCut(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	fill := func(s int) logstore.Fill {
		return logstore.Fill{Lines: []logstore.Line{{Pos: passedAt(s).Pos, Message: fmt.Sprint(s)}}}
	}
	row1 := seedStamped(t, svc, f, rowOf("web-1", "app"), false, fill(1))
	row2 := seedStamped(t, svc, f, rowOf("web-2", "app"), false, fill(0), fill(5))
	reg, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)
	chunksOf := func(row int64) []logstore.Chunk {
		var chunks []logstore.Chunk
		require.NoError(t, reg.File().Read(t.Context(), func(r logstore.Reader) error {
			var err error
			chunks, err = r.Chunks(row)
			return err
		}))
		return chunks
	}
	web1, web2 := cutAt(readerRead(webStream, stopCut, 1)), readerRead(web2Stream, stopFar, 0, 5)
	web1.chunks, web2.chunks = chunksOf(row1), chunksOf(row2)
	require.Len(t, web2.chunks, 2)
	pq := &pageQuery{
		reg: reg, req: FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap},
		cursor: pageCursor{dir: logline.Newer}, readerResults: []readerResult{web1, web2},
	}

	records, _, _ := pq.cut()
	require.Equal(t, []int{0, 1}, secondsOf(records))
	pq.stamp(t.Context(), records)

	assert.NotZero(t, chunksOf(row1)[0].ReadAt)
	assert.NotZero(t, chunksOf(row2)[0].ReadAt)
	assert.Zero(t, chunksOf(row2)[1].ReadAt)
}

// An answer holds its lines oldest first, the request as it ran and the first page's
// clock, and notices that are never nil.
func TestAnAnswerHoldsItsLinesOldestFirst(t *testing.T) {
	t.Parallel()
	req := FetchRequest{PageSize: 3}
	pq := &pageQuery{req: req, cursor: pageCursor{dir: logline.Older, window: resolvedWindow{resolvedAt: at(time.Hour)}}}

	resp := pq.answer(webLines(2, 1, 0), Page{}, nil, pq.cursor.excluded)
	assert.Equal(t, webLines(0, 1, 2), resp.Records)
	assert.Equal(t, req, resp.Request)
	assert.Equal(t, at(time.Hour), resp.ResolvedAt)
	assert.NotNil(t, resp.Notices)
	assert.Empty(t, resp.Notices)
}

// poll fetches the page cursor names, and requires it to be a page.
func poll(t *testing.T, svc *Service, cursor *string) FetchResponse {
	t.Helper()
	require.NotNil(t, cursor)
	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: cursor})
	require.NoError(t, err)
	return resp
}

// On a live window, the newest page sets Follow and no Next, from either end. A page
// from the end that holds every line has no Prev (G5, G19).
func TestALiveWindowsNewestPageSetsFollow(t *testing.T) {
	t.Parallel()
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		t.Run(string(from), func(t *testing.T) {
			t.Parallel()
			svc, _ := serviceOver(t, sharedMirror(t), webServer())

			resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: from})
			require.NoError(t, err)

			assert.Equal(t, []int{0, 3, 5, 12}, secondsOf(resp.Records))
			assert.NotNil(t, resp.Page.Follow)
			assert.Nil(t, resp.Page.Next)
			assert.Nil(t, resp.Page.Prev)
		})
	}
}

// A live window's newest page from the end with older lines past it sets Prev and
// Follow, and its Follow polls from its newest lines (G5, G19).
func TestALiveWindowsNewestPageFromTheEndPollsFromItsNewestLines(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := serviceOver(t, sharedMirror(t), s)

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromLast, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, []int{5, 12}, secondsOf(first.Records))
	assert.NotNil(t, first.Page.Prev)
	assert.Nil(t, first.Page.Next)

	writeWeb(s, "web-2", 13)
	assert.Equal(t, []int{13}, secondsOf(poll(t, svc, first.Page.Follow).Records))
}

// After web-1 writes one more line, a poll shows it and sets Follow again. A poll with
// nothing new shows no line and sets Follow again (G5).
func TestAPollShowsTheLinesWrittenSince(t *testing.T) {
	t.Parallel()
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		t.Run(string(from), func(t *testing.T) {
			t.Parallel()
			s := webServer()
			svc, _ := serviceOver(t, sharedMirror(t), s)
			first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: from})
			require.NoError(t, err)

			writeWeb(s, "web-1", 13)
			polled := poll(t, svc, first.Page.Follow)
			assert.Equal(t, []int{13}, secondsOf(polled.Records))
			assert.NotNil(t, polled.Page.Follow)
			assert.Nil(t, polled.Page.Next)
			assert.NotNil(t, polled.Page.Prev)
			assert.Equal(t, first.ResolvedAt, polled.ResolvedAt)

			quiet := poll(t, svc, polled.Page.Follow)
			assert.Empty(t, quiet.Records)
			assert.NotNil(t, quiet.Page.Follow)
			assert.Nil(t, quiet.Page.Next)
		})
	}
}

// A poll that finds more than a page sets Next, and the pages from it end in a Follow
// (G5, G18).
func TestAPollWithMoreThanAPageSetsNext(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := serviceOver(t, sharedMirror(t), s)
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst})
	require.NoError(t, err)
	for second := 13; second <= 15; second++ {
		writeWeb(s, "web-1", second)
	}

	polled, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Follow, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, []int{13, 14}, secondsOf(polled.Records))
	assert.Nil(t, polled.Page.Follow)

	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: polled.Page.Next, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, []int{15}, secondsOf(next.Records))
	assert.NotNil(t, next.Page.Follow)
	assert.Nil(t, next.Page.Next)
}

// web-1's clock runs slow. After a page that showed 10:00:12, web-1 writes a line
// stamped 10:00:08. The next poll shows it, once, and no later poll does (G12).
func TestAPollShowsALateLineOnce(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := serviceOver(t, sharedMirror(t), s)
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst})
	require.NoError(t, err)
	require.Equal(t, []int{0, 3, 5, 12}, secondsOf(first.Records))

	writeWeb(s, "web-1", 8)
	polled := poll(t, svc, first.Page.Follow)
	assert.Equal(t, []int{8}, secondsOf(polled.Records))
	assert.Equal(t, "web-1", polled.Records[0].Stream.PodName)

	again := poll(t, svc, polled.Page.Follow)
	assert.Empty(t, again.Records)
	assert.NotNil(t, again.Page.Follow)
}

// A view no pod passes answers an empty page, with Follow while its window is live and
// with no cursor once it is closed (G19, G35).
func TestAViewWithNoContainerAnswersAnEmptyPage(t *testing.T) {
	t.Parallel()
	nowhere := webScope
	nowhere.Filters = []ScopeFilter{{Field: FilterZone, Values: []string{"nowhere"}}}
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		t.Run(string(from), func(t *testing.T) {
			t.Parallel()
			svc, _ := serviceOver(t, sharedMirror(t), webServer())

			live, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: nowhere, PageFrom: from})
			require.NoError(t, err)
			assert.Empty(t, live.Records)
			assert.Equal(t, Page{Follow: live.Page.Follow}, live.Page)
			require.NotNil(t, live.Page.Follow)

			polled := poll(t, svc, live.Page.Follow)
			assert.Empty(t, polled.Records)
			assert.Equal(t, Page{Follow: polled.Page.Follow}, polled.Page)
			require.NotNil(t, polled.Page.Follow)

			closed, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: nowhere, PageFrom: from, Until: timeAt(time.Minute)})
			require.NoError(t, err)
			assert.Empty(t, closed.Records)
			assert.Equal(t, Page{}, closed.Page)
		})
	}
}

// A counted After reads up to the first page's clock, and polls fill the rest as its
// lines arrive. The window closes when it is full (G5).
func TestPollsFillACountedAfter(t *testing.T) {
	t.Parallel()
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		t.Run(string(from), func(t *testing.T) {
			t.Parallel()
			s := webServer()
			svc, _ := serviceOver(t, sharedMirror(t), s)
			svc.set.now = func() time.Time { return at(10 * time.Second) }

			first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: from, Until: timeAt(4 * time.Second), After: Padding{Lines: 3}})
			require.NoError(t, err)
			assert.Equal(t, []int{0, 3, 5}, secondsOf(first.Records), "10:00:12 lies past the clock")
			require.NotNil(t, first.Page.Follow)

			polled := poll(t, svc, first.Page.Follow)
			assert.Equal(t, []int{12}, secondsOf(polled.Records))
			require.NotNil(t, polled.Page.Follow, "the After owes one more line")

			writeWeb(s, "web-1", 20)
			writeWeb(s, "web-1", 21)
			full := poll(t, svc, polled.Page.Follow)
			assert.Equal(t, []int{20}, secondsOf(full.Records))
			assert.Nil(t, full.Page.Follow)
			assert.Nil(t, full.Page.Next)
		})
	}
}

// quietWeb is a server on which web-1 has written the lines at seconds past 10:00, and
// web-2 none yet.
func quietWeb(seconds ...int) *logstest.Server {
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(seconds...)...)
	s.Add("prod/web-2/app")
	return s
}

// An exclusion leaves the counted After what the pages delivered of it: the poll that
// excludes the one instance with a position owes no more than the cursor did (G3, G5,
// G29).
func TestAnExclusionKeepsWhatTheCountedAfterDelivered(t *testing.T) {
	t.Parallel()
	s := quietWeb(5)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.now = func() time.Time { return at(10 * time.Second) }

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromLast, Since: timeAt(2 * time.Second), Until: timeAt(4 * time.Second), Before: Padding{Lines: 1}, After: Padding{Lines: 2}})
	require.NoError(t, err)
	require.Equal(t, []int{5}, secondsOf(first.Records))
	without, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Follow, Excluded: []string{exclusionOf(webStream).Encode()}})
	require.NoError(t, err)
	require.Empty(t, without.Records)

	writeWeb(s, "web-2", 6)
	writeWeb(s, "web-2", 7)
	full := poll(t, svc, without.Page.Follow)
	assert.Equal(t, []int{6}, secondsOf(full.Records), "the After's second line")
	assert.Nil(t, full.Page.Follow)
	assert.Nil(t, full.Page.Next)
}

// A poll whose one instance with a position is excluded hands on a Prev with no
// position. That page reads no After behind it again, so every cursor of the traversal
// decodes, and the polls deliver the After (G3, G19).
func TestAPrevWithNoPositionReadsNoCountedAfterAgain(t *testing.T) {
	t.Parallel()
	s := quietWeb(1)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.now = func() time.Time { return at(10 * time.Second) }

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(4 * time.Second), After: Padding{Lines: 2}, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{1}, secondsOf(first.Records))
	without, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Follow, PageSize: 1, Excluded: []string{exclusionOf(webStream).Encode()}})
	require.NoError(t, err)
	require.Empty(t, without.Records)

	writeWeb(s, "web-2", 11)
	writeWeb(s, "web-2", 12)
	prev := poll(t, svc, without.Page.Prev)
	assert.Empty(t, prev.Records, "the After is the polls' to read")
	assert.Nil(t, prev.Page.Prev)
	polled := poll(t, svc, prev.Page.Follow)
	assert.Equal(t, []int{11, 12}, secondsOf(polled.Records))
	assert.Nil(t, polled.Page.Follow, "the After is full")
}

// A poll shows no line outside a counted Before: neither one older than the count's
// last line, whether or not the newest page showed that line, nor one written since
// between the count's lines and Since, which is late, beyond the count (G3, G12).
func TestAPollShowsNoLineOutsideACountedBefore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		from     PageFrom
		since    int
		pageSize int
		web1     []int
		web2     []int
		first    []int
		// written is the line its pod writes after the first page.
		pod     string
		written int
	}{
		{"older than the count, which the page showed", PageFromLast, 10, 5, []int{9}, []int{1}, []int{9}, "web-2", 2},
		{"older than the count, which the page left to Prev", PageFromLast, 10, 1, []int{9, 11}, []int{1}, []int{11}, "web-2", 2},
		{"late, after a first page from the first line", PageFromFirst, 8, 5, []int{5}, nil, []int{5}, "web-1", 6},
		{"late, after a first page from the last line", PageFromLast, 8, 5, []int{5}, nil, []int{5}, "web-1", 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := quietWeb(tc.web1...)
			s.Add("prod/web-2/app", stampedLines(tc.web2...)...)
			svc, _ := serviceOver(t, sharedMirror(t), s)
			svc.set.now = func() time.Time { return at(20 * time.Second) }

			first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: tc.from, Since: timeAt(time.Duration(tc.since) * time.Second), Before: Padding{Lines: 1}, PageSize: tc.pageSize})
			require.NoError(t, err)
			require.Equal(t, tc.first, secondsOf(first.Records))

			writeWeb(s, tc.pod, tc.written)
			polled := poll(t, svc, first.Page.Follow)
			assert.Empty(t, polled.Records)
			assert.NotNil(t, polled.Page.Follow)
		})
	}
}

// walk goes on from resp a page of one line at a time, each step by the cursor it
// names, "prev", "next" or "follow", and requires the seconds each page shows. It
// answers the last page.
func walk(t *testing.T, svc *Service, resp FetchResponse, steps []string, want [][]int) FetchResponse {
	t.Helper()
	for i, step := range steps {
		cursor := map[string]*string{"prev": resp.Page.Prev, "next": resp.Page.Next, "follow": resp.Page.Follow}[step]
		require.NotNil(t, cursor, "step %d: no %s", i, step)
		var err error
		resp, err = svc.Fetch(t.Context(), "7", FetchRequest{Cursor: cursor, PageSize: 1})
		require.NoError(t, err)
		require.Equal(t, want[i], secondsOf(resp.Records), "step %d: %s", i, step)
	}
	return resp
}

// A line written late into a counted After still filling takes no line's place: paged
// older past it and newer again, the pages show every line of the After, and the
// window closes on its count (G3, G5, G12).
func TestALateLineInACountedAfterTakesNoLinesPlace(t *testing.T) {
	t.Parallel()
	s := quietWeb(5, 7)
	s.Add("prod/web-2/app", stampedLines(1)...)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.now = func() time.Time { return at(10 * time.Second) }

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromLast, Until: timeAt(4 * time.Second), After: Padding{Lines: 3}, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{7}, secondsOf(first.Records))

	writeWeb(s, "web-2", 6)
	last := walk(t, svc, first,
		[]string{"prev", "prev", "prev", "next", "next", "next"},
		[][]int{{6}, {5}, {1}, {5}, {6}, {7}})
	assert.Nil(t, last.Page.Follow, "the After is full")
	assert.Nil(t, last.Page.Next)
}

// A counted After stays full once an instance that gave a line of it is excluded: paged
// back and newer again, the pages show the lines left and the window stays closed (G3,
// G5, G29).
func TestAFullCountedAfterStaysFullPastAnExclusion(t *testing.T) {
	t.Parallel()
	s := quietWeb(5)
	s.Add("prod/web-2/app", stampedLines(1, 2, 6, 7)...)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.now = func() time.Time { return at(10 * time.Second) }

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(4 * time.Second), After: Padding{Lines: 2}, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{1}, secondsOf(first.Records))
	third := walk(t, svc, first, []string{"next", "next"}, [][]int{{2}, {5}})
	full, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: third.Page.Next, PageSize: 1, Excluded: []string{exclusionOf(webStream).Encode()}})
	require.NoError(t, err)
	require.Equal(t, []int{6}, secondsOf(full.Records))
	require.Nil(t, full.Page.Follow)

	last := walk(t, svc, full, []string{"prev", "prev", "next", "next"}, [][]int{{2}, {1}, {2}, {6}})
	assert.Nil(t, last.Page.Follow)
	assert.Nil(t, last.Page.Next)
}

// The pages of a counted Before the first page found keep to it, read newer, older and
// newer again: they show no line of an instance older than the padding's edge, and
// none written late once the padding's lines are shown (G3, G12).
func TestForwardPagesKeepToTheCountedBeforeTheFirstPageFound(t *testing.T) {
	t.Parallel()
	request := FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Since: timeAt(8 * time.Second), Until: timeAt(10 * time.Second), Before: Padding{Lines: 2}, PageSize: 1}

	t.Run("older than the edge", func(t *testing.T) {
		t.Parallel()
		s := quietWeb(5, 7, 9)
		s.Add("prod/web-2/app", at(5*time.Second-time.Nanosecond).Format(logline.KubeletTimeFormat)+" 4")
		svc, _ := serviceOver(t, sharedMirror(t), s)
		svc.set.now = func() time.Time { return at(20 * time.Second) }
		req := request
		req.After = Padding{Lines: 1}

		first, err := svc.Fetch(t.Context(), "7", req)
		require.NoError(t, err)
		require.Equal(t, []int{5}, secondsOf(first.Records))
		walk(t, svc, first, []string{"next", "prev", "next", "next"}, [][]int{{7}, {5}, {7}, {9}})
	})
	t.Run("written late", func(t *testing.T) {
		t.Parallel()
		s := quietWeb(5, 7, 9)
		s.Add("prod/web-2/app", stampedLines(1)...)
		svc, _ := serviceOver(t, sharedMirror(t), s)
		svc.set.now = func() time.Time { return at(20 * time.Second) }

		first, err := svc.Fetch(t.Context(), "7", request)
		require.NoError(t, err)
		require.Equal(t, []int{5}, secondsOf(first.Records))
		second := walk(t, svc, first, []string{"next"}, [][]int{{7}})
		writeWeb(s, "web-2", 6)
		walk(t, svc, second, []string{"next"}, [][]int{{9}})
	})
}

// A page read older from a full counted After's edge is not the window's newest, even
// on a window whose end is later than the clock: it sets Next, not Follow (G5).
func TestAPageOlderThanAFullCountedAfterSetsNext(t *testing.T) {
	t.Parallel()
	s := quietWeb(1, 5, 7)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	clock := at(10 * time.Second)
	svc.set.now = func() time.Time { return clock }

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromLast, Until: timeAt(4 * time.Second), After: Padding{Lines: 2}, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{7}, secondsOf(first.Records))
	second := walk(t, svc, first, []string{"prev"}, [][]int{{5}})

	// The machine's clock is set back before Until.
	clock = at(3 * time.Second)
	third := walk(t, svc, second, []string{"prev"}, [][]int{{1}})
	assert.NotNil(t, third.Page.Next)
	assert.Nil(t, third.Page.Follow)
}

// openFollow opens a follow of row's instance, which the mirror runs, through the
// registry of f's cache, as a tail would: from the newest line the file holds, or the
// log's beginning. It answers the follow, released when the test ends, and its row.
func openFollow(t testing.TB, svc *Service, f *fakeService, row logstore.Stream) (*logsync.Following, int64) {
	t.Helper()
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{row})
	require.NoError(t, err)
	inst := logsync.Instance{Namespace: row.Namespace, PodName: row.PodName, PodUID: row.PodUID, ContainerName: row.ContainerName, ContainerID: row.ContainerID}
	h, err := reg.Handle(ids[0], inst, logsync.Caller{Tries: logsync.PageTries})
	require.NoError(t, err)
	defer h.Release()
	hf, err := h.Follow(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(hf.Release)
	return hf, ids[0]
}

// awaitFollow waits until the follow's state passes ok and the file behind svc holds
// row's lines up to until, nil for none.
func awaitFollow(t testing.TB, svc *Service, f *fakeService, hf *logsync.Following, row int64, until *logstore.Pos, ok func(logsync.FollowState) bool) {
	t.Helper()
	file := fileOf(t, svc, f)
	rx, err := file.ListenForStreamChanges(row)
	require.NoError(t, err)
	defer rx.Close()
	saved := func() bool {
		if until == nil {
			return true
		}
		var chunks []logstore.Chunk
		require.NoError(t, file.Read(t.Context(), func(r logstore.Reader) error {
			chunks, err = r.Chunks(row)
			return err
		}))
		return slices.ContainsFunc(chunks, func(c logstore.Chunk) bool { return c.To.Compare(*until) >= 0 })
	}
	for {
		// Taken before the state is read, so no change between the two is missed.
		changed := hf.Changed()
		if ok(hf.State()) && saved() {
			return
		}
		select {
		case <-changed:
		case <-rx.Chan():
		case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
			t.Fatalf("the follow never got there: %+v", hf.State())
		}
	}
}

// connected is a follow's state with a GET open.
func connected(st logsync.FollowState) bool { return st.Connected }

// A page going newer at a follow of web-1 that has saved its lines returns them and
// sets Follow. After the follow's next commit, a poll returns the new line. Neither
// asks the kubelet for web-1's log (step 12, cases 7, 8 and 14).
func TestAPageAtAFollowReadsWhatItSaved(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := webServer()
	svc, f := serviceOver(t, sharedMirror(t), s)
	hf, row := openFollow(t, svc, f, rowOf("web-1", "app"))
	awaitFollow(t, svc, f, hf, row, new(posAt(5*time.Second)), connected)
	asked := len(s.RequestsOf(web1))

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Since: timeAt(4 * time.Second)})
	require.NoError(t, err)
	assert.Equal(t, []int{5, 12}, secondsOf(page.Records))
	require.NotNil(t, page.Page.Follow)
	assert.Nil(t, page.Page.Next)

	writeWeb(s, "web-1", 13)
	awaitFollow(t, svc, f, hf, row, new(posAt(13*time.Second)), connected)
	polled := poll(t, svc, page.Page.Follow)
	assert.Equal(t, []int{13}, secondsOf(polled.Records))
	assert.NotNil(t, polled.Page.Follow)
	assert.Len(t, s.RequestsOf(web1), asked, "the follow's GET is the only one")
}

// A page read while a follow of web-1 holds lines it has not saved shows every line
// (G18, step 12, case 6). The writer saves the follow's lines only when a batch fills,
// so the follow holds 10:00:00 and 10:00:05 until web-1 writes a long line, which it
// writes once the demand of the page's reader of web-1 waits for the commit.
func TestAPageAtAFollowHoldingLinesShowsEveryLine(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := webServer()
	s.SetRefusal(web1, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "not yet"})
	ret := testRetention
	ret.WriteTick, ret.WriteBatchBytes = time.Hour, 64
	svc, f := serviceIn(t, sharedMirror(t), s, t.TempDir(), ret)
	svc.set.timing.Retry, svc.set.timing.RetryCap, svc.set.timing.Steady = time.Millisecond, time.Millisecond, time.Hour
	// A demand starts its wait for a commit once it listens for commits and has noted
	// the line it waits for.
	waiting := make(chan struct{})
	var once sync.Once
	svc.set.timing.After = func(d time.Duration) <-chan time.Time {
		if d == 2*ret.WriteTick {
			once.Do(func() { close(waiting) })
		}
		return time.After(d)
	}
	hf, row := openFollow(t, svc, f, rowOf("web-1", "app"))
	// A follow clears its failure once it hands the writer a line: then it holds them.
	awaitFollow(t, svc, f, hf, row, nil, func(st logsync.FollowState) bool { return st.Failure != nil })
	s.SetRefusal(web1, nil)
	awaitFollow(t, svc, f, hf, row, nil, func(st logsync.FollowState) bool { return st.Connected && st.Failure == nil })
	pages := make(chan FetchResponse, 1)
	go func() {
		resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst})
		assert.NoError(t, err)
		pages <- resp
	}()

	testutil.Wait(t, waiting, "the demand's wait for the commit")
	s.Add(web1, at(13*time.Second).Format(logline.KubeletTimeFormat)+" "+strings.Repeat("x", 64))
	select {
	case page := <-pages:
		assert.Equal(t, []int{0, 3, 5, 12, 13}, secondsOf(page.Records))
		assert.NotNil(t, page.Page.Follow)
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatal("the page never ended")
	}
}

// A page's reader at a follow of web-1 that stays disconnected stops Failed after the
// page's tries, and the page excludes web-1 (step 12, case 9).
func TestAPageAtADisconnectedFollowExcludesItsInstance(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := webServer()
	s.SetRefusal(web1, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "the kubelet is down"})
	svc, f := serviceOver(t, sharedMirror(t), s)
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
	hf, row := openFollow(t, svc, f, rowOf("web-1", "app"))
	awaitFollow(t, svc, f, hf, row, nil, func(st logsync.FollowState) bool { return st.Failure != nil })

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst})
	require.NoError(t, err)
	assert.Equal(t, []int{3, 12}, secondsOf(resp.Records))
	require.Len(t, resp.Excluded, 1)
	assert.Equal(t, webStream.key, resp.Excluded[0].Stream)
	assert.Equal(t, refusal.CodeReadFailed, resp.Excluded[0].Reason)
	assert.Contains(t, resp.Excluded[0].Message, "the kubelet is down")
}

// A page query that cannot be acquired gives back what it took and returns its error.
func TestAPageQueryThatCannotBeAcquiredReturnsItsError(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	f.acquireErr = errors.New("no connection")
	svc, _ := serviceOver(t, f, newLogServer())

	_, _, err := svc.acquirePageQuery(t.Context(), "7", pageSpec{cursor: pageCursor{scope: webScope}})

	assert.EqualError(t, err, "no connection")
}

// A page query that cannot take its syncers gives back the claim it took.
func TestAPageQueryThatCannotTakeItsSyncersGivesBackItsClaim(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	svc.cache(int64(f.active.Cache.ID)).reg = closedRegistry(t, svc, f)

	_, _, err := svc.acquirePageQuery(t.Context(), "7", pageSpec{cursor: pageCursor{scope: webScope}})

	require.ErrorIs(t, err, logstore.ErrClosed)
	assert.Equal(t, int32(1), f.lease.released.Load())
}

// A view moves when the instances it reads change under a page's reads.
func TestAViewMovesWhenItsInstancesChange(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	spec := pageSpec{cursor: pageCursor{scope: web1Scope}}
	resolved, err := resolveOf(t, f, web1Scope)
	require.NoError(t, err)

	current, moved, err := svc.viewMoved(t.Context(), "7", spec, resolved)
	require.NoError(t, err)
	assert.False(t, moved)
	assert.Equal(t, resolved.streams, current)

	f.store.Apply(t, web1At(1))
	current, moved, err = svc.viewMoved(t.Context(), "7", spec, resolved)
	require.NoError(t, err)
	assert.True(t, moved)
	want, err := resolveOf(t, f, web1Scope)
	require.NoError(t, err)
	assert.Equal(t, want.streams, current)

	unknown := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: "unknown", Name: "x"}}}
	_, _, err = svc.viewMoved(t.Context(), "7", pageSpec{cursor: pageCursor{scope: unknown}}, resolved)
	assert.Error(t, err, "a resolve that fails fails the page")
}

// stampedLines is a line saying its second at each of seconds past 10:00, as the
// kubelet serves it.
func stampedLines(seconds ...int) []string {
	out := make([]string, len(seconds))
	for i, n := range seconds {
		out[i] = fmt.Sprintf("%s %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n)
	}
	return out
}

// instancesOf is the runtime id of each record's instance.
func instancesOf(records []logline.Record) []string {
	out := make([]string, len(records))
	for i, rec := range records {
		out[i] = rec.ContainerID
	}
	return out
}

// web-1's app ran A, then B, and runs C now. A page shows B's and C's lines, B's marked
// previous, and with Previous B's alone. It shows none of A's, though the file holds
// some. (G20)
func TestAPageReadsThePreviousAndTheCurrentInstance(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	b, c := containerID("uid-web-1", "app", 1), containerID("uid-web-1", "app", 2)
	for name, tc := range map[string]struct {
		scope     Scope
		seconds   []int
		instances []string
	}{
		"a plain source":         {web1Scope, []int{3, 4, 6, 7}, []string{b, b, c, c}},
		"a source with Previous": {podSource("web-1", true, "app"), []int{3, 4}, []string{b, b}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(3, 4)...)
			s.Restart(key, stampedLines(6, 7)...)
			f := webMirror(t)
			f.store.Apply(t, web1At(2))
			svc, _ := serviceOver(t, f, s)
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(0, 1)})

			resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: tc.scope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)})
			require.NoError(t, err)

			assert.Equal(t, tc.seconds, secondsOf(resp.Records))
			assert.Equal(t, tc.instances, instancesOf(resp.Records))
			for _, rec := range resp.Records {
				assert.Equal(t, rec.ContainerID == b, rec.Stream.Previous, "%s", describe(rec))
			}
		})
	}
}

// A deleted pod's lines are on no page, though the file holds them: web-3's, and those
// of a web-1 that another pod of its name took the place of. (G20)
func TestAPageReadsNoDeletedPod(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, webMirror(t), webServer())
	gone := rowOf("web-3", "app")
	replaced := rowOf("web-1", "app")
	replaced.PodUID, replaced.ContainerID = "uid-web-1-before", containerID("uid-web-1-before", "app", 0)
	seed(t, svc, f, gone, logstore.Fill{Lines: secondLines(1, 2)})
	seed(t, svc, f, replaced, logstore.Fill{Lines: secondLines(4)})

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)})
	require.NoError(t, err)

	assert.Equal(t, []int{0, 3, 5, 12}, secondsOf(resp.Records), "the living pods' lines alone")
}

// web-1 restarts between two pages. The second page reads the instance the first read
// as the previous one, goes on past its last line and shows each line once, the old
// instance's marked previous. (G20)
func TestAPageAfterARestartShowsEachLineOnce(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(0, 1, 2)...)
	f := webMirror(t)
	svc, _ := serviceOver(t, f, s)
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 2})
	require.NoError(t, err)
	require.Equal(t, []int{0, 1}, secondsOf(first.Records))
	require.False(t, first.Records[1].Stream.Previous)
	require.NotNil(t, first.Page.Next)

	restartWeb1(t, f, s, stampedLines(5, 6)...)
	second, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)

	assert.Equal(t, []int{2, 5, 6}, secondsOf(second.Records))
	old, restarted := containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)
	assert.Equal(t, []string{old, old}, instancesOf(first.Records))
	assert.Equal(t, []string{old, restarted, restarted}, instancesOf(second.Records))
	assert.True(t, second.Records[0].Stream.Previous)
	assert.False(t, second.Records[1].Stream.Previous)
	assert.Nil(t, second.Page.Next)
}

// A page ends on a line of A, past a line of B, and web-1 then restarts a second time,
// so the view reads B and C and A no longer. The cursor goes on with them: B past the
// line the page gave, and C from its first line, whose lines behind the cursor are
// late. (G12, G20)
func TestACursorPastAnInstanceNoLongerReadGoesOnWithTheViewsInstances(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	a, b, c := containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1), containerID("uid-web-1", "app", 2)
	s := newLogServer()
	s.Add(key, stampedLines(0, 2, 5)...)
	s.Restart(key, stampedLines(1, 4)...)
	f := webMirror(t)
	f.store.Apply(t, web1At(1))
	svc, _ := serviceOver(t, f, s)
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 3})
	require.NoError(t, err)
	require.Equal(t, []int{0, 1, 2}, secondsOf(first.Records))
	require.Equal(t, []string{a, b, a}, instancesOf(first.Records))

	s.Restart(key, stampedLines(0, 3, 6)...)
	f.store.Apply(t, web1At(2))
	second, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)

	assert.Equal(t, []int{0, 3, 4, 6}, secondsOf(second.Records), "B's line at 1 once, and A's at 5 on no page")
	assert.Equal(t, []string{c, c, b, c}, instancesOf(second.Records))
	assert.True(t, second.Records[2].Stream.Previous)
}

// web-1 ran A, then B, and runs C, and the node serves B's log as the previous one.
// Paged either way at any page size, with a counted padding into B, before A or past
// C's last line, the pages give B's and C's lines in the window each once, and none
// of A's (G3, G20).
func TestTwoRestartsPagedWithACountedPaddingGiveEachLineOnce(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, tc := range []struct {
		name   string
		window Window
		want   []int
	}{
		{"before the range, into B", Window{Since: timeAt(6 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}}, []int{3, 4, 5, 6, 7, 8}},
		{"before the range, past B's first line", Window{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 5}}, []int{3, 4, 5, 6, 7, 8}},
		{"after the range", Window{Since: timeAt(time.Second), Until: timeAt(4 * time.Second), After: Padding{Lines: 3}}, []int{3, 4, 5, 6, 7}},
		{"both ways", Window{Since: timeAt(4 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Lines: 1}, After: Padding{Lines: 1}}, []int{3, 4, 5, 6}},
	} {
		for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
			for size := 1; size <= 3; size++ {
				t.Run(fmt.Sprintf("%s, %s, %d a page", tc.name, from, size), func(t *testing.T) {
					t.Parallel()
					s := newLogServer()
					s.Add(key, stampedLines(0, 1, 2)...)
					s.Restart(key, stampedLines(3, 4, 5)...)
					s.Restart(key, stampedLines(6, 7, 8)...)
					f := webMirror(t)
					f.store.Apply(t, web1At(2))
					svc, _ := serviceOver(t, f, s)
					svc.set.now = func() time.Time { return at(time.Hour) }

					records, _ := web1Pages(t, svc, FetchRequest{Window: tc.window, PageFrom: from, PageSize: size})

					assert.Equal(t, tc.want, secondsOf(records))
				})
			}
		}
	}
}

// The mirror shows web-1 restarted twice while the node has restarted it once, so the
// log each request names is the instance before the one the view reads it as. Paged
// newer with a counted padding, the node restarts web-1 again after the first page:
// each later read locates its instance and finds its log moved. The pages end, in
// order, with no error (G20, G25).
func TestPagesAcrossARestartTheMirrorShowedEarlyEnd(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, tc := range []struct {
		name   string
		window Window
		size   int
	}{
		{"after the range", Window{Since: timeAt(0), Until: timeAt(2 * time.Second), After: Padding{Lines: 2}}, 1},
		{"after the range, two a page", Window{Since: timeAt(0), Until: timeAt(2 * time.Second), After: Padding{Lines: 2}}, 2},
		{"both ways", Window{Since: timeAt(time.Second), Until: timeAt(2 * time.Second), Before: Padding{Lines: 1}, After: Padding{Lines: 1}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(0, 1, 2)...)
			s.Restart(key, stampedLines(3, 4)...)
			f := webMirror(t)
			f.store.Apply(t, web1At(2))
			svc, _ := serviceOver(t, f, s)
			svc.set.now = func() time.Time { return at(time.Hour) }
			first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, Window: tc.window, PageFrom: PageFromFirst, PageSize: tc.size})
			require.NoError(t, err)
			require.NotNil(t, first.Page.Next)

			s.Restart(key, stampedLines(5, 6)...)
			rest := pagesFrom(t, svc, FetchRequest{Cursor: first.Page.Next, PageSize: tc.size})

			records := first.Records
			for _, page := range rest {
				records = append(records, page.Records...)
			}
			assert.True(t, slices.IsSortedFunc(records, func(a, b logline.Record) int { return a.Timestamp.Compare(b.Timestamp) }), "%v", secondsOf(records))
		})
	}
}

// A view of 100 containers, one of them restarted, pages through all 101 instances,
// each line once. (G20)
func TestAViewOfAHundredContainersPagesThroughEveryInstance(t *testing.T) {
	t.Parallel()
	const pods = 98
	s := webServer()
	s.Restart("prod/web-1/app", stampedLines(7)...)
	f := webMirror(t)
	f.store.Apply(t, web1At(1))
	addPods(t, f, pods)
	want := []int{0, 3, 5, 7, 12}
	for i := range pods {
		s.Add(fmt.Sprintf("prod/many-%d/app", i), stampedLines(20+i)...)
		want = append(want, 20+i)
	}
	svc, _ := serviceOver(t, f, s)

	var records []logline.Record
	for _, page := range pagesFrom(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Hour), PageSize: 10}) {
		records = append(records, page.Records...)
	}

	assert.Equal(t, want, secondsOf(records))
	instances := instancesOf(records)
	slices.Sort(instances)
	assert.Len(t, slices.Compact(instances), 101)
	assert.True(t, records[0].Stream.Previous, "web-1's first instance is its previous")
	assert.False(t, records[3].Stream.Previous, "its second is its current")
}

// closedRegistry is a registry over the log file of f's active cache, closed.
func closedRegistry(t *testing.T, svc *Service, f *fakeService) *logsync.Registry {
	t.Helper()
	file, err := svc.files.OpenOrCreate(int64(f.active.Cache.ID))
	require.NoError(t, err)
	reg := logsync.NewRegistry(file, nil, nil, logsync.Timing{})
	require.NoError(t, reg.Close())
	return reg
}

// A view with no container takes no syncer; one whose rows the file refuses fails.
func TestAPageTakesASyncerForEachStream(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	reg := closedRegistry(t, svc, f)

	empty := &pageQuery{reg: reg}
	require.NoError(t, empty.takeSyncers(t.Context(), nil, logsync.PageTries, kubelet.DefaultQuota))
	assert.Empty(t, empty.streams)

	pq := &pageQuery{reg: reg, resolved: resolvedScope{streams: []stream{webStream}}}
	assert.ErrorIs(t, pq.takeSyncers(t.Context(), nil, logsync.PageTries, kubelet.DefaultQuota), logstore.ErrClosed)
}

// A page takes its streams in G11's order of instances, whatever order the resolve
// gave them, so its readers, its merge and its cursor read one order (G11).
func TestAPageTakesItsStreamsInG11sOrder(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	reg, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)

	pq := &pageQuery{reg: reg, resolved: resolvedScope{streams: []stream{web2Stream, webStream}}}
	defer pq.release()
	require.NoError(t, pq.takeSyncers(t.Context(), nil, logsync.PageTries, kubelet.DefaultQuota))
	require.Len(t, pq.streams, 2)
	assert.Equal(t, []stream{webStream, web2Stream}, []stream{pq.streams[0].stream, pq.streams[1].stream})
	assert.Equal(t, []stream{web2Stream, webStream}, pq.resolved.streams, "the resolve keeps its own order")
}

// A page files the row of an instance its cursor excludes, so the store can trim a
// restart by both instances' rows, but takes no syncer for it. (G29)
func TestAPageFilesTheRowOfAnExcludedInstanceButTakesNoSyncerForIt(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	reg, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)

	pq := &pageQuery{
		reg:      reg,
		resolved: resolvedScope{streams: []stream{webStream, web2Stream}},
		cursor:   pageCursor{excluded: []Exclusion{exclusionOf(web2Stream)}},
	}
	defer pq.release()
	require.NoError(t, pq.takeSyncers(t.Context(), nil, logsync.PageTries, kubelet.DefaultQuota))
	require.Len(t, pq.streams, 1)
	assert.Equal(t, webStream, pq.streams[0].stream)

	rows := rowsOf(t, f, "prod", "web-2")
	assert.Len(t, rows, 1)
	assert.Contains(t, rows, web2Stream.gen.instance)
}

// A page's instances share one query's limits: each it reads takes an allowance of
// the query's bytes divided among them, at most a stream's, and the rest seeds the pool
// they share. An instance the cursor excludes takes no share (G24).
func TestAPagesInstancesShareOneQuerysLimits(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	reg, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)

	pq := &pageQuery{
		reg:      reg,
		resolved: resolvedScope{streams: []stream{webStream, web2Stream, podStream("web-3")}},
		cursor:   pageCursor{excluded: []Exclusion{exclusionOf(podStream("web-3"))}},
	}
	defer pq.release()
	require.NoError(t, pq.takeSyncers(t.Context(), nil, logsync.PageTries, kubelet.Quota{Stream: 30, Gets: 16, Query: 100}))
	require.Len(t, pq.streams, 2)
	pool := pq.streams[0].limits.Pool
	assert.Same(t, pool, pq.streams[1].limits.Pool)
	assert.Equal(t, int64(100-2*30), pool.Load())
}

// A page's service reads under the default limits.
func TestAPageReadsUnderTheDefaultLimits(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), newLogServer())

	assert.Equal(t, kubelet.DefaultQuota, svc.set.quota)
}

// Under the default limits, a page that reads one way sizes each instance's first
// window, a quarter of its allowance, at least MinWindow, over the most instances a
// view reads: MaxStreams containers, each with a previous instance too. Under it,
// every page would read each instance's one-second window alone, and a long quiet
// range would take a page a second (G19, G24). Only a first page reads both ways, on
// a smaller share; it is one page, so it cannot do that.
func TestTheDefaultLimitsSizeEveryFirstWindowAtLeastTheLeast(t *testing.T) {
	t.Parallel()
	q := kubelet.DefaultQuota
	allowance := min(q.Stream, q.Query/(2*MaxStreams))

	assert.GreaterOrEqual(t, allowance/4, q.MinWindow)
}

// A page's reader gives its stream's share of the query back to the pool once it
// returns, failing or not, so the readers still going may spend it (G24).
func TestAReaderThatReturnsGivesItsShareBack(t *testing.T) {
	t.Parallel()
	limits := kubelet.QueryLimits(kubelet.Quota{Stream: 30, Gets: 16, Query: 100}, 2)
	pool := limits[0].Pool
	require.Equal(t, int64(40), pool.Load())
	done := sharingReader{limits: limits[0], lineReader: readerOf(t, readerResult{}, 1)}
	failing := sharingReader{limits: limits[1], lineReader: scriptedReader(func(context.Context, int) (readerResult, error) {
		return readerResult{}, errors.New("file broke")
	})}

	_, err := (&pageQuery{}).readAll(t.Context(), []lineReader{done, failing})

	require.EqualError(t, err, "file broke")
	assert.Equal(t, int64(100), pool.Load())
}

// A page that showed no line stamps nothing, and one whose stamp the file refuses is
// still answered.
func TestAStampThatFailsDoesNotFailThePage(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	chunk := logstore.Chunk{ID: 1, From: logstore.Pos{TS: at(0).UnixNano()}, To: logstore.Pos{TS: at(0).UnixNano()}}
	pq := &pageQuery{reg: closedRegistry(t, svc, f), readerResults: []readerResult{{
		st: webStream, records: webLines(0), passed: []logsync.PassedLine{{Pos: chunk.From}}, chunks: []logstore.Chunk{chunk},
	}}}

	pq.stamp(t.Context(), nil)
	pq.stamp(t.Context(), webLines(0))
}

// webServer is a log server where web-1's app writes at 10:00:00 and 10:00:05, and
// web-2's at 10:00:03 and 10:00:12.
func webServer() *logstest.Server {
	s := newLogServer()
	for _, l := range []struct {
		pod    string
		second int
	}{{"web-1", 0}, {"web-2", 3}, {"web-1", 5}, {"web-2", 12}} {
		writeWeb(s, l.pod, l.second)
	}
	return s
}

// writeWeb has pod's app container write a line stamped second seconds past 10:00.
func writeWeb(s *logstest.Server, pod string, second int) {
	s.Add("prod/"+pod+"/app", fmt.Sprintf("%s %d", at(time.Duration(second)*time.Second).Format(logline.KubeletTimeFormat), second))
}

// secondsOf is the second past 10:00 of each record.
func secondsOf(records []logline.Record) []int {
	out := make([]int, len(records))
	for i, rec := range records {
		out[i] = int(rec.Timestamp.Sub(at(0)) / time.Second)
	}
	return out
}

// A first page of several containers shows their lines merged by time, and with
// nothing past them, no Next (G7, G19).
func TestAPageMergesItsContainersByTime(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)})
	require.NoError(t, err)
	assert.Equal(t, []int{0, 3, 5, 12}, secondsOf(resp.Records))
	assert.Equal(t, Page{}, resp.Page)
}

// A page's Next goes on from where each container stopped, and the last page has no
// Next (G18).
func TestNextGoesOnWhereThePageEnded(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, []int{0, 3}, secondsOf(first.Records))
	require.NotNil(t, first.Page.Next)
	assert.Nil(t, first.Page.Prev)

	second, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, []int{5, 12}, secondsOf(second.Records))
	assert.Nil(t, second.Page.Next)
	assert.NotNil(t, second.Page.Prev)
	assert.Equal(t, first.ResolvedAt, second.ResolvedAt)
	assert.Equal(t, webScope, second.Request.Scope)
}

// webPages is every page of req over webServer, following Next, or Prev for a first
// page from the end.
func webPages(t *testing.T, req FetchRequest) []FetchResponse {
	t.Helper()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())
	req.Scope = Scope{Sources: webScope.Sources, Grep: req.Grep}
	var pages []FetchResponse
	for {
		resp, err := svc.Fetch(t.Context(), "7", req)
		require.NoError(t, err)
		pages = append(pages, resp)
		on := resp.Page.Next
		if pages[0].Request.PageFrom == PageFromLast {
			on = resp.Page.Prev
		}
		if on == nil {
			return pages
		}
		require.Less(t, len(pages), 10, "the pages end")
		req = FetchRequest{Cursor: on, PageSize: req.PageSize}
	}
}

// secondsOfPages is the second past 10:00 of each page's records, a list a page.
func secondsOfPages(pages []FetchResponse) [][]int {
	out := make([][]int, len(pages))
	for i, p := range pages {
		out[i] = secondsOf(p.Records)
	}
	return out
}

// A span of padding shows the lines that much time around the range, each edge
// including its moment, and the grep applies to the range alone (G3, G6).
func TestASpanOfPaddingShowsTheLinesAroundTheRange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		req  FetchRequest
		want [][]int
	}{
		{"After whatever the grep", FetchRequest{Grep: "^0$", Until: timeAt(4 * time.Second), After: Padding{Span: 8 * time.Second}},
			[][]int{{0, 5, 12}}},
		{"Before", FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Span: time.Second}},
			[][]int{{3, 5, 12}}},
		{"both around a grep", FetchRequest{Grep: "^5$", Since: timeAt(4 * time.Second), Until: timeAt(6 * time.Second), Before: Padding{Span: time.Second}, After: Padding{Span: 6 * time.Second}},
			[][]int{{3, 5, 12}}},
		{"short of a line", FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Span: time.Second - time.Nanosecond}, After: Padding{Span: 7*time.Second - time.Nanosecond}},
			[][]int{{5}}},
		{"page by page", FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Span: 8 * time.Second}, PageSize: 1},
			[][]int{{0}, {3}, {5}, {12}}},
		{"from the end, page by page", FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Span: time.Second}, PageFrom: PageFromLast, PageSize: 2},
			[][]int{{5, 12}, {3}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.req.PageFrom == "" {
				tc.req.PageFrom = PageFromFirst
			}
			pages := webPages(t, tc.req)
			assert.Equal(t, tc.want, secondsOfPages(pages))
			for _, p := range pages {
				assert.Equal(t, tc.req.Window, p.Request.Window, "every page echoes the window")
				assert.Empty(t, p.Notices)
			}
		})
	}
}

// With an open Since there is no padding before it, by span or by count, and the first
// page says so, from either end. A page after it says nothing (G4).
func TestBeforeAnOpenSinceThereIsNoPadding(t *testing.T) {
	t.Parallel()
	for _, before := range []Padding{{Span: time.Hour}, {Lines: 3}} {
		for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
			pages := webPages(t, FetchRequest{Until: timeAt(time.Minute), Before: before, PageFrom: from, PageSize: 2})
			require.Len(t, pages, 2, "%v %s", before, from)
			assert.ElementsMatch(t, []int{0, 3, 5, 12}, slices.Concat(secondsOfPages(pages)...), "%v %s", before, from)
			require.Len(t, pages[0].Notices, 1, "%v %s", before, from)
			assert.Equal(t, refusal.CodeEmptyPadding, pages[0].Notices[0].Code, "%v %s", before, from)
			assert.Empty(t, pages[1].Notices, "%v %s", before, from)
		}
	}

	pages := webPages(t, FetchRequest{Until: timeAt(time.Minute), PageFrom: PageFromFirst})
	assert.Empty(t, pages[0].Notices, "a page that asks for no Before is owed no notice")
}

// A count of padding shows that many lines past its bound, counted over the merged
// lines of the view and shared by the pages, from either end, and the grep applies to
// the range alone (G3, G6). The pages that take the count's last line end the window.
func TestACountOfPaddingShowsThatManyLinesAroundTheRange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		req  FetchRequest
		want [][]int
	}{
		{"After", FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 1}},
			[][]int{{0, 3, 5}}},
		{"After whatever the grep", FetchRequest{Grep: "^0$", Until: timeAt(4 * time.Second), After: Padding{Lines: 1}},
			[][]int{{0, 5}}},
		{"Before", FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 1}},
			[][]int{{3, 5, 12}}},
		{"both around a grep", FetchRequest{Grep: "^5$", Since: timeAt(4 * time.Second), Until: timeAt(6 * time.Second), Before: Padding{Lines: 1}, After: Padding{Lines: 1}},
			[][]int{{3, 5, 12}}},
		{"After page by page", FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 2}, PageSize: 1},
			[][]int{{0}, {3}, {5}, {12}}},
		{"Before page by page", FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 2}, PageSize: 1},
			[][]int{{0}, {3}, {5}, {12}}},
		{"After from the end", FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 1}, PageFrom: PageFromLast},
			[][]int{{0, 3, 5}}},
		{"After from the end, page by page", FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 2}, PageFrom: PageFromLast, PageSize: 1},
			[][]int{{12}, {5}, {3}, {0}}},
		{"Before from the end, page by page", FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 1}, PageFrom: PageFromLast, PageSize: 1},
			[][]int{{12}, {5}, {3}}},
		{"both, page by page", FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(4 * time.Second), Before: Padding{Lines: 1}, After: Padding{Lines: 1}, PageSize: 1},
			[][]int{{3}, {5}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.req.PageFrom == "" {
				tc.req.PageFrom = PageFromFirst
			}
			pages := webPages(t, tc.req)
			assert.Equal(t, tc.want, secondsOfPages(pages))
			for _, p := range pages {
				assert.Equal(t, tc.req.Window, p.Request.Window, "every page echoes the window")
				assert.Empty(t, p.Notices)
			}
			last := pages[len(pages)-1].Page
			assert.Nil(t, last.Follow, "a count filled closes the window")
		})
	}
}

// A page hands on a cursor back the way it came, and the way back gives the counted
// padding's lines the pages passed, and no line past its count, from inside the
// padding or past it, from either end (G3, G19).
func TestACursorBackGivesTheCountedPaddingPassed(t *testing.T) {
	t.Parallel()
	before := FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 2}, PageFrom: PageFromFirst, PageSize: 1}
	after := FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 2}, PageFrom: PageFromLast, PageSize: 1}
	for _, tc := range []struct {
		name string
		req  FetchRequest
		page int
		want [][]int
	}{
		{"inside Before", before, 1, [][]int{{0}}},
		{"past Before", before, 2, [][]int{{3}, {0}}},
		{"inside After", after, 1, [][]int{{12}}},
		{"past After", after, 2, [][]int{{5}, {12}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pages := webPages(t, tc.req)
			require.Len(t, pages, 4)
			svc, _ := serviceOver(t, sharedMirror(t), webServer())
			way := func(p Page) *string {
				if tc.req.PageFrom == PageFromLast {
					return p.Next
				}
				return p.Prev
			}
			var back [][]int
			for on := way(pages[tc.page].Page); on != nil; {
				resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: on, PageSize: 1})
				require.NoError(t, err)
				back = append(back, secondsOf(resp.Records))
				require.Less(t, len(back), 5, "the pages end")
				on = way(resp.Page)
			}
			assert.Equal(t, tc.want, back)
		})
	}
}

// A counted Before that finds fewer lines than it asks for starts the window at the
// oldest line, and the page that finds it says so: the first going newer, the last
// going older (G4).
func TestACountedBeforeThatComesUpShortSaysSo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		from PageFrom
		want [][]int
	}{
		{PageFromFirst, [][]int{{0, 3}, {5, 12}}},
		{PageFromLast, [][]int{{5, 12}, {0, 3}}},
	} {
		pages := webPages(t, FetchRequest{Since: timeAt(0), Until: timeAt(time.Minute), Before: Padding{Lines: 3}, PageFrom: tc.from, PageSize: 2})
		assert.Equal(t, tc.want, secondsOfPages(pages), tc.from)
		said := slices.IndexFunc(pages, func(p FetchResponse) bool {
			return slices.ContainsFunc(p.Notices, func(n Notice) bool { return n.Code == refusal.CodePaddingShort })
		})
		assert.Equal(t, map[PageFrom]int{PageFromFirst: 0, PageFromLast: len(pages) - 1}[tc.from], said, tc.from)
	}

	pages := webPages(t, FetchRequest{Since: timeAt(0), Until: timeAt(time.Minute), Before: Padding{Lines: 3}, PageFrom: PageFromFirst})
	assert.Equal(t, [][]int{{0, 3, 5, 12}}, secondsOfPages(pages))
	require.Len(t, pages[0].Notices, 1)
	assert.Equal(t, refusal.CodePaddingShort, pages[0].Notices[0].Code)
}

// A first page with a counted Before reads both ways from Since, and the read going
// older links up to the line the read going newer found first: the file holds each
// instance's lines as one span across Since.
func TestAFirstPagesTwoReadsLeaveOneSpanAcrossSince(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, webServer())
	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 2}, PageFrom: PageFromFirst})
	require.NoError(t, err)
	require.Equal(t, []int{0, 3, 5, 12}, secondsOf(resp.Records))

	file := fileOf(t, svc, f)
	for pod, lines := range map[string][2]time.Duration{"web-1": {0, 5 * time.Second}, "web-2": {3 * time.Second, 12 * time.Second}} {
		rows := rowsOf(t, f, "prod", pod)
		require.Len(t, rows, 1, pod)
		cov := logstore.CoverageOf(chunksOf(t, file, rows[containerID("uid-"+pod, "app", 0)]), true, nil)
		require.Len(t, cov.Spans, 1, pod)
		assert.Equal(t, at(lines[0]).UnixNano(), cov.Spans[0].From.TS, pod)
		assert.Equal(t, at(lines[1]).UnixNano(), cov.Spans[0].To.TS, pod)
	}
}

// web-1 fails on every try under a counted padding: the page excludes it, and counts
// its padding over web-2 alone, on either side of the range (G3, G26).
func TestACountedPaddingCountsTheInstancesTheViewReads(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	for _, tc := range []struct {
		name string
		req  FetchRequest
	}{
		{"Before", FetchRequest{Since: timeAt(6 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 1}}},
		{"After", FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := webServer()
			s.SetRefusal(web1, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
			svc, _ := serviceOver(t, sharedMirror(t), s)
			svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
			req := tc.req
			req.Scope, req.PageFrom = webScope, PageFromFirst

			resp, err := svc.Fetch(t.Context(), "7", req)
			require.NoError(t, err)
			assert.Equal(t, []int{3, 12}, secondsOf(resp.Records))
			require.Len(t, resp.Excluded, 1)
			assert.Equal(t, webStream.key, resp.Excluded[0].Stream)
			assert.Len(t, s.RequestsOf(web1), 3)
			assert.Nil(t, resp.Page.Next)
		})
	}
}

// A page over lines a page before it read asks the kubelet for nothing, so it
// answers the same while the kubelet is down (G18).
func TestAPageOverSavedLinesAsksTheKubeletForNothing(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := serviceOver(t, sharedMirror(t), s)
	req := FetchRequest{Scope: webScope, PageFrom: PageFromFirst, PageSize: 1}
	first, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	asked := len(s.Requests())

	for _, key := range []string{"prod/web-1/app", "prod/web-2/app"} {
		s.SetRefusal(key, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "the kubelet is down"})
	}
	again, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)

	assert.Equal(t, []int{0}, secondsOf(again.Records))
	assert.Equal(t, first.Records, again.Records)
	assert.Len(t, s.Requests(), asked)
}

// Lines of several containers at one moment are paged through one at a time, each
// once, in the order of their pods and not of the sources that name them (G11, G18).
func TestLinesAtOneMomentArePagedOneAtATime(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var want []string
	for _, pod := range []string{"web-1", "web-2"} {
		for n := range 3 {
			msg := fmt.Sprintf("%s %d", pod, n)
			s.Add("prod/"+pod+"/app", at(0).Format(logline.KubeletTimeFormat)+" "+msg)
			want = append(want, msg)
		}
	}
	// A line the grep rejects, of an instance that keeps none.
	s.Add("prod/web-2/istio-proxy", at(0).Format(logline.KubeletTimeFormat)+" noise")
	svc, _ := serviceOver(t, sharedMirror(t), s)
	reversed := Scope{Grep: "web-", Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourcePod, Name: "web-2", Containers: []string{"istio-proxy", "app"}},
		{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{"app"}},
	}}

	for _, tc := range []struct {
		name  string
		scope Scope
	}{{"a deployment", webScope}, {"its pods named in reverse", reversed}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := FetchRequest{Scope: tc.scope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 1}
			for i, msg := range want {
				resp, err := svc.Fetch(t.Context(), "7", req)
				require.NoError(t, err)
				require.Len(t, resp.Records, 1, "page %d", i)
				assert.Equal(t, msg, resp.Records[0].Message, "page %d", i)
				if i == len(want)-1 {
					assert.Nil(t, resp.Page.Next, "the last page")
					break
				}
				require.NotNil(t, resp.Page.Next, "page %d", i)
				req = FetchRequest{Cursor: resp.Page.Next, PageSize: 1}
			}
		})
	}
}

// A page cursor holds nothing of the file: a Next sent after the file is cleared
// shows the same lines (G18).
func TestANextAnswersTheSameAfterTheFileIsCleared(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), webServer())
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 2})
	require.NoError(t, err)
	require.NotNil(t, first.Page.Next)
	before, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)

	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))
	after, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)
	assert.Equal(t, before.Records, after.Records)
}

// sliceStream is one instance a sliceReader reads, its lines oldest first, and the
// messages its page's grep rejects.
type sliceStream struct {
	st       stream
	lines    []logline.Record
	rejected []string
}

// sliceReader is a reader of s's lines from start, the way dir goes, up to far: a
// reader over a file that holds every line.
func sliceReader(s sliceStream, start readerStart, dir logline.Direction, far *logstore.Pos) lineReader {
	// past is whether p lies past q the way dir goes.
	past := func(p, q logstore.Pos) bool {
		if dir == logline.Older {
			return p.Compare(q) < 0
		}
		return p.Compare(q) > 0
	}
	lines := slices.Clone(s.lines)
	if dir == logline.Older {
		slices.Reverse(lines)
	}
	return scriptedReader(func(_ context.Context, n int) (readerResult, error) {
		rr := readerResult{st: s.st, stop: stop{kind: stopEnd}}
		for _, rec := range lines {
			p := logline.CursorOf(rec).Pos()
			if !past(p, start.at) {
				continue
			}
			if far != nil && past(p, *far) {
				rr.stop.kind = stopFar
				break
			}
			passed := logsync.PassedLine{Pos: p}
			if rr.first == nil {
				rr.first = new(passed)
			}
			rr.last = new(passed)
			if slices.Contains(s.rejected, rec.Message) {
				continue
			}
			rr.records, rr.passed = append(rr.records, rec), append(rr.passed, passed)
			if len(rr.records) == n {
				rr.stop.kind = stopFull
				break
			}
		}
		return rr, nil
	})
}

// slicePage is the page c answers over streams, in G11's order, read by sliceReaders,
// at closed.
func slicePage(t *testing.T, c pageCursor, size int, streams ...sliceStream) FetchResponse {
	t.Helper()
	readers := make([]lineReader, len(streams))
	for i, s := range streams {
		readers[i] = sliceReader(s, c.startOf(s.st), c.dir, c.far())
	}
	pq := &pageQuery{req: FetchRequest{PageSize: size, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap}, cursor: c}
	results, err := pq.readAll(t.Context(), readers)
	require.NoError(t, err)
	pq.readerResults = results
	records, cut, notices := pq.cut()
	return pq.answer(records, pq.nextCursors(records, cut, false, pq.cursor.excluded, closed), notices, pq.cursor.excluded)
}

// cursorOf is the page cursor token encodes.
func cursorOf(t *testing.T, token string) pageCursor {
	t.Helper()
	c, err := decodeCursor(token)
	require.NoError(t, err)
	return c
}

// From the end of a window of a line a second, a page shows its newest lines oldest
// first, and Prev pages reach the window's start. A Next turns back and shows again
// what lies past its page (G11, G18, G19).
func TestPagesFromTheEndReachTheStart(t *testing.T) {
	t.Parallel()
	seconds := make([]int, 60)
	for i := range seconds {
		seconds[i] = i
	}
	web := sliceStream{st: webStream, lines: webLines(seconds...)}
	c, err := firstCursor(FetchRequest{Since: timeAt(0), Until: timeAt(59 * time.Second), PageFrom: PageFromLast}, closed)
	require.NoError(t, err)

	pages := []FetchResponse{slicePage(t, c, 10, web)}
	for prev := pages[0].Page.Prev; prev != nil; prev = pages[len(pages)-1].Page.Prev {
		require.Less(t, len(pages), 6, "the pages did not reach the window's start")
		pages = append(pages, slicePage(t, cursorOf(t, *prev), 10, web))
	}
	require.Len(t, pages, 6)
	for i, page := range pages {
		assert.Equal(t, seconds[50-10*i:60-10*i], secondsOf(page.Records), "page %d", i+1)
	}
	assert.Nil(t, pages[0].Page.Next)

	require.NotNil(t, pages[1].Page.Next)
	back := slicePage(t, cursorOf(t, *pages[1].Page.Next), 10, web)
	assert.Equal(t, seconds[50:], secondsOf(back.Records))
	assert.Nil(t, back.Page.Next)
}

// Through the service, over a log the file does not hold yet, a page of 10 from the end
// of a window of a line a second shows 10:00:50 to 10:00:59. Six Prev pages reach
// 10:00:00, and the last has no Prev. A Next from the second page shows 10:00:50 to
// 10:00:59 again (G11, G18, G19).
func TestServicePagesFromTheEndReachTheStart(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), web1Server())
	seconds := make([]int, 60)
	for i := range seconds {
		seconds[i] = i
	}

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromLast, Since: timeAt(0), Until: timeAt(59 * time.Second), PageSize: 10})
	require.NoError(t, err)
	pages := []FetchResponse{first}
	for prev := first.Page.Prev; prev != nil; prev = pages[len(pages)-1].Page.Prev {
		require.Less(t, len(pages), 6, "the pages did not reach the window's start")
		page, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: prev, PageSize: 10})
		require.NoError(t, err)
		pages = append(pages, page)
	}
	require.Len(t, pages, 6)
	for i, page := range pages {
		assert.Equal(t, seconds[50-10*i:60-10*i], secondsOf(page.Records), "page %d", i+1)
	}
	assert.Nil(t, pages[0].Page.Next)

	require.NotNil(t, pages[1].Page.Next)
	back, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: pages[1].Page.Next, PageSize: 10})
	require.NoError(t, err)
	assert.Equal(t, seconds[50:], secondsOf(back.Records))
	assert.Nil(t, back.Page.Next)
}

// Pages of one line from the end give every line of two containers once, newest page
// first, the reverse of the pages from the start: two lines at one moment come in
// G11's order (G11, G18).
func TestPagesFromEitherEndGiveTheSameLines(t *testing.T) {
	t.Parallel()
	web1 := sliceStream{st: webStream, lines: webLines(0, 5, 20)}
	web2 := sliceStream{st: web2Stream, lines: []logline.Record{
		line("web-2", "app", 3*time.Second, "3"), line("web-2", "app", 12*time.Second, "12"), line("web-2", "app", 20*time.Second, "20"),
	}}
	// traverse is every line of the pages from from, in the order the pages give them.
	traverse := func(from PageFrom) []logline.Record {
		c, err := firstCursor(FetchRequest{Since: timeAt(0), Until: timeAt(time.Minute), PageFrom: from}, closed)
		require.NoError(t, err)
		var out []logline.Record
		// A page of one line each, and one more that finds the window's end.
		for range len(web1.lines) + len(web2.lines) + 1 {
			resp := slicePage(t, c, 1, web1, web2)
			out = append(out, resp.Records...)
			way := resp.Page.Next
			if from == PageFromLast {
				way = resp.Page.Prev
			}
			if way == nil {
				return out
			}
			c = cursorOf(t, *way)
		}
		t.Fatal("the pages did not reach the window's end")
		return nil
	}

	forward := traverse(PageFromFirst)
	assert.Equal(t, []int{0, 3, 5, 12, 20, 20}, secondsOf(forward))
	assert.Equal(t, "web-1", forward[4].Stream.PodName)
	backward := traverse(PageFromLast)
	slices.Reverse(backward)
	assert.Equal(t, forward, backward)
}

// Going older, an instance that read past the page's cut through lines the grep
// rejected goes on from the cut, not from the window's end, whichever side of the cut
// the merge orders its lines at the cut's timestamp (G11, G18, G19).
func TestPagesFromTheEndGoOnFromTheCutPastRejectedLines(t *testing.T) {
	t.Parallel()
	// linesOf is pod's lines at each of seconds, each with message msg.
	linesOf := func(pod, msg string, seconds ...int) []logline.Record {
		out := make([]logline.Record, len(seconds))
		for i, s := range seconds {
			out[i] = line(pod, "app", time.Duration(s)*time.Second, msg)
		}
		return out
	}
	suffix := make([]int, 20)
	for i := range suffix {
		suffix[i] = 40 + i
	}
	for _, tc := range []struct {
		name string
		// noisy is the pod whose suffix the grep rejects; it ends with a match at 10.
		noisy, full string
	}{
		{"ranked after the cut's instance", "web-2", "web-1"},
		{"ranked before the cut's instance", "web-1", "web-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			streams := map[string]stream{"web-1": webStream, "web-2": web2Stream}
			noisy := sliceStream{st: streams[tc.noisy], lines: append(linesOf(tc.noisy, "match", 10), linesOf(tc.noisy, "noise", suffix...)...), rejected: []string{"noise"}}
			full := sliceStream{st: streams[tc.full], lines: linesOf(tc.full, "match", suffix...)}
			ordered := []sliceStream{noisy, full}
			if tc.noisy == "web-2" {
				ordered = []sliceStream{full, noisy}
			}
			c, err := firstCursor(FetchRequest{Since: timeAt(0), Until: timeAt(time.Minute), PageFrom: PageFromLast}, closed)
			require.NoError(t, err)

			var got []logline.Record
			for range 5 {
				resp := slicePage(t, c, 5, ordered...)
				got = append(resp.Records, got...)
				if resp.Page.Prev == nil {
					break
				}
				c = cursorOf(t, *resp.Page.Prev)
				// The noisy instance's reader starts at no line, past every line it
				// rejected on the newer side of the page's oldest line.
				start := c.startOf(noisy.st)
				assert.Nil(t, start.from)
				assert.Equal(t, resp.Records[0].Timestamp.UnixNano(), start.at.TS)
			}
			want := append(linesOf(tc.noisy, "match", 10), full.lines...)
			assert.Equal(t, want, got)
		})
	}
}

// A log quiet for a day, then 5,000 lines a second for the two seconds before the
// point, pages back from the end with lines on every page, every line once, newest
// page first (G18).
func TestServicePagesBackOverABurstAfterADaysQuiet(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	var want []string
	add := func(ts time.Time, msg string) {
		s.Add("prod/web-1/app", ts.Format(logline.KubeletTimeFormat)+" "+msg)
		want = append(want, msg)
	}
	add(at(-24*time.Hour), "quiet")
	for i := range 10_000 {
		add(at(time.Duration(i)*(time.Second/5000)), fmt.Sprintf("burst %d", i))
	}
	svc, _ := serviceOver(t, sharedMirror(t), s)

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromLast, Since: timeAt(-25 * time.Hour), Until: timeAt(2 * time.Second), PageSize: 500})
	require.NoError(t, err)
	var got []string
	for pages := 1; ; pages++ {
		require.NotEmpty(t, page.Records, "page %d", pages)
		var msgs []string
		for _, rec := range page.Records {
			msgs = append(msgs, rec.Message)
		}
		got = append(msgs, got...)
		if page.Page.Prev == nil {
			break
		}
		require.Less(t, pages, 21, "the pages did not reach the window's start")
		page, err = svc.Fetch(t.Context(), "7", FetchRequest{Cursor: page.Page.Prev, PageSize: 500})
		require.NoError(t, err)
	}
	assert.Equal(t, want, got)
}

// webView is a page query over web-1's and web-2's app, going newer, with room for
// every line.
func webView() *pageQuery {
	return &pageQuery{
		req:      FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap},
		cursor:   pageCursor{dir: logline.Newer},
		resolved: resolvedScope{streams: []stream{webStream, web2Stream}},
	}
}

// ended is rr stopped at End with cause.
func ended(rr readerResult, cause error) readerResult {
	rr.stop = stop{kind: stopEnd, cause: cause}
	return rr
}

// streamsOf is the containers err names as a read-failed page's, nil for any other
// error.
func streamsOf(err error) []refusal.Stream {
	failed, _ := errors.AsType[refusal.ReadFailed](err)
	return failed.Streams
}

// errDenied is a 403's cause, as a demand that ended on one carries it.
var errDenied = refusal.New(refusal.CodeDenied, `pods "web-1" is forbidden`)

// A reader that failed after 10:00:00 excludes its instance as read-failed. The page
// keeps that line, goes on with web-2 to its end without a cut, names web-1 in a
// stream-excluded notice, and hands the exclusion on. (G26, G30)
func TestAFailedReaderExcludesItsInstanceAndThePageGoesOn(t *testing.T) {
	t.Parallel()
	pq := webView()
	pq.readerResults = []readerResult{failedAt(readerRead(webStream, stopFailed, 0), 2), readerRead(web2Stream, stopFar, 3, 12)}

	records, at, capped := pq.cut()
	notices, err := pq.excludeStopped(records, pq.resolved.streams)
	require.NoError(t, err)

	want := Exclusion{Stream: webStream.lineKey(), Instance: webStream.gen.instance, Reason: refusal.CodeReadFailed, Message: "the node sent nothing"}
	assert.Equal(t, []int{0, 3, 12}, secondsOf(records))
	assert.Nil(t, at)
	assert.Empty(t, capped)
	assert.Equal(t, []Notice{excludedNotice(want)}, notices)
	assert.Equal(t, []Exclusion{want}, pq.cursor.excluded)
	assert.Equal(t, []Exclusion{want}, pq.answer(records, Page{}, notices, pq.cursor.excluded).Excluded)
}

// A page meets what the cluster answers for web-1 through its syncer's tries. A 503
// once is tried again, and the page shows the four lines with nothing said. A 503 on
// each of the three tries excludes web-1 as read-failed, and a 403 as denied after
// one request: the page shows web-2's lines. (G26, G27)
func TestAPageTriesAFailingInstanceThenExcludesIt(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	for _, tc := range []struct {
		name     string
		code     int
		answers  int
		requests int
		seconds  []int
		reason   refusal.Code
	}{
		{"a 503 once", http.StatusServiceUnavailable, 1, 2, []int{0, 3, 5, 12}, ""},
		{"a 503 on every try", http.StatusServiceUnavailable, 3, 3, []int{3, 12}, refusal.CodeReadFailed},
		{"a 403", http.StatusForbidden, 1, 1, []int{3, 12}, refusal.CodeDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := webServer()
			s.SetRefusal(web1, &logstest.Denial{Code: tc.code, Message: "no"})
			// The request is counted before the hook runs: web-1 is refused tc.answers
			// times, then served.
			s.OnRequest = func(int) {
				if len(s.RequestsOf(web1)) > tc.answers {
					s.SetRefusal(web1, nil)
				}
			}
			svc, _ := serviceOver(t, sharedMirror(t), s)
			svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}

			resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)})
			require.NoError(t, err)

			assert.Equal(t, tc.seconds, secondsOf(resp.Records))
			assert.Len(t, s.RequestsOf(web1), tc.requests)
			if tc.reason == "" {
				assert.Empty(t, resp.Notices)
				assert.Nil(t, resp.Excluded)
				return
			}
			require.Len(t, resp.Excluded, 1)
			assert.Equal(t, webStream.key, resp.Excluded[0].Stream)
			assert.Equal(t, webStream.gen.instance, resp.Excluded[0].Instance)
			assert.Equal(t, tc.reason, resp.Excluded[0].Reason)
			assert.Equal(t, []Notice{excludedNotice(resp.Excluded[0])}, resp.Notices)
		})
	}
}

// web-1 sends 10:00:00, its body breaks, and the next try is answered for good: a 403,
// or its pod gone. The page shows the line the first try saved beside web-2's, and
// excludes web-1 as denied, or leaves it out with nothing said. (G26, G27)
func TestAPageKeepsTheLinesATrySavedBeforeItsInstanceEnded(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	for _, tc := range []struct {
		name   string
		denial logstest.Denial
		reason refusal.Code
	}{
		{"a 403", logstest.Denial{Code: http.StatusForbidden, Message: "no"}, refusal.CodeDenied},
		{"the pod gone", logstest.Denial{Code: http.StatusNotFound, Message: `pods "web-1" not found`, PodGone: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := webServer()
			// web-2 is served once web-1's first body has broken, so the break is web-1's.
			broke := make(chan struct{})
			open := sync.OnceFunc(func() { close(broke) })
			s.OnRequest = func(n int) {
				s.Mu.Lock()
				key := s.Keys[n]
				s.Mu.Unlock()
				switch {
				case key != web1:
					<-broke
				case len(s.RequestsOf(web1)) == 1:
					s.BreakNext(1)
				default:
					s.SetRefusal(web1, &tc.denial)
					open()
				}
			}
			svc, _ := serviceOver(t, sharedMirror(t), s)
			t.Cleanup(open)
			svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}

			resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)})
			require.NoError(t, err)

			assert.Equal(t, []int{0, 3, 12}, secondsOf(resp.Records))
			assert.Len(t, s.RequestsOf(web1), 2)
			if tc.reason == "" {
				assert.Empty(t, resp.Notices)
				assert.Nil(t, resp.Excluded)
				return
			}
			require.Len(t, resp.Excluded, 1)
			assert.Equal(t, webStream.key, resp.Excluded[0].Stream)
			assert.Equal(t, tc.reason, resp.Excluded[0].Reason)
			assert.Equal(t, []Notice{excludedNotice(resp.Excluded[0])}, resp.Notices)
		})
	}
}

// A page of two lines that web-2 fills leaves out web-1's 10:00:05, read before its
// reader failed, or before the cluster denied it. The page does not exclude web-1,
// or that line would never be shown: the next page gives it and meets the failure.
// (G26)
func TestAnInstanceWithALineThePageLeftOutIsNotExcluded(t *testing.T) {
	t.Parallel()
	for name, web1 := range map[string]readerResult{
		"failed": failedAt(readerRead(webStream, stopFailed, 5), 7),
		"denied": ended(readerRead(webStream, stopEnd, 5), errDenied),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pq := webView()
			pq.req.PageSize = 2
			pq.readerResults = []readerResult{web1, readerRead(web2Stream, stopFar, 0, 1)}

			records, at, _ := pq.cut()
			notices, err := pq.excludeStopped(records, pq.resolved.streams)
			require.NoError(t, err)

			assert.Equal(t, []int{0, 1}, secondsOf(records))
			assert.Empty(t, notices)
			assert.Nil(t, pq.cursor.excluded)
			next, ok, _ := pq.cursor.cursorAhead(pq.readerResults, records, at, false, false, closed)
			require.True(t, ok)
			assert.Equal(t, map[InstanceKey]position{keyOf(web2Stream): positionAt(web2Stream, 1)}, next.positions)
		})
	}
}

// A page whose every instance failed, one of them with a line the page left out, is
// a page, not an error: the next page gives that line. (G26, G35)
func TestAPageThatLeftOutALineOfItsLastInstanceIsNotAnError(t *testing.T) {
	t.Parallel()
	pq := webView()
	pq.req.PageSize = 1
	pq.readerResults = []readerResult{failedAt(readerRead(webStream, stopFailed, 0, 1), 2), failedAt(readerRead(web2Stream, stopFailed), 2)}

	records, _, _ := pq.cut()
	notices, err := pq.excludeStopped(records, pq.resolved.streams)
	require.NoError(t, err)

	want := Exclusion{Stream: web2Stream.lineKey(), Instance: web2Stream.gen.instance, Reason: refusal.CodeReadFailed, Message: "the node sent nothing"}
	assert.Equal(t, []int{0}, secondsOf(records))
	assert.Equal(t, []Exclusion{want}, pq.cursor.excluded)
	assert.Equal(t, []Notice{excludedNotice(want)}, notices)
}

// What each reader's end does: a 403 excludes its instance as denied, after the lines
// it had; a pod gone, a container not started, or any other end excludes nothing and
// says nothing. (G27)
func TestWhatEachEndDoesToItsInstance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		cause    error
		excluded bool
	}{
		{"denied", errDenied, true},
		{"gone", nil, false},
		{"another refusal", refusal.New(refusal.CodeNotMirrored, "not mirrored"), false},
		{"another error", errors.New("waiting to start"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pq := webView()
			pq.readerResults = []readerResult{ended(readerRead(webStream, stopEnd, 0), tc.cause), readerRead(web2Stream, stopFar, 3)}

			records, _, _ := pq.cut()
			notices, err := pq.excludeStopped(records, pq.resolved.streams)
			require.NoError(t, err)

			assert.Equal(t, []int{0, 3}, secondsOf(records))
			if !tc.excluded {
				assert.Empty(t, notices)
				assert.Nil(t, pq.cursor.excluded)
				return
			}
			want := Exclusion{Stream: webStream.lineKey(), Instance: webStream.gen.instance, Reason: refusal.CodeDenied, Message: errDenied.Reason}
			assert.Equal(t, []Exclusion{want}, pq.cursor.excluded)
			assert.Equal(t, []Notice{excludedNotice(want)}, notices)
		})
	}
}

// An exclusion's message is its cause's, which the wire cleans; a Failed stop with no
// cause still says why. A cursor carries the exclusion without it or its Previous. (G31)
func TestAnExclusionsMessageIsItsCauses(t *testing.T) {
	t.Parallel()
	cause := errors.New("dial node-1: connection refused")
	rr := failedAt(readerRead(webStream, stopFailed), 2)
	rr.stop.cause = cause
	e, ok := rr.exclusion()
	require.True(t, ok)
	assert.Equal(t, cause.Error(), e.Message)
	decoded, err := decodeExclusion(e.Encode())
	require.NoError(t, err)
	e.Message, e.Stream.Previous = "", false
	assert.Equal(t, e, decoded)

	rr.stop.cause = nil
	e, ok = rr.exclusion()
	require.True(t, ok)
	assert.NotEmpty(t, e.Message)
}

// A continuation going older over web-1 and web-2, where web-1's read is cut at a
// limit at 10:00:30 before its first line, is the honest short page: it shows web-2's
// lines down to the cut and excludes nothing. Its Prev goes on below the cut for both;
// its Next reads web-1 back from the edge, past the stretch its read proved empty,
// and web-2 from past its first line (G24, G30).
func TestAPageCutBeforeAnInstancesFirstLineIsShort(t *testing.T) {
	t.Parallel()
	c := olderFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 55), keyOf(web2Stream): positionAt(web2Stream, 59)})
	c.window.resolvedAt = closed
	web2 := readerRead(web2Stream, stopFull, 50, 40, 20)
	web2.first = new(passedAt(50))
	pq := webView()
	pq.cursor, pq.readerResults = c, []readerResult{cutPast(readerRead(webStream, stopCut), 30), web2}

	records, cut, capped := pq.cut()
	excluded, err := pq.excludeStopped(records, pq.resolved.streams)
	require.NoError(t, err)
	page := pq.nextCursors(records, cut, false, nil, closed)

	assert.Equal(t, []int{50, 40}, secondsOf(records))
	assert.Empty(t, capped)
	assert.Empty(t, excluded)
	assert.Empty(t, pq.cursor.excluded)
	edge := passedAt(30).Pos
	require.NotNil(t, page.Prev)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  {Cursor: webStream.instanceCursor().At(edge), atCut: true},
		keyOf(web2Stream): {Cursor: web2Stream.instanceCursor().At(edge), atCut: true},
	}, cursorOf(t, *page.Prev).positions)
	require.NotNil(t, page.Next)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  {Cursor: webStream.instanceCursor().At(edge), atCut: true},
		keyOf(web2Stream): positionAt(web2Stream, 50),
	}, cursorOf(t, *page.Next).positions)
}

// A first page from the end of a view of web-1 alone, whose read is cut at a limit
// inside its first window, answers no line and no error, and a Prev from that window's
// start, from where the next page reads on (G24, G30).
func TestAViewWhoseOnlyInstanceIsCutBeforeItsFirstLineAnswersAPage(t *testing.T) {
	t.Parallel()
	c, err := firstCursor(FetchRequest{Until: timeAt(time.Minute), PageFrom: PageFromLast}, closed)
	require.NoError(t, err)
	pq := webView()
	pq.cursor, pq.resolved.streams = c, []stream{webStream}
	pq.readerResults = []readerResult{cutPast(readerRead(webStream, stopCut), 58)}

	records, cut, _ := pq.cut()
	excluded, err := pq.excludeStopped(records, pq.resolved.streams)
	require.NoError(t, err)
	resp := pq.answer(records, pq.nextCursors(records, cut, false, nil, closed), excluded, nil)

	assert.Empty(t, resp.Records)
	assert.Empty(t, resp.Notices)
	assert.Nil(t, resp.Page.Next)
	require.NotNil(t, resp.Page.Prev)
	edge := passedAt(58).Pos
	assert.Equal(t, readerStart{at: edge}, cursorOf(t, *resp.Page.Prev).startOf(webStream))
}

// loudAt is the loud second at second s.
func loudAt(s int) kubelet.LoudSecond {
	return kubelet.LoudAt(at(time.Duration(s) * time.Second))
}

// tooLoudAt is rr stopped Cut at the top of the loud second at second s, past its last
// line, as a backward read leaves it.
func tooLoudAt(rr readerResult, s int) readerResult {
	rr = cutPast(rr, s)
	rr.stop.cause = loudAt(s)
	return rr
}

// tooLoudNotice is the stream-skipped notice of st cut by the loud second at second s.
func tooLoudNotice(st stream, s int) Notice {
	return Notice{Code: refusal.CodeStreamSkipped, Message: loudAt(s).Error(), Stream: new(st.lineKey()), Reason: refusal.CodeTooLoud}
}

// A continuation going older over web-1 and web-2, where web-1 has a loud second at
// 10:00:30, is cut at that second's top and names web-1 in a stream-skipped notice
// whose message says too loud. It excludes nothing, and its Prev reads web-1 on below
// the second (G23).
func TestAPageCutAtALoudSecondNamesItsInstance(t *testing.T) {
	t.Parallel()
	c := olderFrom(map[InstanceKey]position{keyOf(webStream): positionAt(webStream, 55), keyOf(web2Stream): positionAt(web2Stream, 59)})
	c.window.resolvedAt = closed
	pq := webView()
	pq.cursor = c
	pq.readerResults = []readerResult{tooLoudAt(readerRead(webStream, stopCut, 50, 40), 30), readerRead(web2Stream, stopFull, 45, 35, 20)}

	records, cut, notices := pq.cut()
	excluded, err := pq.excludeStopped(records, pq.resolved.streams)
	require.NoError(t, err)
	page := pq.nextCursors(records, cut, false, nil, closed)

	assert.Equal(t, []int{50, 45, 40, 35}, secondsOf(records))
	assert.Equal(t, []Notice{tooLoudNotice(webStream, 30)}, notices)
	assert.Empty(t, excluded)
	require.NotNil(t, page.Prev)
	assert.Equal(t, position{Cursor: webStream.instanceCursor().At(passedAt(30).Pos), atCut: true},
		cursorOf(t, *page.Prev).positions[keyOf(webStream)])
}

// A page going newer, where web-1 has a loud second at 10:00:30, keeps the line of
// that second web-1's read took before the limit, is cut past every line of the
// second's last nanosecond and names web-1. Its Next reads web-1 on past the second:
// its reader demands from that place, and the syncer reads from strictly past it,
// which is the next second's start, so the read neither downloads the loud second
// again nor meets its limit there (G23).
func TestAPageReadNewerIsCutAtALoudSecondsEndAndReadsOnPastIt(t *testing.T) {
	t.Parallel()
	edge := logstore.Pos{TS: at(31*time.Second).UnixNano() - 1, Ord: math.MaxInt}
	web1 := readerRead(webStream, stopCut, 10, 30)
	web1.stop.edge, web1.stop.cause = &edge, loudAt(30)
	pq := webView()
	pq.cursor = newerFrom(nil)
	pq.readerResults = []readerResult{web1, readerRead(web2Stream, stopFull, 15, 25, 40)}

	records, cut, notices := pq.cut()
	next, ok, _ := pq.cursor.cursorAhead(pq.readerResults, records, cut, false, false, closed)

	assert.Equal(t, []int{10, 15, 25, 30}, secondsOf(records))
	assert.Equal(t, []Notice{tooLoudNotice(webStream, 30)}, notices)
	require.True(t, ok)
	assert.Equal(t, map[InstanceKey]position{
		keyOf(webStream):  {Cursor: webStream.instanceCursor().At(edge), atCut: true},
		keyOf(web2Stream): positionAt(web2Stream, 25),
	}, next.positions)

	file, row := readerFile(t)
	s := &scriptedSyncer{cover: func(logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Ended}, nil
	}}
	_, err := web1ReaderFrom(next, file, row, s).next(t.Context(), 10)
	require.NoError(t, err)
	require.Len(t, s.demands, 1)
	assert.Equal(t, posAt(31*time.Second), s.demands[0].At.Next())
}

// web1ReaderFrom is the reader of web-1's app a page from c runs, over file's row and
// s, keeping every line.
func web1ReaderFrom(c pageCursor, file *logstore.Store, row int64, s *scriptedSyncer) *reader {
	start := c.startOf(web1Stream())
	r := &reader{
		file: file, syncer: s, st: web1Stream(), row: row, at: start.at, from: start.from, hole: start.hole, dir: c.dir, far: c.far(),
		keep: func(int64, string) bool { return true }, lookBytes: testRetention.LookBytes,
	}
	if c.dir == logline.Newer {
		r.lookFrom = start.lookFrom()
	}
	return r
}

// web1Page is the page of pageSize lines c answers over web-1 alone, read by
// web1ReaderFrom, at closed.
func web1Page(t *testing.T, c pageCursor, pageSize int, file *logstore.Store, row int64, s *scriptedSyncer) FetchResponse {
	t.Helper()
	pq := webView()
	pq.req.PageSize, pq.cursor, pq.resolved.streams = pageSize, c, []stream{web1Stream()}
	results, err := pq.readAll(t.Context(), []lineReader{web1ReaderFrom(c, file, row, s)})
	require.NoError(t, err)
	pq.readerResults = results
	records, cut, notices := pq.cut()
	place := pq.nextCursors(records, cut, false, nil, closed)
	return pq.answer(records, place, append(notices, pq.holesLeft(place)...), nil)
}

// tooLoudOver is cover, a syncer's answer, with its Cut caused by the loud second at
// second s.
func tooLoudOver(cover func(logsync.Demand) (logsync.Outcome, error), s int) func(logsync.Demand) (logsync.Outcome, error) {
	return func(d logsync.Demand) (logsync.Outcome, error) {
		o, err := cover(d)
		o.Cause = loudAt(s)
		return o, err
	}
}

// olderPages is the records and the notices of the pages read older from c, of
// pageSize lines each, over file's row and s, up to the last.
func olderPages(t *testing.T, c pageCursor, pageSize int, file *logstore.Store, row int64, s *scriptedSyncer) (records []logline.Record, notices [][]Notice) {
	t.Helper()
	for range 10 {
		resp := web1Page(t, c, pageSize, file, row, s)
		records, notices = append(resp.Records, records...), append(notices, resp.Notices)
		if resp.Page.Prev == nil {
			return records, notices
		}
		c = cursorOf(t, *resp.Page.Prev)
	}
	t.Fatal("the pages read older do not end")
	return nil, nil
}

// Pages going older, whose file already holds lines of web-1's loud second at 10:00:30
// from an earlier read, hold none of them: a reader stops above them on its way to the
// edge at the second's start, so they take no room on a page. The page cut at the
// second names web-1 once, and the next reads on below it. A page full before the
// second names nothing, and the next meets the second again (G23).
func TestPagesReadOlderHoldNoSavedLineOfALoudSecondAndNameItOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		pageSize int
		// named is the page that names web-1.
		named int
	}{
		{"with room to spare", 10, 0},
		{"with room for the lines above the second alone", 5, 0},
		{"full before the second", 4, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			saved := logstore.Fill{Stream: row, Lines: []logstore.Line{web1Line(30), {Pos: posAt(30500 * time.Millisecond), Message: "loud"}}}
			_, err := file.Write(t.Context(), []logstore.Fill{saved}, false)
			require.NoError(t, err)
			s := &scriptedSyncer{}
			s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
				switch {
				case d.At.Compare(posAt(30*time.Second)) <= 0:
					return logsync.Outcome{Ending: logsync.Ended}, nil
				case d.At.Compare(posAt(31*time.Second)) <= 0:
					return tooLoudOver(cutOlderAt(t, file, row, 30, 1, 0), 30)(d)
				}
				return tooLoudOver(cutOlderAt(t, file, row, 30, 31, 35), 30)(d)
			}
			c, err := firstCursor(FetchRequest{Until: timeAt(time.Minute), PageFrom: PageFromLast}, closed)
			require.NoError(t, err)

			records, notices := olderPages(t, c, tc.pageSize, file, row, s)

			assert.Equal(t, web1Records(31, 35), records)
			for i, ns := range notices {
				if i == tc.named {
					assert.Equal(t, []Notice{tooLoudNotice(web1Stream(), 30)}, ns, "page %d", i)
				} else {
					assert.Empty(t, ns, "page %d", i)
				}
			}
		})
	}
}

// Pages going older, whose file holds web-1's lines at 10:00:30.800 and 10:00:30.900,
// inside its loud second, up to 10:00:35 in one span, show those two lines whatever
// the page size: a reader walks down into the second before its demand below meets the
// limit there, and keeps what the file held. The page cut at the second names web-1
// once, and the pages below give every line once (G18, G23).
func TestPagesReadOlderKeepTheSavedLinesAboveALoudSecondsUnreadStretch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		pageSize int
		// named is the page that names web-1.
		named int
	}{
		{"on the page cut at the second", 10, 0},
		{"on a page full inside the second", 6, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			saved := web1Fill(row, 31, 35)
			saved.Lines = append([]logstore.Line{
				{Pos: posAt(30800 * time.Millisecond), Message: "loud"}, {Pos: posAt(30900 * time.Millisecond), Message: "loud"},
			}, saved.Lines...)
			_, err := file.Write(t.Context(), []logstore.Fill{saved}, false)
			require.NoError(t, err)
			s := &scriptedSyncer{}
			s.cover = func(d logsync.Demand) (logsync.Outcome, error) {
				switch {
				case d.At.Compare(posAt(35*time.Second)) > 0:
					return logsync.Outcome{Ending: logsync.Covered, Proved: []logsync.Proved{{From: posAt(35 * time.Second).Next(), To: d.At.Prev()}}}, nil
				case d.At.Compare(posAt(30*time.Second)) > 0:
					return logsync.Outcome{Ending: logsync.Cut, Edge: new(posAt(30 * time.Second)), Cause: loudAt(30)}, nil
				}
				return writesOlder(t, file, row)(d)
			}
			c, err := firstCursor(FetchRequest{Since: timeAt(20 * time.Second), Until: timeAt(time.Minute), PageFrom: PageFromLast}, closed)
			require.NoError(t, err)

			records, notices := olderPages(t, c, tc.pageSize, file, row, s)

			inside := []logline.Record{line("web-1", "app", 30800*time.Millisecond, "loud"), line("web-1", "app", 30900*time.Millisecond, "loud")}
			assert.Equal(t, slices.Concat(web1Records(20, 29), inside, web1Records(31, 35)), records)
			for i, ns := range notices {
				if i == tc.named {
					assert.Equal(t, []Notice{tooLoudNotice(web1Stream(), 30)}, ns, "page %d", i)
				} else {
					assert.Empty(t, ns, "page %d", i)
				}
			}
		})
	}
}

// A loud second across the window's bound cuts the page at the bound, not past it: the
// second's end going newer lies past Until, its start going older before Since, and a
// cursor holds no place outside the window. The page names web-1 and hands on a cursor
// whose page reads nothing, names nothing and ends the traversal (G19, G23).
func TestAPageCutAtALoudSecondAcrossTheWindowsBoundHandsOnACursorInsideIt(t *testing.T) {
	t.Parallel()
	bound := at(30500 * time.Millisecond)
	for _, tc := range []struct {
		name    string
		req     FetchRequest
		cover   func(*testing.T, *logstore.Store, int64) func(logsync.Demand) (logsync.Outcome, error)
		records []logline.Record
		cursor  func(Page) *string
		at      logstore.Pos
	}{
		{
			"newer, past Until", FetchRequest{Until: &bound, PageFrom: PageFromFirst},
			func(t *testing.T, file *logstore.Store, row int64) func(logsync.Demand) (logsync.Outcome, error) {
				return func(d logsync.Demand) (logsync.Outcome, error) {
					_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 26, 30)}, false)
					require.NoError(t, err)
					edge := logstore.Pos{TS: at(31*time.Second).UnixNano() - 1, Ord: math.MaxInt}
					proved := []logsync.Proved{{From: d.At.Next(), To: posAt(26 * time.Second).Prev()}, {From: posAt(30 * time.Second).Next(), To: edge}}
					return logsync.Outcome{Ending: logsync.Cut, Edge: &edge, Proved: proved}, nil
				}
			},
			web1Records(26, 30), func(p Page) *string { return p.Next },
			logstore.Pos{TS: bound.UnixNano(), Ord: math.MaxInt},
		},
		{
			"older, before Since", FetchRequest{Since: &bound, Until: timeAt(time.Minute), PageFrom: PageFromLast},
			func(t *testing.T, file *logstore.Store, row int64) func(logsync.Demand) (logsync.Outcome, error) {
				return cutOlderAt(t, file, row, 30, 31, 35)
			},
			web1Records(31, 35), func(p Page) *string { return p.Prev },
			logstore.Pos{TS: bound.UnixNano()},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			s := &scriptedSyncer{cover: tooLoudOver(tc.cover(t, file, row), 30)}
			c, err := firstCursor(tc.req, closed)
			require.NoError(t, err)

			resp := web1Page(t, c, 10, file, row, s)

			assert.Equal(t, tc.records, resp.Records)
			assert.Equal(t, []Notice{tooLoudNotice(web1Stream(), 30)}, resp.Notices)
			require.NotNil(t, tc.cursor(resp.Page))
			on := cursorOf(t, *tc.cursor(resp.Page))
			assert.Equal(t, readerStart{at: tc.at}, on.startOf(webStream))

			// The cursor ends the traversal: the page it answers reads nothing and names
			// nothing again.
			demands := len(s.demands)
			resp = web1Page(t, on, 10, file, row, s)

			assert.Len(t, s.demands, demands)
			assert.Empty(t, resp.Records)
			assert.Empty(t, resp.Notices)
			assert.Nil(t, tc.cursor(resp.Page))
		})
	}
}

// A page going older from web-1's line at 10:00:40, whose reader is cut at the loud
// second at 10:00:30 before its first line, names web-1. Its Prev reads on below the
// second, and its Next, having no line to read back from, from the second's start
// (G18, G23).
func TestAContinuationCutAtALoudSecondBeforeItsFirstLineReadsBothWaysFromTheSecond(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	s := &scriptedSyncer{cover: tooLoudOver(cutOlderAt(t, file, row, 30, 1, 0), 30)}
	c := olderFrom(map[InstanceKey]position{keyOf(web1Stream()): positionAt(web1Stream(), 40)})
	c.window.resolvedAt = closed

	resp := web1Page(t, c, 10, file, row, s)

	assert.Empty(t, resp.Records)
	assert.Equal(t, []Notice{tooLoudNotice(web1Stream(), 30)}, resp.Notices)
	require.NotNil(t, resp.Page.Prev)
	require.NotNil(t, resp.Page.Next)
	assert.Equal(t, readerStart{at: posAt(30 * time.Second)}, cursorOf(t, *resp.Page.Prev).startOf(webStream))
	assert.Equal(t, readerStart{at: posAt(30 * time.Second)}, cursorOf(t, *resp.Page.Next).startOf(webStream))
}

// A first page from the end of a view of web-1 alone, whose first window is a loud
// second, answers no line and no error: the notice, and a Prev that reads on below the
// second (G23).
func TestAViewOfOneTooLoudStreamAnswersThePage(t *testing.T) {
	t.Parallel()
	c, err := firstCursor(FetchRequest{Until: timeAt(time.Minute), PageFrom: PageFromLast}, closed)
	require.NoError(t, err)
	pq := webView()
	pq.cursor, pq.resolved.streams = c, []stream{webStream}
	pq.readerResults = []readerResult{tooLoudAt(readerRead(webStream, stopCut), 59)}

	records, cut, notices := pq.cut()
	excluded, err := pq.excludeStopped(records, pq.resolved.streams)
	require.NoError(t, err)
	resp := pq.answer(records, pq.nextCursors(records, cut, false, nil, closed), append(excluded, notices...), nil)

	assert.Empty(t, resp.Records)
	assert.Equal(t, []Notice{tooLoudNotice(webStream, 59)}, resp.Notices)
	assert.Empty(t, resp.Excluded)
	require.NotNil(t, resp.Page.Prev)
	assert.Equal(t, readerStart{at: passedAt(59).Pos}, cursorOf(t, *resp.Page.Prev).startOf(webStream))
}

// A page that ends anywhere but at a loud second has no stream-skipped notice. A loud
// second past its cut is the next page's to name, once (G23); a cut at a limit names
// nothing, whatever its cause (G24).
func TestAPageThatEndsBeforeALoudSecondNamesNothing(t *testing.T) {
	t.Parallel()
	web1 := readerRead(webStream, stopCut, 50, 40)
	atLimit := cutPast(web1, 30)
	atLimit.stop.cause = errors.New("the stream's bytes are spent")
	for _, tc := range []struct {
		name       string
		pageSize   int
		web1, web2 readerResult
		records    []int
		cut        mergePlace
	}{
		{"at another instance's nearer cut", 10, tooLoudAt(web1, 30), cutPast(readerRead(web2Stream, stopCut, 45), 35),
			[]int{50, 45, 40}, mergePlace{rank: 1, pos: passedAt(35).Pos}},
		{"at a full page", 2, tooLoudAt(web1, 30), readerRead(web2Stream, stopFull, 45, 35),
			[]int{50, 45}, mergePlace{rank: 1, pos: passedAt(45).Pos}},
		{"at a limit", 10, atLimit, readerRead(web2Stream, stopFull, 45, 35),
			[]int{50, 45, 40, 35}, mergePlace{rank: 0, pos: passedAt(30).Pos}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pq := webView()
			pq.req.PageSize, pq.cursor = tc.pageSize, olderFrom(nil)
			pq.readerResults = []readerResult{tc.web1, tc.web2}

			records, cut, notices := pq.cut()

			assert.Equal(t, tc.records, secondsOf(records))
			assert.Equal(t, &tc.cut, cut)
			assert.Empty(t, notices)
		})
	}
}

// Going older, a page full at web-2's line at 10:00:30.500, inside web-1's loud second
// at 10:00:30, names web-1: web-1 goes on from that line, and its next read, which ends
// there, counts only the bytes below, so no later page is sure to name the second (G23).
func TestAPageCutInsideAnotherInstancesLoudSecondNamesIt(t *testing.T) {
	t.Parallel()
	inside := logsync.PassedLine{Pos: posAt(30500 * time.Millisecond)}
	web2 := readerRead(web2Stream, stopFull, 45)
	web2.records = append(web2.records, line("web-2", "app", 30500*time.Millisecond, "inside"), line("web-2", "app", 30400*time.Millisecond, "below"))
	web2.passed = append(web2.passed, inside, logsync.PassedLine{Pos: posAt(30400 * time.Millisecond)})
	web2.last = &web2.passed[len(web2.passed)-1]
	pq := webView()
	pq.req.PageSize, pq.cursor = 3, olderFrom(nil)
	pq.readerResults = []readerResult{tooLoudAt(readerRead(webStream, stopCut, 40), 30), web2}

	records, cut, notices := pq.cut()

	assert.Len(t, records, 3)
	assert.Equal(t, &mergePlace{rank: 1, pos: inside.Pos}, cut)
	assert.Equal(t, []Notice{tooLoudNotice(webStream, 30)}, notices)
}

// A page whose every instance is excluded, with no line to show, is an error, which
// records no exclusion: unauthorized where the cluster denied each, else read-failed,
// naming each. (G35)
func TestAPageWhoseEveryInstanceIsExcludedIsAnError(t *testing.T) {
	t.Parallel()
	failed := func(st stream) readerResult { return failedAt(readerRead(st, stopFailed), 1) }
	denied := func(st stream) readerResult { return ended(readerRead(st, stopEnd), errDenied) }
	for _, tc := range []struct {
		name    string
		results []readerResult
		code    refusal.Code
		streams []refusal.Stream
	}{
		{"failed", []readerResult{failed(webStream), failed(web2Stream)}, refusal.CodeReadFailed, []refusal.Stream{webStream.lineKey(), web2Stream.lineKey()}},
		{"denied", []readerResult{denied(webStream), denied(web2Stream)}, refusal.CodeUnauthorized, nil},
		{"denied and failed", []readerResult{denied(webStream), failed(web2Stream)}, refusal.CodeReadFailed, []refusal.Stream{webStream.lineKey(), web2Stream.lineKey()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pq := webView()
			pq.readerResults = tc.results

			records, _, _ := pq.cut()
			notices, err := pq.excludeStopped(records, pq.resolved.streams)

			assert.Nil(t, notices)
			r, ok := refusal.As(err)
			require.True(t, ok)
			assert.Equal(t, tc.code, r.Code)
			assert.Equal(t, tc.streams, streamsOf(err))
		})
	}
}

// A page whose readers all failed with no line is not an error where an instance
// joined the view during its reads: it hands on a cursor, which reads that instance.
// (G35)
func TestAPageWhoseViewGainedAnInstanceDuringItsReadsIsNotAnError(t *testing.T) {
	t.Parallel()
	pq := webView()
	pq.readerResults = []readerResult{
		failedAt(readerRead(webStream, stopFailed), 1),
		failedAt(readerRead(web2Stream, stopFailed), 1),
	}
	restarted := web2Stream
	restarted.gen.instance = containerID("uid-web-2", "app", 1)

	current := []stream{webStream, web2Stream, restarted}
	records, at, _ := pq.cut()
	notices, err := pq.excludeStopped(records, current)

	require.NoError(t, err)
	assert.Len(t, notices, 2)
	assert.Len(t, pq.cursor.excluded, 2)
	next, ok, _ := pq.cursor.cursorAhead(pq.readerResults, records, at, false, true, closed)
	require.True(t, ok)
	assert.False(t, next.excludes(restarted))
}

// An excluded view names each instance as the page resolved it: an exclusion does not
// carry previous, so a container's two instances are told apart by their streams. (G35)
func TestAnExcludedViewNamesEachInstanceAsTheViewResolvesIt(t *testing.T) {
	t.Parallel()
	last, current := webStream, webStream
	last.current, last.last = containerID("uid-web-1", "app", 1), webStream.gen.instance
	current.current, current.last = last.current, last.last
	current.gen.instance = last.current
	pq := webView()
	pq.cursor.excluded = mergeExclusions(nil, []Exclusion{exclusionOf(current), exclusionOf(last)})

	err := pq.viewExcluded([]stream{current, last})

	streams := streamsOf(err)
	require.Len(t, streams, 2)
	assert.Equal(t, []refusal.Stream{last.lineKey(), current.lineKey()}, streams)
	assert.True(t, streams[0].Previous)
	assert.False(t, streams[1].Previous)
}

// A page that excludes every instance of its view, with a line to show, is a page:
// web-1's reader failed after 10:00:00 and 10:00:05, and web-2's with no line. The
// page shows the two lines, excludes both and names each in a notice. Its window is
// closed, so it hands on no cursor ahead, and the cursor back carries the exclusions
// and no position: the page it leads to reads nothing. (G26, G35)
func TestAPageWithLinesWhoseEveryInstanceIsExcludedIsAPage(t *testing.T) {
	t.Parallel()
	for name, web1 := range map[string]readerResult{
		"failed": failedAt(readerRead(webStream, stopFailed, 0, 5), 7),
		"denied": ended(readerRead(webStream, stopEnd, 0, 5), errDenied),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pq := webView()
			pq.cursor.window.Until = timeAt(time.Minute)
			pq.readerResults = []readerResult{web1, failedAt(readerRead(web2Stream, stopFailed), 1)}

			records, at, _ := pq.cut()
			notices, err := pq.excludeStopped(records, pq.resolved.streams)
			require.NoError(t, err)

			assert.Equal(t, []int{0, 5}, secondsOf(records))
			require.Len(t, pq.cursor.excluded, 2)
			assert.Equal(t, []Notice{excludedNotice(pq.cursor.excluded[0]), excludedNotice(pq.cursor.excluded[1])}, notices)
			assert.Equal(t, pq.cursor.excluded, pq.answer(records, Page{}, notices, pq.cursor.excluded).Excluded)
			_, ok, _ := pq.cursor.cursorAhead(pq.readerResults, records, at, false, false, closed)
			assert.False(t, ok)
			back := pq.cursor.cursorBack(pq.readerResults)
			assert.Empty(t, back.positions)
			assert.Equal(t, pq.cursor.excluded, back.excluded)
		})
	}
}

// A view of web-1 alone: it sends 10:00:00, then its body breaks and every later try
// is a 503. The page is not an error: it shows the line and excludes web-1. The
// view's next request, sent with that exclusion, is read-failed and asks the cluster
// for nothing. (G26, G29, G35)
func TestAPageThatExcludesItsOnlyInstanceKeepsTheLinesItRead(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := webServer()
	s.BreakNext(1)
	s.OnRequest = func(n int) {
		if n > 0 {
			s.SetRefusal(web1, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
		}
	}
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
	req := FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)}

	resp, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)

	assert.Equal(t, []int{0}, secondsOf(resp.Records))
	require.Len(t, resp.Excluded, 1)
	assert.Equal(t, webStream.key, resp.Excluded[0].Stream)
	assert.Equal(t, refusal.CodeReadFailed, resp.Excluded[0].Reason)
	assert.Equal(t, []Notice{excludedNotice(resp.Excluded[0])}, resp.Notices)
	assert.Nil(t, resp.Page.Next)
	assert.Len(t, s.RequestsOf(web1), 3)

	req.Excluded = []string{resp.Excluded[0].Encode()}
	_, err = svc.Fetch(t.Context(), "7", req)

	r, ok := refusal.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, refusal.CodeReadFailed, r.Code)
	assert.Equal(t, []refusal.Stream{webStream.key}, streamsOf(err))
	assert.Len(t, s.RequestsOf(web1), 3)
}

// A page whose every instance the cluster will not serve is an error, through the
// syncers' tries: unauthorized where each answers 403, read-failed naming each where
// each answers 503 on every try. (G35)
func TestAPageWhoseEveryInstanceTheClusterRefusesIsAnError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		status  int
		code    refusal.Code
		streams []refusal.Stream
	}{
		{"a 403 for each", http.StatusForbidden, refusal.CodeUnauthorized, nil},
		{"a 503 on every try of each", http.StatusServiceUnavailable, refusal.CodeReadFailed, []refusal.Stream{webStream.key, web2Stream.key}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := webServer()
			for _, key := range []string{"prod/web-1/app", "prod/web-2/app"} {
				s.SetRefusal(key, &logstest.Denial{Code: tc.status, Message: "no"})
			}
			svc, _ := serviceOver(t, sharedMirror(t), s)
			svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}

			_, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)})

			r, ok := refusal.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.code, r.Code)
			assert.Equal(t, tc.streams, streamsOf(err))
		})
	}
}

// A view with no instance in it is not an error. (G35)
func TestAnEmptyViewIsNotExcluded(t *testing.T) {
	t.Parallel()
	pq := webView()
	pq.resolved.streams = nil

	notices, err := pq.excludeStopped(nil, pq.resolved.streams)

	require.NoError(t, err)
	assert.Empty(t, notices)
}

// A request that excludes every instance of its view is an error that asks the
// cluster for nothing: unauthorized where each was denied, else read-failed, naming
// each. (G29, G35)
func TestARequestThatExcludesEveryInstanceIsAnError(t *testing.T) {
	t.Parallel()
	deny := func(e Exclusion) Exclusion {
		e.Reason, e.Message = refusal.CodeDenied, "forbidden"
		return e
	}
	for _, tc := range []struct {
		name     string
		excluded []Exclusion
		code     refusal.Code
		streams  []refusal.Stream
	}{
		{"read-failed", []Exclusion{exclusionOf(webStream), deny(exclusionOf(web2Stream))}, refusal.CodeReadFailed, []refusal.Stream{webStream.key, web2Stream.key}},
		{"denied", []Exclusion{deny(exclusionOf(webStream)), deny(exclusionOf(web2Stream))}, refusal.CodeUnauthorized, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := webServer()
			svc, _ := serviceOver(t, sharedMirror(t), s)
			var tokens []string
			for _, e := range tc.excluded {
				tokens = append(tokens, e.Encode())
			}

			_, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), Excluded: tokens})

			r, ok := refusal.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.code, r.Code)
			assert.Equal(t, tc.streams, streamsOf(err))
			assert.Empty(t, s.RequestsOf("prod/web-1/app"))
			assert.Empty(t, s.RequestsOf("prod/web-2/app"))
		})
	}
}

// quotaOf is the default limits with q's nonzero fields in their place.
func quotaOf(q kubelet.Quota) kubelet.Quota {
	d := kubelet.DefaultQuota
	return kubelet.Quota{
		Second: cmp.Or(q.Second, d.Second), Stream: cmp.Or(q.Stream, d.Stream), Gets: cmp.Or(q.Gets, d.Gets),
		Query: cmp.Or(q.Query, d.Query), Window: cmp.Or(q.Window, d.Window), MinWindow: cmp.Or(q.MinWindow, d.MinWindow),
		Part: cmp.Or(q.Part, d.Part),
	}
}

// secondsServer is a log server where each of logs writes a line at each of its
// seconds past 10:00, saying the second, and burst more lines in the second given.
func secondsServer(logs map[string][]int, burst map[string]int, bursts int) *logstest.Server {
	s := newLogServer()
	for key, seconds := range logs {
		for _, n := range seconds {
			s.Add(key, fmt.Sprintf("%s %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n))
			if b, ok := burst[key]; ok && b == n {
				for i := range bursts {
					s.Add(key, fmt.Sprintf("%s burst %d", at(time.Duration(n)*time.Second+time.Duration(i+1)*time.Millisecond).Format(logline.KubeletTimeFormat), i))
				}
			}
		}
	}
	return s
}

// secondLines is web-1's lines at seconds, as the file holds those of secondsServer.
func secondLines(seconds ...int) []logstore.Line {
	out := make([]logstore.Line, len(seconds))
	for i, n := range seconds {
		out[i] = logstore.Line{TS: at(time.Duration(n) * time.Second).UnixNano(), Message: fmt.Sprint(n)}
	}
	return out
}

// secondsTo is the seconds from 0 up to n, n left out.
func secondsTo(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// tenSeconds is the seconds from 0 to 9, and minute those from 0 to 59.
var tenSeconds, minute = secondsTo(10), secondsTo(60)

// pagesFrom is the pages from first on, each one the cursor before it hands on the way
// first reads, to the last.
func pagesFrom(t *testing.T, svc *Service, first FetchRequest) []FetchResponse {
	t.Helper()
	resp, err := svc.Fetch(t.Context(), "7", first)
	require.NoError(t, err)
	pages := []FetchResponse{resp}
	for {
		next := resp.Page.Next
		if first.PageFrom == PageFromLast {
			next = resp.Page.Prev
		}
		if next == nil {
			return pages
		}
		require.Less(t, len(pages), 100, "the pages do not end")
		resp, err = svc.Fetch(t.Context(), "7", FetchRequest{Cursor: next, PageSize: first.PageSize})
		require.NoError(t, err)
		pages = append(pages, resp)
	}
}

// Reading newer over web-1 and web-2, a line a second from 10:00:00 to 10:00:09, with
// web-1's lines to 10:00:01 and at 10:00:03 saved apart, and one GET an instance: web-1
// reads the gap between, then has sent its GET at 10:00:03. The page shows the lines up
// to web-1's 10:00:03, excludes nothing and has a Next, which shows the rest (G24).
func TestAPageCutAtAnInstancesRequestLimitShowsTheLinesUpToIt(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": tenSeconds, "prod/web-2/app": tenSeconds}, nil, 0)
	svc, f := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Gets: 1})
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(0, 1)}, logstore.Fill{Lines: secondLines(3)})

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Since: timeAt(0), Until: timeAt(time.Minute)})
	require.NoError(t, err)

	assert.Equal(t, []int{0, 0, 1, 1, 2, 2, 3}, secondsOf(page.Records))
	assert.Empty(t, page.Excluded)
	assert.Empty(t, page.Notices)
	assert.Len(t, s.RequestsOf("prod/web-1/app"), 1)
	require.NotNil(t, page.Page.Next)
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: page.Page.Next})
	require.NoError(t, err)
	assert.Equal(t, []int{3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9}, secondsOf(next.Records))
	assert.Nil(t, next.Page.Next)
}

// A view of web-1, a line a second from 10:00:00 to 10:00:09, read newer from the first
// moment a line can be stamped at, with no GET to send: the page is cut where web-1
// stands, before every line, and its Next shows every line (G24).
func TestAPageFromTheLogsStartWithItsGETsSpentShowsTheLinesNext(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": tenSeconds}, nil, 0)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	quota := quotaOf(kubelet.Quota{})
	quota.Gets = 0
	svc.set.quota = quota

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst, Since: new(logline.MinTime), Until: timeAt(time.Minute)})
	require.NoError(t, err)

	assert.Empty(t, page.Records)
	assert.Empty(t, s.RequestsOf("prod/web-1/app"))
	require.NotNil(t, page.Page.Next)
	svc.set.quota = quotaOf(kubelet.Quota{})
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: page.Page.Next})
	require.NoError(t, err)
	assert.Equal(t, tenSeconds, secondsOf(next.Records))
}

// Reading older over web-1 and web-2, a line a second from 10:00:00 to 10:00:09, with
// web-1's lines at 10:00:05 and from 10:00:07 saved apart, and four GETs an instance:
// web-1 reads the gap above its saved lines and the gap between, two GETs each, then
// has sent its GETs at 10:00:05. The page shows the lines from 10:00:05 on, excludes
// nothing and has a Prev, which shows the rest (G24).
func TestAPageReadOlderCutAtAnInstancesRequestLimitShowsTheLinesFromIt(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": tenSeconds, "prod/web-2/app": tenSeconds}, nil, 0)
	svc, f := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Gets: 4})
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(5)}, logstore.Fill{Lines: secondLines(7, 8, 9)})

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromLast, Until: timeAt(9 * time.Second)})
	require.NoError(t, err)

	assert.Equal(t, []int{5, 5, 6, 6, 7, 7, 8, 8, 9, 9}, secondsOf(page.Records))
	assert.Empty(t, page.Excluded)
	assert.Len(t, s.RequestsOf("prod/web-1/app"), 4)
	require.NotNil(t, page.Page.Prev)
	prev, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: page.Page.Prev})
	require.NoError(t, err)
	assert.Equal(t, []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4}, secondsOf(prev.Records))
	assert.Nil(t, prev.Page.Prev)
}

// Reading older from 10:01:00 over web-1, a line a second from 10:00:00 to 10:00:59, and
// web-2, from 10:00:52, with two GETs an instance: web-1 has sent its GETs inside its
// first window, 10:00:50 to 10:01:00. The page is cut at that window's edge, excludes
// nothing and has a Prev, and the pages from it read on, each line once (G24, G30).
func TestAPageCutInsideAnInstancesFirstWindowReadsOn(t *testing.T) {
	t.Parallel()
	last := minute[52:]
	s := secondsServer(map[string][]int{"prod/web-1/app": minute, "prod/web-2/app": last}, nil, 0)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Gets: 2})

	pages := pagesFrom(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, Until: timeAt(time.Minute), PageSize: 500})

	require.Greater(t, len(pages), 1)
	first := pages[0]
	assert.Equal(t, 50, secondsOf(first.Records)[0])
	assert.Len(t, first.Records, 10+8)
	assert.Empty(t, first.Excluded)
	var got []int
	for _, p := range slices.Backward(pages) {
		assert.Empty(t, p.Excluded)
		got = append(got, secondsOf(p.Records)...)
	}
	want := slices.Concat(minute, last)
	slices.Sort(want)
	assert.Equal(t, want, got)
}

// Reading older over web-1 and web-2, a line a second from 10:00:00 to 10:00:59, where
// web-1 writes over the loud limit at 10:00:30: the page is cut at that second's top,
// shows web-1 from 10:00:31 and web-2 from 10:00:30, and names web-1 too loud. Its
// Prev shows the lines below the second, and no line of it is ever shown (G23).
func TestAPageReadOlderSkipsALoudSecondAndReadsBelowIt(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": minute, "prod/web-2/app": minute}, map[string]int{"prod/web-1/app": 30}, 100)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})

	pages := pagesFrom(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, Until: timeAt(time.Minute), PageSize: 500})

	require.Len(t, pages, 2)
	first := pages[0]
	require.Len(t, first.Notices, 1)
	assert.Equal(t, refusal.CodeStreamSkipped, first.Notices[0].Code)
	assert.Equal(t, refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}, *first.Notices[0].Stream)
	assert.Contains(t, first.Notices[0].Message, "more than 1 MiB of log in the second at 2026-10-08T10:00:30Z")
	assert.Equal(t, 30, secondsOf(first.Records)[0])
	assert.Len(t, first.Records, 29+30)
	assert.Empty(t, first.Excluded)
	below := pages[1]
	assert.Empty(t, below.Notices)
	assert.Len(t, below.Records, 30+30)
	assert.Equal(t, 29, secondsOf(below.Records)[len(below.Records)-1])
	for _, p := range pages {
		for _, rec := range p.Records {
			assert.False(t, rec.Stream.PodName == "web-1" && rec.Timestamp.Truncate(time.Second).Equal(at(30*time.Second)), "web-1's loud second is shown")
		}
	}
}

// Pages older from 10:00:30.5 over web-1, which writes over the loud limit at 10:00:29,
// under two lines at 10:00:30.1 and 10:00:30.2: windows that reach past the second are
// stopped at it, and the one-second window above it gives the two lines. The first page
// shows them and names the second, and its Prev shows the line below it: each line is
// given once, and the second is named once (G18, G23).
func TestPagesOlderFromInsideTheSecondAboveALoudOneGiveItsLinesOnce(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": {10, 29}}, map[string]int{"prod/web-1/app": 29}, 100)
	for _, d := range []time.Duration{30100 * time.Millisecond, 30200 * time.Millisecond} {
		s.Add("prod/web-1/app", at(d).Format(logline.KubeletTimeFormat)+" quiet "+d.String())
	}
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})

	pages := pagesFrom(t, svc, FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromLast, Until: timeAt(30500 * time.Millisecond), PageSize: 500})

	var shown [][]string
	for _, p := range pages {
		var msgs []string
		for _, rec := range p.Records {
			msgs = append(msgs, rec.Message)
		}
		shown = append(shown, msgs)
	}
	require.Equal(t, [][]string{{"quiet 30.1s", "quiet 30.2s"}, {"10"}}, shown)
	assert.Equal(t, []Notice{servedLoudNotice("web-1", 29)}, noticesOf(pages))
	assert.Empty(t, pages[1].Notices)
}

// Over web-1, a line a second from 10:00:00 to 10:00:59 and over the loud limit at
// 10:00:30, three traversals of one file. Pages newer show the lines of the second
// read before the limit and name web-1 once. Pages older from the end then read none of
// the second and show none of what the file holds of it, below the stretch left unread,
// and name web-1 once. The Prev of the newer page that named web-1 starts inside the
// second: it shows the lines the file holds below it, and names nothing, since it
// leaves none out. Every line outside the second is on each of the first two (G18, G23).
func TestTraversalsOverALoudSecondAgreeOutsideItAndNameIt(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": minute}, map[string]int{"prod/web-1/app": 30}, 100)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})
	// outside is the seconds of pages' records outside the loud second, inside the
	// records in it, and named the index of each page with a notice.
	split := func(pages []FetchResponse) (outside []int, inside []logline.Record, named []int) {
		for i, p := range pages {
			if len(p.Notices) > 0 {
				named = append(named, i)
			}
			for _, rec := range p.Records {
				if rec.Timestamp.Truncate(time.Second).Equal(at(30 * time.Second)) {
					inside = append(inside, rec)
				} else {
					outside = append(outside, int(rec.Timestamp.Sub(at(0))/time.Second))
				}
			}
		}
		return outside, inside, named
	}
	rest := slices.DeleteFunc(slices.Clone(minute), func(n int) bool { return n == 30 })

	newer := pagesFrom(t, svc, FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 7})

	outside, inside, named := split(newer)
	assert.Equal(t, rest, outside)
	assert.NotEmpty(t, inside)
	assert.Less(t, len(inside), 101, "the second is read whole")
	require.Len(t, named, 1)

	older := pagesFrom(t, svc, FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromLast, Until: timeAt(time.Minute), PageSize: 7})

	slices.Reverse(older)
	outside, shown, namedOlder := split(older)
	assert.Equal(t, rest, outside)
	assert.Empty(t, shown)
	assert.Len(t, namedOlder, 1)

	back, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: newer[named[0]].Page.Prev, PageSize: 500})
	require.NoError(t, err)

	var before []logline.Record
	for _, p := range newer[:named[0]] {
		before = append(before, p.Records...)
	}
	assert.Equal(t, before, back.Records)
	assert.Empty(t, back.Notices)
}

// A view of web-1 alone, whose newest second, 10:00:59, is too loud, answers a page
// from the end with no line, the notice and a Prev, which shows the lines below the
// second (G23).
func TestAViewOfOneTooLoudInstanceAnswersAPageWithNoLine(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": append(slices.Clone(tenSeconds), 59)}, map[string]int{"prod/web-1/app": 59}, 100)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromLast, Until: timeAt(time.Minute)})
	require.NoError(t, err)

	assert.Empty(t, page.Records)
	require.Len(t, page.Notices, 1)
	assert.Equal(t, refusal.CodeStreamSkipped, page.Notices[0].Code)
	assert.Empty(t, page.Excluded)
	require.NotNil(t, page.Page.Prev)
	prev, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: page.Page.Prev})
	require.NoError(t, err)
	assert.Equal(t, tenSeconds, secondsOf(prev.Records))
	assert.Empty(t, prev.Notices)
}

// limitedCase pages c through the service over its world under quota, and answers what
// broke the rules of stable history (checkStableTraversal) and the bytes each page read
// of the kubelet's bodies.
func limitedCase(t *testing.T, c stableCase, quota kubelet.Quota) (problems, []int64) {
	t.Helper()
	p := newServicePager(t, c.w, c.now)
	p.svc.set.quota = quota
	var read []int64
	last := int64(0)
	after := func(answer) {
		n := p.read.Load()
		read = append(read, n-last)
		last = n
	}
	return checkStableTraversal(t.Context(), &hookedPager{pager: p, after: after}, c), read
}

// manyContainers is a world of n pods, web-1 to web-n, each one's app writing lines(p),
// p counted from 0.
func manyContainers(n int, lines func(p int) []worldLine) world {
	var w world
	for p := range n {
		w.instances = append(w.instances, webInstance(fmt.Sprintf("web-%d", p+1), 0, lines(p)...))
	}
	return w
}

// A grep that matches nothing over 100 containers, 500 lines each, pages from the end
// under the default limits scaled down to a tenth of each log: each page reads no more
// than the query's bytes and a reserve for each container, one probe for its first
// line and one second of log at the loud limit, and the pages go on, with no line,
// until every container reaches its first line (G24).
func TestAGrepWithNoMatchOverManyContainersReadsWithinItsLimits(t *testing.T) {
	t.Parallel()
	w := manyContainers(100, func(p int) []worldLine {
		lines := make([]worldLine, 500)
		for i := range lines {
			lines[i] = served(time.Duration(p)*time.Second+time.Duration(i)*time.Second/10, fmt.Sprintf("line %d", i))
		}
		return lines
	})
	req := FetchRequest{PageFrom: PageFromLast, Until: timeAt(3 * time.Minute), Grep: "^nothing$"}
	quota := kubelet.Quota{Second: 16 << 10, Stream: 256 << 10, Gets: 16, Query: 1 << 20, Window: 64 << 10, MinWindow: 1 << 10, Part: 256}

	found, read := limitedCase(t, stableCase{w: w, req: req, now: at(time.Hour), then: []FetchRequest{{}}}, quota)

	assert.Empty(t, found)
	assert.Greater(t, len(read), 1, "the query's bytes cut the first page")
	bound := quota.Query + int64(len(w.instances))*(quota.Second+100)
	for i, n := range read {
		assert.LessOrEqual(t, n, bound, "page %d", i)
	}
}

// A burst of fifty lines in each of 100 containers over five seconds, the window ending
// as it does, pages back under small limits with lines on every page, every line once
// in G11's order (G18, G24).
func TestABurstInManyContainersPagesBackWithLinesOnEveryPage(t *testing.T) {
	t.Parallel()
	w := manyContainers(100, func(int) []worldLine {
		lines := make([]worldLine, 50)
		for i := range lines {
			lines[i] = served(10*time.Second+time.Duration(i)*time.Second/10, fmt.Sprintf("burst %d", i))
		}
		return lines
	})
	req := FetchRequest{PageFrom: PageFromLast, Until: timeAt(15 * time.Second), PageSize: 500}
	quota := quotaOf(kubelet.Quota{Second: 512, Stream: 4 << 10, Gets: 3, Query: 64 << 10, Window: 4 << 10, MinWindow: 64, Part: 64})
	var empty []int
	p := newServicePager(t, w, at(time.Hour))
	p.svc.set.quota = quota
	after := func(a answer) {
		if len(a.Records) == 0 {
			empty = append(empty, a.page)
		}
	}

	found := checkStableTraversal(t.Context(), &hookedPager{pager: p, after: after}, stableCase{w: w, req: req, now: at(time.Hour), then: []FetchRequest{{PageSize: 500}}})

	assert.Empty(t, found)
	assert.Empty(t, empty, "pages with no line")
}

// Pages newer over web-1, whose line at 10:00:01 is 12 KiB, larger than the query's
// bytes, and web-2, under a query's bytes the first GET spends: the line is read on a
// page of its own, which reads it once and beside it no more than the query's bytes
// and what the bodies' buffers hold, and every page moves (G19, G24).
func TestALineLargerThanTheReserveIsReadAndThePagesMove(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 12<<10)
	w := world{instances: []instance{
		webInstance("web-1", 0, served(0, "a"), served(time.Second, big), served(2*time.Second, "b"), served(3*time.Second, "c")),
		webInstance("web-2", 0, served(0, "a"), served(2*time.Second, "b")),
	}}
	req := FetchRequest{PageFrom: PageFromFirst, Until: timeAt(time.Minute)}
	quota := quotaOf(kubelet.Quota{Query: 4 << 10})

	found, read := limitedCase(t, stableCase{w: w, req: req, now: at(time.Hour), then: []FetchRequest{{}}}, quota)

	assert.Empty(t, found)
	assert.Greater(t, len(read), 1)
	for i, n := range read {
		assert.LessOrEqual(t, n, quota.Query+int64(len(big))+16<<10, "page %d", i)
	}
}

// A view of web-1, a line a second from 10:00:00 to 10:00:09, whose query's bytes are
// spent before its first GET: the GET sends 10:00:00, the line it may read past them,
// and its body breaks. The try after reads one more line past the one it joins, and the
// page shows both, excludes nothing and has a Next: a try that fails after spending
// the reserve leaves no instance unread (G24, G26).
func TestATryThatFailsAfterItsReserveExcludesNothing(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": tenSeconds}, nil, 0)
	s.BreakNext(1)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Query: 1})
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst, Since: timeAt(0), Until: timeAt(time.Minute)})
	require.NoError(t, err)

	assert.Equal(t, []int{0, 1}, secondsOf(page.Records))
	assert.Empty(t, page.Excluded)
	assert.Empty(t, page.Notices)
	assert.NotNil(t, page.Page.Next)
	assert.Len(t, s.RequestsOf("prod/web-1/app"), 2)
}

// A view of web-1, a line a second from 10:00:00 to 10:00:09, read newer from its line
// at 10:00:00 with one GET an instance, which breaks before its first line. The try
// after reads, though web-1 has sent its GET: the page shows the lines from 10:00:01
// on and excludes nothing. Cut where it stood, the page would not move (G19, G24, G26).
func TestATryPastAnInstancesRequestLimitStillReads(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": tenSeconds}, nil, 0)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
	// The query's bytes cut the first page at its first line, so the file holds no
	// line past the one the next page reads on from.
	svc.set.quota = quotaOf(kubelet.Quota{Query: 1})
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst, Since: timeAt(0), Until: timeAt(time.Minute)})
	require.NoError(t, err)
	require.Equal(t, []int{0}, secondsOf(first.Records))
	require.NotNil(t, first.Page.Next)
	svc.set.quota = quotaOf(kubelet.Quota{Gets: 1})
	s.BreakNext(0)

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)

	assert.Equal(t, tenSeconds[1:], secondsOf(page.Records))
	assert.Empty(t, page.Excluded)
	assert.Empty(t, page.Notices)
	assert.Nil(t, page.Page.Next)
	assert.Len(t, s.RequestsOf("prod/web-1/app"), 3)
}

// Pages older over web-1 and web-2, a line a second from 10:00:00 to 10:00:59, where
// web-1 writes over the loud limit at 10:00:20 and web-2 at 10:00:40: each page is cut
// at the nearer loud second and names its instance, once. The pages move past each,
// show every other line once, and no line of either second (G19, G23).
func TestPagesOverInstancesEachTooLoudMovePastEverySecond(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": minute, "prod/web-2/app": minute}, map[string]int{"prod/web-1/app": 20, "prod/web-2/app": 40}, 100)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})

	pages := pagesFrom(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, Until: timeAt(time.Minute), PageSize: 500})

	require.Len(t, pages, 3)
	var named []string
	shown := map[string][]int{}
	for _, p := range slices.Backward(pages) {
		for _, n := range p.Notices {
			named = append(named, n.Stream.PodName)
		}
		for _, rec := range p.Records {
			shown[rec.Stream.PodName] = append(shown[rec.Stream.PodName], int(rec.Timestamp.Sub(at(0))/time.Second))
		}
	}
	assert.Equal(t, []string{"web-1", "web-2"}, named, "oldest page first")
	without := func(skip int) []int {
		return slices.DeleteFunc(slices.Clone(minute), func(n int) bool { return n == skip })
	}
	assert.Equal(t, without(20), shown["web-1"])
	assert.Equal(t, without(40), shown["web-2"])
}

// Pages newer over web-1, whose lines of a kilobyte spend the query's bytes on every
// page, and web-2, whose short lines spend almost none: web-1 cuts every page, and
// every page moves, web-2 too, to the last line, each line once in G11's order (G11,
// G19, G24).
func TestAnInstanceThatCutsEveryPageStarvesNoOther(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 1<<10)
	var web1, web2 []worldLine
	for n := range 20 {
		web1 = append(web1, served(time.Duration(n)*time.Second, fmt.Sprintf("%d %s", n, long)))
		web2 = append(web2, served(time.Duration(n)*time.Second+time.Second/2, fmt.Sprint(n)))
	}
	w := world{instances: []instance{webInstance("web-1", 0, web1...), webInstance("web-2", 0, web2...)}}
	req := FetchRequest{PageFrom: PageFromFirst, Until: timeAt(time.Minute)}
	quota := quotaOf(kubelet.Quota{Query: 8 << 10})

	found, read := limitedCase(t, stableCase{w: w, req: req, now: at(time.Hour), then: []FetchRequest{{}}}, quota)

	assert.Empty(t, found)
	assert.Greater(t, len(read), 2, "web-1 cuts the pages")
}

// Pages newer over web-1, twenty lines of a kilobyte at 10:00:05, and web-2, three
// lines at 10:00:05, under a query's bytes that cut web-1 inside that timestamp: the
// pages give every line once, web-1's at 10:00:05 before web-2's, as G11 orders lines
// of one timestamp (G11, G18, G24).
func TestACutInsideATimestampSkipsNoLineOfIt(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 1<<10)
	var web1 []worldLine
	for n := range 20 {
		web1 = append(web1, served(5*time.Second, fmt.Sprintf("%d %s", n, long)))
	}
	w := world{instances: []instance{
		webInstance("web-1", 0, append(web1, served(9*time.Second, "last"))...),
		webInstance("web-2", 0, served(5*time.Second, "a"), served(5*time.Second, "b"), served(5*time.Second, "c"), served(9*time.Second, "last")),
	}}
	req := FetchRequest{PageFrom: PageFromFirst, Until: timeAt(time.Minute)}
	quota := quotaOf(kubelet.Quota{Query: 8 << 10})

	found, read := limitedCase(t, stableCase{w: w, req: req, now: at(time.Hour), then: []FetchRequest{{}}}, quota)

	assert.Empty(t, found)
	assert.Greater(t, len(read), 1, "the query's bytes cut web-1 inside 10:00:05")
}

// Reading newer over web-1, a line a second from 10:00:00 to 10:00:59, which writes
// over the loud limit at 10:00:30: the page keeps the lines of that second read before
// the limit, is cut past the second and names web-1 too loud. Its Next reads on from
// 10:00:31 and never reads the second again (G23).
func TestAPageReadNewerSkipsTheRestOfALoudSecond(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": minute}, map[string]int{"prod/web-1/app": 30}, 100)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})

	pages := pagesFrom(t, svc, FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst, Since: timeAt(0), Until: timeAt(time.Minute), PageSize: 500})

	require.Len(t, pages, 2)
	first, next := pages[0], pages[1]
	require.Len(t, first.Notices, 1)
	assert.Equal(t, refusal.CodeStreamSkipped, first.Notices[0].Code)
	seconds := secondsOf(first.Records)
	assert.Equal(t, minute[:31], slices.Compact(seconds))
	assert.Less(t, len(seconds), 31+100, "the second is cut")
	assert.Empty(t, next.Notices)
	assert.Equal(t, minute[31:], secondsOf(next.Records))
	for _, q := range s.RequestsOf("prod/web-1/app")[1:] {
		assert.Equal(t, "2026-10-08T10:00:31Z", q.Get("sinceTime"))
	}
}

// Once pages newer over web-1 have saved the lines of its loud second, 10:00:30, that
// they read before the limit, pages older show no line of that second: they name web-1
// too loud and read on below it (G23).
func TestAPageReadOlderShowsNoSavedLineOfALoudSecond(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": minute}, map[string]int{"prod/web-1/app": 30}, 100)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})
	loud := func(pages []FetchResponse) []string {
		var out []string
		for _, p := range pages {
			for _, rec := range p.Records {
				if rec.Timestamp.Truncate(time.Second).Equal(at(30 * time.Second)) {
					out = append(out, rec.Message)
				}
			}
		}
		return out
	}
	saved := loud(pagesFrom(t, svc, FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst, Since: timeAt(0), Until: timeAt(time.Minute), PageSize: 500}))
	require.NotEmpty(t, saved)

	pages := pagesFrom(t, svc, FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromLast, Until: timeAt(time.Minute), PageSize: 500})

	require.Len(t, pages, 2)
	assert.Empty(t, loud(pages))
	require.Len(t, pages[0].Notices, 1)
	assert.Equal(t, refusal.CodeStreamSkipped, pages[0].Notices[0].Code)
	assert.Len(t, pages[1].Records, 30)
}

// Reading older to 10:00:31, included, over web-1, a line at 10:00:29, 10:00:30 and
// 10:00:31, where 10:00:30 is over the loud limit: the page shows 10:00:31, a second of
// its own above the loud one, and names web-1. Its Prev shows 10:00:29 (G18, G23).
func TestAPageReadOlderShowsTheLineAtItsBoundAboveALoudSecond(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": {29, 30, 31}}, map[string]int{"prod/web-1/app": 30}, 100)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})

	pages := pagesFrom(t, svc, FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromLast, Until: timeAt(31 * time.Second), PageSize: 500})

	var shown []int
	notices := 0
	for _, p := range slices.Backward(pages) {
		shown = append(shown, secondsOf(p.Records)...)
		notices += len(p.Notices)
	}
	assert.Equal(t, []int{29, 31}, shown)
	assert.Equal(t, 1, notices)
}

// beforePage is a first page going newer from Since 10:00:04 over web-1 and web-2 with
// 2 lines of Before, whose reads went as ranged and pads, joined.
func beforePage(ranged, pads []readerResult) *pageQuery {
	since := timeAt(4 * time.Second)
	pq := &pageQuery{
		req: FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap},
		cursor: pageCursor{
			dir:    logline.Newer,
			window: resolvedWindow{Window: Window{Since: since, Until: timeAt(time.Minute), Before: Padding{Lines: 2}}, resolvedAt: closed},
			start:  logline.Bound{At: logline.MomentAt(*since), Inclusive: true},
		},
		readerResults: ranged,
		padResults:    pads,
	}
	pq.joinPadding()
	return pq
}

// beforeEdge is the edge of a Before whose farthest line is st's at second s past
// 10:00, and with no st the edge of one that holds no line.
func beforeEdge(st *stream, s int) *paddingEdge {
	if st == nil {
		return &paddingEdge{}
	}
	return &paddingEdge{line: new(st.instanceCursor().At(passedAt(s).Pos))}
}

// beforeRange is the reads of beforePage's range: web-1's 10:00:05 and web-2's
// 10:00:12.
func beforeRange() []readerResult {
	return []readerResult{readerRead(webStream, stopEnd, 5), readerRead(web2Stream, stopEnd, 12)}
}

// A first page's counted padding behind comes before its range, the count's lines
// nearest Since across the instances. Its farthest line is the window's edge, where an
// instance the page shows no line of stands (G3).
func TestAFirstPagesPaddingBehindIsJoinedToItsRange(t *testing.T) {
	t.Parallel()
	pads := func() []readerResult {
		return []readerResult{readerRead(webStream, stopEnd, 0), readerRead(web2Stream, stopFull, 3, 2, 1)}
	}

	pq := beforePage(beforeRange(), pads())
	records, at, notices := pq.cut()
	assert.Equal(t, []int{2, 3, 5, 12}, secondsOf(records))
	assert.Nil(t, at)
	assert.Empty(t, notices)
	assert.Equal(t, beforeEdge(&web2Stream, 2), pq.cursor.padEdge)

	// A page of one line. web-1 has no line of the padding, so it reads on from Since.
	pq = beforePage(beforeRange(), pads())
	pq.req.PageSize = 1
	records, at, _ = pq.cut()
	assert.Equal(t, []int{2}, secondsOf(records))
	next, ok, _ := pq.cursor.cursorAhead(pq.readerResults, records, at, true, false, closed)
	require.True(t, ok)
	assert.NotContains(t, next.positions, keyOf(webStream))
	assert.Equal(t, positionAt(web2Stream, 2), next.positions[keyOf(web2Stream)])
	assert.Equal(t, beforeEdge(&web2Stream, 2), next.padEdge, "the cursor holds the edge")

	// web-1's 10:00:03 is the padding's, which the page leaves out: web-1 stands at the
	// padding's edge.
	pq = beforePage(beforeRange(), []readerResult{readerRead(webStream, stopEnd, 3), readerRead(web2Stream, stopFull, 2, 1)})
	pq.req.PageSize = 1
	records, at, _ = pq.cut()
	assert.Equal(t, []int{2}, secondsOf(records))
	next, ok, _ = pq.cursor.cursorAhead(pq.readerResults, records, at, true, false, closed)
	require.True(t, ok)
	assert.Equal(t, logstore.Pos{TS: passedAt(2).Pos.TS, Ord: math.MaxInt}, next.positions[keyOf(webStream)].Pos())
}

// A first page's padding behind cut short of its count ends at the cut: the page shows
// the padding's lines nearer than the cut beside its range, and says why the padding is
// short, padding-short for a limit or a restart and the instance's name for a loud
// second. The window starts at the padding's farthest line, or at Since where the cut
// leaves no line: the next cursor holds that edge, and counts none of the padding (G3,
// G20, G23, G24).
func TestAPaddingCutShortOfItsCountEndsAtTheCutAndSaysSo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		web2    readerResult
		seconds []int
		notice  Notice
		edge    *paddingEdge
	}{
		{"at a limit", cutPast(readerRead(web2Stream, stopCut, 3), 2), []int{3, 5, 12}, limitCut, beforeEdge(&web2Stream, 3)},
		{"at a restart", replacedAt(readerRead(web2Stream, stopReplaced, 3), 3), []int{3, 5, 12}, restartCut, beforeEdge(&web2Stream, 3)},
		{"at a loud second", tooLoudAt(readerRead(web2Stream, stopCut, 3), 2), []int{3, 5, 12}, tooLoudNotice(web2Stream, 2), beforeEdge(&web2Stream, 3)},
		{"before its first line", tooLoudAt(readerRead(web2Stream, stopCut), 3), []int{5, 12}, tooLoudNotice(web2Stream, 3), beforeEdge(nil, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pads := func() []readerResult { return []readerResult{readerRead(webStream, stopEnd, 0), tc.web2} }

			pq := beforePage(beforeRange(), pads())
			records, at, notices := pq.cut()
			assert.Equal(t, tc.seconds, secondsOf(records))
			assert.Nil(t, at)
			assert.Equal(t, []Notice{tc.notice}, notices)
			assert.Equal(t, tc.edge, pq.cursor.padEdge)
			assert.Equal(t, []Notice{tc.notice}, pq.padNotices)

			// A page of one line shows the padding's one line, or with none the range's
			// first: web-2 has left the padding, and reads on from Since.
			pq = beforePage(beforeRange(), pads())
			pq.req.PageSize = 1
			records, at, _ = pq.cut()
			require.Len(t, records, 1)
			next, ok, _ := pq.cursor.cursorAhead(pq.readerResults, records, at, true, false, closed)
			require.True(t, ok)
			assert.Equal(t, pq.cursor.start, next.start)
			assert.NotContains(t, next.positions, keyOf(web2Stream))
			assert.Equal(t, tc.edge, next.padEdge)
			back := next.cursorBack(pq.readerResults)
			assert.Equal(t, tc.edge, back.padEdge)
			for _, c := range []pageCursor{next, back} {
				got, err := decodeCursor(c.encode())
				require.NoError(t, err)
				assert.Equal(t, tc.edge, got.padEdge)
			}
		})
	}
}

// Two padding reads that stop short, web-1's failing at 10:00:02 and web-2's cut at a
// limit past it: the padding ends at web-1's failure, the nearer to Since, and the page
// names it alone (G3).
func TestAPaddingTwoReadsStopShortOfEndsAtTheNearestAndNamesItAlone(t *testing.T) {
	t.Parallel()
	pads := []readerResult{failedAt(readerRead(webStream, stopFailed, 3), 2), cutPast(readerRead(web2Stream, stopCut, 1), 0)}
	pq := beforePage(beforeRange(), pads)

	records, _, notices := pq.cut()
	assert.Equal(t, []int{3, 5, 12}, secondsOf(records))
	require.Len(t, notices, 1)
	assert.Equal(t, refusal.CodePaddingShort, notices[0].Code)
	assert.Equal(t, refusal.CodeReadFailed, notices[0].Reason)
	assert.Equal(t, webStream.lineKey(), *notices[0].Stream)
}

// limitCut is the notice of a counted padding a page's read limits cut short.
var limitCut = paddingCut(readerResult{})

// restartCut is the notice of a counted padding web-2's restart cut short.
var restartCut = Notice{Code: refusal.CodePaddingShort, Message: "the padding ends where this container restarted", Stream: new(web2Stream.lineKey())}

// replacedAt is rr stopped Replaced at second s.
func replacedAt(rr readerResult, s int) readerResult {
	rr.stop = stop{kind: stopReplaced, edge: new(passedAt(s).Pos)}
	return rr
}

// A counted After behind a first page that comes up short with no cut owes the rest,
// and has no edge yet. A padding read that fails with no line of its instance found
// either way cuts nothing: it hands its stop to the range's read, so the page excludes
// the instance (G3, G26).
func TestAFirstPagesShortPaddingBehindEndsWhereItsReadsDo(t *testing.T) {
	t.Parallel()
	after := &pageQuery{
		req:           FetchRequest{PageSize: 10, MaxMessageBytes: MaxMessageBytesCap, MaxPageBytes: MaxPageBytesCap},
		cursor:        pageCursor{dir: logline.Older, window: resolvedWindow{Window: Window{Until: timeAt(4 * time.Second), After: Padding{Lines: 2}}, resolvedAt: closed}},
		readerResults: []readerResult{readerRead(webStream, stopEnd, 0), readerRead(web2Stream, stopEnd, 3)},
		padResults:    []readerResult{readerRead(webStream, stopEnd), readerRead(web2Stream, stopEnd, 12)},
	}
	after.joinPadding()
	records, _, notices := after.cut()
	assert.Equal(t, []int{12, 3, 0}, secondsOf(records), "newest first, as a page read older merges")
	assert.Empty(t, notices)
	assert.Nil(t, after.cursor.padEdge)
	assert.Equal(t, 1, after.cursor.owedIn(logline.Newer))

	pq := beforePage(
		[]readerResult{{st: webStream, stop: stop{kind: stopEnd}}, readerRead(web2Stream, stopEnd, 12)},
		[]readerResult{readerRead(webStream, stopFailed), readerRead(web2Stream, stopFull, 3, 2, 1)},
	)
	records, _, notices = pq.cut()
	assert.Equal(t, []int{2, 3, 12}, secondsOf(records))
	assert.Empty(t, notices)
	assert.Equal(t, stopFailed, pq.readerResults[0].stop.kind)
}

// A padding read that fails, of an instance the page has a line of, ends the padding
// where it failed, or at Since where it proved nothing: the page may leave out a line
// of the instance and so not exclude it, and the next page reads away from the failure.
// The page says padding-short with the failure's reason, and names the container (G3,
// G26).
func TestAFailedPaddingReadEndsThePaddingWhereItFailed(t *testing.T) {
	t.Parallel()
	failed := Notice{
		Code: refusal.CodePaddingShort, Message: "the padding ends where this container's read failed: the node sent nothing",
		Stream: new(webStream.lineKey()), Reason: refusal.CodeReadFailed,
	}
	for _, tc := range []struct {
		name    string
		web1    readerResult
		seconds []int
		edge    *paddingEdge
	}{
		{"with no line found", failedAt(readerRead(webStream, stopFailed), 0), []int{5, 12}, beforeEdge(nil, 0)},
		{"past a line it found", failedAt(readerRead(webStream, stopFailed, 3), 2), []int{3, 5, 12}, beforeEdge(&webStream, 3)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.edge.line == nil {
				tc.web1.stop.edge = nil
			}
			pq := beforePage(beforeRange(), []readerResult{tc.web1, readerRead(web2Stream, stopFull, 1, 0)})

			records, at, notices := pq.cut()
			assert.Equal(t, tc.seconds, secondsOf(records))
			assert.Nil(t, at)
			assert.Equal(t, []Notice{failed}, notices)
			assert.Equal(t, tc.edge, pq.cursor.padEdge)
		})
	}
}

// A range read that excludes its instance leaves the padding's read unread: with a line
// of the instance on the page, the padding ends at Since, and the instance stops as its
// range's read did, edge and all (G3, G26).
func TestAFailedRangeReadWithALineEndsThePaddingAtSince(t *testing.T) {
	t.Parallel()
	ranged := []readerResult{failedAt(readerRead(webStream, stopFailed, 5), 6), readerRead(web2Stream, stopEnd, 12)}
	pq := beforePage(ranged, []readerResult{{st: webStream, stop: stop{kind: stopFailed, cause: ranged[0].stop.cause}}, readerRead(web2Stream, stopFull, 3, 2)})

	records, _, notices := pq.cut()
	assert.Equal(t, []int{5, 12}, secondsOf(records))
	require.Len(t, notices, 1)
	assert.Equal(t, refusal.CodeReadFailed, notices[0].Reason)
	assert.Equal(t, beforeEdge(nil, 0), pq.cursor.padEdge)
	assert.Equal(t, passedAt(6).Pos, *pq.readerResults[0].stop.edge)
}

// A padding read that found web-1's line at 10:00:03, then failed, keeps it: the
// padding is 10:00:03 and web-2's 10:00:02, not web-2's two lines, and the page
// excludes web-1 (G3, G26).
func TestAFailedPaddingReadKeepsTheLinesItFound(t *testing.T) {
	t.Parallel()
	pq := beforePage(
		[]readerResult{{st: webStream, stop: stop{kind: stopEnd}}, readerRead(web2Stream, stopEnd, 12)},
		[]readerResult{failedAt(readerRead(webStream, stopFailed, 3), 1), readerRead(web2Stream, stopFull, 2, 1)},
	)

	records, _, _ := pq.cut()
	assert.Equal(t, []int{2, 3, 12}, secondsOf(records))
	notices, err := pq.excludeStopped(records, []stream{webStream, web2Stream})
	require.NoError(t, err)
	require.Len(t, notices, 1)
	assert.Equal(t, refusal.CodeStreamExcluded, notices[0].Code)
	assert.Equal(t, webStream.lineKey(), *notices[0].Stream)
}

// A loud second past the last line of a counted padding skips none of it: the page
// names no instance (G3, G23).
func TestALoudSecondPastACountedPaddingsLastLineIsNotNamed(t *testing.T) {
	t.Parallel()
	pq := beforePage(beforeRange(), []readerResult{readerRead(webStream, stopFull, 3, 2), tooLoudAt(readerRead(web2Stream, stopCut), 1)})

	records, _, notices := pq.cut()
	assert.Equal(t, []int{2, 3, 5, 12}, secondsOf(records))
	assert.Empty(t, notices)
	assert.Equal(t, beforeEdge(&webStream, 2), pq.cursor.padEdge)
}

// paddedByThree is a first page of web-1, with lines at 10:00:01 to 10:00:03 and
// 10:00:10 to 10:00:19, from 10:00:10 with three lines before, under a walk budget of
// walk bytes. A line's message is its second.
func paddedByThree(t *testing.T, walk int64) FetchResponse {
	t.Helper()
	s := loudServer(map[string][]int{"prod/web-1/app": {1, 2, 3, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19}}, nil)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.walkBudget = walk
	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}, PageFrom: PageFromFirst})
	require.NoError(t, err)
	return resp
}

// A range's walk that spends its budget, here of two lines, leaves a first page's counted
// padding behind whole: the padding's walk has a budget of its own.
func TestACountedPaddingBehindIsNotCutByTheRangesWalk(t *testing.T) {
	t.Parallel()
	resp := paddedByThree(t, 2*(lineCost+2))

	assert.Equal(t, []int{1, 2, 3, 10, 11}, secondsOf(resp.Records))
	assert.Empty(t, resp.Notices)
	assert.NotNil(t, resp.Page.Next)
}

// A first page's counted padding behind whose walk spends its own budget, here of one
// lines, ends there: the page says padding-short with the reason read-limit (G3).
func TestACountedPaddingBehindIsCutByItsOwnWalkBudget(t *testing.T) {
	t.Parallel()
	resp := paddedByThree(t, lineCost+2)

	assert.Equal(t, []int{2, 3, 10}, secondsOf(resp.Records))
	assert.Equal(t, []Notice{limitCut}, resp.Notices)
}

// loudServer is a log server where each of logs writes a line at each of its seconds
// past 10:00, saying the second, and a hundred more lines in each of its loud seconds.
func loudServer(logs map[string][]int, loud map[string][]int) *logstest.Server {
	s := newLogServer()
	for key, seconds := range logs {
		for _, n := range seconds {
			s.Add(key, fmt.Sprintf("%s %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n))
			if slices.Contains(loud[key], n) {
				for i := range 100 {
					s.Add(key, fmt.Sprintf("%s burst %d", at(time.Duration(n)*time.Second+time.Duration(i+1)*time.Millisecond).Format(logline.KubeletTimeFormat), i))
				}
			}
		}
	}
	return s
}

// traverse is the pages from first on, the way it reads, then from the last of them
// back the way they came, each way to the window's end. It runs between after each
// page, and checks that every cursor a page hands on decodes and that no direction
// shows a line twice.
func traverse(t *testing.T, svc *Service, first FetchRequest, between func()) (ahead, back []FetchResponse) {
	t.Helper()
	onward, backward := func(p Page) *string { return p.Next }, func(p Page) *string { return p.Prev }
	if first.PageFrom == PageFromLast {
		onward, backward = backward, onward
	}
	fetch := func(req FetchRequest) FetchResponse {
		resp, err := svc.Fetch(t.Context(), "7", req)
		require.NoError(t, err)
		for _, c := range []*string{resp.Page.Prev, resp.Page.Next} {
			if c != nil {
				_, err := decodeCursor(*c)
				require.NoError(t, err, "a page hands on a cursor it refuses")
			}
		}
		between()
		return resp
	}
	walk := func(from FetchResponse, way func(Page) *string) []FetchResponse {
		var pages []FetchResponse
		seen := map[string]bool{}
		for c := way(from.Page); c != nil; c = way(pages[len(pages)-1].Page) {
			require.Less(t, len(pages), 100, "the pages do not end")
			pages = append(pages, fetch(FetchRequest{Cursor: c, PageSize: first.PageSize}))
			for _, rec := range pages[len(pages)-1].Records {
				id := fmt.Sprint(rec.Stream, rec.Timestamp.UnixNano(), rec.Message)
				require.False(t, seen[id], "a line shown twice: %s", id)
				seen[id] = true
			}
		}
		return pages
	}
	firstPage := fetch(first)
	ahead = append([]FetchResponse{firstPage}, walk(firstPage, onward)...)
	shown := map[string]bool{}
	for _, p := range ahead {
		for _, rec := range p.Records {
			id := fmt.Sprint(rec.Stream, rec.Timestamp.UnixNano(), rec.Message)
			require.False(t, shown[id], "a line shown twice: %s", id)
			shown[id] = true
		}
	}
	return ahead, walk(ahead[len(ahead)-1], backward)
}

// servedLoudNotice is the stream-skipped notice a page sends for the app container of
// pod cut by the loud second at second s.
func servedLoudNotice(pod string, s int) Notice {
	return Notice{Code: refusal.CodeStreamSkipped, Message: loudAt(s).Error(), Stream: &refusal.Stream{Namespace: "prod", PodName: pod, ContainerName: "app"}, Reason: refusal.CodeTooLoud}
}

// noticesOf is the notices of pages, in order.
func noticesOf(pages []FetchResponse) []Notice {
	var out []Notice
	for _, p := range pages {
		out = append(out, p.Notices...)
	}
	return out
}

// Three lines before 10:00:10, over web-1, with lines at 10:00:05 to 10:00:09 and
// 10:00:12, and web-2, with a line at 10:00:11. A loud second at 10:00:08, or one at
// 10:00:06 too, cuts the padding after 10:00:09. The traversal ends at the cut: it
// shows 10:00:09 once, names web-1 once and never reads the second again, whatever the
// page size and though the file is cleared between pages. The way back from the last
// page ends at 10:00:09, the one padding line it owes (G3, G18, G19, G23).
func TestACountedPaddingCutAtALoudSecondEndsTheTraversalThere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		loud     []int
		pageSize int
		clear    bool
		back     []int
	}{
		{"one loud second", []int{8}, 0, false, nil},
		{"two loud seconds", []int{6, 8}, 0, false, nil},
		{"a page of one line", []int{8}, 1, false, []int{11, 9}},
		{"two loud seconds, a page of one line", []int{6, 8}, 1, false, []int{11, 9}},
		{"a page of one line over a file cleared between pages", []int{8}, 1, true, []int{11, 9}},
		{"a file cleared between pages", []int{8}, 20, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := loudServer(map[string][]int{"prod/web-1/app": {5, 6, 7, 8, 9, 12}, "prod/web-2/app": {11}}, map[string][]int{"prod/web-1/app": tc.loud})
			svc, f := serviceOver(t, sharedMirror(t), s)
			svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})
			between := func() {
				if tc.clear {
					require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))
				}
			}

			ahead, back := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, PageSize: tc.pageSize, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}}, between)

			var shown []int
			for _, p := range ahead {
				shown = append(shown, secondsOf(p.Records)...)
			}
			assert.Equal(t, []int{9, 11, 12}, shown)
			assert.Equal(t, []Notice{servedLoudNotice("web-1", 8)}, noticesOf(ahead))
			var shownBack []int
			for _, p := range back {
				shownBack = append(shownBack, secondsOf(p.Records)...)
			}
			assert.Equal(t, tc.back, shownBack)
			assert.Empty(t, noticesOf(back))
		})
	}
}

// One line after 10:00:04, over web-1, with lines at 10:00:01 and 10:00:05 to 10:00:09,
// under limits of a byte, the file cleared after every page. The padding's read is cut
// after its reserve's line: the first page from the end says padding-short, the pages
// go older to 10:00:01 and end, and the way back ends at the padding's edge
// (G3, G18, G24).
func TestACountedAfterCutAtALimitEndsTheTraversalThere(t *testing.T) {
	t.Parallel()
	s := loudServer(map[string][]int{"prod/web-1/app": {1, 5, 6, 7, 8, 9}}, nil)
	svc, f := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Stream: 1, Query: 1})
	between := func() { require.NoError(t, svc.Clear(int64(f.active.Cache.ID))) }

	ahead, back := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, Since: timeAt(0), Until: timeAt(4 * time.Second), After: Padding{Lines: 3}}, between)

	var shown []int
	for _, p := range ahead {
		shown = append(shown, secondsOf(p.Records)...)
	}
	assert.Equal(t, []int{5, 1}, shown)
	assert.Equal(t, []Notice{limitCut}, noticesOf(ahead))
	var shownBack []int
	for _, p := range back {
		shownBack = append(shownBack, secondsOf(p.Records)...)
	}
	assert.Equal(t, []int{5}, shownBack)
}

// Three lines before 10:00:10, over web-1, whose line at 10:00:11 the first GET gives
// and every try after refuses, and web-2, with lines at 10:00:05 to 10:00:09 and
// 10:00:12. web-1's padding read failed with a line of web-1 on the page, so the
// padding ends at Since: the page shows 10:00:11 and 10:00:12, says padding-short with
// the failure's reason, and excludes web-1, every line of which it shows (G3, G26).
func TestAFailedPaddingReadEndsThePaddingAndExcludesItsInstance(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := loudServer(map[string][]int{web1: {11}, "prod/web-2/app": {5, 6, 8, 9, 12}}, nil)
	// The request is counted before the hook runs: web-1 is served once, then refused.
	s.OnRequest = func(int) {
		if len(s.RequestsOf(web1)) > 1 {
			s.SetRefusal(web1, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
		}
	}
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}

	ahead, back := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}}, func() {})

	require.Len(t, ahead, 1)
	assert.Equal(t, []int{11, 12}, secondsOf(ahead[0].Records))
	require.Len(t, ahead[0].Excluded, 1)
	assert.Equal(t, webStream.key, ahead[0].Excluded[0].Stream)
	require.Len(t, ahead[0].Notices, 2)
	assert.Equal(t, excludedNotice(ahead[0].Excluded[0]), ahead[0].Notices[0])
	assert.Equal(t, refusal.CodePaddingShort, ahead[0].Notices[1].Code)
	assert.Equal(t, refusal.CodeReadFailed, ahead[0].Notices[1].Reason)
	assert.Equal(t, ahead[0].Excluded[0].Stream, *ahead[0].Notices[1].Stream)
	assert.Empty(t, back)
}

// Three lines before 10:00:10, over web-1, with lines at 10:00:04 to 10:00:08 and from
// 10:00:11, and web-2, with lines at 10:00:01 to 10:00:03 and 10:00:12. web-1's read
// going newer is served and its read going older refused, on a page too small to show
// every line of web-1, so the page cannot exclude it. The padding ends at Since and the
// page says why: web-2's older lines do not stand in for web-1's. web-1 then works
// again, and no later page reads before Since (G3, G26).
func TestAFailedPaddingReadOnASmallPageEndsThePaddingAndSaysSo(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	for _, size := range []int{1, 3} {
		s := loudServer(map[string][]int{web1: {4, 5, 6, 7, 8, 11, 13, 14, 15}, "prod/web-2/app": {1, 2, 3, 12}}, nil)
		refusing := true
		s.OnRequest = func(int) {
			if refusing && len(s.RequestsOf(web1)) > 1 {
				s.SetRefusal(web1, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
			}
		}
		svc, _ := serviceOver(t, sharedMirror(t), s)
		svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}

		// web-1 works again once the first page has answered.
		heal := func() {
			refusing = false
			s.SetRefusal(web1, nil)
		}
		pages, _ := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, PageSize: size, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}}, heal)

		assert.Equal(t, []int{11, 12, 13, 14, 15}, secondsOf(recordsOf(pages)), "page size %d", size)
		require.Len(t, pages[0].Notices, 1, "page size %d", size)
		assert.Equal(t, refusal.CodePaddingShort, pages[0].Notices[0].Code)
		assert.Equal(t, refusal.CodeReadFailed, pages[0].Notices[0].Reason)
		assert.Empty(t, pages[0].Excluded)
		assert.Empty(t, noticesOf(pages[1:]))
	}
}

// Three lines before 10:00:10, a page of one line. After the first page a line stamped
// 10:00:09 is written to web-2: a node whose clock runs behind. It is late, beyond the
// count, so the forward pages do not show it. The way back does, every cursor the pages
// hand on decodes, and the way back ends at the padding's edge, 10:00:06 (G3, G12, G19).
func TestALineWrittenLateIntoACountedPaddingLeavesTheCursorsGood(t *testing.T) {
	t.Parallel()
	s := loudServer(map[string][]int{"prod/web-1/app": {5, 6, 7, 8, 12}, "prod/web-2/app": {4}}, nil)
	svc, _ := serviceOver(t, sharedMirror(t), s)
	late := func() {
		s.Add("prod/web-2/app", at(9*time.Second).Format(logline.KubeletTimeFormat)+" 9")
	}
	var once sync.Once

	ahead, back := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, PageSize: 1, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}}, func() { once.Do(late) })

	assert.Equal(t, []int{6, 7, 8, 12}, secondsOf(recordsOf(ahead)))
	assert.Equal(t, []int{9, 8, 7, 6}, secondsOf(recordsOf(back)))
}

// One line before 10:00:10, over web-1, with a line at 10:00:09, and web-2, with lines
// at 10:00:11 to 10:00:13. After the first page web-1 restarts, and its new instance
// writes a line stamped 10:00:09: a late line, beyond the count. The forward pages do
// not show it. The way back does: the first page did not read the instance, and G11
// orders its line nearer than the edge (G3, G12).
func TestALateLineAtTheEdgeOfAnInstanceTheFirstPageDidNotReadIsOnTheWayBackAlone(t *testing.T) {
	t.Parallel()
	s := loudServer(map[string][]int{"prod/web-1/app": {9}, "prod/web-2/app": {11, 12, 13}}, nil)
	svc, f := serviceOver(t, webMirror(t), s)
	var once sync.Once
	restart := func() {
		restartWeb1(t, f, s, at(9*time.Second).Format(logline.KubeletTimeFormat)+" 9")
	}

	ahead, back := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, PageSize: 1, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 1}}, func() { once.Do(restart) })

	assert.Equal(t, []int{9, 11, 12, 13}, secondsOf(recordsOf(ahead)))
	assert.Equal(t, webStream.gen.instance, recordsOf(ahead)[0].ContainerID)
	backRecords := recordsOf(back)
	require.Equal(t, []int{12, 11, 9, 9}, secondsOf(backRecords))
	assert.NotEqual(t, webStream.gen.instance, backRecords[2].ContainerID, "the new instance's late line")
	assert.Equal(t, webStream.gen.instance, backRecords[3].ContainerID, "the edge")
}

// Three lines before 10:00:10, over web-1, with lines at 10:00:00, 10:00:09 and
// 10:00:11, and web-2, with lines at 10:00:04 to 10:00:08 and 10:00:12, its second
// 10:00:07 loud. The padding is web-2's 10:00:08 and web-1's 10:00:09, cut at the loud
// second. web-1 then fails and is excluded. The way back from the last page ends at the
// padding's edge, 10:00:08: web-2 gives no line in web-1's place, so no page reads the
// loud second again, or past it (G3, G23, G29).
func TestTheWayBackOverACutPaddingEndsAtItsEdgeWhateverIsExcluded(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := loudServer(map[string][]int{web1: {0, 9, 11}, "prod/web-2/app": {4, 5, 6, 7, 8, 12}}, map[string][]int{"prod/web-2/app": {7}})
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Second: 1 << 10})
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
	page := 0
	between := func() {
		// From the second page on, web-1 is refused.
		if page++; page == 1 {
			require.NoError(t, svc.Clear(int64(sharedMirror(t).active.Cache.ID)))
			s.SetRefusal(web1, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
		}
	}

	ahead, back := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, PageSize: 3, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}}, between)

	assert.Equal(t, []int{8, 9, 11, 12}, secondsOf(recordsOf(ahead)))
	assert.Equal(t, []Notice{servedLoudNotice("web-2", 7)}, noticesOf(ahead[:1]))
	assert.Equal(t, []int{8}, secondsOf(recordsOf(back)))
	for _, n := range noticesOf(back) {
		assert.NotEqual(t, refusal.CodeTooLoud, n.Reason, "the loud second is named once")
	}
}

// Three lines before 10:00:10 over web-1, whose range holds six seconds of a hundred
// lines each under a grep that matches few, and limits the range's read spends whole.
// The padding's read has limits of its own, so the first page still shows the three
// lines, 10:00:07 to 10:00:09, and says nothing of them (G3, G24).
func TestTheRangesReadDoesNotSpendThePaddingsLimits(t *testing.T) {
	t.Parallel()
	loud := []int{11, 12, 13, 14, 15, 16}
	s := loudServer(map[string][]int{"prod/web-1/app": append([]int{5, 6, 7, 8, 9}, loud...)}, map[string][]int{"prod/web-1/app": loud})
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.quota = quotaOf(kubelet.Quota{Stream: 4 << 10, Query: 4 << 10, MinWindow: 1})

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{
		Sources: web1Scope.Sources, Grep: "burst 9[0-9]", PageFrom: PageFromFirst, PageSize: 4,
		Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3},
	})

	require.NoError(t, err)
	require.GreaterOrEqual(t, len(resp.Records), 3)
	assert.Equal(t, []int{7, 8, 9}, secondsOf(resp.Records[:3]))
	assert.Empty(t, resp.Notices)
	require.NotNil(t, resp.Page.Next, "the range's read was cut")
}

// One line before 10:00:10, a page of one line, over web-1 and web-2, each with a line
// at 10:00:09. The padding is web-2's, the later in a merge going older, and web-1's
// lies past it. web-2 then fails and is excluded. The way back still ends at the
// padding's edge: web-1's 10:00:09 is beyond the window, whatever is read (G3, G11).
func TestTheWayBackEndsAtAPaddingsEdgeWhoseInstanceIsExcluded(t *testing.T) {
	t.Parallel()
	const web2 = "prod/web-2/app"
	s := loudServer(map[string][]int{"prod/web-1/app": {9, 11}, web2: {9, 12}}, nil)
	svc, f := serviceOver(t, sharedMirror(t), s)
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
	page := 0
	between := func() {
		if page++; page == 1 {
			require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))
			s.SetRefusal(web2, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
		}
	}

	ahead, back := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromFirst, PageSize: 1, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 1}}, between)

	assert.Equal(t, []int{9, 11}, secondsOf(recordsOf(ahead)))
	assert.Empty(t, recordsOf(back))
}

// One line after 10:00:04, read from the end a line a page, over web-1 and web-2, each
// with a line at 10:00:05. The padding is web-1's, the earlier in a merge going newer.
// web-1 then fails and is excluded. The way back newer ends at the padding's edge:
// web-2's 10:00:05 is beyond the window (G3, G11).
func TestTheWayBackEndsAtACountedAftersEdgeWhoseInstanceIsExcluded(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := loudServer(map[string][]int{web1: {1, 5}, "prod/web-2/app": {2, 5}}, nil)
	svc, f := serviceOver(t, sharedMirror(t), s)
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
	page := 0
	between := func() {
		if page++; page == 1 {
			require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))
			s.SetRefusal(web1, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
		}
	}

	ahead, back := traverse(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, PageSize: 1, Since: timeAt(0), Until: timeAt(4 * time.Second), After: Padding{Lines: 1}}, between)

	assert.Equal(t, []int{5, 2}, secondsOf(recordsOf(ahead)))
	assert.Empty(t, recordsOf(back))
}

// recordsOf is the records of pages, in order.
func recordsOf(pages []FetchResponse) []logline.Record {
	var out []logline.Record
	for _, p := range pages {
		out = append(out, p.Records...)
	}
	return out
}

// A first page with a counted padding behind fails with its context, whichever of its
// two reads the context ends during.
func TestAFirstPageReadBothWaysFailsWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// ends is whether the context ends at a request.
		ends func(q url.Values) bool
	}{
		{"during the read going newer", func(url.Values) bool { return true }},
		{"during the read going older", func(q url.Values) bool { return !q.Has("sinceTime") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := webServer()
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.ends(r.URL.Query()) {
					cancel()
				}
				s.ServeHTTP(w, r)
			})
			svc, _ := serviceOver(t, sharedMirror(t), h)

			_, err := svc.Fetch(ctx, "7", FetchRequest{Scope: webScope, Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 2}, PageFrom: PageFromFirst})

			assert.ErrorIs(t, err, context.Canceled)
		})
	}
}

// A first page with Seen starts each instance it names from the caller's line, and
// every other from the window's edge, from either end. An entry for an instance the
// view does not read adds no line, and one outside the window positions nothing, so
// the pages go on. The first page hands on a cursor back the way it came only where an
// entry places an instance it reads. The pages from the end carry the entries on (G19,
// G33).
func TestSeenStartsEachInstanceFromTheCallersLine(t *testing.T) {
	t.Parallel()
	seen := func(pod string, s int) string {
		return logline.Encode(lineAt(logline.StreamKey{Namespace: "prod", PodName: pod, ContainerName: "app"}, time.Duration(s)*time.Second, 0))
	}
	for _, tc := range []struct {
		name string
		req  FetchRequest
		want [][]int
		back bool
	}{
		{"from the start", FetchRequest{Seen: []string{seen("web-1", 0)}}, [][]int{{3, 5, 12}}, true},
		{"from the end", FetchRequest{Seen: []string{seen("web-2", 12)}, PageFrom: PageFromLast}, [][]int{{0, 3, 5}}, true},
		{"from the end, page by page", FetchRequest{Seen: []string{seen("web-2", 12)}, PageFrom: PageFromLast, PageSize: 1}, [][]int{{5}, {3}, {0}}, true},
		{"naming a container the view does not hold", FetchRequest{Seen: []string{seen("web-3", 0)}}, [][]int{{0, 3, 5, 12}}, false},
		{"from the end, naming a container the view does not hold", FetchRequest{Seen: []string{seen("web-3", 0)}, PageFrom: PageFromLast}, [][]int{{0, 3, 5, 12}}, false},
		{"outside the window", FetchRequest{Seen: []string{seen("web-2", 12)}, Until: timeAt(4 * time.Second), PageSize: 1}, [][]int{{0}, {3}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.req.PageFrom = cmp.Or(tc.req.PageFrom, PageFromFirst)
			tc.req.Until = cmp.Or(tc.req.Until, timeAt(time.Minute))
			pages := webPages(t, tc.req)
			assert.Equal(t, tc.want, secondsOfPages(pages))
			back := pages[0].Page.Prev
			if tc.req.PageFrom == PageFromLast {
				back = pages[0].Page.Next
			}
			assert.Equal(t, tc.back, back != nil, "a cursor back the way the first page came")
			assert.Equal(t, tc.req.Seen, pages[0].Request.Seen)
			assert.Empty(t, pages[0].Notices)
		})
	}
}

// Beside a Next, Seen merges into the cursor's own positions, and the newer line of
// each instance stands (G33).
func TestSeenBesideANextKeepsTheNewerLine(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Until: timeAt(time.Minute), PageFrom: PageFromFirst, PageSize: 2})
	require.NoError(t, err)
	require.Equal(t, []int{0, 3}, secondsOf(first.Records))

	// web-1's 10:00:05 is newer than its place in the cursor, and web-2's 10:00:01
	// older: web-1 gives nothing more, and web-2 its 10:00:12 alone.
	seen := []string{logline.Encode(lineAt(webStream.key, 5*time.Second, 0)), logline.Encode(lineAt(web2Stream.key, time.Second, 0))}
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, Seen: seen})
	require.NoError(t, err)
	assert.Equal(t, []int{12}, secondsOf(next.Records))
}

// Beside a Next still inside a counted Before, Seen holds the padding's lines up to
// the edge the first page found: web-2's 10:00:03 is not shown again (G3, G33).
func TestSeenBesideANextInsideACountedBeforeKeepsTheNewerLine(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Since: timeAt(12 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}, PageFrom: PageFromFirst, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{0}, secondsOf(first.Records))

	seen := []string{logline.Encode(lineAt(web2Stream.key, 3*time.Second, 0))}
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, Seen: seen, PageSize: 1})
	require.NoError(t, err)
	assert.Equal(t, []int{5}, secondsOf(next.Records))
}

// At the moment of a counted Before's edge, Seen holds another instance's line the
// merge orders inside the padding. web-1's and web-2's 10:00:03 are the padding, web-1's
// first: beside the first page's Next, web-2's is not shown again (G11, G33).
func TestSeenAtACountedBeforesEdgeMomentIsHeldAsTheMergeOrdersIt(t *testing.T) {
	t.Parallel()
	server := newLogServer()
	for _, l := range []struct {
		stream string
		second int
	}{{"prod/web-1/app", 3}, {"prod/web-2/app", 3}, {"prod/web-1/app", 12}, {"prod/web-2/app", 15}} {
		server.Add(l.stream, fmt.Sprintf("%s %d", at(time.Duration(l.second)*time.Second).Format(logline.KubeletTimeFormat), l.second))
	}
	svc, _ := serviceOver(t, sharedMirror(t), server)
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Since: timeAt(10 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 2}, PageFrom: PageFromFirst, PageSize: 1})
	require.NoError(t, err)
	require.Len(t, first.Records, 1)
	require.Equal(t, webStream.key, first.Records[0].Stream)

	seen := []string{logline.Encode(lineAt(web2Stream.key, 3*time.Second, 0))}
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, Seen: seen, PageSize: 1})
	require.NoError(t, err)
	assert.Equal(t, []int{12}, secondsOf(next.Records))
	require.Len(t, next.Records, 1)
	assert.Equal(t, webStream.key, next.Records[0].Stream)
}

// Beside a Next with no position whose counted Before the pages have not reached, Seen
// starts the instance it names from the caller's line. The page reads from Since, and
// no padding behind it: its Prev reads the Before by its count (G3, G33).
func TestSeenBesideANextWithNoPositionKeepsTheCountedBefore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// lines are each stream's seconds past 10:00 beside web-1's.
		web2, web3 []int
		want, prev []int
	}{
		// web-3's 10:00:03 is the Before's line.
		{"another instance's padding", []int{6, 10}, []int{3}, []int{10}, []int{3, 6}},
		// web-2's 10:00:03 is the Before's line.
		{"the placed instance's padding", []int{3, 5, 6, 10}, []int{2}, []int{10}, []int{3, 5, 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newLogServer()
			server.Add("prod/web-1/app", stampedLines(1, 15, 20)...)
			server.Add("prod/web-2/app", stampedLines(tc.web2...)...)
			server.Add("prod/web-3/app", stampedLines(tc.web3...)...)
			web1 := pod("web-1", "uid-web-1", "node-a", webReplicaSet(), container{name: "app"})
			f := newMirror(t, append([]map[string]any{
				workload("apps/v1", "Deployment", "web", "dep-web", nil),
				workload("apps/v1", "ReplicaSet", "web-7d9f", "rs-web", controller("apps/v1", "Deployment", "web", "dep-web")),
				web1,
			}, webNodes()...)...)
			svc, _ := serviceOver(t, f, server)

			last, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 1}, PageFrom: PageFromLast, PageSize: 1})
			require.NoError(t, err)
			require.Equal(t, []int{20}, secondsOf(last.Records))
			require.NotNil(t, last.Page.Prev)

			// With web-1 gone, the page back has nothing to show and hands on a Next with
			// no position.
			f.store.Delete(t, web1)
			back, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: last.Page.Prev, PageSize: 1})
			require.NoError(t, err)
			require.Empty(t, back.Records)
			require.NotNil(t, back.Page.Next)

			f.store.Apply(t, pod("web-2", "uid-web-2", "node-b", webReplicaSet(), container{name: "app"}))
			f.store.Apply(t, pod("web-3", "uid-web-3", "node-a", webReplicaSet(), container{name: "app"}))
			seen := []string{logline.Encode(lineAt(web2Stream.key, 6*time.Second, 0))}
			next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: back.Page.Next, Seen: seen})
			require.NoError(t, err)
			assert.Equal(t, tc.want, secondsOf(next.Records))
			assert.Empty(t, next.Notices)
			require.NotNil(t, next.Page.Prev)

			prev, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: next.Page.Prev})
			require.NoError(t, err)
			assert.Equal(t, tc.prev, secondsOf(prev.Records))
		})
	}
}

// Beside a Next with no position whose counted Before the pages have not reached, a
// Seen entry inside that Before places nothing: the window holds no line there until a
// page reads it. The page reads from Since, and its Prev reads the Before by its count,
// the caller's line with it (G3, G33).
func TestSeenInsideACountedBeforeThePagesHaveNotReachedPlacesNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// web3 is web-3's seconds past 10:00; web-2's are 6 and 10.
		web3   []int
		before int
		// seen is each Seen entry's pod and second.
		seen       []string
		secs       []int
		want, prev []int
	}{
		{"the caller holds the Before's line", []int{3}, 1, []string{"web-3"}, []int{3}, []int{6, 10}, []int{3}},
		{"beside an entry in the range", []int{3}, 1, []string{"web-2", "web-3"}, []int{6, 3}, []int{10}, []int{3, 6}},
		{"a padding line past the caller's", []int{2, 3}, 2, []string{"web-3"}, []int{2}, []int{6, 10}, []int{2, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newLogServer()
			server.Add("prod/web-1/app", stampedLines(1, 15, 20)...)
			server.Add("prod/web-2/app", stampedLines(6, 10)...)
			server.Add("prod/web-3/app", stampedLines(tc.web3...)...)
			web1 := pod("web-1", "uid-web-1", "node-a", webReplicaSet(), container{name: "app"})
			f := newMirror(t, append([]map[string]any{
				workload("apps/v1", "Deployment", "web", "dep-web", nil),
				workload("apps/v1", "ReplicaSet", "web-7d9f", "rs-web", controller("apps/v1", "Deployment", "web", "dep-web")),
				web1,
			}, webNodes()...)...)
			svc, _ := serviceOver(t, f, server)

			last, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: tc.before}, PageFrom: PageFromLast, PageSize: 1})
			require.NoError(t, err)
			require.Equal(t, []int{20}, secondsOf(last.Records))
			f.store.Delete(t, web1)
			back, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: last.Page.Prev, PageSize: 1})
			require.NoError(t, err)
			require.Empty(t, back.Records)
			require.NotNil(t, back.Page.Next)

			f.store.Apply(t, pod("web-2", "uid-web-2", "node-b", webReplicaSet(), container{name: "app"}))
			f.store.Apply(t, pod("web-3", "uid-web-3", "node-a", webReplicaSet(), container{name: "app"}))
			seen := make([]string, len(tc.seen))
			for i, podName := range tc.seen {
				key := logline.StreamKey{Namespace: "prod", PodName: podName, ContainerName: "app"}
				seen[i] = logline.Encode(lineAt(key, time.Duration(tc.secs[i])*time.Second, 0))
			}
			next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: back.Page.Next, Seen: seen})
			require.NoError(t, err)
			assert.Equal(t, tc.want, secondsOf(next.Records))
			assert.Empty(t, next.Notices)
			require.NotNil(t, next.Page.Prev)
			prev, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: next.Page.Prev})
			require.NoError(t, err)
			assert.Equal(t, tc.prev, secondsOf(prev.Records))
		})
	}
}

// Beside a Next with no position whose counted Before the pages have not reached, Seen
// places B, which finished at 10:00:05 and whose log the node removed, and C past it.
// The page names B, since C's Seen line does not show the caller has B's lines. Its
// Prev reads the Before back into B, and names it once (G3, G22, G33).
func TestAPrevFromANextWithNoPositionReadsThePaddingIntoAPreviousInstance(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	server := newLogServer()
	server.Add("prod/web-2/app", stampedLines(15, 20)...)
	server.Add("prod/web-3/app", stampedLines(3)...)
	// With no restart, the server has no previous log, and answers a 400.
	server.Add(key, stampedLines(7, 8)...)
	web2 := pod("web-2", "uid-web-2", "node-b", webReplicaSet(), container{name: "app"})
	f := newMirror(t, append([]map[string]any{
		workload("apps/v1", "Deployment", "web", "dep-web", nil),
		workload("apps/v1", "ReplicaSet", "web-7d9f", "rs-web", controller("apps/v1", "Deployment", "web", "dep-web")),
		web2,
	}, webNodes()...)...)
	svc, _ := serviceOver(t, f, server)

	last, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 1}, PageFrom: PageFromLast, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{20}, secondsOf(last.Records))
	f.store.Delete(t, web2)
	back, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: last.Page.Prev, PageSize: 1})
	require.NoError(t, err)
	require.Empty(t, back.Records)
	require.NotNil(t, back.Page.Next)

	// web-1's previous instance finished at 10:00:05.
	f.store.Apply(t, restartedWeb1())
	f.store.Apply(t, pod("web-3", "uid-web-3", "node-a", webReplicaSet(), container{name: "app"}))
	app := logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	seenB := logline.Cursor{Namespace: app.Namespace, PodName: app.PodName, ContainerName: app.ContainerName, ContainerID: containerID("uid-web-1", "app", 0), Timestamp: at(4 * time.Second)}
	seenC := logline.Cursor{Namespace: app.Namespace, PodName: app.PodName, ContainerName: app.ContainerName, ContainerID: containerID("uid-web-1", "app", 1), Timestamp: at(7 * time.Second)}
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: back.Page.Next, Seen: []string{logline.Encode(seenB), logline.Encode(seenC)}})
	require.NoError(t, err)
	assert.Equal(t, []int{8}, secondsOf(next.Records))
	require.Len(t, next.Notices, 1)
	assert.True(t, namesWebPrevious(next.Notices), "%v", next.Notices)

	prev, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: next.Page.Prev})
	require.NoError(t, err)
	assert.Equal(t, []int{3, 7}, secondsOf(prev.Records))
	skipped := slices.DeleteFunc(slices.Clone(prev.Notices), func(n Notice) bool { return n.Code != refusal.CodeStreamSkipped })
	require.Len(t, skipped, 1)
	assert.Equal(t, &webPreviousStream, skipped[0].Stream)
	assert.Empty(t, prev.Excluded)
}

// Beside a Next whose instances read from the window's edge, an entry for an instance
// the view does not read puts no line behind the page: it has no Prev (G19, G33).
func TestSeenOfAnInstanceTheViewDoesNotReadBesideANextGivesNoPrev(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())
	last, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, Until: timeAt(time.Minute), PageFrom: PageFromLast, Seen: []string{logline.Encode(lineAt(webStream.key, 0, 0))}})
	require.NoError(t, err)
	require.Empty(t, last.Records)
	require.NotNil(t, last.Page.Next)

	seen := []string{logline.Encode(lineAt(web2Stream.key, 3*time.Second, 0))}
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: last.Page.Next, Seen: seen})
	require.NoError(t, err)
	assert.Equal(t, []int{0, 5}, secondsOf(next.Records))
	assert.Nil(t, next.Page.Prev)
}

// A continuation whose only positioned instance the caller excludes still hands on a
// Prev, though every other instance read from the window's edge. It leads to one page
// with no lines and no Prev, which ends the way back (G19, G29).
func TestAnExcludedInstancesPositionLeadsBackToOneEmptyPage(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), webServer())
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, Until: timeAt(time.Minute), PageFrom: PageFromFirst, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{0}, secondsOf(first.Records))

	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, Excluded: []string{exclusionOf(webStream).Encode()}})
	require.NoError(t, err)
	require.Equal(t, []int{3, 12}, secondsOf(next.Records))
	require.NotNil(t, next.Page.Prev)

	back, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: next.Page.Prev})
	require.NoError(t, err)
	assert.Empty(t, back.Records)
	assert.Nil(t, back.Page.Prev)
}

// A first page from the end is a live window's newest page though Seen gives it
// positions, so it sets Follow and no Next. The Follow reads web-2 on from the line the
// caller holds, and web-1 from the newest line the page read. The caller's newest line
// beside the Follow leaves out what it holds (G5, G33).
func TestAFirstPageFromTheEndWithSeenFollowsOnFromTheCallersLine(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, _ := serviceOver(t, sharedMirror(t), s)
	seen := []string{logline.Encode(lineAt(web2Stream.key, 3*time.Second, 0))}

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromLast, Seen: seen})
	require.NoError(t, err)
	assert.Equal(t, []int{0, 5}, secondsOf(first.Records))
	assert.Nil(t, first.Page.Next)
	assert.Nil(t, first.Page.Prev)

	writeWeb(s, "web-1", 13)
	assert.Equal(t, []int{12, 13}, secondsOf(poll(t, svc, first.Page.Follow).Records))

	newest := []string{logline.Encode(lineAt(web2Stream.key, 12*time.Second, 0))}
	held, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Follow, Seen: newest})
	require.NoError(t, err)
	assert.Equal(t, []int{13}, secondsOf(held.Records))
}

// Seen goes beside a Next or a Follow alone: beside a Prev or a cursor whose After is
// a count, it is conflicting-parameters, before anything is read (G33, G34).
func TestSeenBesideACursorItCannotGoWithIsRefused(t *testing.T) {
	t.Parallel()
	entry := logline.Encode(lineAt(webStream.key, 0, 0))
	base := pageCursor{scope: web1Scope, window: resolvedWindow{Window: Window{Since: timeAt(0), Until: timeAt(time.Minute)}, resolvedAt: at(time.Hour)}, dir: logline.Newer}
	base.start = base.window.start()
	prev := base
	prev.dir = logline.Older
	prev.start = prev.window.end()
	countedAfter := base
	countedAfter.window.After = Padding{Lines: 2}
	for name, c := range map[string]pageCursor{"a prev": prev, "a counted after": countedAfter} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newLogServer()
			svc, _ := serviceOver(t, sharedMirror(t), server)
			token := c.encode()
			_, err := decodeCursor(token)
			require.NoError(t, err, "a cursor a page writes")

			resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: &token, Seen: []string{entry}})
			r, ok := refusal.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, refusal.CodeConflictingParameters, r.Code)
			assert.Zero(t, resp)
			assert.Empty(t, server.Requests())
		})
	}
}

// previousFailure is the failure a kubelet ends a 200's body with when it cannot read
// web-1's previous log.
const previousFailure = "failed to open log file \"/var/log/pods/prod_web-1/app/1.log\": no such file or directory"

// webPreviousStream is web-1's app as a line of its previous instance names it.
var webPreviousStream = refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app", Previous: true}

// B's log is gone from the node, a 400 or a 200 whose body is the failure, and the
// file holds half of it: the page shows that half and C's lines, either way, with a
// stream-skipped notice that names web-1's previous log, and excludes nothing (G22).
func TestAPageServesWhatTheFileHoldsOfAPreviousLogTheClusterNoLongerServes(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, reason := range []string{"a 400", "a failure in a 200's body"} {
		for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
			t.Run(fmt.Sprintf("%s, %s", reason, from), func(t *testing.T) {
				t.Parallel()
				s := newLogServer()
				// With no restart, the server has no previous log, and answers a 400.
				if reason == "a 400" {
					s.Add(key, stampedLines(8, 9)...)
				} else {
					s.Restart(key, stampedLines(8, 9)...)
					s.SetRefusal(key+"/previous", &logstest.Denial{Code: http.StatusOK, Message: previousFailure, Late: true})
				}
				f := webMirror(t)
				f.store.Apply(t, web1At(2))
				svc, _ := serviceOver(t, f, s)
				b := rowOf("web-1", "app")
				b.ContainerID = containerID("uid-web-1", "app", 1)
				seed(t, svc, f, b, logstore.Fill{Lines: secondLines(3, 4), AtBeginning: true})

				resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: from, Until: timeAt(time.Minute)})
				require.NoError(t, err)

				assert.Equal(t, []int{3, 4, 8, 9}, secondsOf(resp.Records))
				assert.True(t, resp.Records[0].Stream.Previous)
				require.Len(t, resp.Notices, 1)
				assert.Equal(t, refusal.CodeStreamSkipped, resp.Notices[0].Code)
				assert.Equal(t, &webPreviousStream, resp.Notices[0].Stream)
				assert.Empty(t, resp.Excluded)
				assert.NotEmpty(t, s.RequestsOf(key+"/previous"))
			})
		}
	}
}

// A previous log the cluster no longer serves is named on the page that reaches where
// it broke off, and on no page before it (G22). Going newer, B's log breaks off after
// 10:00:05 in a 200's body: the page that shows 10:00:05 names it. Going older, the
// node removed B's log and the file holds 10:00:03 and 10:00:04: the page that shows
// 10:00:04 names it, and no page after it reads the log again.
func TestAPreviousLogTheClusterNoLongerServesIsNamedOnThePageThatReachesWhereItBrokeOff(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, tc := range []struct {
		name  string
		from  PageFrom
		size  int
		pages [][]int
		named []bool
	}{
		{"newer, on one page", PageFromFirst, 4, [][]int{{3, 4, 5, 8}}, []bool{true}},
		{"newer, past the page's cut", PageFromFirst, 2, [][]int{{3, 4}, {5, 8}}, []bool{false, true}},
		{"older, past the page's cut", PageFromLast, 2, [][]int{{8, 9}, {3, 4}}, []bool{false, true}},
		{"older, before the page's cut", PageFromLast, 3, [][]int{{4, 8, 9}, {3}}, []bool{true, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			f := webMirror(t)
			svc, _ := serviceOver(t, f, s)
			if tc.from == PageFromFirst {
				s.Add(key, stampedLines(3, 4, 5)...)
				s.Restart(key, stampedLines(8)...)
				s.SetRefusal(key+"/previous", &logstest.Denial{Code: http.StatusOK, Message: previousFailure, Late: true})
				f.store.Apply(t, web1At(1))
			} else {
				s.Add(key, stampedLines(8, 9)...)
				f.store.Apply(t, restartedWeb1())
				seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3, 4), AtBeginning: true})
			}

			req := FetchRequest{Scope: web1Scope, PageFrom: tc.from, Until: timeAt(time.Minute), PageSize: tc.size}
			for i, want := range tc.pages {
				resp, err := svc.Fetch(t.Context(), "7", req)
				require.NoError(t, err)
				assert.Equal(t, want, secondsOf(resp.Records), "page %d", i)
				assert.Equal(t, tc.named[i], namesWebPrevious(resp.Notices), "page %d: %v", i, resp.Notices)
				assert.Empty(t, resp.Excluded)
				more := resp.Page.Next
				if tc.from == PageFromLast {
					more = resp.Page.Prev
				}
				if i == len(tc.pages)-1 {
					assert.Nil(t, more)
					break
				}
				require.NotNil(t, more)
				req = FetchRequest{Cursor: more, PageSize: tc.size}
			}
		})
	}
}

// namesWebPrevious is whether notices name web-1's previous log as stream-skipped.
func namesWebPrevious(notices []Notice) bool {
	return slices.ContainsFunc(notices, func(n Notice) bool {
		return n.Code == refusal.CodeStreamSkipped && n.Stream != nil && *n.Stream == webPreviousStream
	})
}

// A first page from 10:00:06 with three lines before it reads its padding back into
// B, which finished at 10:00:05 and whose log the node removed. The padding holds the
// two lines the file has of B, and the page names B once, though its range is past B
// (G3, G22).
func TestAPaddingReadIntoAPreviousLogTheClusterNoLongerServesNamesIt(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(8, 9)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3, 4), AtBeginning: true})

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{
		Scope: web1Scope, PageFrom: PageFromFirst, Since: timeAt(6 * time.Second), Before: Padding{Lines: 3}, Until: timeAt(time.Minute),
	})
	require.NoError(t, err)

	assert.Equal(t, []int{3, 4, 8, 9}, secondsOf(resp.Records))
	skipped := slices.DeleteFunc(slices.Clone(resp.Notices), func(n Notice) bool { return n.Code != refusal.CodeStreamSkipped })
	require.Len(t, skipped, 1)
	assert.Equal(t, &webPreviousStream, skipped[0].Stream)
	assert.Empty(t, resp.Excluded)
}

// A page past B, which finished at 10:00:05, ignores a 503 on B's log: a page from a
// moment after it finished, one going older to such a moment, and one from such a
// moment beside a Seen line of C. B has nothing for the page, so it excludes nothing
// (G22).
func TestAPagePastAPreviousInstanceIgnoresItsFailure(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	seenC := logline.Encode(logline.Cursor{Namespace: "prod", PodName: "web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 1), Timestamp: at(7 * time.Second)})
	for _, tc := range []struct {
		name string
		req  FetchRequest
		want []int
	}{
		{"from after it finished", FetchRequest{PageFrom: PageFromFirst, Since: timeAt(6 * time.Second)}, []int{7, 8}},
		{"going older to after it finished", FetchRequest{PageFrom: PageFromLast, Since: timeAt(6 * time.Second)}, []int{7, 8}},
		{"from after it finished, with a later instance's seen line", FetchRequest{PageFrom: PageFromFirst, Since: timeAt(6 * time.Second), Seen: []string{seenC}}, []int{8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(1, 2)...)
			s.Restart(key, stampedLines(7, 8)...)
			s.SetRefusal(key+"/previous", &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
			f := webMirror(t)
			f.store.Apply(t, restartedWeb1())
			svc, _ := serviceOver(t, f, s)
			svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
			req := tc.req
			req.Scope, req.Until = web1Scope, timeAt(time.Minute)

			resp, err := svc.Fetch(t.Context(), "7", req)
			require.NoError(t, err)

			assert.Equal(t, tc.want, secondsOf(resp.Records))
			assert.Empty(t, resp.Notices)
			assert.Empty(t, resp.Excluded)
			assert.Nil(t, resp.Page.Next)
		})
	}
}

// A caller that holds C's 10:00:07 can lack lines of B, which finished at 10:00:05: a
// tail sends C's lines while B's are still to come. So a page with that Seen line names
// B where it cannot read B's log, a first page and one from a Follow beside the newest
// line held of each instance, as the viewer sends it (G22).
func TestAPageWithALaterInstancesSeenLineNamesAPreviousInstanceItCannotRead(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	seenB := logline.Encode(logline.Cursor{Namespace: "prod", PodName: "web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 0), Timestamp: at(2 * time.Second)})
	seenC := logline.Encode(logline.Cursor{Namespace: "prod", PodName: "web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 1), Timestamp: at(7 * time.Second)})
	for _, failure := range []struct {
		name     string
		denial   logstest.Denial
		code     refusal.Code
		excluded int
	}{
		{"a 503", logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"}, refusal.CodeStreamExcluded, 1},
		{"a log the cluster no longer serves", logstest.Denial{Code: http.StatusBadRequest, Message: previousFailure}, refusal.CodeStreamSkipped, 0},
	} {
		for _, fromFollow := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, from a follow %t", failure.name, fromFollow), func(t *testing.T) {
				t.Parallel()
				s := newLogServer()
				s.Add(key, stampedLines(1, 2)...)
				f := webMirror(t)
				svc, _ := serviceOver(t, f, s)
				svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
				req := FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Seen: []string{seenC}}
				if fromFollow {
					landing, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromLast})
					require.NoError(t, err)
					require.Equal(t, []int{1, 2}, secondsOf(landing.Records))
					req = FetchRequest{Cursor: landing.Page.Follow, Seen: []string{seenB, seenC}}
				}
				s.Add(key, stampedLines(3)...)
				s.Restart(key, stampedLines(7, 8)...)
				s.SetRefusal(key+"/previous", &failure.denial)
				f.store.Apply(t, restartedWeb1())

				resp, err := svc.Fetch(t.Context(), "7", req)
				require.NoError(t, err)

				assert.Equal(t, []int{8}, secondsOf(resp.Records))
				require.Len(t, resp.Notices, 1)
				assert.Equal(t, failure.code, resp.Notices[0].Code)
				assert.Equal(t, &webPreviousStream, resp.Notices[0].Stream)
				assert.Len(t, resp.Excluded, failure.excluded)
			})
		}
	}
}

// A first page with a Seen line of C stops short of where B's log broke off, and names
// nothing. Its Next, sent without Seen, still holds C's line, which no page passed: the
// page that reaches the place names B's log (G22).
func TestANextWithoutSeenNamesAPreviousLogTheFirstPagesSeenLineIsPast(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	seenC := logline.Encode(logline.Cursor{Namespace: "prod", PodName: "web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 1), Timestamp: at(7 * time.Second)})
	s := newLogServer()
	// With no restart, the server has no previous log, and answers a 400.
	s.Add(key, stampedLines(7, 8)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3, 4), AtBeginning: true})

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Seen: []string{seenC}, Until: timeAt(time.Minute), PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []int{3}, secondsOf(first.Records))
	require.Empty(t, first.Notices)
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)

	assert.Equal(t, []int{4, 8}, secondsOf(next.Records))
	require.Len(t, next.Notices, 1)
	assert.True(t, namesWebPrevious(next.Notices), "%v", next.Notices)
}

// A page reads B, web-2's 10:00:03 and C's 10:00:07. B's log then answers a 503. The
// Next gives C's next line and no notice: the pages passed a line of C, so they are past
// B. A Seen entry beside it changes nothing where it names no line of C the page counts:
// one of another container, one of an instance the view does not read, and one of C
// outside the window (G22, G33).
func TestANextPastALaterInstancesLineIgnoresAPreviousInstancesFailure(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	seenOf := func(pod, container string, id string, d time.Duration) []string {
		return []string{logline.Encode(logline.Cursor{Namespace: "prod", PodName: pod, ContainerName: container, ContainerID: id, Timestamp: at(d)})}
	}
	for _, tc := range []struct {
		name string
		seen []string
	}{
		{"with no Seen", nil},
		{"beside a Seen line of another container", seenOf("web-2", "app", containerID("uid-web-2", "app", 0), 3*time.Second)},
		{"beside a Seen line of an instance the view does not read", seenOf("job-1", "main", containerID("uid-job-1", "main", 0), 3*time.Second)},
		{"beside a Seen line of C outside the window", seenOf("web-1", "app", containerID("uid-web-1", "app", 1), 2*time.Minute)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(1, 2)...)
			s.Restart(key, stampedLines(7, 8)...)
			s.Add("prod/web-2/app", stampedLines(3)...)
			f := webMirror(t)
			f.store.Apply(t, restartedWeb1())
			svc, _ := serviceOver(t, f, s)
			svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}

			first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 4})
			require.NoError(t, err)
			require.Equal(t, []int{1, 2, 3, 7}, secondsOf(first.Records))
			s.SetRefusal(key+"/previous", &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
			asked := len(s.RequestsOf(key + "/previous"))
			next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next, Seen: tc.seen})
			require.NoError(t, err)

			assert.Equal(t, []int{8}, secondsOf(next.Records))
			assert.Empty(t, next.Notices)
			assert.Empty(t, next.Excluded)
			assert.Greater(t, len(s.RequestsOf(key+"/previous")), asked, "the page did not meet the failure")
		})
	}
}

// A page stands at the live end of B's follow, which has yet to save B's last lines,
// and passes C's 10:00:08. B's log then answers a 503. The next page, with C's line as
// Seen, names B, though its cursor passed that line too (G22).
func TestAPageWithSeenNamesAPreviousInstanceItsCursorPassedALaterLineOf(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	seenC := logline.Encode(logline.Cursor{Namespace: "prod", PodName: "web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 1), Timestamp: at(8 * time.Second)})
	s := newLogServer()
	s.Add(key, stampedLines(1, 2)...)
	s.Restart(key, stampedLines(7, 8)...)
	s.SetRefusal(key+"/previous", &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "no"})
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}
	rows, err := fileOf(t, svc, f).PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	svc.covering = liveOnce(rows[0], nil, func(context.Context) {})

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst})
	require.NoError(t, err)
	require.Equal(t, []int{7, 8}, secondsOf(first.Records))
	require.Empty(t, first.Notices)
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Follow, Seen: []string{seenC}})
	require.NoError(t, err)

	assert.Empty(t, next.Records)
	require.Len(t, next.Notices, 1)
	assert.Equal(t, refusal.CodeStreamExcluded, next.Notices[0].Code)
	assert.Equal(t, &webPreviousStream, next.Notices[0].Stream)
}

// A page from a Seen line of C reads B too, whose log the node removed. It shows what
// the file holds of B in its window, whether or not the file marks that span as the
// log's beginning, and names B's log once (G22).
func TestAPageWithALaterInstancesSeenLineShowsWhatTheFileHoldsOfAPreviousLog(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	seenC := logline.Encode(logline.Cursor{Namespace: "prod", PodName: "web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 1), Timestamp: at(7 * time.Second)})
	for _, atBeginning := range []bool{true, false} {
		t.Run(fmt.Sprintf("at beginning %t", atBeginning), func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			// With no restart, the server has no previous log, and answers a 400.
			s.Add(key, stampedLines(7, 8)...)
			f := webMirror(t)
			f.store.Apply(t, restartedWeb1())
			svc, _ := serviceOver(t, f, s)
			seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3, 4), AtBeginning: atBeginning})

			resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Seen: []string{seenC}, Until: timeAt(time.Minute)})
			require.NoError(t, err)

			assert.Equal(t, []int{3, 4, 8}, secondsOf(resp.Records))
			require.Len(t, resp.Notices, 1)
			assert.True(t, namesWebPrevious(resp.Notices), "%v", resp.Notices)
			assert.Empty(t, resp.Excluded)
		})
	}
}

// A page past B, which finished at 10:00:05, counts B toward no refusal: where the
// cluster refuses C too, the view is refused as though it were C's alone (G35).
func TestAPagePastAPreviousInstanceCountsItTowardNoRefusal(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, tc := range []struct {
		name   string
		status int
		code   refusal.Code
	}{
		{"denied", http.StatusForbidden, refusal.CodeUnauthorized},
		{"failed", http.StatusServiceUnavailable, refusal.CodeReadFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(1, 2)...)
			s.Restart(key, stampedLines(7, 8)...)
			s.SetRefusal(key, &logstest.Denial{Code: tc.status, Message: "no"})
			s.SetRefusal(key+"/previous", &logstest.Denial{Code: tc.status, Message: "no"})
			f := webMirror(t)
			f.store.Apply(t, restartedWeb1())
			svc, _ := serviceOver(t, f, s)
			svc.set.pageTries.Waits = []time.Duration{time.Millisecond, time.Millisecond}

			_, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Since: timeAt(6 * time.Second), Until: timeAt(time.Minute)})

			r, ok := refusal.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.code, r.Code)
		})
	}
}

// A page from the end at 10:00:07 with a line after it reads B, which finished at
// 10:00:05 and whose log the node removed, going older. Its padding read is past B,
// but its range's is not, so the page names B once (G3, G22).
func TestAPaddingPastAPreviousLogTheClusterNoLongerServesLeavesTheRangesNotice(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(8, 9)...)
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	svc, _ := serviceOver(t, f, s)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3, 4), AtBeginning: true})

	resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromLast, Until: timeAt(7 * time.Second), After: Padding{Lines: 1}})
	require.NoError(t, err)

	assert.Equal(t, []int{3, 4, 8}, secondsOf(resp.Records))
	skipped := slices.DeleteFunc(slices.Clone(resp.Notices), func(n Notice) bool { return n.Code != refusal.CodeStreamSkipped })
	require.Len(t, skipped, 1)
	assert.Equal(t, &webPreviousStream, skipped[0].Stream)
	assert.Empty(t, resp.Excluded)
}

// A view of B alone that the user may not read is unauthorized, unless the page is
// past B, its padding included (G22, G35).
func TestAViewOfAPreviousInstanceAloneTheUserMayNotReadIsUnauthorized(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, tc := range []struct {
		name   string
		since  *time.Time
		code   refusal.Code
		before Padding
	}{
		{"over its lines", nil, refusal.CodeUnauthorized, Padding{}},
		{"past it", timeAt(6 * time.Second), "", Padding{}},
		{"past it, with a padding over its lines", timeAt(6 * time.Second), refusal.CodeUnauthorized, Padding{Lines: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(1, 2)...)
			s.Restart(key, stampedLines(7, 8)...)
			s.SetRefusal(key+"/previous", &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})
			f := webMirror(t)
			f.store.Apply(t, restartedWeb1())
			svc, _ := serviceOver(t, f, s)

			resp, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: podSource("web-1", true, "app"), PageFrom: PageFromFirst, Since: tc.since, Before: tc.before, Until: timeAt(time.Minute)})

			if tc.code == "" {
				require.NoError(t, err)
				assert.Empty(t, resp.Records)
				assert.Empty(t, resp.Excluded)
				return
			}
			r, ok := refusal.As(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.code, r.Code)
		})
	}
}

// web-1 restarts once a page's GET has gone out, before its first write: the read
// writes nothing and ends Replaced, so the page is cut where its reader began and hands
// on a cursor. The next page resolves both instances and gives each line once (G20).
func TestAPageWhoseInstanceRestartsBeforeItsFirstWriteHandsOnBoth(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	s := newLogServer()
	s.Add("prod/web-1/app", "2026-10-08T10:00:01Z a1", "2026-10-08T10:00:02Z a2")
	var restart sync.Once
	s.OnRequest = func(int) { restart.Do(func() { restartWeb1(t, f, s, "2026-10-08T10:00:06Z b1") }) }
	svc, _ := serviceOver(t, f, s)

	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)})
	require.NoError(t, err)
	assert.Empty(t, first.Records)
	require.NotNil(t, first.Page.Next)

	second, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)
	var messages []string
	for _, rec := range second.Records {
		messages = append(messages, rec.Message)
	}
	assert.Equal(t, []string{"a1", "a2", "b1"}, messages)
	assert.True(t, second.Records[0].Stream.Previous)
}

// A page the service's close cut fails with the close, whichever error its read ended
// with. A fatal failure the page met first stays its answer, and a page of an open
// service keeps its own error.
func TestAPageCutByTheServicesCloseFailsWithTheClose(t *testing.T) {
	t.Parallel()
	closed, cancel := context.WithCancelCause(t.Context())
	cancel(errServiceClosed)
	open := t.Context()
	unauthorized := refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log")
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want error
	}{
		{"a page that answered", closed, nil, nil},
		{"a read the close cancelled", closed, context.Canceled, errServiceClosed},
		{"a read that failed", closed, errors.New("boom"), errServiceClosed},
		{"a read the cluster refused", closed, unauthorized, unauthorized},
		{"a read whose claim was revoked", closed, kubelet.ErrRevoked, kubelet.ErrRevoked},
		{"a page of an open service", open, context.Canceled, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, endedByClose(tc.ctx, tc.err))
		})
	}
}

// A fatal failure a reader met first stays the page's error though the page's context
// ends while its other readers stop, as the service's close ends it.
func TestAReadersFatalFailureOutlivesThePagesCancel(t *testing.T) {
	t.Parallel()
	pq := &pageQuery{req: FetchRequest{PageSize: 3}}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	unauthorized := refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log")
	failing := scriptedReader(func(context.Context, int) (readerResult, error) { return readerResult{}, unauthorized })
	// It stops for the failure, and the close cuts the page before it has.
	stopping := scriptedReader(func(readCtx context.Context, _ int) (readerResult, error) {
		<-readCtx.Done()
		cancel(errServiceClosed)
		return readerResult{}, readCtx.Err()
	})

	_, err := pq.readAll(ctx, []lineReader{stopping, failing})

	assert.Equal(t, unauthorized, err)
	assert.Equal(t, unauthorized, endedByClose(ctx, err))
}
