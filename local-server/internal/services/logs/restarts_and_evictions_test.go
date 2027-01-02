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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// In the restart tests A is web-1's first instance and B its restart. While the mirror
// lags, it shows A as the one that runs, though the node serves B's log.

// A page under the lagging mirror reads A and is served B's log. Where A started in an
// earlier second than its line, the page finds the restart and gives nothing. Where A
// started in the second of its line, it cannot, and gives B's line as A's. Either way,
// once the mirror catches up, a new first page gives each line under the instance that
// wrote it (G20).
func TestAFirstPageAfterALaggedRestartGivesEachLineUnderItsInstance(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	for _, tc := range []struct {
		name    string
		started int
		lagged  []int
	}{
		{"the lagged page finds the restart", 2, []int{}},
		{"the lagged page takes B's line for A's", 3, []int{6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedLines(3)...)
			s.Restart(key, stampedLines(6)...)
			f := webMirror(t)
			f.store.Apply(t, web1Started([]int{tc.started}))
			svc, _ := serviceOver(t, f, s)
			req := FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst}
			lagged, err := svc.Fetch(t.Context(), "7", req)
			require.NoError(t, err)
			require.Equal(t, tc.lagged, secondsOf(lagged.Records))

			f.store.Apply(t, web1Started([]int{tc.started, 6}))
			fresh, err := svc.Fetch(t.Context(), "7", req)
			require.NoError(t, err)

			assert.Equal(t, []int{3, 6}, secondsOf(fresh.Records))
			assert.Equal(t, []string{containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)}, instancesOf(fresh.Records))
		})
	}
}

// The runtime lost A's container, so the node serves B's log as the current one and no
// previous one, as a kubelet that finds none of the container's instances does. A page
// under the lagging mirror saves B's line as A's. While B waits to start, the mirror shows
// the restart as ContainerStatusUnknown, with no container and no times; once B runs, it
// shows no last state. The file cannot trim A, but neither page reads A, which the mirror
// no longer names: the first gives nothing, the second B's line once, under B (G20, G25).
func TestAPageAfterTheRuntimeLostAnInstanceGivesNoneOfItsSavedLines(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(6)...)
	f := webMirror(t)
	f.store.Apply(t, web1Started([]int{3}))
	svc, _ := serviceOver(t, f, s)
	req := FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst}
	lagged, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	require.Equal(t, []int{6}, secondsOf(lagged.Records))
	require.Equal(t, []string{containerID("uid-web-1", "app", 0)}, instancesOf(lagged.Records))

	body := waiting(web1Started([]int{3}))
	app := appStatus(body)
	app["restartCount"] = int64(1)
	app["lastState"] = map[string]any{"terminated": map[string]any{"reason": "ContainerStatusUnknown", "exitCode": int64(137)}}
	f.store.Apply(t, body)
	waited, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	assert.Empty(t, waited.Records)

	body = web1Started([]int{3, 6})
	app = appStatus(body)
	app["restartCount"] = int64(0)
	app["lastState"] = map[string]any{}
	f.store.Apply(t, body)
	running, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)

	assert.Equal(t, []int{6}, secondsOf(running.Records))
	assert.Equal(t, []string{containerID("uid-web-1", "app", 1)}, instancesOf(running.Records))
}

// A started in an earlier second than its line, so a page under the lagging mirror finds
// the restart and hands on its cursor. Once the mirror catches up, the pages from the
// cursor miss no line of A or of B (G20).
func TestPagesGoingOnAfterALaggedRestartMissNoLine(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(3)...)
	s.Restart(key, stampedLines(6)...)
	f := webMirror(t)
	f.store.Apply(t, web1Started([]int{2}))
	svc, _ := serviceOver(t, f, s)
	lagged, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst})
	require.NoError(t, err)
	require.NotNil(t, lagged.Page.Next)

	f.store.Apply(t, web1Started([]int{2, 6}))
	records := lagged.Records
	for _, page := range pagesFrom(t, svc, FetchRequest{Cursor: lagged.Page.Next}) {
		records = append(records, page.Records...)
	}

	assert.Equal(t, []int{3, 6}, secondsOf(records))
	assert.Equal(t, []string{containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)}, instancesOf(records))
}

// A started in an earlier second than its line, and the grep rejects B's only line, which
// the node serves a page under the lagging mirror as A's. The page finds the restart
// before the grep sees that line, so it does not take A as read past it: once the mirror
// catches up, the pages from its cursor give A's line (G20).
func TestAGrepThatRejectsALaggedRestartsLinesStillGivesTheLineBeforeIt(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedAt(3*time.Second, "error"))
	s.Restart(key, stampedAt(6*time.Second, "ok"))
	f := webMirror(t)
	f.store.Apply(t, web1Started([]int{2}))
	svc, _ := serviceOver(t, f, s)
	lagged, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, Grep: "error", PageFrom: PageFromFirst})
	require.NoError(t, err)
	require.NotNil(t, lagged.Page.Next)

	f.store.Apply(t, web1Started([]int{2, 6}))
	records := lagged.Records
	for _, page := range pagesFrom(t, svc, FetchRequest{Cursor: lagged.Page.Next}) {
		records = append(records, page.Records...)
	}

	assert.Equal(t, []string{"3s error"}, stamps(records))
}

// The file holds A's lines at 10:00:01 and 10:00:03 apart. A page under the lagging
// mirror reads the gap between them and is served B's log, which is empty. That read
// must not say A's log begins at 10:00:03: with the mirror caught up and the chunk at
// 10:00:01 evicted, a new first page gives every line of A (G19, G21).
func TestAnEmptyReadOfALaggedRestartLeavesNoBeginning(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedLines(1, 2, 3)...)
	f := webMirror(t)
	f.store.Apply(t, web1Started([]int{0}))
	svc, _ := serviceOver(t, f, s)
	req := FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, PageSize: 1}
	first, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)
	require.Equal(t, []int{1}, secondsOf(first.Records))
	evictWeb1(t, svc, f)
	row := seed(t, svc, f, rowOf("web-1", "app"),
		logstore.Fill{Lines: []logstore.Line{{Pos: posAt(time.Second), Message: "1"}}},
		logstore.Fill{Lines: []logstore.Line{{Pos: posAt(3 * time.Second), Message: "3"}}},
	)

	s.Restart(key)
	lagged, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)
	require.Empty(t, lagged.Records)
	f.store.Apply(t, web1Started([]int{0, 6}))
	file := fileOf(t, svc, f)
	chunks := chunksOf(t, file, row)
	require.Len(t, chunks, 2)
	evictChunk(t, file, chunks[0])
	req.PageSize = 0
	fresh, err := svc.Fetch(t.Context(), "7", req)
	require.NoError(t, err)

	assert.Equal(t, []int{1, 2, 3}, secondsOf(fresh.Records))
	assert.Equal(t, []*logline.Gap{nil, nil, nil}, holesOf(fresh.Records))
}

// laggedOnAClockSetBack is the service once a page under the lagging mirror saved B's
// lines at 10:00:03.2 and 10:00:04.8 as A's, and the mirror then caught up: A wrote
// "a" at 10:00:04 and finished at 10:00:05, the clock was set back, and B started at
// 10:00:03. A started in the second of its line, so the page could not tell the
// restart.
func laggedOnAClockSetBack(t *testing.T) *Service {
	t.Helper()
	const key = "prod/web-1/app"
	s := newLogServer()
	s.Add(key, stampedAt(4*time.Second, "a"))
	s.Restart(key, stampedAt(3200*time.Millisecond, "b1"), stampedAt(4800*time.Millisecond, "b2"))
	f := webMirror(t)
	f.store.Apply(t, web1Started([]int{4}))
	svc, _ := serviceOver(t, f, s)
	lagged, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst})
	require.NoError(t, err)
	require.Equal(t, []string{"b1", "b2"}, messagesOf(lagged.Records))
	a := containerID("uid-web-1", "app", 0)
	require.Equal(t, []string{a, a}, instancesOf(lagged.Records))
	body := web1Started([]int{4, 3})
	appStatus(body)["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "2026-10-08T10:00:05Z"
	f.store.Apply(t, body)
	return svc
}

// B's lines were saved as A's, on both sides of A's own line, and a new first page then
// files both instances, each line under its own. The file keeps no claim to have read A
// between B's lines: a page of that stretch gives A's line (G14, G19).
func TestAPageBetweenLinesSavedUnderTheWrongInstanceGivesItsOwnLine(t *testing.T) {
	t.Parallel()
	svc := laggedOnAClockSetBack(t)
	a, b := containerID("uid-web-1", "app", 0), containerID("uid-web-1", "app", 1)
	both, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst})
	require.NoError(t, err)
	require.Equal(t, []string{"b1", "a", "b2"}, messagesOf(both.Records))
	require.Equal(t, []string{b, a, b}, instancesOf(both.Records))

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{
		Scope: web1Scope, PageFrom: PageFromFirst,
		Since: timeAt(3500 * time.Millisecond), Until: timeAt(4500 * time.Millisecond),
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"4s a"}, stamps(page.Records))
	assert.Equal(t, []string{a}, instancesOf(page.Records))
}

// B's lines were saved as A's, and the first page to know of B excludes it. The page
// gives A's line and none of B's, under either instance, though B started before A
// finished (G29).
func TestAnExcludedRestartOnAClockSetBackCannotLeakThroughThePreviousInstance(t *testing.T) {
	t.Parallel()
	svc := laggedOnAClockSetBack(t)
	denied := Exclusion{Stream: webStream.key, Instance: containerID("uid-web-1", "app", 1), Reason: refusal.CodeDenied}

	page, err := svc.Fetch(t.Context(), "7", FetchRequest{
		Scope: web1Scope, PageFrom: PageFromFirst,
		Since: timeAt(3200 * time.Millisecond), Until: timeAt(4800 * time.Millisecond),
		Excluded: []string{denied.Encode()},
	})
	require.NoError(t, err)

	assert.Equal(t, []Exclusion{denied}, page.Excluded)
	assert.Equal(t, []string{"4s a"}, stamps(page.Records))
	assert.Equal(t, []string{containerID("uid-web-1", "app", 0)}, instancesOf(page.Records))
}

// A page ends on x, the first line of its timestamp, and the file holds x alone. The
// node then rotates every line away but the timestamp's last, which it serves at x's
// place. The next page, whether its window ends at the timestamp or is open, gives
// that line with the timestamp's hole. Where the grep rejects the line, no record
// comes later to carry the hole, and the page names it in a notice (G21, G47).
func TestAPageFromALineRotatedAwayAtTheEndOfTheLogReportsIt(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	const ts = 9500 * time.Millisecond
	for _, window := range []struct {
		name  string
		until *time.Time
	}{
		{"until the timestamp", timeAt(ts)},
		{"open", nil},
	} {
		for _, tc := range []struct {
			name, grep string
			records    []string
			holes      []*logline.Gap
			notices    []Notice
		}{
			{"the line is given", "", []string{"y"}, []*logline.Gap{gapOf(ts, ts)}, []Notice{}},
			{"the grep rejects the line", "x", []string{}, nil, []Notice{holeNotice(web1Stream().lineKey(), *gapOf(ts, ts))}},
		} {
			t.Run(window.name+", "+tc.name, func(t *testing.T) {
				t.Parallel()
				s := newLogServer()
				s.Add(key, stampedAt(ts, "x"), stampedAt(ts, "x again"), stampedAt(ts, "y"))
				svc, f := serviceOver(t, sharedMirror(t), s)
				first, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, Grep: tc.grep, PageFrom: PageFromFirst, Until: window.until, PageSize: 1})
				require.NoError(t, err)
				require.Equal(t, []string{"x"}, messagesOf(first.Records))
				evictWeb1(t, svc, f)
				seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{Pos: posAt(ts), Message: "x"}}})

				s.Clear(key)
				s.Add(key, stampedAt(ts, "y"))
				next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
				require.NoError(t, err)

				assert.Equal(t, tc.records, messagesOf(next.Records))
				assert.Equal(t, tc.holes, holesOf(next.Records))
				assert.Equal(t, tc.notices, next.Notices)
				assert.Nil(t, next.Page.Next)
			})
		}
	}
}

// A page ends on a, and the file holds a and, apart, x at a later timestamp. The node
// still serves a, and y at x's place. The next page joins a, so it misses nothing up to
// the timestamp: it gives y in x's place, carrying the hole of the timestamp alone (G21,
// G47).
func TestAPageReachingAHeldLineRotatedAwayGivesTheLineInItsPlaceWithAHole(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	const ts = 9500 * time.Millisecond
	s := newLogServer()
	s.Add(key, stampedAt(time.Second, "a"), stampedAt(ts, "x"), stampedAt(ts, "y"))
	svc, f := serviceOver(t, sharedMirror(t), s)
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, messagesOf(first.Records))
	evictWeb1(t, svc, f)
	seed(t, svc, f, rowOf("web-1", "app"),
		logstore.Fill{Lines: []logstore.Line{{Pos: posAt(time.Second), Message: "a"}}},
		logstore.Fill{Lines: []logstore.Line{{Pos: posAt(ts), Message: "x"}}},
	)

	s.Clear(key)
	s.Add(key, stampedAt(time.Second, "a"), stampedAt(ts, "y"))
	next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)

	assert.Equal(t, []string{"y"}, messagesOf(next.Records))
	assert.Equal(t, []*logline.Gap{gapOf(ts, ts)}, holesOf(next.Records))
	assert.Nil(t, next.Page.Next)
}

// A page ends on a, and the file holds a and, apart, x at a later timestamp, with m
// between them unread. The node then rotates a and m away, and serves x unchanged or y
// at its place. The next page cannot join a, so the stretch from a to the timestamp may
// have held lines: the line it gives there carries the hole (G21, G47).
func TestAPageReachingAHeldLineFromOneRotatedAwayReportsTheStretchBetween(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	const ts = 9500 * time.Millisecond
	for _, tc := range []struct{ name, served string }{
		{"the held line is served", "x"},
		{"another line is served in its place", "y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedAt(time.Second, "a"), stampedAt(5*time.Second, "m"), stampedAt(ts, "x"), stampedAt(ts, "y"))
			svc, f := serviceOver(t, sharedMirror(t), s)
			first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, PageSize: 1})
			require.NoError(t, err)
			require.Equal(t, []string{"a"}, messagesOf(first.Records))
			evictWeb1(t, svc, f)
			seed(t, svc, f, rowOf("web-1", "app"),
				logstore.Fill{Lines: []logstore.Line{{Pos: posAt(time.Second), Message: "a"}}},
				logstore.Fill{Lines: []logstore.Line{{Pos: posAt(ts), Message: "x"}}},
			)

			s.Clear(key)
			s.Add(key, stampedAt(ts, tc.served))
			next, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
			require.NoError(t, err)

			assert.Equal(t, []string{tc.served}, messagesOf(next.Records))
			assert.Equal(t, []*logline.Gap{gapOf(time.Second, ts)}, holesOf(next.Records))
			assert.Empty(t, next.Notices)
		})
	}
}

// Going older, a page ends on z, the third line of its timestamp. The file then drops
// what it read below z, or z too, and the node rotates the first line away, so y and z
// each move up a place. The next page gives the timestamp again, its oldest line
// carrying the hole, and ends the pages: it does not stop where it stood (G19, G47).
func TestAPageGoingOlderFromALineThatMovedGivesItsTimestampAgain(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	const ts = 9500 * time.Millisecond
	for _, tc := range []struct {
		name string
		held []logstore.Fill
	}{
		{"the file holds z alone", []logstore.Fill{{Lines: []logstore.Line{{TS: posAt(ts).TS, Ord: 2, Message: "z"}}}}},
		{"the file holds nothing", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add(key, stampedAt(ts, "x"), stampedAt(ts, "y"), stampedAt(ts, "z"))
			svc, f := serviceOver(t, sharedMirror(t), s)
			last, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromLast, PageSize: 1})
			require.NoError(t, err)
			require.Equal(t, []string{"z"}, messagesOf(last.Records))
			evictWeb1(t, svc, f)
			seed(t, svc, f, rowOf("web-1", "app"), tc.held...)

			s.Clear(key)
			s.Add(key, stampedAt(ts, "y"), stampedAt(ts, "z"))
			older, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: last.Page.Prev})
			require.NoError(t, err)

			assert.Equal(t, []string{"y", "z"}, messagesOf(older.Records))
			assert.Equal(t, []*logline.Gap{gapOf(ts, ts), nil}, holesOf(older.Records))
			assert.Nil(t, older.Page.Prev)
		})
	}
}

// A page goes on from x with one GET to spend, and the node has rotated x away: the GET
// finds another line at its place. The page gives the timestamp as the node serves it
// now and is cut there. w, which it did not reach, comes on the next page (G24, G47).
func TestAPageWhoseLimitsGoOnAReplacedTimestampLeavesTheNextLineDue(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	const ts = 9500 * time.Millisecond
	s := newLogServer()
	s.Add(key, stampedAt(ts, "x"), stampedAt(ts, "y"))
	svc, f := serviceOver(t, sharedMirror(t), s)
	first, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []string{"x"}, messagesOf(first.Records))
	evictWeb1(t, svc, f)
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: []logstore.Line{{Pos: posAt(ts), Message: "x"}}})

	s.Clear(key)
	s.Add(key, stampedAt(ts, "y"), stampedAt(ts, "z"), stampedAt(20*time.Second, "w"))
	svc.set.quota = quotaOf(kubelet.Quota{Gets: 1})
	cut, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)
	assert.Equal(t, []string{"y", "z"}, messagesOf(cut.Records))
	assert.Equal(t, []*logline.Gap{gapOf(ts, ts), nil}, holesOf(cut.Records))
	require.NotNil(t, cut.Page.Next)
	rest, err := svc.Fetch(t.Context(), "7", FetchRequest{Cursor: cut.Page.Next})
	require.NoError(t, err)

	assert.Equal(t, []string{"w"}, messagesOf(rest.Records))
	assert.Equal(t, []*logline.Gap{nil}, holesOf(rest.Records))
}

// web-1 has finished, and the file holds its log with a lost gap, past which the grep
// rejects every line. The tail names the hole in a notice before it ends (G21, G42).
func TestATailNamesAHoleTheGrepHidesBeforeItEnds(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, inPhase(web1At(0), "Succeeded"))
	svc, _ := serviceOver(t, f, newLogServer())
	later := grepped(0, 40, 49)
	later.AtBeginning, later.AtEnd = true, true
	seed(t, svc, f, rowOf("web-1", "app"), grepped(0, 0, 9, 0), later)

	tail, _ := tailOf(t, svc, TailRequest{Sources: web1Scope.Sources, Grep: "ERROR", Since: timeAt(0)})

	assert.Equal(t, []int{0}, secondsOf(takeRecords(t, tail.Frames, 1)))
	assert.Equal(t, TailFrame{Notice: new(holeNotice(web1Stream().lineKey(), *holeFrom(9, 40)))}, takeFrame(t, tail.Frames))
	assert.Equal(t, new(refusal.New(refusal.CodeFinished, "pods/web-1 in prod finished")), takeFrame(t, tail.Frames).Ended)
}
