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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// The node rotates logs away before and between the pages of a traversal through the
// service. The pages keep the rules of changing history: each page in order, no line
// given twice but at a timestamp a rotation split, and every line of the window not
// given reported by a hole or a notice, or lost before any line of its instance the
// caller was given (G21, G22, G47). A world the node does not rotate keeps the rules of
// a stable one.
func TestChangingHistoryIsReported(t *testing.T) {
	t.Parallel()
	for seed := range seeds(100) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			c := newGen(uint64(seed), everything).changingCase()
			p := newServicePager(t, c.w, c.now)
			file := fileOf(t, p.svc, p.f)
			hooked := &hookedPager{pager: p, after: func(a answer) { c.rotate(p, a.page) }}
			var found problems
			if c.rotated() {
				found = checkChangingTraversal(t.Context(), hooked, c, p.fileHolds(t, file))
			} else {
				found = checkStableTraversal(t.Context(), hooked, c.stableCase)
			}
			if len(found) > 0 {
				t.Errorf("%s, %+v:\n%s\n%s", c.name, c.req, strings.Join(found, "\n"), c.w)
			}
		})
	}
}

// rotate rotates the logs c rotates once page has been read.
func (c changingCase) rotate(p *servicePager, page int) {
	for _, r := range c.rotations {
		if r.page == page {
			p.rotate(&c.w.instances[r.in], r.keep)
		}
	}
}

// fileHolds is whether file, when it is called, holds a line of the instance named by
// id at l's timestamp with l's message.
func (p *servicePager) fileHolds(t *testing.T, file *logstore.Store) func(id string, l worldLine) bool {
	return func(id string, l worldLine) bool {
		row, ok := p.rows(t)[id]
		if !ok {
			return false
		}
		held := false
		at := logstore.Pos{TS: l.ts.UnixNano()}
		err := file.Read(t.Context(), func(r logstore.Reader) error {
			return r.Lines(row, at.Prev(), logstore.Pos{TS: at.TS, Ord: int(^uint(0) >> 1)}, func(saved logstore.Line) bool {
				held = saved.Message == l.message
				return !held
			})
		})
		require.NoError(t, err)
		return held
	}
}

// checkChangingTraversal pages c through p to the end of its window and answers what
// broke the rules of changing history (G21, G47):
//
//   - a page that fails, or whose records are out of their way's order;
//   - a line given twice, but at a timestamp of its instance where the kubelet serves
//     some lines no more and still serves or the file still holds others, which a read
//     may not join (G47);
//   - a line of the window not given that no hole on a record of its instance covers
//     and no stream-skipped notice of its container names. A line is owed none where
//     no line of its instance before it was given: nothing tells a log whose oldest
//     lines were dropped from one that begins there.
//
// holds is whether the file holds a line of an instance once the traversal ends.
func checkChangingTraversal(ctx context.Context, p pager, c changingCase, holds func(id string, l worldLine) bool) problems {
	var found problems
	dir, way := logline.Newer, "Next"
	if c.req.PageFrom == PageFromLast {
		dir, way = logline.Older, "Prev"
	}
	fuse := 100
	for _, in := range c.w.instances {
		fuse += 4 * len(in.lines)
	}
	req := c.req
	req.Window = copyWindow(req.Window)
	var given []logline.Record
	named := map[logline.ContainerKey]bool{}
	for page := 0; ; page++ {
		if page == fuse {
			found.add("the traversal does not end within the test's fuse of %d pages (G19)", fuse)
			return found
		}
		resp, err := p.Fetch(ctx, "", req)
		if err != nil {
			found.add("page %d: %v", page, err)
			return found
		}
		for i := 1; i < len(resp.Records); i++ {
			if resp.Records[i].Timestamp.Before(resp.Records[i-1].Timestamp) {
				found.add("page %d: %s comes after %s (G11)", page, describe(resp.Records[i]), describe(resp.Records[i-1]))
			}
		}
		for _, n := range resp.Notices {
			if n.Code == refusal.CodeStreamSkipped && n.Stream != nil {
				named[logline.ContainerKey{Namespace: n.Stream.Namespace, PodName: n.Stream.PodName, ContainerName: n.Stream.ContainerName}] = true
			}
		}
		given = append(given, resp.Records...)
		next := resp.Page.Next
		if dir == logline.Older {
			next = resp.Page.Prev
		}
		if next == nil {
			break
		}
		if req.Cursor != nil && *next == *req.Cursor {
			found.add("page %d hands back its %s (G19)", page, way)
			return found
		}
		req = c.then[page%len(c.then)]
		req.Cursor = next
	}

	window := c.eligible()
	for _, in := range c.w.read(nil) {
		checkInstanceGiven(in, givenOf(given, in.id), named[in.ContainerKey], window[in.id], holds, &found)
	}
	return found
}

// givenOf is the lines of given of the instance named id.
func givenOf(given []logline.Record, id string) []logline.Record {
	var out []logline.Record
	for _, g := range given {
		if g.ContainerID == id {
			out = append(out, g)
		}
	}
	return out
}

// checkInstanceGiven adds to found what given, the lines a traversal gave of in, breaks of changing history (checkChangingTraversal). named is whether a notice
// names in's container, and window whether the window holds each of in's lines.
func checkInstanceGiven(in *instance, given []logline.Record, named bool, window map[int]bool, holds func(id string, l worldLine) bool, found *problems) {
	// Each line's message is its own (changingCase), so a message names its line.
	is := func(l worldLine) func(logline.Record) bool {
		return func(g logline.Record) bool { return g.Timestamp.Equal(l.ts) && g.Message == l.message }
	}
	for i, l := range in.lines {
		if n := len(slices.DeleteFunc(slices.Clone(given), func(g logline.Record) bool { return !is(l)(g) })); n > 1 && !splitAt(in, l.ts, holds) {
			found.add("%s at %s is given %d times, though no rotation split its timestamp (G47)", in.id, l.ts.Sub(at(0)), n)
		}
		if !window[i] || slices.ContainsFunc(given, is(l)) || named {
			continue
		}
		covered := slices.ContainsFunc(given, func(g logline.Record) bool {
			return g.Gap != nil && !l.ts.Before(g.Gap.After) && !l.ts.After(g.Gap.Before)
		})
		below := slices.ContainsFunc(given, func(g logline.Record) bool { return g.Timestamp.Before(l.ts) })
		if covered || !below {
			continue
		}
		found.add("%s at %s is neither given nor reported by a hole or a notice (G21)", in.id, l.ts.Sub(at(0)))
	}
}

// splitAt is whether a rotation split in's timestamp ts: the kubelet serves some of
// its lines no more, and serves or the file holds others, so a read cannot join there
// (G47).
func splitAt(in *instance, ts time.Time, holds func(id string, l worldLine) bool) bool {
	gone, kept := false, false
	for _, l := range in.lines {
		if !l.ts.Equal(ts) {
			continue
		}
		if l.served || holds(in.id, l) {
			kept = true
		} else {
			gone = true
		}
	}
	return gone && kept
}

// eligible is the lines c's window holds and its grep passes, by their instance's id
// and their place among its lines, whatever the kubelet and the file hold of them.
func (c changingCase) eligible() map[string]map[int]bool {
	all := world{instances: slices.Clone(c.w.instances)}
	for k := range all.instances {
		lines := slices.Clone(all.instances[k].lines)
		for j := range lines {
			lines[j].served = true
		}
		all.instances[k].lines = lines
	}
	out := map[string]map[int]bool{}
	for _, l := range all.sides(c.req.Window, c.req.Grep, firstWorldCursor(c.req, c.now)).eligible() {
		if out[l.in.id] == nil {
			out[l.in.id] = map[int]bool{}
		}
		out[l.in.id][l.i] = true
	}
	return out
}

// The changing-history check fails a traversal that drops a line with no hole or
// notice, or gives one twice where no rotation split its timestamp, and passes one
// that reports the line by a hole or a notice (G21, G47).
func TestTheChangingHistoryCheckFindsALossOrARepeat(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0,
		served(time.Second, "a"), served(2*time.Second, "b"), served(3*time.Second, "c"),
	)}}
	c := changingCase{name: "three lines", w: w, req: FetchRequest{PageFrom: PageFromFirst, Until: timeAt(time.Minute)}, now: at(time.Hour), then: []FetchRequest{{}}}
	holds := func(string, worldLine) bool { return false }
	for _, tc := range []struct {
		name  string
		after func(answer)
		want  string
	}{
		{"the model's lines", func(answer) {}, ""},
		{"a line dropped", func(a answer) { a.Records = slices.Delete(a.Records, 1, 2) }, "is neither given nor reported"},
		{"a line dropped, its hole on the next", func(a answer) {
			a.Records = slices.Delete(a.Records, 1, 2)
			a.Records[1].Gap = gapOf(time.Second, 3*time.Second)
		}, ""},
		{"a line dropped, its container named", func(a answer) {
			a.Records = slices.Delete(a.Records, 1, 2)
			a.Notices = append(a.Notices, holeNotice(web1Stream().lineKey(), *gapOf(time.Second, 3*time.Second)))
		}, ""},
		{"a line given twice", func(a answer) { a.Records = slices.Insert(a.Records, 1, a.Records[1]) }, "is given 2 times"},
		{"out of order", func(a answer) { a.Records[0], a.Records[1] = a.Records[1], a.Records[0] }, "comes after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			found := checkChangingTraversal(t.Context(), &hookedPager{pager: newModelPager(w, c.now), after: tc.after}, c, holds)
			if tc.want == "" {
				assert.Empty(t, found)
				return
			}
			assert.True(t, found.has(tc.want), "%v", found)
		})
	}
}

// The generator rotates logs where rotations are built: before the first page, an
// earlier view's saved lines with them or not, inside a timestamp, and between pages.
func TestTheGeneratorRotatesLogs(t *testing.T) {
	t.Parallel()
	made := map[string]bool{}
	for seed := range generatorSeeds(200) {
		c := newGen(uint64(seed), everything).changingCase()
		assert.False(t, newGen(uint64(seed), features{}).changingCase().rotated(), "seed %d: a rotation with none built", seed)
		made["between pages"] = made["between pages"] || len(c.rotations) > 0
		for _, in := range c.w.instances {
			for j, l := range in.lines {
				made["before the first page"] = made["before the first page"] || !l.served
				made["a line saved"] = made["a line saved"] || !l.served && l.saved
				made["inside a timestamp"] = made["inside a timestamp"] || !l.served && j+1 < len(in.lines) && in.lines[j+1].served && in.lines[j+1].ts.Equal(l.ts)
			}
		}
	}
	for _, history := range []string{"before the first page", "a line saved", "inside a timestamp", "between pages"} {
		assert.True(t, made[history], history)
	}
}
