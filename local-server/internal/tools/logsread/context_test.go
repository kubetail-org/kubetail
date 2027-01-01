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

package logsread

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/internal/logsinput/logsinputtest"
)

// toolOver is the tool over svc and f on the tests' clock, its reads' deadline the test
// binary's.
func toolOver(svc cluster.Service, f Fetcher) *Tool {
	tool := New(svc, f)
	tool.now = func() time.Time { return clock }
	tool.readTimeout = time.Hour
	return tool
}

// stampOf is s seconds past the fixture's first line, as a line prints it.
func stampOf(s int) string { return fmt.Sprintf("2026-10-08T10:00:%02d.000000000Z", s) }

// rangeOf is a webapp call from second since to second until, left open for more keys.
func rangeOf(since, until int) string {
	return webapp + `,"since":"` + stampOf(since) + `","until":"` + stampOf(until) + `"`
}

// linesIn is a read's record lines, past its header.
func linesIn(text string) []string {
	out := []string{}
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, "2026-") {
			out = append(out, line)
		}
	}
	return out
}

// shortIn is a read's padding-short notices, past their code.
func shortIn(text string) []string {
	out := []string{}
	for line := range strings.SplitSeq(text, "\n") {
		if short, ok := strings.CutPrefix(line, "notice: padding-short: "); ok {
			out = append(out, short)
		}
	}
	return out
}

// A moment with lines of context shows the nearest on each side, marked, whether the
// range has a grep or not, which the context is not matched against. The header counts
// them apart from the range's, and the action keeps the counts and every line.
func TestAMomentShowsTheLinesOnEachSide(t *testing.T) {
	t.Parallel()
	for _, grep := range []string{``, `,"grep":"error"`} {
		l := webappLogs(t, "m0", "m1", "m2", "error", "m4", "m5", "m6")

		text, read := readOf(t, l, rangeOf(3, 3)+grep+`,"before":2,"after":2}`)

		assert.Equal(t, []string{
			stampOf(1) + " prod/webapp-a/app [before] m1", stampOf(2) + " prod/webapp-a/app [before] m2", stampOf(3) + " prod/webapp-a/app error",
			stampOf(4) + " prod/webapp-a/app [after] m4", stampOf(5) + " prod/webapp-a/app [after] m5",
		}, linesIn(text))
		header := strings.Split(text, "\n")
		assert.True(t, strings.HasPrefix(header[0], "Read 1 line of deployments/webapp in prod"), header[0])
		assert.Contains(t, header[0], ", with 2 lines before and 2 lines after.")
		assert.Contains(t, header[1], " before=2 after=2 page_from=last page_size=50 ")
		assert.Equal(t, "page: prev=none next=none follow=none", header[2])
		assert.Empty(t, shortIn(text))

		assert.Equal(t, tools.LogsPadding{Lines: 2}, read.Before)
		assert.Equal(t, tools.LogsPadding{Lines: 2}, read.After)
		assert.Len(t, read.Lines, 5)
	}
}

// The result keeps within the inline limit with its tokens whole: the context loses its
// lines farthest from the range, as few as the limit needs, and says so.
func TestContextIsTrimmedToTheInlineLimit(t *testing.T) {
	t.Parallel()
	var msgs []string
	for i := range 40 {
		msgs = append(msgs, fmt.Sprintf("m%d", i))
	}
	l := webappLogs(t, msgs...)
	call := rangeOf(20, 30) + `,"page_from":"first","page_size":2`
	plain, _ := readOf(t, l, call+`}`)
	r := &recorder{Fetcher: l.Logs}
	tool := toolOver(l.Service, r)
	line := func(s int) string { return fmt.Sprintf("%s prod/webapp-a/app [before] m%d", stampOf(s), s) }
	// Room for the range and some of its context, not all 20 lines.
	tool.inlineLimit = len(plain) + contextReserve + 3*len("\n"+line(19))

	text, isError, _ := tool.RunShown(t.Context(), tools.Runtime{ClusterID: "7"}, json.RawMessage(call+`,"before":20}`))

	require.False(t, isError, text)
	assert.LessOrEqual(t, len(text), tool.inlineLimit)
	lines := linesIn(text)
	shown := len(lines) - 2
	require.Positive(t, shown)
	require.Less(t, shown, 20)
	assert.Equal(t, line(20-shown), lines[0])
	assert.Greater(t, len(text)+len("\n"+line(19-shown)), tool.inlineLimit, "one more line would have fit")
	assert.Equal(t, []string{fmt.Sprintf("%d of the 20 lines before the range: %s", shown, noRoom)}, shortIn(text))
	require.Len(t, r.asked, 2, "the range alone, then with its context")
	assert.Equal(t, []int{0, 20}, []int{r.asked[0].Before.Lines, r.asked[1].Before.Lines})
	next, _ := readOf(t, l, `{"cursor":"`+tokenOf(t, text, "next")+`","page_size":2}`)
	assert.Equal(t, []string{"m22", "m23"}, messagesOf(next))
}

// A call refused as too large says its context may be what does not fit.
func TestATooLargeCallWithContextSaysToDropIt(t *testing.T) {
	t.Parallel()
	l := webappLogs(t, "m0", "m1")
	tool := toolOver(l.Service, l.Logs)
	tool.inlineLimit = 200

	text, isError, _ := tool.RunShown(t.Context(), tools.Runtime{ClusterID: "7"}, json.RawMessage(rangeOf(1, 1)+`,"before":1}`))

	assert.True(t, isError)
	assert.JSONEq(t, `{"error":"too-large","message":"`+tooLarge+`, or drop before and after, whose notices need room too"}`, text)
}

// A call passes its counts to the service, beside a cursor too. The request line keeps the
// count of a side not read, for the next call, and the action drops it, since it shows none
// of its lines: the chat's card would mark lines of an open range as padding.
func TestACountIsPrintedAsAskedAndStoredWhereItShows(t *testing.T) {
	t.Parallel()
	l := webappLogs(t, "m0", "m1", "m2", "m3", "m4", "m5")

	text, read := readOf(t, l, rangeOf(1, 4)+`,"page_from":"first","page_size":2,"before":10,"after":1}`)
	assert.Contains(t, text, " before=10 after=1 ")
	assert.Len(t, shortIn(text), 2)
	assert.Equal(t, []tools.LogsPadding{{Lines: 10}, {}}, []tools.LogsPadding{read.Before, read.After})

	text, read = readOf(t, l, `{"cursor":"`+tokenOf(t, text, "next")+`","before":1,"after":1}`)
	assert.Contains(t, text, " before=1 after=1 ")
	assert.Equal(t, []string{"0 of the 1 line before the range: it prints on the page whose prev is none"}, shortIn(text))
	assert.Equal(t, []string{"m3", "m4", "m5"}, []string{read.Lines[0].Message, read.Lines[1].Message, read.Lines[2].Message})
	assert.Equal(t, []tools.LogsPadding{{}, {Lines: 1}}, []tools.LogsPadding{read.Before, read.After})

	text, read = readOf(t, l, webapp+`,"before":2,"after":3}`)
	assert.Contains(t, text, "request: since=open until=open before=2 after=3 page_from=last ")
	assert.Equal(t, []tools.LogsPadding{{}, {}}, []tools.LogsPadding{read.Before, read.After})
}

// rangeLines answers n lines of 400 bytes at req's Since, as many as its page holds.
func rangeLines(req logs.FetchRequest, n int) logs.FetchResponse {
	resp := logs.FetchResponse{Request: req, Dir: logline.Older, Notices: []logs.Notice{}}
	for range min(n, req.PageSize) {
		resp.Records = append(resp.Records, logline.Record{Timestamp: *req.Since, Message: strings.Repeat("x", 400)})
	}
	return resp
}

// A range over the inline limit is read again with fewer lines before any side is read, so
// a side that hangs spends no time the range needs: the call answers the range, each side
// saying it ran out of time, and is not refused as timed-out.
func TestASlowSideKeepsTheRange(t *testing.T) {
	t.Parallel()
	for name, hang := range map[string]fetchCtxFunc{
		"as a side": func(ctx context.Context, _ cluster.ClusterID, req logs.FetchRequest) (logs.FetchResponse, error) {
			<-ctx.Done()
			resp := rangeLines(req, 100)
			resp.Notices = []logs.Notice{
				logs.PaddingShort(logline.Older, 0, req.Before.Lines, "the read ran out of time", refusal.CodeReadFailed),
				logs.PaddingShort(logline.Newer, 0, req.After.Lines, "the read ran out of time", refusal.CodeReadFailed),
			}
			return resp, nil
		},
		"as the whole call": func(ctx context.Context, _ cluster.ClusterID, _ logs.FetchRequest) (logs.FetchResponse, error) {
			<-ctx.Done()
			return logs.FetchResponse{}, ctx.Err()
		},
	} {
		tool := toolOver(logsinputtest.Watching(t), fetchCtxFunc(func(ctx context.Context, id cluster.ClusterID, req logs.FetchRequest) (logs.FetchResponse, error) {
			if req.Before.Lines+req.After.Lines > 0 {
				return hang(ctx, id, req)
			}
			return rangeLines(req, 100), nil
		}))
		tool.readTimeout = time.Millisecond

		text, isError, shown := tool.RunShown(t.Context(), tools.Runtime{ClusterID: "7"}, json.RawMessage(rangeOf(1, 1)+`,"page_size":100,"before":5,"after":5}`))

		require.False(t, isError, "%s: %s", name, text)
		assert.LessOrEqual(t, len(text), tools.InlineLimit, name)
		assert.Greater(t, len(linesIn(text)), 50, name)
		assert.Contains(t, text, " before=5 after=5 ", name)
		assert.Equal(t, []string{"0 of the 5 lines before the range: the read ran out of time", "0 of the 5 lines after the range: the read ran out of time"}, shortIn(text), name)
		assert.Equal(t, []tools.LogsPadding{{}, {}}, []tools.LogsPadding{shown.LogsRead.Before, shown.LogsRead.After}, name)
	}
}

// A range that grew past the inline limit as its context was read is answered as it was
// read alone, its context left out for room.
func TestARangeThatGrewKeepsTheOneThatFit(t *testing.T) {
	t.Parallel()
	text, isError, _ := runOn(t, func(req logs.FetchRequest) (logs.FetchResponse, error) {
		if req.Before.Lines > 0 {
			return rangeLines(req, 100), nil
		}
		return rangeLines(req, 3), nil
	}, rangeOf(1, 1)+`,"page_size":100,"before":5}`)
	require.False(t, isError, text)
	assert.Len(t, linesIn(text), 3)
	assert.Equal(t, []string{"0 of the 5 lines before the range: " + noRoom}, shortIn(text))
}

// A server move as the context is read refuses the call and ends the run.
func TestAServerMoveWithTheContextRefusesTheCall(t *testing.T) {
	t.Parallel()
	text, isError, shown := runOn(t, func(req logs.FetchRequest) (logs.FetchResponse, error) {
		if req.Before.Lines > 0 {
			return logs.FetchResponse{}, cluster.ErrIdentityMismatch
		}
		return rangeLines(req, 1), nil
	}, rangeOf(1, 1)+`,"before":1}`)
	assert.True(t, isError)
	assert.Nil(t, shown)
	assert.JSONEq(t, `{"error":"server-changed"}`, text)
}

// A chat's call reads one server: the range's reread to fit and its context's read are
// pinned to the server its first read met.
func TestAChatsCallRereadsTheServerItFirstRead(t *testing.T) {
	t.Parallel()
	var pinned []string
	text, isError, _ := runOn(t, func(req logs.FetchRequest) (logs.FetchResponse, error) {
		pinned = append(pinned, req.ServerUID)
		resp := rangeLines(req, 100)
		// An unpinned read meets the server the cluster reaches now, another each call.
		if req.ServerUID == "" {
			resp.Request.ServerUID = fmt.Sprint("uid-", len(pinned))
		}
		return resp, nil
	}, rangeOf(1, 1)+`,"page_size":100,"before":1}`)
	require.False(t, isError, text)
	assert.Equal(t, []string{"", "uid-1", "uid-1"}, pinned)
}

// A container the range's read left out that then left the view is not in the response's
// Excluded, but it is the range's exclusion, never one of context alone.
func TestARangeExclusionOutOfTheViewIsNotContextOnly(t *testing.T) {
	t.Parallel()
	web := refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	e := logs.Exclusion{Stream: web, Instance: "containerd://a", Reason: refusal.CodeDenied, Message: "forbidden"}
	text, isError, _ := runOn(t, echo(logs.Notice{Code: refusal.CodeStreamExcluded, Message: "left out", Stream: &web, Exclusion: &e}), rangeOf(1, 1)+`}`)
	require.False(t, isError, text)
	assert.Equal(t, 1, strings.Count(text, "excluded: prod/web-1/app: denied: forbidden"))
	assert.NotContains(t, text, "excluded from context:")
}

// A container only the context's read left out is named with why, though the response's
// Excluded, the range's, does not list it.
func TestAContainerOnlyTheContextLeftOutIsNamed(t *testing.T) {
	t.Parallel()
	web := refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	e := logs.Exclusion{Stream: web, Instance: "containerd://a", Reason: refusal.CodeDenied, Message: "forbidden"}
	text, isError, _ := runOn(t, echo(logs.Notice{Code: refusal.CodeStreamExcluded, Message: "left out", Stream: &web, Exclusion: &e, Dir: logline.Older}), rangeOf(1, 1)+`,"before":1}`)
	require.False(t, isError, text)
	assert.Equal(t, 1, strings.Count(text, "excluded from context: prod/web-1/app: denied: forbidden"))
}

// fetchCtxFunc is a log service that answers each call as the func does.
type fetchCtxFunc func(ctx context.Context, id cluster.ClusterID, req logs.FetchRequest) (logs.FetchResponse, error)

func (f fetchCtxFunc) Fetch(ctx context.Context, id cluster.ClusterID, req logs.FetchRequest) (logs.FetchResponse, error) {
	return f(ctx, id, req)
}

// wide is a service whose page has lines of context and range at one moment each, and
// notices past a header's budget, the newer side's own first.
func wide(req logs.FetchRequest) (logs.FetchResponse, error) {
	resp := logs.FetchResponse{Request: req, Dir: logline.Older}
	if req.After.Lines > 0 {
		resp.Notices = append(resp.Notices, logs.PaddingShort(logline.Newer, 90, req.After.Lines, "the service's reason", ""))
	}
	for i := range 100 {
		resp.Notices = append(resp.Notices, logs.Notice{Code: refusal.CodeStreamSkipped, Message: fmt.Sprintf("%d %s", i, strings.Repeat("n", 100))})
	}
	add := func(at time.Time, n int) {
		for range n {
			resp.Records = append(resp.Records, logline.Record{Timestamp: at, Message: strings.Repeat("x", 80), Stream: logline.StreamKey{PodName: strings.Repeat("p", 200)}})
		}
	}
	add(req.Since.Add(-1), req.Before.Lines)
	add(*req.Since, 1)
	add(req.Until.Add(1), min(req.After.Lines, 90))
	return resp, nil
}

// The widest answer, its notices past their budget, keeps within the inline limit, each
// side with an even share of its room. A trimmed side has one notice, the trim's, in place
// of the service's.
func TestATrimmedAnswerKeepsWithinTheInlineLimit(t *testing.T) {
	t.Parallel()
	text, isError, _ := runOn(t, wide, rangeOf(1, 1)+`,"before":100,"after":100}`)

	require.False(t, isError, text)
	assert.LessOrEqual(t, len(text), tools.InlineLimit)
	before, after := strings.Count(text, " [before] "), strings.Count(text, " [after] ")
	assert.Greater(t, after, 1)
	assert.InDelta(t, before, after, 1)
	room := "the answer has no room for more: lower max_message_bytes or page_size"
	assert.Equal(t, []string{
		fmt.Sprintf("%d of the 100 lines before the range: %s", before, room),
		fmt.Sprintf("%d of the 100 lines after the range: %s", after, room),
	}, shortIn(text))
	assert.Contains(t, text, "more notices left out")
}

// A trim that shortens a side's notice can let a notice past the budget into the header:
// the answer is measured whole, so it still keeps within the inline limit.
func TestATrimThatGrowsTheHeaderKeepsWithinTheInlineLimit(t *testing.T) {
	t.Parallel()
	long := logs.Notice{Code: refusal.CodeStreamSkipped, Message: "the cluster said " + strings.Repeat("e", 1800)}
	text, isError, _ := runOn(t, func(req logs.FetchRequest) (logs.FetchResponse, error) {
		resp := rangeLines(req, 1)
		if req.After.Lines == 0 {
			return resp, nil
		}
		resp.Notices = []logs.Notice{logs.PaddingShort(logline.Newer, 100, 100, strings.Repeat("r", 600), ""), long}
		for range 100 {
			resp.Records = append(resp.Records, logline.Record{Timestamp: req.Until.Add(1), Message: strings.Repeat("y", 400)})
		}
		return resp, nil
	}, rangeOf(1, 1)+`,"after":100}`)

	require.False(t, isError, text)
	assert.LessOrEqual(t, len(text), tools.InlineLimit)
	assert.Contains(t, text, long.Message)
	after := strings.Count(text, " [after] ")
	assert.Equal(t, []string{fmt.Sprintf("%d of the 100 lines after the range: %s", after, noRoom)}, shortIn(text))
}

// A range that grew past the inline limit as its context was read keeps what the read said
// of a side with no lines and of a container only it left out; a side whose lines did not
// fit says so.
func TestARangeThatGrewKeepsWhatEachSideSaid(t *testing.T) {
	t.Parallel()
	web := refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	e := logs.Exclusion{Stream: web, Instance: "containerd://a", Reason: refusal.CodeDenied, Message: "forbidden"}
	text, isError, _ := runOn(t, func(req logs.FetchRequest) (logs.FetchResponse, error) {
		if req.Before.Lines == 0 {
			return rangeLines(req, 3), nil
		}
		resp := rangeLines(req, 100)
		resp.Notices = []logs.Notice{
			logs.PaddingShort(logline.Older, 0, 2, "the read failed: forbidden", refusal.CodeDenied),
			{Code: refusal.CodeStreamExcluded, Message: "left out of the lines before the range alone", Stream: &web, Exclusion: &e, Dir: logline.Older},
		}
		resp.Records = append(resp.Records, logline.Record{Timestamp: req.Until.Add(1), Message: "newer"})
		return resp, nil
	}, rangeOf(1, 1)+`,"page_size":100,"before":2,"after":1}`)

	require.False(t, isError, text)
	assert.Len(t, linesIn(text), 3)
	assert.Equal(t, []string{"0 of the 2 lines before the range: the read failed: forbidden", "0 of the 1 line after the range: " + noRoom}, shortIn(text))
	assert.Contains(t, text, "notice: stream-excluded: left out of the lines before the range alone")
}

// Where the range as first read excluded a container the grown one read, the answer, that
// first range, names it once, as its own exclusion, never as one of its context alone.
func TestARangeThatGrewNamesItsOwnExclusionOnce(t *testing.T) {
	t.Parallel()
	web := refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	e := logs.Exclusion{Stream: web, Instance: "containerd://a", Reason: refusal.CodeDenied, Message: "forbidden"}
	text, isError, _ := runOn(t, func(req logs.FetchRequest) (logs.FetchResponse, error) {
		if req.Before.Lines == 0 {
			resp := rangeLines(req, 3)
			resp.Excluded = []logs.Exclusion{e}
			return resp, nil
		}
		resp := rangeLines(req, 100)
		resp.Notices = []logs.Notice{{Code: refusal.CodeStreamExcluded, Message: "left out of the lines before the range", Stream: &web, Exclusion: &e, Dir: logline.Older}}
		return resp, nil
	}, rangeOf(1, 1)+`,"page_size":100,"before":2}`)

	require.False(t, isError, text)
	assert.Len(t, linesIn(text), 3)
	assert.Equal(t, 1, strings.Count(text, "excluded: prod/web-1/app: denied: forbidden"))
	assert.NotContains(t, text, "excluded from context:")
	assert.NotContains(t, text, "left out of the lines before the range")
}

// Where the range as first read is answered, a side keeps no word of the grown range's
// cursors, which the answer does not hand on: it says there was no room.
func TestARangeThatGrewGivesNoAdviceOnItsCursors(t *testing.T) {
	t.Parallel()
	text, isError, _ := runOn(t, func(req logs.FetchRequest) (logs.FetchResponse, error) {
		if req.After.Lines == 0 {
			return rangeLines(req, 3), nil
		}
		resp := rangeLines(req, 100)
		resp.Page.Next = new("grown")
		resp.Notices = []logs.Notice{logs.PaddingShort(logline.Newer, 0, 1, "lines of the range may lie between: read on with next and send after again", "")}
		return resp, nil
	}, rangeOf(1, 1)+`,"page_size":100,"after":1}`)

	require.False(t, isError, text)
	assert.Len(t, linesIn(text), 3)
	assert.Contains(t, text, "page: prev=none next=none follow=none")
	assert.Equal(t, []string{"0 of the 1 line after the range: " + noRoom}, shortIn(text))
}

// A failed side whose reason does not fit beside a range that fills the answer says there
// was no room, so the answer keeps within the inline limit.
func TestAFailedSideThatDoesNotFitSaysThereWasNoRoom(t *testing.T) {
	t.Parallel()
	reason := "the read failed: " + strings.Repeat("f", 1500)
	text, isError, _ := runOn(t, func(req logs.FetchRequest) (logs.FetchResponse, error) {
		resp := rangeLines(req, 100)
		if req.Before.Lines > 0 {
			resp.Notices = []logs.Notice{logs.PaddingShort(logline.Older, 0, 2, reason, refusal.CodeDenied)}
		}
		return resp, nil
	}, rangeOf(1, 1)+`,"page_size":100,"before":2}`)

	require.False(t, isError, text)
	assert.LessOrEqual(t, len(text), tools.InlineLimit)
	assert.Equal(t, []string{"0 of the 2 lines before the range: " + noRoom}, shortIn(text))
	assert.NotContains(t, text, reason)
}
