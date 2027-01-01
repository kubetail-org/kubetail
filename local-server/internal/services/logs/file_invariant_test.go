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

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// fileBreaks is every way one instance's part of the file breaks the file's
// invariant: a chunk holds every line the kubelet served inside its range and no
// other, and a link between two chunks says the kubelet held nothing between them.
// served is each state the kubelet's log of the instance was in, oldest first: every
// line it served then, at the place it served it. A read writes what one state served,
// so each chunk and each link holds of one of them, the one it breaks the least.
func fileBreaks(ctx context.Context, file *logstore.Store, row int64, served [][]logstore.Line) (problems, error) {
	var chunks []logstore.Chunk
	var saved []logstore.Line
	err := file.Read(ctx, func(r logstore.Reader) error {
		var err error
		if chunks, err = r.Chunks(row); err != nil {
			return err
		}
		return r.Lines(row, logstore.Oldest, logstore.Newest, func(l logstore.Line) bool {
			saved = append(saved, l)
			return true
		})
	})
	if err != nil {
		return nil, err
	}

	var found problems
	for _, c := range chunks {
		found = append(found, leastOf(served, func(state []logstore.Line) problems { return chunkBreaks(c, saved, state) })...)
		if c.Prev != nil {
			found = append(found, leastOf(served, func(state []logstore.Line) problems { return linkBreaks(c, state) })...)
		}
	}
	return found, nil
}

// leastOf is the fewest problems check finds in one of states.
func leastOf(states [][]logstore.Line, check func([]logstore.Line) problems) problems {
	var least problems
	for i, state := range states {
		if found := check(state); i == 0 || len(found) < len(least) {
			least = found
		}
	}
	return least
}

// chunkBreaks is how c, a chunk holding saved's lines in its range, breaks with what
// the kubelet served in state.
func chunkBreaks(c logstore.Chunk, saved, state []logstore.Line) problems {
	var found problems
	inChunk := func(p logstore.Pos) bool { return p.Compare(c.From) >= 0 && p.Compare(c.To) <= 0 }
	for _, l := range saved {
		if inChunk(l.Pos) && !slices.Contains(state, l) {
			found.add("the file holds %+v inside a chunk, which the kubelet never served", l)
		}
	}
	for _, l := range state {
		if inChunk(l.Pos) && !slices.Contains(saved, l) {
			found.add("a chunk lacks %+v, which the kubelet served inside its range", l)
		}
	}
	return found
}

// linkBreaks is how c's link breaks with what the kubelet served in state.
func linkBreaks(c logstore.Chunk, state []logstore.Line) problems {
	var found problems
	switch {
	case c.Prev.Compare(c.From) >= 0:
		found.add("the chunk at %+v links to %+v, not before it", c.From, *c.Prev)
	case !slices.ContainsFunc(state, func(l logstore.Line) bool { return l.Pos == *c.Prev }):
		found.add("the chunk at %+v links to %+v, which the kubelet never served", c.From, *c.Prev)
	}
	for _, l := range state {
		if l.Compare(*c.Prev) > 0 && l.Compare(c.From) < 0 {
			found.add("the chunk at %+v links to %+v across %+v, which the kubelet served", c.From, *c.Prev, l)
		}
	}
	return found
}

// After every page of a random traversal through the service, the file holds what the
// kubelet served and its links are true, while chunks are evicted between pages and
// the node rotates logs away before and between them; and the traversal still gives
// the model's lines, or over a rotated log keeps the rules of changing history (G18,
// G21, G47).
func TestTheFileKeepsItsInvariant(t *testing.T) {
	t.Parallel()
	for seed := range seeds(50) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			checkTheFileKeepsItsInvariant(t, uint64(seed), func(int) kubelet.Quota { return kubelet.DefaultQuota })
		})
	}
}

// Under limits that cut most pages, chunks evicted between every page, the file keeps
// its invariant and the pages still move and give the model's lines (G18, G24).
func TestTheFileKeepsItsInvariantUnderSmallLimits(t *testing.T) {
	t.Parallel()
	for seed := range seeds(30) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			checkTheFileKeepsItsInvariant(t, uint64(seed), smallQuota)
		})
	}
}

// checkTheFileKeepsItsInvariant pages a changing case of seed through the service
// under quota for its instances, with lines of context on every request
// (countedPager), checks the file after every page, rotates the logs the case rotates
// and evicts chunks from the file between pages.
func checkTheFileKeepsItsInvariant(t *testing.T, seed uint64, quota func(streams int) kubelet.Quota) {
	g := newGen(seed, everything)
	c := g.changingCase()
	p := newServicePager(t, c.w, c.now)
	p.svc.set.quota = quota(len(c.w.instances))
	file := fileOf(t, p.svc, p.f)
	// No page reads another instance: its lines stay as newServicePager filed them.
	viewed := c.w.read(nil)
	var broken problems
	check := func(page int) {
		rows := p.rows(t)
		for _, in := range viewed {
			row, ok := rows[in.id]
			if !ok {
				broken.add("after page %d, %s has no row", page, in.id)
				continue
			}
			breaks, err := fileBreaks(t.Context(), file, row, p.served[in.id])
			require.NoError(t, err)
			for _, b := range breaks {
				broken.add("after page %d, %s: %s", page, in.id, b)
			}
		}
	}
	// Draws follow the world's order, never a map's, so a seed evicts the same chunks
	// on every run.
	evict := func() {
		rows := p.rows(t)
		for _, in := range viewed {
			row, ok := rows[in.id]
			if !ok {
				continue
			}
			for _, chunk := range chunksOf(t, file, row) {
				if g.chance(0.3) {
					evictChunk(t, file, chunk)
				}
			}
		}
	}
	after := func(a answer) {
		check(a.page)
		// Nothing reads the file after the last page.
		if a.Page.Next != nil {
			evict()
		}
		c.rotate(p, a.page)
	}
	counted := newCountedPager(p, g, c.req)
	hooked := &hookedPager{pager: counted, after: after}
	var found problems
	if c.rotated() {
		found = checkChangingTraversal(t.Context(), hooked, c, p.fileHolds(t, file))
	} else {
		found = checkStableTraversal(t.Context(), hooked, c.stableCase)
		found = append(found, checkContext(c.w, counted)...)
	}
	if found = append(found, broken...); len(found) > 0 {
		t.Errorf("%s, %+v:\n%s\n%s", c.name, c.req, strings.Join(found, "\n"), c.w)
	}
}

// A page reads an evicted chunk from the kubelet again, which the seeded run over
// evictions relies on.
func TestAPageReadsAnEvictedChunkAgain(t *testing.T) {
	t.Parallel()
	p := newServicePager(t, webWorld(), at(time.Hour))
	req := FetchRequest{PageFrom: PageFromFirst, Until: timeAt(time.Minute)}
	first, err := p.Fetch(t.Context(), "", req)
	require.NoError(t, err)

	file := fileOf(t, p.svc, p.f)
	evicted := 0
	for _, row := range p.rows(t) {
		for _, chunk := range chunksOf(t, file, row) {
			evictChunk(t, file, chunk)
			evicted++
		}
		assert.Empty(t, chunksOf(t, file, row))
	}
	require.Positive(t, evicted)

	asked := len(p.kubelet.Requests())
	again, err := p.Fetch(t.Context(), "", req)
	require.NoError(t, err)
	assert.Equal(t, stamps(first.Records), stamps(again.Records))
	assert.Greater(t, len(p.kubelet.Requests()), asked)
}

func chunksOf(t *testing.T, file *logstore.Store, row int64) []logstore.Chunk {
	t.Helper()
	chunks, err := file.Chunks(t.Context(), row)
	require.NoError(t, err)
	return chunks
}

// evictChunk evicts chunk, as a sweep does.
func evictChunk(t *testing.T, file *logstore.Store, chunk logstore.Chunk) {
	t.Helper()
	require.NoError(t, file.Evict(t.Context(), chunk.ID))
}

// The file check passes a file that holds what the kubelet served, and fails one
// with a chunk that claims a line the kubelet never served, one that lacks a line
// inside its range, a link across a line, and a link to a line that is not an
// earlier one the kubelet served.
func TestTheFileCheckFindsABrokenFile(t *testing.T) {
	t.Parallel()
	line := func(sec, ord int, msg string) logstore.Line {
		return logstore.Line{TS: at(time.Duration(sec) * time.Second).UnixNano(), Ord: ord, Message: msg}
	}
	served := []logstore.Line{line(1, 0, "a"), line(2, 0, "b"), line(2, 1, "c"), line(3, 0, "d")}
	for _, tc := range []struct {
		name  string
		fills []logstore.Fill
		want  int
	}{
		{"what the kubelet served", []logstore.Fill{{Lines: served}}, 0},
		{"two reads, linked", []logstore.Fill{{Lines: served[:2]}, {Lines: served[2:], Prev: &served[1].Pos}}, 0},
		{"two reads, apart", []logstore.Fill{{Lines: served[:1]}, {Lines: served[3:]}}, 0},
		{"a line the kubelet never served", []logstore.Fill{{Lines: []logstore.Line{served[0], line(1, 1, "x"), served[1]}}}, 1},
		{"a changed message", []logstore.Fill{{Lines: []logstore.Line{served[0], line(2, 0, "x")}}}, 2},
		{"a line missing inside a chunk", []logstore.Fill{{Lines: []logstore.Line{served[0], served[1], served[3]}}}, 1},
		{"a link across a line", []logstore.Fill{{Lines: served[:1]}, {Lines: served[2:], Prev: &served[0].Pos}}, 1},
		{"a link to itself", []logstore.Fill{{Lines: served[:2]}, {Lines: served[2:], Prev: &served[2].Pos}}, 1},
		{"a link to a line never served", []logstore.Fill{{Lines: served[:3]}, {Lines: served[3:], Prev: &logstore.Pos{TS: line(2, 0, "").TS, Ord: 5}}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := logstore.NewManager(t.TempDir(), testRetention)
			t.Cleanup(func() { assert.NoError(t, m.Close()) })
			file, err := m.OpenOrCreate(1)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, file.Close()) })
			rows, err := file.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
			require.NoError(t, err)
			for _, fill := range tc.fills {
				fill.Stream = rows[0]
				_, err := file.Write(t.Context(), []logstore.Fill{fill})
				require.NoError(t, err)
			}

			found, err := fileBreaks(t.Context(), file, rows[0], [][]logstore.Line{served})
			require.NoError(t, err)
			assert.Len(t, found, tc.want, "%v", found)
		})
	}
}
