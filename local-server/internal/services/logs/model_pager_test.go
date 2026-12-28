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
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// modelPager answers pages from the model, as the contract owes them over a world
// that does not change. It keeps the view and the worldCursor behind each page cursor
// it hands out.
type modelPager struct {
	w       world
	now     time.Time
	cursors map[string]modelCursor
}

// modelCursor is a page cursor of the model: the first page's request, which holds
// the view, and where the traversal stands.
type modelCursor struct {
	view FetchRequest
	cur  worldCursor
}

func newModelPager(w world, now time.Time) *modelPager {
	return &modelPager{w: w, now: now, cursors: map[string]modelCursor{}}
}

func (p *modelPager) Fetch(_ context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
	view, cur := req, firstWorldCursor(req, p.now)
	if req.Cursor != nil {
		c, ok := p.cursors[*req.Cursor]
		if !ok {
			return FetchResponse{}, refusal.New(refusal.CodeCursorInvalid, "the model wrote no such cursor")
		}
		view, cur = c.view, c.cur
	}
	// A page runs its view with its own request's caps (G2).
	ran := view
	ran.Window = copyWindow(view.Window)
	ran.Cursor = req.Cursor
	ran.PageSize = capOf(req.PageSize, DefaultPageSize, MaxPageSize)
	ran.MaxPageBytes = capOf(req.MaxPageBytes, MaxPageBytesCap, MaxPageBytesCap)
	page := p.w.page(ran, cur, p.now)

	// A first line alone over the byte cap is kept, and said (G9).
	notices := []Notice{}
	if len(page.records) == 1 && len(page.records[0].Message) > ran.MaxPageBytes {
		notices = append(notices, Notice{Code: refusal.CodePageByteLimitExceeded, Message: "the first line alone is over the page's byte cap"})
	}
	// A counted Before short of its count is said by the page that finds it: the first
	// going newer, the last going older (G4).
	short := view.Since != nil && view.Before.Lines > len(p.w.sides(view.Window, view.Grep, cur).before)
	if short && (cur.dir == logline.Newer && req.Cursor == nil || cur.dir == logline.Older && !page.more) {
		notices = append(notices, Notice{Code: refusal.CodePaddingShort, Message: "fewer lines lie before since than the padding asks for"})
	}
	return FetchResponse{Request: ran, ResolvedAt: cur.resolvedAt, Records: page.records, Notices: notices, Page: p.cursorsOf(view, cur, page)}, nil
}

// copyWindow is window with moments of its own, so a change to one does not change
// the other.
func copyWindow(window Window) Window {
	if window.Since != nil {
		window.Since = new(*window.Since)
	}
	if window.Until != nil {
		window.Until = new(*window.Until)
	}
	return window
}

// cursorsOf is a page's cursors: on in its direction while lines are due, a Follow in
// place of a Next while the window is live, and the other way only where a line lies
// (G5, G19).
func (p *modelPager) cursorsOf(view FetchRequest, cur worldCursor, page worldPage) Page {
	var out Page
	mint := func(c worldCursor) *string {
		token := fmt.Sprintf("model-%d", len(p.cursors)+1)
		p.cursors[token] = modelCursor{view, c}
		return &token
	}
	// back reads the other way from the page's first line. An empty page stands past
	// every line, so its way back starts at the window's far end.
	back := worldCursor{dir: cur.dir.Back(), resolvedAt: cur.resolvedAt, excluded: cur.excluded}
	if len(page.records) > 0 {
		back.last = p.firstDue(view, cur)
	}
	ahead := p.w.page(view, back, p.now)
	switch {
	case page.more && cur.dir == logline.Newer:
		out.Next = mint(page.next)
	case page.more:
		out.Prev = mint(page.next)
	case cur.dir == logline.Newer && page.live:
		out.Follow = mint(page.next)
	}
	switch {
	case len(ahead.records) > 0 && back.dir == logline.Older:
		out.Prev = mint(back)
	case len(ahead.records) > 0 && back.dir == logline.Newer:
		out.Next = mint(back)
	case back.dir == logline.Newer && ahead.live:
		out.Follow = mint(back)
	}
	return out
}

// firstDue is the place of the first line a page of view at cur gives.
func (p *modelPager) firstDue(view FetchRequest, cur worldCursor) *lineKey {
	lines := p.w.sides(view.Window, view.Grep, cur).eligible()
	if cur.dir == logline.Older {
		slices.Reverse(lines)
	}
	for _, l := range lines {
		if cur.last == nil || beyond(l.key(), *cur.last, cur.dir) {
			return new(l.key())
		}
	}
	return nil
}

// cursorNames is the cursors a page sets, by name.
func cursorNames(page Page) []string {
	var out []string
	for _, c := range []struct {
		name  string
		token *string
	}{{"follow", page.Follow}, {"next", page.Next}, {"prev", page.Prev}} {
		if c.token != nil {
			out = append(out, c.name)
		}
	}
	return out
}

// The model's pager hands out a Next while lines are due, a Follow at a live
// window's end and a Prev where an older line lies, and keeps them apart (G5, G19).
func TestTheModelsPagerHandsOutCursors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		req  FetchRequest
		want [][]string
	}{
		{"forward, closed", FetchRequest{Until: timeAt(time.Minute), PageSize: 3}, [][]string{{"next"}, {"prev"}}},
		{"forward, live", FetchRequest{PageSize: 3}, [][]string{{"next"}, {"follow", "prev"}}},
		{"backward, closed", FetchRequest{Until: timeAt(time.Minute), PageFrom: PageFromLast, PageSize: 3}, [][]string{{"prev"}, {"next"}}},
		{"backward, live", FetchRequest{PageFrom: PageFromLast, PageSize: 3}, [][]string{{"follow", "prev"}, {"next"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newModelPager(webWorld(), at(time.Minute))
			var got [][]string
			req := tc.req
			for range 2 {
				resp, err := p.Fetch(t.Context(), "", req)
				require.NoError(t, err)
				got = append(got, cursorNames(resp.Page))
				req = FetchRequest{Cursor: resp.Page.Next}
				if tc.req.PageFrom == PageFromLast {
					req.Cursor = resp.Page.Prev
				}
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// A cursor back reads the lines before its page, newest last.
func TestTheModelsPagerReadsBackFromAPage(t *testing.T) {
	t.Parallel()
	p := newModelPager(webWorld(), at(time.Minute))
	first, err := p.Fetch(t.Context(), "", FetchRequest{Until: timeAt(time.Minute), PageSize: 3})
	require.NoError(t, err)
	second, err := p.Fetch(t.Context(), "", FetchRequest{Cursor: first.Page.Next})
	require.NoError(t, err)
	require.Equal(t, []string{"12s d"}, stamps(second.Records))
	back, err := p.Fetch(t.Context(), "", FetchRequest{Cursor: second.Page.Prev, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, []string{"3s c", "5s b"}, stamps(back.Records))
	assert.Equal(t, []string{"next", "prev"}, cursorNames(back.Page))
}

// The model's pager keeps a first line alone over the byte cap, and says so (G9).
func TestTheModelsPagerSaysAFirstLineIsOverTheCap(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0, served(0, "aaaa"), served(time.Second, "b"), served(2*time.Second, "cccc"))}}
	for _, tc := range []struct {
		from PageFrom
		want []string
	}{
		{PageFromFirst, []string{"0s aaaa"}},
		{PageFromLast, []string{"2s cccc"}},
	} {
		resp, err := newModelPager(w, at(time.Minute)).Fetch(t.Context(), "", FetchRequest{PageFrom: tc.from, MaxPageBytes: 2})
		require.NoError(t, err)
		assert.Equal(t, tc.want, stamps(resp.Records))
		require.Len(t, resp.Notices, 1, tc.from)
		assert.Equal(t, refusal.CodePageByteLimitExceeded, resp.Notices[0].Code)
	}
	resp, err := newModelPager(w, at(time.Minute)).Fetch(t.Context(), "", FetchRequest{MaxPageBytes: 5})
	require.NoError(t, err)
	assert.Equal(t, []string{"0s aaaa", "1s b"}, stamps(resp.Records))
	assert.Empty(t, resp.Notices)
}

// The model's pager echoes the view with its request's caps filled, and refuses a
// cursor it did not write (G2).
func TestTheModelsPagerEchoesItsRequestAsItRan(t *testing.T) {
	t.Parallel()
	p := newModelPager(webWorld(), at(time.Hour))
	since := at(0)
	resp, err := p.Fetch(t.Context(), "", FetchRequest{Since: &since, Grep: "a"})
	require.NoError(t, err)
	assert.Equal(t, "a", resp.Request.Grep)
	assert.Equal(t, DefaultPageSize, resp.Request.PageSize)
	assert.Equal(t, MaxPageBytesCap, resp.Request.MaxPageBytes)
	*resp.Request.Since = at(time.Minute)
	assert.Equal(t, at(0), since)

	_, err = p.Fetch(t.Context(), "", FetchRequest{Cursor: new("other")})
	r, ok := refusal.As(err)
	require.True(t, ok)
	assert.Equal(t, refusal.CodeCursorInvalid, r.Code)
}
