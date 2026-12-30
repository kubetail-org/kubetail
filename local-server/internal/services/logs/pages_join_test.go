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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// Over stable history, the pages of a traversal hold exactly the model's records,
// once each, in G11's order, whatever the page size and byte cap (G18, G19).
func TestPagesJoinWithoutLossOrRepeat(t *testing.T) {
	t.Parallel()
	for seed := range seeds(300) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			c := newGen(uint64(seed), everything).stableCase()
			if found := checkStableTraversal(t.Context(), newModelPager(c.w, c.now), c); len(found) > 0 {
				t.Errorf("%s, %+v:\n%s\n%s", c.name, c.req, strings.Join(found, "\n"), c.w)
			}
		})
	}
}

// The service's pages of stable history join as the model's do (G18, G19).
func TestServicePagesJoinWithoutLossOrRepeat(t *testing.T) {
	t.Parallel()
	for seed := range seeds(100) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			c := newGen(uint64(seed), built).stableCase()
			if found := checkStableTraversal(t.Context(), newServicePager(t, c.w, c.now), c); len(found) > 0 {
				t.Errorf("%s, %+v:\n%s\n%s", c.name, c.req, strings.Join(found, "\n"), c.w)
			}
		})
	}
}

// The service's pages of stable history join as the model's do with a follow open on
// one container: a page answers at the follow's stretch from what it saved (G18, G19,
// step 12, case 19).
func TestServicePagesJoinWithAFollowOpen(t *testing.T) {
	t.Parallel()
	for seed := range seeds(100) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			c := newGen(uint64(seed), built).stableCase()
			p := newServicePager(t, c.w, c.now)
			if !p.followOne(t, c.w) {
				t.Skip("no container runs")
			}
			if found := checkStableTraversal(t.Context(), p, c); len(found) > 0 {
				t.Errorf("%s, %+v:\n%s\n%s", c.name, c.req, strings.Join(found, "\n"), c.w)
			}
		})
	}
}

// smallQuota is limits small enough to cut most pages of a seeded world of streams
// instances: a stream's GETs and bytes, the query's bytes and the windows a few lines
// each. Its second is the default, so no seeded line is too loud. Its query sizes
// each instance's first window at least MinWindow, as the default's does for the
// most instances a view reads, even on a first page that keeps a share for its
// padding: a first window under MinWindow reads only its one-second window, and a
// long quiet range takes a page a second.
func smallQuota(streams int) kubelet.Quota {
	q := kubelet.Quota{
		Second: kubelet.DefaultQuota.Second, Stream: 2 << 10, Gets: 4, Query: 4 << 10,
		Window: 1 << 10, MinWindow: 64, Part: 64,
	}
	q.Query = max(q.Query, 2*4*q.MinWindow*int64(streams))
	return q
}

// Under limits that cut most pages, the service's pages of stable history still join
// as the model's do: a cut page is short, and the next reads on (G18, G19, G24).
func TestServicePagesJoinUnderSmallLimits(t *testing.T) {
	t.Parallel()
	for seed := range seeds(50) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			c := newGen(uint64(seed), built).stableCase()
			p := newServicePager(t, c.w, c.now)
			p.svc.set.quota = smallQuota(len(c.w.instances))
			if found := checkStableTraversal(t.Context(), p, c); len(found) > 0 {
				t.Errorf("%s, %+v:\n%s\n%s", c.name, c.req, strings.Join(found, "\n"), c.w)
			}
		})
	}
}

// checkStableTraversal pages c through p to the end of its window and answers what
// broke the rules of stable history: a line lost, repeated or out of order, a page
// over its caps, a request echoed wrong, a cursor that does not move or is missing
// either way, or a notice the page does not owe. A first page that says a limit or a
// loud second cut its counted padding behind may leave out that padding's farthest
// lines, and only those (G3).
func checkStableTraversal(ctx context.Context, p pager, c stableCase) problems {
	var found problems
	first := firstWorldCursor(c.req, c.now)
	s := c.w.sides(c.req.Window, c.req.Grep, first)
	// held is the lines the caller has (Seen), which lie behind the first page.
	var want []logline.Record
	held := 0
	for _, l := range s.eligible() {
		if first.due(l) {
			want = append(want, c.w.record(l, s))
		} else {
			held++
		}
	}
	// A Seen entry places an instance the view reads where the range holds it (G33).
	placed := slices.ContainsFunc(c.w.read(first.excluded), func(in *instance) bool {
		_, ok := first.positions[in.key()]
		return ok
	})
	dir, way, wayBack := logline.Newer, "Next", "Prev"
	if c.req.PageFrom == PageFromLast {
		dir, way, wayBack = logline.Older, "Prev", "Next"
		slices.Reverse(want)
	}
	live := c.w.firstPage(c.req, c.now).live
	// A counted Before that finds fewer lines than it asks for is said once (G4).
	short := c.req.Since != nil && c.req.Before.Lines > len(s.before)
	saidShort := 0
	// count is the lines of padding the first page reads behind its bound, and behind
	// those the view holds, farthest first, as want begins.
	count, behind := c.req.Before.Lines, s.before
	if dir == logline.Older {
		count, behind = c.req.After.Lines, s.after
	}
	saidCut := 0

	// A page may find no line and still move on (G19), so a traversal can take more
	// pages than it gives lines. The fuse is the test's, generous over the lines the
	// world holds.
	fuse := 100
	for _, in := range c.w.instances {
		fuse += 4 * len(in.lines)
	}
	// The pager gets a request of its own: one that changes its moments changes none
	// of the check's.
	req := c.req
	req.Window = copyWindow(req.Window)
	var got []logline.Record
	seen := map[string]bool{}
	for pages := 0; ; pages++ {
		if pages == fuse {
			found.add("the traversal does not end within the test's fuse of %d pages (G19)", fuse)
			return found
		}
		resp, err := p.Fetch(ctx, "", req)
		if err != nil {
			found.add("page %d: %v", pages, err)
			return found
		}
		checkCaps(req, resp, &found)
		checkRan(c.req, req, c.now, resp, &found)
		for _, n := range resp.Notices {
			if !paddingCutBy(n) {
				if n.Code == refusal.CodePaddingShort {
					saidShort++
				}
				continue
			}
			saidCut++
			if pages > 0 || count == 0 {
				found.add("page %d says %s: %s, though no counted padding behind its first page was read (G3)", pages, n.Code, n.Message)
			}
		}

		next, back := resp.Page.Next, resp.Page.Prev
		if dir == logline.Older {
			next, back = back, next
		}
		// Going older, the first page holds the way back to the live edge (G5).
		switch {
		case !live && resp.Page.Follow != nil:
			found.add("page %d of a closed window sets Follow (G5)", pages)
		case resp.Page.Next != nil && resp.Page.Follow != nil:
			found.add("page %d sets both Next and Follow (G5)", pages)
		case live && dir == logline.Older && pages == 0 && resp.Page.Follow == nil:
			found.add("the first page of a live window sets no Follow (G5)")
		case live && dir == logline.Newer && next == nil && resp.Page.Follow == nil:
			found.add("the last page of a live window sets no Follow (G5)")
		// A first page whose Seen places an instance may hand on a way back, and must
		// where the caller's lines lie, but for a live window's newest page, whose way
		// back is its Follow.
		case pages == 0 && back != nil && !placed:
			found.add("the first page sets %s, though it starts at its window's end (G19)", wayBack)
		case pages == 0 && back == nil && held > 0 && !(live && dir == logline.Older):
			found.add("the first page sets no %s, though the caller's lines lie that way (G19, G33)", wayBack)
		case len(got) > 0 && back == nil:
			found.add("page %d sets no %s, though lines it passed lie that way (G19)", pages, wayBack)
		}
		for _, token := range []*string{resp.Page.Prev, resp.Page.Next} {
			if token != nil && req.Cursor != nil && *token == *req.Cursor {
				found.add("page %d hands back the cursor it was given (G19)", pages)
			}
		}
		if prev := resp.Page.Prev; prev != nil && (sameToken(prev, resp.Page.Next) || sameToken(prev, resp.Page.Follow)) {
			found.add("page %d hands out one cursor both ways (G19)", pages)
		}

		records := slices.Clone(resp.Records)
		if dir == logline.Older {
			slices.Reverse(records)
		}
		got = append(got, records...)
		if next == nil {
			break
		}
		if seen[*next] {
			found.add("page %d hands back a %s already given (G19)", pages, way)
			return found
		}
		seen[*next] = true
		req = c.then[pages%len(c.then)]
		req.Cursor = next
	}
	// A cut padding leaves out its farthest lines: those before the traversal's first
	// line, or all of the padding.
	cut := 0
	for saidCut > 0 && cut < len(behind) && (len(got) == 0 || !recordsEqual(got[0], want[cut])) {
		cut++
	}
	switch {
	case saidCut > 1:
		found.add("the traversal says its padding was cut %d times, want at most 1 (G3)", saidCut)
	case saidCut == 1 && cut == 0 && len(behind) == count:
		found.add("the traversal says its padding was cut, yet gives its farthest line (G3)")
	}
	sameRecords(got, want[cut:], &found)
	// A cut said in place of a short Before stands for it: the read never reached the
	// view's oldest line.
	if want := map[bool]int{true: 1}[short && !(saidCut > 0 && dir == logline.Newer)]; saidShort != want {
		found.add("the traversal says padding-short %d times, want %d (G4)", saidShort, want)
	}
	return found
}

// paddingCutBy is whether n says a first page's counted padding was cut short of its
// count: padding-short for a limit, or a loud second (G3, G23, G24).
func paddingCutBy(n Notice) bool {
	return n.Code == refusal.CodePaddingShort && n.Reason != "" ||
		n.Code == refusal.CodeStreamSkipped && n.Reason == refusal.CodeTooLoud
}

func sameToken(a, b *string) bool { return a != nil && b != nil && *a == *b }

// The generator makes each hard case, and only what is built.
func TestTheGeneratorMakesTheHardCases(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for seed := range 200 {
		seen[newGen(uint64(seed), everything).stableCase().name] = true
	}
	assert.Len(t, seen, 3, "random worlds and each hard case")

	for seed := range 50 {
		c := newGen(uint64(seed), features{}).stableCase()
		assert.Len(t, c.w.instances, 1, "seed %d: several containers with one built", seed)
		assert.NotEqual(t, PageFromLast, c.req.PageFrom, "seed %d", seed)
		assert.False(t, c.w.firstPage(c.req, c.now).live, "seed %d: a live window with none built", seed)
		assert.Zero(t, c.req.Before, "seed %d: padding with none built", seed)
		assert.Zero(t, c.req.After, "seed %d: padding with none built", seed)
		assert.Empty(t, c.req.Seen, "seed %d: Seen with none built", seed)
		assert.Empty(t, c.req.Excluded, "seed %d: Excluded with none built", seed)
		for _, in := range c.w.instances {
			assert.False(t, in.restarts > 0 || in.podGone || in.previousOnly || in.waiting, "seed %d: a restart with none built", seed)
		}
	}
}

// The generator makes each history of instances a view meets: a container that
// restarted once or twice, one waiting to start again, a source of the previous
// instance alone, and a deleted pod of a name of its own or of a living pod's (G20).
func TestTheGeneratorMakesEveryHistoryOfInstances(t *testing.T) {
	t.Parallel()
	made := map[string]bool{}
	for seed := range 200 {
		w := newGen(uint64(seed), everything).stableCase().w
		living := map[string]bool{}
		for _, in := range w.instances {
			if !in.podGone {
				living[in.Namespace+"/"+in.PodName] = true
			}
		}
		for _, in := range w.instances {
			named := living[in.Namespace+"/"+in.PodName]
			for history, is := range map[string]bool{
				"one restart":                          in.restarts == 1,
				"two restarts":                         in.restarts == 2,
				"waiting to start again":               in.waiting,
				"the previous instance alone":          in.previousOnly,
				"a deleted pod":                        in.podGone && !named,
				"a deleted pod of a living pod's name": in.podGone && named,
			} {
				made[history] = made[history] || is
			}
		}
	}
	assert.Len(t, made, 6)
	for history, was := range made {
		assert.True(t, was, history)
	}
}

// Without live windows built, the generator closes every window: a counted After the
// view's lines fill, the lines of the instances a request excludes left out (G5).
func TestTheGeneratorClosesEveryWindowWithoutLive(t *testing.T) {
	t.Parallel()
	closed := everything
	closed.live = false
	for seed := range seeds(2000) {
		c := newGen(uint64(seed), closed).stableCase()
		assert.False(t, c.w.firstPage(c.req, c.now).live, "seed %d: a live window with none built\n%v%+v", seed, c.w, c.req)
	}
}

// stallingPager answers its first stalls continuations with no line, the way back its
// real page has, and a fresh cursor that reads the same page again: a page that
// found no line and moved on.
type stallingPager struct {
	pager
	stalls int
	// held is the real cursor behind each cursor a stall handed out, and older
	// whether a cursor reads toward older lines.
	held  map[string]*string
	older map[string]bool
}

func newStallingPager(p pager, stalls int) *stallingPager {
	return &stallingPager{pager: p, stalls: stalls, held: map[string]*string{}, older: map[string]bool{}}
}

func (s *stallingPager) Fetch(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
	sent := req.Cursor
	if sent != nil {
		if real, ok := s.held[*sent]; ok {
			req.Cursor = real
		}
	}
	resp, err := s.pager.Fetch(ctx, id, req)
	if err != nil {
		return resp, err
	}
	if resp.Page.Prev != nil {
		s.older[*resp.Page.Prev] = true
	}
	if s.stalls == 0 || sent == nil {
		return resp, nil
	}
	s.stalls--
	again := fmt.Sprintf("stall-%d", s.stalls)
	s.held[again], s.older[again] = req.Cursor, s.older[*sent]
	stalled := FetchResponse{Request: resp.Request, ResolvedAt: resp.ResolvedAt, Notices: []Notice{}, Page: Page{Next: &again, Prev: resp.Page.Prev}}
	if s.older[*sent] {
		stalled.Page = Page{Prev: &again, Next: resp.Page.Next}
	}
	return stalled, nil
}

// The stable check passes empty pages that move on, and a traversal that never ends
// runs the test's fuse out (G19).
func TestTheStableCheckBoundsEmptyPages(t *testing.T) {
	t.Parallel()
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		c := stableCase{w: webWorld(), req: FetchRequest{Until: timeAt(time.Minute), PageSize: 1, PageFrom: from}, now: at(time.Hour), then: []FetchRequest{{PageSize: 1}}}
		p := newStallingPager(newModelPager(c.w, c.now), 5)
		assert.Empty(t, checkStableTraversal(t.Context(), p, c), from)
		assert.Zero(t, p.stalls, from)

		p = newStallingPager(newModelPager(c.w, c.now), 1<<30)
		assert.True(t, checkStableTraversal(t.Context(), p, c).has("does not end within the test's fuse"), from)
	}
}

// The stable check fails a pager that breaks a rule, and passes one that keeps them:
// each case is a request over one small world, a hook that changes its pages, and the
// problem the check must find, "" for none. A seeded test that cannot fail checks
// nothing.
func TestTheStableCheckCatchesABrokenPager(t *testing.T) {
	t.Parallel()
	closed := FetchRequest{Until: timeAt(time.Minute), PageSize: 2}
	fromLast := FetchRequest{Until: timeAt(time.Minute), PageSize: 2, PageFrom: PageFromLast}
	open := FetchRequest{PageSize: 2}
	onPage := func(page int, change func(a answer)) func(answer) {
		return func(a answer) {
			if a.page == page {
				change(a)
			}
		}
	}
	// padded's first page holds its two lines of Before, 0s a and 3s c; shortBefore's
	// view holds one line of the three its Before asks for; paddedFromLast's first page
	// holds its two lines of After, 5s b and 12s d.
	padded := FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 2}, PageSize: 2}
	shortBefore := FetchRequest{Since: timeAt(time.Second), Until: timeAt(time.Minute), Before: Padding{Lines: 3}, PageSize: 2}
	paddedFromLast := FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 2}, PageFrom: PageFromLast, PageSize: 2}
	loud := Notice{Code: refusal.CodeStreamSkipped, Message: "loud", Reason: refusal.CodeTooLoud}
	// cut keeps what keep picks of page's lines and adds the notices said.
	cut := func(page int, keep func([]logline.Record) []logline.Record, said ...Notice) func(answer) {
		return onPage(page, func(a answer) {
			a.Records = keep(a.Records)
			a.Notices = append(a.Notices, said...)
		})
	}
	all := func(r []logline.Record) []logline.Record { return r }
	notFirst := func(r []logline.Record) []logline.Record { return r[1:] }
	for _, tc := range []struct {
		name string
		req  FetchRequest
		// then is the size of the pages after the first: the first's, with none.
		then   int
		before func(*FetchRequest)
		after  func(answer)
		want   string
	}{
		{name: "from the start", req: closed},
		{name: "from the end", req: fromLast},
		{name: "a live window from the start", req: open},
		{name: "a live window from the end", req: FetchRequest{PageSize: 2, PageFrom: PageFromLast}},
		{name: "a grep", req: FetchRequest{Until: timeAt(time.Minute), Grep: "[bd]", PageSize: 1}},
		{
			name: "a line dropped", req: closed,
			after: onPage(0, func(a answer) { a.Records = a.Records[1:] }),
			want:  "record 0 is",
		},
		{
			name: "the last line dropped", req: closed,
			after: onPage(1, func(a answer) { a.Records = a.Records[:1] }),
			want:  "the traversal ends after 3 records",
		},
		{
			name: "a line repeated", req: closed,
			after: onPage(1, func(a answer) { a.Records = append(a.Records, a.Records[1]) }),
			want:  "past the last line it owes",
		},
		{
			name: "two lines swapped", req: closed,
			after: onPage(0, func(a answer) { a.Records[0], a.Records[1] = a.Records[1], a.Records[0] }),
			want:  "record 0 is",
		},
		{
			name: "from the end, two lines swapped", req: fromLast,
			after: onPage(0, func(a answer) { a.Records[0], a.Records[1] = a.Records[1], a.Records[0] }),
			want:  "record 0 is",
		},
		{
			name: "a line the grep rejects", req: FetchRequest{Until: timeAt(time.Minute), Grep: "[bd]", PageSize: 2},
			before: func(req *FetchRequest) { req.Grep = "" },
			after:  func(a answer) { a.Request.Grep = "[bd]" },
			want:   "record 0 is",
		},
		{
			name: "a line outside the window", req: FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(time.Minute), PageSize: 2},
			before: func(req *FetchRequest) { req.Since = nil },
			after:  func(a answer) { a.Request.Since = timeAt(4 * time.Second) },
			want:   "record 0 is",
		},
		{
			name: "another message", req: closed,
			after: onPage(0, func(a answer) { a.Records[0].Message = "z" }),
			want:  "record 0 is",
		},
		{
			name: "another stream", req: closed,
			after: onPage(0, func(a answer) { a.Records[0].Stream.PodName = "web-9" }),
			want:  "record 0 is",
		},
		{
			name: "a hole on a record", req: closed,
			after: onPage(0, func(a answer) { a.Records[1].Gap = &logline.Gap{After: at(0), Before: at(time.Second)} }),
			want:  "record 1 is",
		},
		{
			name: "a page over its size", req: closed,
			before: func(req *FetchRequest) { req.PageSize = 3 },
			after:  func(a answer) { a.Request.PageSize = 2 },
			want:   "a page holds 3 lines, over its size 2",
		},
		{
			name: "the first page's size kept", req: closed, then: 1,
			before: func(req *FetchRequest) { req.PageSize = 2 },
			after:  func(a answer) { a.Request.PageSize = a.sent.PageSize },
			want:   "a page holds 2 lines, over its size 1",
		},
		{
			name: "a page over its byte cap", req: FetchRequest{Until: timeAt(time.Minute), MaxPageBytes: 1},
			before: func(req *FetchRequest) { req.MaxPageBytes = 2 },
			after:  func(a answer) { a.Request.MaxPageBytes = 1 },
			want:   "a page's messages sum to 2 bytes, over its cap 1 (G9)",
		},
		{
			name: "a first line over the byte cap, not said", req: closed,
			after: func(a answer) {
				a.Records = a.Records[:1]
				a.Records[0].Message = strings.Repeat("x", MaxPageBytesCap+1)
			},
			want: "over the byte cap true says so 0 times (G9)",
		},
		{
			name: "the byte cap said of a page under it", req: closed,
			after: func(a answer) { a.Notices = append(a.Notices, Notice{Code: refusal.CodePageByteLimitExceeded}) },
			want:  "over the byte cap false says so 1 times (G9)",
		},
		{
			name: "another notice", req: closed,
			after: func(a answer) {
				a.Notices = append(a.Notices, Notice{Code: refusal.CodeStreamSkipped, Message: "skipped"})
			},
			want: "a page says stream-skipped: skipped",
		},
		{
			name: "notices that are nil", req: closed,
			after: func(a answer) { a.Notices = nil },
			want:  "a page's notices are nil",
		},
		{
			name: "another grep echoed", req: closed,
			after: func(a answer) { a.Request.Grep = "x" },
			want:  "a page ran with the grep",
		},
		{
			name: "another window echoed", req: closed,
			after: func(a answer) { a.Request.Until = timeAt(time.Hour) },
			want:  "a page is resolved at",
		},
		{
			name: "another clock", req: closed,
			after: func(a answer) { a.ResolvedAt = at(0) },
			want:  "a page is resolved at",
		},
		{
			name: "the default size not filled", req: FetchRequest{Until: timeAt(time.Minute)},
			after: func(a answer) { a.Request.PageSize = 0 },
			want:  "a page ran as 0 lines",
		},
		{
			name: "a Follow on a closed window", req: closed,
			after: onPage(1, func(a answer) { a.Page.Follow = new("follow") }),
			want:  "page 1 of a closed window sets Follow (G5)",
		},
		{
			name: "Next and Follow", req: open,
			after: onPage(0, func(a answer) { a.Page.Follow = new("follow") }),
			want:  "page 0 sets both Next and Follow (G5)",
		},
		{
			name: "no Follow at a live window's end", req: open,
			after: onPage(1, func(a answer) { a.Page.Follow = nil }),
			want:  "the last page of a live window sets no Follow (G5)",
		},
		{
			name: "from the end, no Follow on the first page", req: FetchRequest{PageSize: 2, PageFrom: PageFromLast},
			after: onPage(0, func(a answer) { a.Page.Follow = nil }),
			want:  "the first page of a live window sets no Follow (G5)",
		},
		{
			name: "a Prev on the first page", req: closed,
			after: onPage(0, func(a answer) { a.Page.Prev = new("prev") }),
			want:  "the first page sets Prev",
		},
		{
			name: "from the end, a Next on the first page", req: fromLast,
			after: onPage(0, func(a answer) { a.Page.Next = new("next") }),
			want:  "the first page sets Next",
		},
		{
			name: "no Prev past the first page", req: closed,
			after: onPage(1, func(a answer) { a.Page.Prev = nil }),
			want:  "page 1 sets no Prev",
		},
		{
			name: "from the end, no Next past the first page", req: fromLast,
			after: onPage(1, func(a answer) { a.Page.Next = nil }),
			want:  "page 1 sets no Next",
		},
		{
			name: "the cursor it was given, handed back", req: FetchRequest{Until: timeAt(time.Minute), PageSize: 1},
			after: onPage(1, func(a answer) { a.Page.Next = a.sent.Cursor }),
			want:  "page 1 hands back the cursor it was given (G19)",
		},
		{
			name: "a Next given before", req: FetchRequest{Until: timeAt(time.Minute), PageSize: 1},
			after: func() func(answer) {
				var first *string
				return func(a answer) {
					switch a.page {
					case 0:
						first = a.Page.Next
					case 2:
						a.Page.Next = first
					}
				}
			}(),
			want: "page 2 hands back a Next already given (G19)",
		},
		{
			name: "one cursor both ways", req: FetchRequest{Until: timeAt(time.Minute), PageSize: 1},
			after: onPage(1, func(a answer) { a.Page.Prev = a.Page.Next }),
			want:  "page 1 hands out one cursor both ways (G19)",
		},
		{name: "a padding a limit cuts", req: padded, after: cut(0, notFirst, limitCut)},
		{name: "a padding a loud second cuts", req: padded, after: cut(0, notFirst, loud)},
		{name: "a padding cut to none", req: padded, after: cut(0, func([]logline.Record) []logline.Record { return nil }, limitCut)},
		{
			name: "from the end, a padding a limit cuts", req: paddedFromLast,
			after: cut(0, func(r []logline.Record) []logline.Record { return r[:1] }, limitCut),
		},
		{name: "a padding line lost, not said", req: padded, after: cut(0, notFirst), want: "record 0 is"},
		{
			name: "a cut padding without its nearest line", req: padded,
			after: cut(0, func(r []logline.Record) []logline.Record { return r[:1] }, limitCut),
			want:  "record 1 is",
		},
		{
			name: "a cut padding and a range line lost", req: padded,
			after: func(a answer) {
				cut(0, notFirst, limitCut)(a)
				cut(1, notFirst)(a)
			},
			want: "record 1 is",
		},
		{name: "a cut said of a full padding", req: padded, after: cut(0, all, limitCut), want: "yet gives its farthest line (G3)"},
		{name: "a cut said twice", req: padded, after: cut(0, notFirst, limitCut, loud), want: "was cut 2 times"},
		{name: "a cut said past the first page", req: padded, after: cut(1, all, limitCut), want: "page 1 says padding-short"},
		{name: "a cut said of no padding", req: closed, after: cut(0, all, loud), want: "page 0 says stream-skipped"},
		{name: "a short Before", req: shortBefore},
		{
			name: "a short Before, not said", req: shortBefore,
			after: onPage(0, func(a answer) { a.Notices = []Notice{} }),
			want:  "padding-short 0 times, want 1 (G4)",
		},
		{
			name: "a short Before, a cut said in its place", req: shortBefore,
			after: onPage(0, func(a answer) { a.Notices = []Notice{limitCut} }),
		},
		{
			name: "a short Before, a cut said beside it", req: shortBefore, after: cut(0, all, limitCut),
			want: "padding-short 1 times, want 0 (G4)",
		},
		{
			name: "a page that fails", req: closed,
			after: onPage(1, func(a answer) { *a.err = errors.New("broken") }),
			want:  "page 1: broken",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			then := FetchRequest{PageSize: cmp.Or(tc.then, tc.req.PageSize), MaxPageBytes: tc.req.MaxPageBytes}
			c := stableCase{w: webWorld(), req: tc.req, now: at(time.Hour), then: []FetchRequest{then}}
			p := &hookedPager{pager: newModelPager(c.w, c.now), before: tc.before, after: tc.after}
			found := checkStableTraversal(t.Context(), p, c)
			if tc.want == "" {
				assert.Empty(t, found)
				return
			}
			assert.True(t, found.has(tc.want), "want %q in %q", tc.want, found)
		})
	}
}

// The stable check owes a traversal with Seen the lines past the caller's, and has its
// first page hand on a way back, where the caller's lines lie. A pager that drops Seen
// fails it, and so does one whose first page drops the way back, or sets one where no
// entry places an instance (G19, G33).
func TestTheStableCheckReadsPastSeen(t *testing.T) {
	t.Parallel()
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		w := webWorld()
		// web-1's 10:00:00 from the start, web-2's 10:00:12 from the end.
		l := lineRef{&w.instances[0], 0}
		if from == PageFromLast {
			l = lineRef{&w.instances[1], 1}
		}
		c := stableCase{
			w:    w,
			req:  FetchRequest{Until: timeAt(time.Minute), PageSize: 2, PageFrom: from, Seen: []string{logline.Encode(l.cursor())}},
			now:  at(time.Hour),
			then: []FetchRequest{{PageSize: 2}},
		}
		assert.Empty(t, checkStableTraversal(t.Context(), newModelPager(w, c.now), c), from)

		dropped := &hookedPager{pager: newModelPager(w, c.now), before: func(req *FetchRequest) { req.Seen = nil }}
		assert.True(t, checkStableTraversal(t.Context(), dropped, c).has("record 0 is"), from)

		noWayBack := &hookedPager{pager: newModelPager(w, c.now), after: func(a answer) {
			switch {
			case a.page > 0:
			case from == PageFromLast:
				a.Page.Next = nil
			default:
				a.Page.Prev = nil
			}
		}}
		assert.True(t, checkStableTraversal(t.Context(), noWayBack, c).has("the first page sets no"), from)
	}

	// web-2's 10:00:12 lies past an Until of 10:00:04, so it places nothing.
	w := webWorld()
	c := stableCase{
		w:    w,
		req:  FetchRequest{Until: timeAt(4 * time.Second), PageSize: 5, Seen: []string{logline.Encode(lineRef{&w.instances[1], 1}.cursor())}},
		now:  at(time.Hour),
		then: []FetchRequest{{PageSize: 5}},
	}
	assert.Empty(t, checkStableTraversal(t.Context(), newModelPager(w, c.now), c))
	wayBack := &hookedPager{pager: newModelPager(w, c.now), after: func(a answer) {
		if a.page == 0 {
			a.Page.Prev = new("prev")
		}
	}}
	assert.True(t, checkStableTraversal(t.Context(), wayBack, c).has("the first page sets Prev"))
}
