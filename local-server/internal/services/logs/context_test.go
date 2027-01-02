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
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// contextOver is the service over web's pods and s, where web-1's app wrote msgs a second
// apart from 10:00:00. Its clock is 11:00, past every range these tests close.
func contextOver(t *testing.T, s *logstest.Server, msgs ...string) *Service {
	t.Helper()
	for i, msg := range msgs {
		addLine(s, "web-1", time.Duration(i)*time.Second, msg)
	}
	svc, _ := serviceOver(t, sharedMirror(t), s)
	svc.set.now = func() time.Time { return at(time.Hour) }
	return svc
}

func addLine(s *logstest.Server, pod string, d time.Duration, msg string) {
	s.Add("prod/"+pod+"/app", at(d).Format(logline.KubeletTimeFormat)+" "+msg)
}

// counted is a request for the newest page of web's range from second since to second
// until, with before and after lines of context.
func counted(since, until, before, after int) FetchRequest {
	return FetchRequest{
		Scope: webScope, PageFrom: PageFromLast, Since: timeAt(time.Duration(since) * time.Second), Until: timeAt(time.Duration(until) * time.Second),
		Before: Padding{Lines: before}, After: Padding{Lines: after},
	}
}

func fetched(t *testing.T, svc *Service, req FetchRequest) FetchResponse {
	t.Helper()
	resp, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	return resp
}

// shortOf is resp's padding-short notices, each with its reason in front when it has one.
func shortOf(resp FetchResponse) []string {
	out := []string{}
	for _, n := range resp.Notices {
		if n.Code != refusal.CodePaddingShort {
			continue
		}
		text := n.Message
		if n.Reason != "" {
			text = "[" + string(n.Reason) + "] " + text
		}
		out = append(out, text)
	}
	return out
}

// A moment with a count on both sides answers the nearest lines on each, whether the range
// has a grep or not, which the context is not matched against. The echo keeps the counts.
func TestAMomentAnswersTheLinesOnEachSide(t *testing.T) {
	t.Parallel()
	for _, grep := range []string{"", "error"} {
		svc := contextOver(t, newLogServer(), "m0", "m1", "m2", "error", "m4", "m5", "m6")
		req := counted(3, 3, 2, 2)
		req.Grep = grep

		resp := fetched(t, svc, req)

		assert.Equal(t, []string{"1s m1", "2s m2", "3s error", "4s m4", "5s m5"}, stamps(resp.Records))
		assert.Equal(t, Page{}, resp.Page)
		assert.Empty(t, resp.Notices)
		assert.Equal(t, grep, resp.Request.Grep)
		assert.Equal(t, req.Window, resp.Request.Window)
	}
}

// Lines stamped at each bound, and the nanosecond past it, each come once, from one
// container and from two: a bound's moment is the range's.
func TestLinesAtABoundComeOnce(t *testing.T) {
	t.Parallel()
	for _, pods := range [][]string{{"web-1"}, {"web-1", "web-2"}} {
		s := newLogServer()
		var want []string
		for _, d := range []time.Duration{time.Second - 1, time.Second, 2 * time.Second, 2*time.Second + 1} {
			for _, pod := range pods {
				addLine(s, pod, d, pod)
				want = append(want, d.String()+" "+pod)
			}
		}

		resp := fetched(t, contextOver(t, s), counted(1, 2, 5, 5))

		assert.Equal(t, want, stamps(resp.Records))
	}
}

// A range paged either way with the counts on every request gives each of its lines once,
// and each side once, on the page that reaches that end. The cursors are those of the
// range paged with no count.
func TestPagingARangeGivesEachContextOnce(t *testing.T) {
	t.Parallel()
	for _, way := range []struct {
		from PageFrom
		want [][]string
	}{
		{PageFromFirst, [][]string{{"m1", "m2", "m3", "m4"}, {"m5", "m6"}, {"m7", "m8", "m9"}}},
		{PageFromLast, [][]string{{"m6", "m7", "m8", "m9"}, {"m4", "m5"}, {"m1", "m2", "m3"}}},
	} {
		svc := contextOver(t, newLogServer(), "m0", "m1", "m2", "m3", "m4", "m5", "m6", "m7", "m8", "m9")
		req := counted(3, 7, 2, 2)
		req.PageFrom, req.PageSize = way.from, 2
		for i, want := range way.want {
			resp := fetched(t, svc, req)
			assert.Equal(t, want, messagesOf(resp.Records), "%s page %d", way.from, i)

			req.Before, req.After = Padding{}, Padding{}
			assert.Equal(t, fetched(t, svc, req).Page, resp.Page, "%s page %d", way.from, i)
			on := resp.Page.Next
			if way.from == PageFromLast {
				on = resp.Page.Prev
			}
			req = FetchRequest{Cursor: on, PageSize: 2, Before: Padding{Lines: 2}, After: Padding{Lines: 2}}
		}
		assert.Nil(t, req.Cursor, "the range's last page")
	}
}

// A side a first page does not reach says to read on, and one with fewer lines than asked
// for says none is left. Past the first page a side not reached says where it prints, so a
// caller reading one way is not sent back.
func TestASideSaysWhyItIsShort(t *testing.T) {
	t.Parallel()
	svc := contextOver(t, newLogServer(), "m0", "m1", "m2", "m3", "m4", "m5")
	req := counted(1, 4, 10, 1)
	req.PageFrom, req.PageSize = PageFromFirst, 2

	resp := fetched(t, svc, req)
	assert.Equal(t, []string{
		"1 of the 10 lines before the range: no older line can be read",
		"0 of the 1 line after the range: lines of the range may lie between: read on with next and send after again",
	}, shortOf(resp))
	assert.Equal(t, []logline.Direction{logline.Older, logline.Newer}, []logline.Direction{resp.Notices[0].Dir, resp.Notices[1].Dir})
	assert.Equal(t, req.Window, resp.Request.Window, "the echo keeps the count of a side not read")

	resp = fetched(t, svc, FetchRequest{Cursor: resp.Page.Next, PageSize: 1, Before: Padding{Lines: 1}, After: Padding{Lines: 1}})
	assert.Equal(t, []string{
		"0 of the 1 line before the range: it prints on the page whose prev is none",
		"0 of the 1 line after the range: it prints on the page whose next and follow are none",
	}, shortOf(resp))

	req = counted(1, 4, 10, 3)
	req.PageSize = 2
	assert.Equal(t, []string{
		"0 of the 10 lines before the range: lines of the range may lie between: read on with prev and send before again",
		"1 of the 3 lines after the range: no newer line can be read",
	}, shortOf(fetched(t, svc, req)))
}

// An open bound has no context past it, and says so.
func TestAnOpenBoundHasNoContextPastIt(t *testing.T) {
	t.Parallel()
	svc := contextOver(t, newLogServer(), "m0", "m1")

	resp := fetched(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, Before: Padding{Lines: 2}, After: Padding{Lines: 3}})

	assert.Equal(t, []string{"m0", "m1"}, messagesOf(resp.Records))
	assert.Equal(t, []string{
		"0 of the 2 lines before the range: since is open, so no line lies before the range",
		"0 of the 3 lines after the range: until is open, so no line lies after the range",
	}, shortOf(resp))
	assert.Len(t, resp.Notices, 2, "no empty-padding beside them")
}

// A range that excludes every instance it reads, with no line to show, is a page while a
// side has a line: web-1's previous instance finished before the range, which reads the
// current one alone, and the cluster denies that. With the line before the range, the page
// excludes the current instance and names it. With no line on a side, it is unauthorized.
// (G35)
func TestARangeThatExcludesEveryInstanceIsAPageWhileASideHasALine(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app/previous", logstest.Stamped(time.Second, "a1"))
	s.Add("prod/web-1/app", logstest.Stamped(3*time.Minute, "b1"))
	s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})
	svc, _ := serviceOver(t, newMirror(t, append([]map[string]any{restartedWeb1()}, webNodes()...)...), s)
	req := FetchRequest{Scope: web1Scope, Since: timeAt(10 * time.Minute), PageFrom: PageFromFirst, PageSize: 10}

	before := req
	before.Before = Padding{Lines: 1}
	resp := fetched(t, svc, before)
	assert.Equal(t, []string{"a1"}, messagesOf(resp.Records))
	require.Len(t, resp.Excluded, 1)
	assert.Equal(t, refusal.CodeDenied, resp.Excluded[0].Reason)
	i := slices.IndexFunc(resp.Notices, func(n Notice) bool { return n.Code == refusal.CodeStreamExcluded })
	require.GreaterOrEqual(t, i, 0, "%v", resp.Notices)
	assert.Equal(t, &resp.Excluded[0], resp.Notices[i].Exclusion)

	// until is open, so no line lies after the range.
	after := req
	after.After = Padding{Lines: 1}
	for name, req := range map[string]FetchRequest{"no padding": req, "a side with no line": after} {
		_, err := svc.Fetch(t.Context(), "7", req)
		r, ok := refusal.As(err)
		require.True(t, ok, "%s: %v", name, err)
		assert.Equal(t, refusal.CodeUnauthorized, r.Code, name)
	}
}

// A range whose until has not passed can still grow, so nothing is after it yet.
func TestALiveRangeHasNoContextAfterItYet(t *testing.T) {
	t.Parallel()
	svc := contextOver(t, newLogServer(), "m0")

	resp := fetched(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, Until: timeAt(2 * time.Hour), After: Padding{Lines: 3}})
	assert.Equal(t, []string{"0 of the 3 lines after the range: until has not passed, so the range can still grow"}, shortOf(resp))

	resp = fetched(t, svc, FetchRequest{Cursor: resp.Page.Follow, After: Padding{Lines: 3}})
	assert.Equal(t, []string{"0 of the 3 lines after the range: it prints on the page whose next and follow are none"}, shortOf(resp))
}

// Each poll of a quiet live range reads newer, so the lines before it, which its first page
// gave, do not come again: the empty range has no prev, but the poll says why.
func TestPollingAQuietRangeGivesTheContextBeforeItOnce(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	svc := contextOver(t, s, "m0", "m1", "m2")

	resp := fetched(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, Since: timeAt(10 * time.Second), Before: Padding{Lines: 2}})
	assert.Equal(t, []string{"m1", "m2"}, messagesOf(resp.Records))
	assert.Empty(t, shortOf(resp))

	for _, want := range [][]string{{}, {}, {"new"}} {
		if len(want) > 0 {
			addLine(s, "web-1", 12*time.Second, "new")
		}
		require.NotNil(t, resp.Page.Follow)
		resp = fetched(t, svc, FetchRequest{Cursor: resp.Page.Follow, Before: Padding{Lines: 2}})
		assert.Equal(t, want, messagesOf(resp.Records))
		require.Len(t, shortOf(resp), 1)
		assert.Contains(t, shortOf(resp)[0], "0 of the 2 lines before the range: ")
		if len(want) == 0 {
			assert.Equal(t, "0 of the 2 lines before the range: this page read the other way: it prints on the page that reached that end", shortOf(resp)[0])
		}
	}
}

// A cursor of a window padded by a span keeps that padding, and its echo: lines counted
// from the bound would give its lines twice. The span is the reason though until is open.
func TestACountBesideACursorPaddedByASpanReadsNothing(t *testing.T) {
	t.Parallel()
	svc := contextOver(t, newLogServer(), "m0", "m1", "m2", "m3", "m4")
	req := counted(2, 3, 0, 0)
	req.Before, req.PageSize = Padding{Span: time.Second}, 1
	first := fetched(t, svc, req)

	resp := fetched(t, svc, FetchRequest{Cursor: first.Page.Prev, Before: Padding{Lines: 2}})

	assert.Equal(t, []string{"1s m1", "2s m2"}, stamps(resp.Records))
	assert.Equal(t, []string{"0 of the 2 lines before the range: the cursor already names a padding of PT1S there"}, shortOf(resp))
	assert.Equal(t, Padding{Span: time.Second}, resp.Request.Before)

	first = fetched(t, svc, FetchRequest{Scope: webScope, PageFrom: PageFromLast, PageSize: 1, After: Padding{Span: time.Minute}})
	resp = fetched(t, svc, FetchRequest{Cursor: first.Page.Prev, After: Padding{Lines: 2}})
	assert.Equal(t, []string{"0 of the 2 lines after the range: the cursor already names a padding of PT1M there"}, shortOf(resp))
}

// A container the range's page excludes is not asked again by the context's pages, and
// stays named once with why.
func TestContextDoesNotTryAnExcludedContainerAgain(t *testing.T) {
	t.Parallel()
	denied := &logstest.Denial{Code: http.StatusForbidden, Message: "no logs for you"}
	tries := map[int]int{}
	for _, count := range []int{0, 1} {
		s := newLogServer()
		s.SetRefusal("prod/web-2/app", denied)
		resp := fetched(t, contextOver(t, s, "m0", "m1", "m2"), counted(1, 1, count, count))
		assert.Len(t, resp.Records, 1+2*count)
		require.Len(t, resp.Excluded, 1)
		assert.NotEmpty(t, resp.Excluded[0].Message)
		tries[count] = len(s.RequestsOf("prod/web-2/app"))
	}
	assert.NotZero(t, tries[0])
	assert.Equal(t, tries[0], tries[1])
}

// A container that fails as one side is read is left out of the other, which says its lines
// may be missing, never that none is left. Its notice names it once; the answer's Excluded and
// cursors are the range's, so they do not hold it, and the range is read on with its lines.
func TestASideShortWithoutAFailedContainerSaysSo(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	addLine(s, "web-2", 2*time.Second, "w2")
	svc := contextOver(t, s, "m0", "m1", "m2", "m3", "m4")

	req := counted(1, 2, 2, 2)
	req.PageSize = 2
	resp, err := fetchWithContext(t.Context(), "7", req, func(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
		if req.PageFrom == PageFromFirst {
			s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusForbidden, Message: "no logs for you"})
			defer s.SetRefusal("prod/web-1/app", nil)
		}
		return svc.fetchPage(ctx, id, req)
	})

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"m2", "w2"}, messagesOf(resp.Records))
	assert.Equal(t, []string{
		"0 of the 2 lines before the range: lines of the range may lie between: read on with prev and send before again",
		"0 of the 2 lines after the range: no newer line of the containers that could be read",
	}, shortOf(resp))
	assert.Empty(t, resp.Excluded)
	require.Len(t, resp.Notices, 3)
	require.NotNil(t, resp.Notices[2].Exclusion)
	assert.Equal(t, "web-1", resp.Notices[2].Exclusion.Stream.PodName)
	assert.Equal(t, refusal.CodeDenied, resp.Notices[2].Exclusion.Reason)

	assert.Equal(t, []string{"1s m1"}, stamps(fetched(t, svc, FetchRequest{Cursor: resp.Page.Prev}).Records))
}

// pagesOfRange answers the range's page with one line of msg under a page cap of
// maxPageBytes, and each side's page, open at one end, as side does.
func pagesOfRange(msg string, maxPageBytes int, side pageFetcher) pageFetcher {
	return func(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
		if req.Since == nil || req.Until == nil {
			return side(ctx, id, req)
		}
		req.MaxPageBytes, req.ServerUID = maxPageBytes, "uid-1"
		return FetchResponse{Request: req, Records: []logline.Record{{Timestamp: *req.Since, Message: msg}}}, nil
	}
}

// The range's page spends MaxPageBytes first and each side gets a share of what it leaves,
// on the server the range read. With nothing left no page is read: a cap of 0 is the
// service's own.
func TestContextSpendsWhatTheRangeLeavesOfThePageBytes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		maxPageBytes int
		caps         []int
	}{{15, []int{3, 5}}, {11, []int{1}}, {10, nil}} {
		var caps []int
		resp, err := fetchWithContext(t.Context(), "7", counted(1, 1, 2, 2), pagesOfRange("0123456789", tc.maxPageBytes, func(_ context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
			caps = append(caps, req.MaxPageBytes)
			assert.Equal(t, "uid-1", req.ServerUID)
			if tc.maxPageBytes == 11 {
				return FetchResponse{Records: []logline.Record{{Message: "x"}}}, nil
			}
			return FetchResponse{}, nil
		}))
		require.NoError(t, err)
		assert.Equal(t, tc.caps, caps, tc.maxPageBytes)
		require.Len(t, shortOf(resp), 2)
		if tc.maxPageBytes < 15 {
			assert.Equal(t, "[read-limit] 0 of the 2 lines before the range: the lines already read took all of the page's bytes: lower the message cap or the page size, or raise the page's byte cap", shortOf(resp)[0])
		}
	}
}

// A side a limit cut says so: its nearest line over what is left of the page's bytes, which
// is dropped, or over the side's share, which is kept; its lines filling its share; or a read
// with more to go on to. The
// side's own notice of its cap, and its cursors, are not passed on.
func TestASideCutByALimitSaysSo(t *testing.T) {
	t.Parallel()
	over := []Notice{{Code: refusal.CodePageByteLimitExceeded, Message: "the page's first line alone is over its bytes"}}
	for _, tc := range []struct {
		name         string
		maxPageBytes int
		side         FetchResponse
		lines        int
		want         string
	}{
		{"over what is left", 7, FetchResponse{Records: []logline.Record{{Message: "long"}}, Notices: over}, 1,
			"[read-limit] 0 of the 2 lines after the range: its nearest line is over what the lines already read left of the page's bytes: lower the message cap"},
		{"over its share", 100, FetchResponse{Records: []logline.Record{{Message: "long"}}, Notices: over, Page: Page{Next: new("side")}}, 2,
			"[read-limit] 1 of the 2 lines after the range: its nearest line alone is over its share of the page's bytes: lower the message cap"},
		{"cut by its share", 100, FetchResponse{Records: []logline.Record{{Message: "x"}}, Page: Page{Next: new("side")}, bytesCut: true}, 2,
			"[read-limit] 1 of the 2 lines after the range: the lines read took its share of the page's bytes: lower the message cap or the page size, or raise the page's byte cap"},
		{"stopped early", 100, FetchResponse{Page: Page{Next: new("side")}}, 1,
			"0 of the 2 lines after the range: the read stopped before the end, at a limit or because a container changed"},
	} {
		resp, err := fetchWithContext(t.Context(), "7", counted(1, 1, 0, 2), pagesOfRange("here", tc.maxPageBytes, func(context.Context, cluster.ClusterID, FetchRequest) (FetchResponse, error) {
			return tc.side, nil
		}))
		require.NoError(t, err, tc.name)
		assert.Len(t, resp.Records, tc.lines, tc.name)
		assert.Equal(t, []string{tc.want}, shortOf(resp), tc.name)
		assert.Len(t, resp.Notices, 1, tc.name)
		assert.Equal(t, Page{}, resp.Page, tc.name)
	}
}

// A side whose page its share of the bytes cut, going older, says it hit the read limit.
func TestASideCutByItsShareGoingOlderSaysSo(t *testing.T) {
	t.Parallel()
	svc := contextOver(t, newLogServer(), strings.Repeat("a", 10), strings.Repeat("b", 10), "here")
	req := counted(2, 2, 2, 0)
	req.MaxPageBytes = 15

	resp := fetched(t, svc, req)

	assert.Equal(t, []string{"1s bbbbbbbbbb", "2s here"}, stamps(resp.Records))
	assert.Equal(t, []string{"[read-limit] 1 of the 2 lines before the range: the lines read took its share of the page's bytes: lower the message cap or the page size, or raise the page's byte cap"}, shortOf(resp))
}

// A bound at the first or the last moment a line can be stamped at has no line past it, so
// that side reads no page: one would read the bound's own lines again.
func TestABoundAtTheLastMomentHasNoContextPastIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		since, until time.Time
		before       int
		after        int
		want         string
	}{
		{"since at the first moment", logline.MinTime, at(0), 1, 0, "0 of the 1 line before the range: no older line can be read"},
		{"since before it", logline.MinTime.Add(-time.Hour), at(0), 1, 0, "0 of the 1 line before the range: no older line can be read"},
		{"until at the last moment", at(0), logline.MaxTime, 0, 1, "0 of the 1 line after the range: no newer line can be read"},
		{"until past it", at(0), logline.MaxTime.Add(time.Hour), 0, 1, "0 of the 1 line after the range: no newer line can be read"},
	} {
		req := FetchRequest{Scope: webScope, Since: &tc.since, Until: &tc.until, Before: Padding{Lines: tc.before}, After: Padding{Lines: tc.after}}
		resp, err := fetchWithContext(t.Context(), "7", req, pagesOfRange("here", 100, func(context.Context, cluster.ClusterID, FetchRequest) (FetchResponse, error) {
			t.Errorf("%s: a side read a page", tc.name)
			return FetchResponse{}, nil
		}))
		require.NoError(t, err, tc.name)
		assert.Equal(t, []string{"here"}, messagesOf(resp.Records), tc.name)
		assert.Equal(t, []string{tc.want}, shortOf(resp), tc.name)
	}
}

// A side whose read fails says what failed, in words and as the notice's reason, never that
// no line is left, and the range and the other side stand.
func TestAFailedSideKeepsTheRest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want string
	}{
		{refusal.New(refusal.CodeReadFailed, "no container of this view could be read"), "[read-failed] 0 of the 1 line after the range: the read failed: no container of this view could be read"},
		{refusal.New(refusal.CodeUnauthorized, "the cluster refused"), "[denied] 0 of the 1 line after the range: the read failed: the cluster refused"},
		{errors.New("hunter2"), "[read-failed] 0 of the 1 line after the range: the read failed"},
	} {
		resp, err := fetchWithContext(t.Context(), "7", counted(1, 1, 1, 1), pagesOfRange("here", 100, func(_ context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
			if req.PageFrom == PageFromFirst {
				return FetchResponse{}, tc.err
			}
			return FetchResponse{Records: []logline.Record{{Message: "older"}}}, nil
		}))
		require.NoError(t, err)
		assert.Equal(t, []string{"older", "here"}, messagesOf(resp.Records))
		assert.Equal(t, []string{tc.want}, shortOf(resp))
	}
}

// A side that outlasts the caller's deadline is a failed side, not a failed page.
func TestASlowSideRunsOutOfTime(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	resp, err := fetchWithContext(ctx, "7", counted(1, 1, 0, 1), pagesOfRange("here", 100, func(ctx context.Context, _ cluster.ClusterID, _ FetchRequest) (FetchResponse, error) {
		<-ctx.Done()
		return FetchResponse{}, ctx.Err()
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{"here"}, messagesOf(resp.Records))
	assert.Equal(t, []string{"[read-failed] 0 of the 1 line after the range: the read ran out of time"}, shortOf(resp))
}

// A server move, a close or a cancel during a side fails the whole page.
func TestASideThatEndsThePageFailsIt(t *testing.T) {
	t.Parallel()
	for _, want := range []error{cluster.ErrIdentityMismatch, errServiceClosed, context.Canceled} {
		ctx, cancel := context.WithCancel(t.Context())
		resp, err := fetchWithContext(ctx, "7", counted(1, 1, 1, 1), pagesOfRange("here", 100, func(context.Context, cluster.ClusterID, FetchRequest) (FetchResponse, error) {
			if errors.Is(want, context.Canceled) {
				cancel()
			}
			return FetchResponse{}, fmt.Errorf("reading: %w", want)
		}))
		cancel()
		assert.ErrorIs(t, err, want)
		assert.Zero(t, resp)
	}
}

// A range that cannot be read fails the page, and no side is read.
func TestAFailedRangeReadsNoSide(t *testing.T) {
	t.Parallel()
	calls := 0
	_, err := fetchWithContext(t.Context(), "7", counted(1, 1, 1, 1), func(context.Context, cluster.ClusterID, FetchRequest) (FetchResponse, error) {
		calls++
		return FetchResponse{}, errServiceClosed
	})
	assert.ErrorIs(t, err, errServiceClosed)
	assert.Equal(t, 1, calls)
}

// What the sides' pages say is said once: an instance the first side excludes is passed to
// the second, which says it may lack its lines, and is named by the first's notice alone; a
// notice both give comes once, after the sides' own.
func TestTheSidesNoticesAreJoined(t *testing.T) {
	t.Parallel()
	web1 := refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	e := Exclusion{Stream: web1, Instance: "containerd://a", Reason: refusal.CodeDenied, Message: "forbidden"}
	var excluded [][]string
	resp, err := fetchWithContext(t.Context(), "7", counted(1, 1, 1, 1), pagesOfRange("here", 100, func(_ context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
		excluded = append(excluded, req.Excluded)
		notices := []Notice{{Code: refusal.CodeStreamSkipped, Message: "no previous log", Stream: new(web1)}}
		if len(req.Excluded) == 0 {
			notices = append(notices, excludedNotice(e))
		}
		return FetchResponse{Notices: notices, Excluded: []Exclusion{e}}, nil
	}))
	require.NoError(t, err)
	assert.Equal(t, [][]string{nil, {e.Encode()}}, excluded)
	assert.Empty(t, resp.Excluded)
	assert.Equal(t, []string{
		"0 of the 1 line before the range: no older line of the containers that could be read",
		"0 of the 1 line after the range: no newer line of the containers that could be read",
	}, shortOf(resp))
	require.Len(t, resp.Notices, 4)
	assert.Equal(t, refusal.CodeStreamSkipped, resp.Notices[2].Code)
	want := excludedNotice(e)
	want.Dir = logline.Newer
	want.Message = "reading the lines after the range failed for this container, so it is left out of the lines after and before the range; the range's next pages read it again: forbidden"
	assert.Equal(t, want, resp.Notices[3])
}

// Over web-1's "a odd" at 10:00:06, a lost gap, "b even" at 10:00:07 and "c odd" at
// 10:00:07.5, the range 10:00:06 to 10:00:07 with the grep "odd" and a line after it
// gives "a odd" and "c odd". The grep rejects "b even", the range's last line, so the
// range's page names the hole before it in a stream-skipped notice. "c odd" is padding
// and does not carry the hole, whichever end the page reads from (G3, G21).
func TestAHoleBeforeARangesRejectedLastLineIsNamedWithLinesAfterTheRange(t *testing.T) {
	t.Parallel()
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		t.Run(string(from), func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			// The node serves nothing before 10:00:20, so a read finds the gap between the
			// fills lost.
			addLine(s, "web-1", 20*time.Second, "d odd")
			svc, f := serviceOver(t, sharedMirror(t), s)
			seed(t, svc, f, rowOf("web-1", "app"),
				logstore.Fill{Lines: []logstore.Line{{Pos: posAt(6 * time.Second), Message: "a odd"}}},
				logstore.Fill{Lines: []logstore.Line{
					{Pos: posAt(7 * time.Second), Message: "b even"},
					{Pos: posAt(7500 * time.Millisecond), Message: "c odd"},
				}},
			)

			resp := fetched(t, svc, FetchRequest{
				Sources: web1Scope.Sources, Grep: "odd", PageFrom: from, PageSize: 10,
				Since: timeAt(6 * time.Second), Until: timeAt(7 * time.Second), After: Padding{Lines: 1},
			})

			assert.Equal(t, []string{"a odd", "c odd"}, messagesOf(resp.Records))
			assert.Equal(t, []*logline.Gap{nil, nil}, holesOf(resp.Records))
			skipped := slices.DeleteFunc(slices.Clone(resp.Notices), func(n Notice) bool { return n.Code != refusal.CodeStreamSkipped })
			assert.Equal(t, []Notice{holeNotice(web1Stream().lineKey(), *holeFrom(6, 7))}, skipped)
		})
	}
}

// Over web-1's "a even" at 10:00:05 and "b even" at 10:00:06, a lost gap, "c odd" at
// 10:00:07 and "d even" at 10:00:08.5, the range 10:00:06 to 10:00:08 with the grep
// "odd" and a line before it gives "a even" and "c odd". The grep rejects "b even", the
// range's first line, so "c odd", the range's next line, carries the hole after it and
// no notice names it, whichever end the page reads from (G3, G21).
func TestAHoleAfterARangesRejectedFirstLineIsCarriedWithLinesBeforeTheRange(t *testing.T) {
	t.Parallel()
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		t.Run(string(from), func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			// The node serves nothing before 10:00:20, so a read finds the gap between the
			// fills lost.
			addLine(s, "web-1", 20*time.Second, "e odd")
			svc, f := serviceOver(t, sharedMirror(t), s)
			seed(t, svc, f, rowOf("web-1", "app"),
				logstore.Fill{Lines: []logstore.Line{
					{Pos: posAt(5 * time.Second), Message: "a even"},
					{Pos: posAt(6 * time.Second), Message: "b even"},
				}},
				logstore.Fill{Lines: []logstore.Line{
					{Pos: posAt(7 * time.Second), Message: "c odd"},
					{Pos: posAt(8500 * time.Millisecond), Message: "d even"},
				}},
			)

			resp := fetched(t, svc, FetchRequest{
				Sources: web1Scope.Sources, Grep: "odd", PageFrom: from, PageSize: 10,
				Since: timeAt(6 * time.Second), Until: timeAt(8 * time.Second), Before: Padding{Lines: 1},
			})

			assert.Equal(t, []string{"a even", "c odd"}, messagesOf(resp.Records))
			assert.Equal(t, []*logline.Gap{nil, holeFrom(6, 7)}, holesOf(resp.Records))
			skipped := slices.DeleteFunc(slices.Clone(resp.Notices), func(n Notice) bool { return n.Code != refusal.CodeStreamSkipped })
			assert.Empty(t, skipped)
		})
	}
}

// An instance the caller excludes that was out of the view as the range resolved, and so
// is not in its Excluded, is left out of each side's read too.
func TestTheSidesReadNoInstanceTheCallerExcluded(t *testing.T) {
	t.Parallel()
	e := exclusionOf(webStream)
	req := counted(1, 1, 1, 1)
	req.Excluded = []string{e.Encode()}
	var excluded [][]string
	resp, err := fetchWithContext(t.Context(), "7", req, pagesOfRange("here", 100, func(_ context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
		excluded = append(excluded, req.Excluded)
		return FetchResponse{}, nil
	}))
	require.NoError(t, err)
	assert.Equal(t, [][]string{{e.Encode()}, {e.Encode()}}, excluded)
	assert.Empty(t, resp.Excluded)
}

// The exclusions a request holds are its cursor's and its Excluded's, once each; one that
// does not decode refuses the request before anything is read.
func TestHeldExclusionsJoinTheCursorsAndTheRequests(t *testing.T) {
	t.Parallel()
	a, b := exclusionOf(webStream), exclusionOf(web2Stream)
	c, err := firstCursor(FetchRequest{Scope: webScope, PageFrom: PageFromLast}, at(time.Minute))
	require.NoError(t, err)
	c.excluded = []Exclusion{a}
	cursor := c.encode()
	held, err := heldExclusions(FetchRequest{Cursor: &cursor, Excluded: []string{b.Encode()}})
	require.NoError(t, err)
	assert.Equal(t, []string{a.Encode(), b.Encode()}, encoded(held))
	held, err = heldExclusions(FetchRequest{Cursor: &cursor, Excluded: []string{a.Encode()}})
	require.NoError(t, err)
	assert.Equal(t, []string{a.Encode()}, encoded(held))

	for name, req := range map[string]FetchRequest{
		"excluded": {Excluded: []string{"x"}},
		"cursor":   {Cursor: new("x")},
	} {
		_, err := fetchWithContext(t.Context(), "7", FetchRequest{Cursor: req.Cursor, Excluded: req.Excluded, Before: Padding{Lines: 1}}, func(context.Context, cluster.ClusterID, FetchRequest) (FetchResponse, error) {
			t.Fatal("read with a request that does not decode")
			return FetchResponse{}, nil
		})
		r, ok := refusal.As(err)
		require.True(t, ok, name)
		assert.Equal(t, refusal.CodeCursorInvalid, r.Code, name)
	}
}

// encoded is each of excluded's tokens.
func encoded(excluded []Exclusion) []string {
	var out []string
	for _, e := range excluded {
		out = append(out, e.Encode())
	}
	return out
}

// A container a side's notice names is left out of the later sides, though it left the
// side's view and so its Excluded (G26), and one notice names it, though a later side's
// names it too.
func TestASidesNoticedExclusionIsCarriedToTheNextSide(t *testing.T) {
	t.Parallel()
	web1 := refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	e := Exclusion{Stream: web1, Instance: "containerd://a", Reason: refusal.CodeDenied, Message: "forbidden"}
	var excluded [][]string
	resp, err := fetchWithContext(t.Context(), "7", counted(1, 1, 1, 1), pagesOfRange("here", 100, func(_ context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
		excluded = append(excluded, req.Excluded)
		return FetchResponse{Notices: []Notice{excludedNotice(e)}}, nil
	}))
	require.NoError(t, err)
	assert.Equal(t, [][]string{nil, {e.Encode()}}, excluded)
	want := excludedNotice(e)
	want.Dir = logline.Newer
	want.Message = "reading the lines after the range failed for this container, so it is left out of the lines after and before the range; the range's next pages read it again: forbidden"
	assert.Equal(t, []Notice{want}, slices.DeleteFunc(slices.Clone(resp.Notices), func(n Notice) bool { return n.Code == refusal.CodePaddingShort }))
}

// Each side reads with the previous logs the range's cursors carry as named unserved,
// and the answer's cursors carry those a side names too (G22).
func TestASidesNamedLogsAreCarriedToTheAnswersCursors(t *testing.T) {
	t.Parallel()
	web1, web2 := keyOf(webStream), keyOf(web2Stream)
	back, err := firstCursor(FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)}, at(time.Hour))
	require.NoError(t, err)
	var sent [][]InstanceKey
	resp, err := fetchWithContext(t.Context(), "7", counted(1, 1, 0, 1), func(_ context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
		if req.Since != nil && req.Until != nil {
			req.MaxPageBytes = 100
			// Only the cursor back: the side after the range is read.
			return FetchResponse{Request: req, Records: []logline.Record{{Timestamp: *req.Since, Message: "here"}}, Page: Page{Prev: new(back.encode())}, named: []InstanceKey{web1}}, nil
		}
		sent = append(sent, req.named)
		return FetchResponse{named: []InstanceKey{web1, web2}}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, [][]InstanceKey{{web1}}, sent)
	require.NotNil(t, resp.Page.Prev)
	prev, err := decodeCursor(*resp.Page.Prev)
	require.NoError(t, err)
	assert.Equal(t, []InstanceKey{web1, web2}, prev.named)
	assert.Nil(t, resp.Page.Next)
}

// A container a side left out is named for the sides read without it, not for one the
// page's bytes left unread.
func TestAnExclusionNamesOnlyTheSidesRead(t *testing.T) {
	t.Parallel()
	web1 := refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	e := Exclusion{Stream: web1, Instance: "containerd://a", Reason: refusal.CodeDenied, Message: "forbidden"}
	resp, err := fetchWithContext(t.Context(), "7", counted(1, 1, 1, 1), pagesOfRange("0123", 5, func(context.Context, cluster.ClusterID, FetchRequest) (FetchResponse, error) {
		return FetchResponse{Records: []logline.Record{{Message: "x"}}, Notices: []Notice{excludedNotice(e)}, Excluded: []Exclusion{e}}, nil
	}))
	require.NoError(t, err)
	want := excludedNotice(e)
	want.Dir = logline.Newer
	want.Message = "reading the lines after the range failed for this container, so it is left out of the lines after the range; the range's next pages read it again: forbidden"
	assert.Equal(t, []Notice{want}, slices.DeleteFunc(slices.Clone(resp.Notices), func(n Notice) bool { return n.Code == refusal.CodePaddingShort }))
	assert.Equal(t, []string{"[read-limit] 0 of the 1 line before the range: the lines already read took all of the page's bytes: lower the message cap or the page size, or raise the page's byte cap"}, shortOf(resp))
}

// countedPager reads each page of a seeded case through its service as Service.Fetch
// does, with before and after lines of context on every request, and hands the seeded
// checks the range's own page, which a case with no count owes. pages keeps each page
// for checkContext.
type countedPager struct {
	p             *servicePager
	before, after int
	pages         []countedPage
}

// countedPage is one page of a countedPager: the request as sent, the range's page and
// the answer, the context joined to the range.
type countedPage struct {
	sent           FetchRequest
	ranged, joined FetchResponse
}

// newCountedPager is a countedPager over p with up to 4 lines of context on each side of
// req that is not padded by a span, drawn from g's padding stream. A first page with Seen
// has none (G33).
func newCountedPager(p *servicePager, g gen, req FetchRequest) *countedPager {
	c := &countedPager{p: p}
	if len(req.Seen) > 0 {
		return c
	}
	pad := g.from(g.pad)
	if req.Before.Span == 0 {
		c.before = pad.IntN(5)
	}
	if req.After.Span == 0 {
		c.after = pad.IntN(5)
	}
	return c
}

func (c *countedPager) Fetch(ctx context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
	if req.Cursor == nil {
		req.Sources = c.p.sources
	}
	req.Before.Lines, req.After.Lines = c.before, c.after
	var ranged *FetchResponse
	joined, err := fetchWithContext(ctx, "7", req, func(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
		resp, err := c.p.svc.fetchPage(ctx, id, req)
		if ranged == nil {
			ranged = &resp
		}
		return resp, err
	})
	if err != nil {
		return joined, err
	}
	c.pages = append(c.pages, countedPage{sent: req, ranged: *ranged, joined: joined})
	return *ranged, nil
}

// checkContext is what broke the rules of counted context on c's pages over w (G3): an
// answer that is not its range's page with lines of context around it, a side's lines
// on a page that does not reach that end, lines that are not the nearest past the bound,
// and a side short of its count with no notice, or one that says no line is left while
// the view holds one.
func checkContext(w world, c *countedPager) problems {
	var found problems
	for i, pg := range c.pages {
		window := pg.ranged.Request.Window
		records := pg.joined.Records
		older := 0
		for pg.sent.Before.Lines > 0 && window.Since != nil && older < len(records) && records[older].Timestamp.Before(*window.Since) {
			older++
		}
		newer := 0
		for pg.sent.After.Lines > 0 && window.Until != nil && newer < len(records)-older && records[len(records)-1-newer].Timestamp.After(*window.Until) {
			newer++
		}
		ranged := records[older : len(records)-newer]
		switch {
		case !slices.EqualFunc(ranged, pg.ranged.Records, recordsEqual):
			found.add("page %d: the answer's range is not the range's page", i)
		case !samePage(pg.joined.Page, pg.ranged.Page):
			found.add("page %d: the answer's cursors are not the range's", i)
		case !slices.Equal(pg.joined.Excluded, pg.ranged.Excluded):
			found.add("page %d: the answer's Excluded is not the range's", i)
		}
		excluded := map[InstanceKey]bool{}
		for _, e := range pg.ranged.Excluded {
			excluded[e.Key()] = true
		}
		onCursor := pg.sent.Cursor != nil
		page := pg.ranged.Page
		checkSide(w, excluded, pg, logline.Older, pg.sent.Before.Lines, records[:older],
			window.Since != nil && page.Prev == nil && (!onCursor || pg.ranged.Dir == logline.Older), i, &found)
		checkSide(w, excluded, pg, logline.Newer, pg.sent.After.Lines, records[len(records)-newer:],
			window.Until != nil && page.Next == nil && page.Follow == nil && (!onCursor || pg.ranged.Dir == logline.Newer), i, &found)
	}
	return found
}

// samePage is whether a and b hand out the same cursors.
func samePage(a, b Page) bool {
	same := func(x, y *string) bool { return x == nil && y == nil || sameToken(x, y) }
	return same(a.Prev, b.Prev) && same(a.Next, b.Next) && same(a.Follow, b.Follow)
}

// checkSide checks the side of page i going dir, asked lines of context, that gave got:
// none unless the page reaches that end, else the nearest lines past the bound of the
// instances the view reads, but those excluded, and a padding-short notice where fewer
// than asked.
func checkSide(w world, excluded map[InstanceKey]bool, pg countedPage, dir logline.Direction, asked int, got []logline.Record, reaches bool, i int, found *problems) {
	if asked == 0 {
		return
	}
	var short *Notice
	for _, n := range pg.joined.Notices {
		if n.Code == refusal.CodePaddingShort && n.Dir == dir {
			short = &n
		}
	}
	if !reaches {
		if len(got) > 0 || short == nil {
			found.add("page %d gives %d lines going %s and notice %v, though it does not reach that end", i, len(got), dir, short)
		}
		return
	}
	window := pg.ranged.Request.Window
	var past []lineRef
	for _, in := range w.read(excluded) {
		for j, l := range in.lines {
			if l.readable() && (dir == logline.Older && l.ts.Before(*window.Since) || dir == logline.Newer && l.ts.After(*window.Until)) {
				past = append(past, lineRef{in, j})
			}
		}
	}
	slices.SortFunc(past, func(a, b lineRef) int { return compareKeys(a.key(), b.key()) })
	// The nearest len(got) lines, oldest first.
	var want []lineRef
	if dir == logline.Older {
		want = past[max(0, len(past)-len(got)):]
	} else {
		want = past[:min(len(got), len(past))]
	}
	same := len(want) == len(got)
	for k := 0; same && k < len(got); k++ {
		c := want[k].cursor()
		same = got[k].Timestamp.Equal(c.Timestamp) && got[k].ContainerID == c.ContainerID && got[k].Ordinal == c.Ordinal
	}
	switch {
	case !same:
		found.add("page %d gives %d lines going %s that are not the nearest past the bound", i, len(got), dir)
	case len(got) == asked && short != nil:
		found.add("page %d gives its %d lines going %s, yet says %q", i, asked, dir, short.Message)
	case len(got) < asked && short == nil:
		found.add("page %d gives %d of %d lines going %s and no padding-short notice", i, len(got), asked, dir)
	case short != nil && short.Reason == "" && strings.HasSuffix(short.Message, "line can be read") && len(got) < min(asked, len(past)):
		found.add("page %d says %q, though the view holds %d lines going %s", i, short.Message, len(past), dir)
	}
}

// closeBounds sets each open bound of req, most of the time, on the moment of one of w's
// lines, so a count has lines past it. A bound that comes after the other swaps with it. A
// request with Seen keeps its bounds: it has no count (newCountedPager).
func closeBounds(g gen, w world, req *FetchRequest) {
	if len(req.Seen) > 0 {
		return
	}
	var stamps []time.Time
	for _, in := range w.instances {
		for _, l := range in.lines {
			stamps = append(stamps, l.ts)
		}
	}
	pad := g.from(g.pad)
	if len(stamps) == 0 || pad.chance(0.2) {
		return
	}
	if req.Since == nil {
		req.Since = new(stamps[pad.IntN(len(stamps))])
	}
	if req.Until == nil {
		req.Until = new(stamps[pad.IntN(len(stamps))])
	}
	if req.Since.After(*req.Until) {
		req.Since, req.Until = req.Until, req.Since
	}
}

// Over seeded stable histories, each page of a traversal with lines of context on every
// request is its range's page, which joins as the model's do, with the nearest lines past
// each end on the page that reaches it, whatever the containers, restarts, caps and limits
// (G3, G18, G19).
func TestServiceContextJoinsThePages(t *testing.T) {
	t.Parallel()
	for _, quota := range []struct {
		name  string
		of    func(streams int) kubelet.Quota
		seeds int
	}{
		{"default limits", func(int) kubelet.Quota { return kubelet.DefaultQuota }, 100},
		{"small limits", smallQuota, 50},
	} {
		for seed := range seeds(quota.seeds) {
			t.Run(fmt.Sprintf("%s/%d", quota.name, seed), func(t *testing.T) {
				t.Parallel()
				g := newGen(uint64(seed), everything)
				c := g.stableCase()
				closeBounds(g, c.w, &c.req)
				p := newServicePager(t, c.w, c.now)
				p.svc.set.quota = quota.of(len(c.w.instances))
				counted := newCountedPager(p, g, c.req)
				found := checkStableTraversal(t.Context(), counted, c)
				found = append(found, checkContext(c.w, counted)...)
				if len(found) > 0 {
					t.Errorf("%s, %+v, before %d, after %d:\n%s\n%s", c.name, c.req, counted.before, counted.after, strings.Join(found, "\n"), c.w)
				}
			})
		}
	}
}
