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
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// The merge of one container's lines is its first n lines.
func TestTheMergeOfOneContainerIsItsFirstLines(t *testing.T) {
	t.Parallel()
	runs := [][]logline.Record{webLines(0, 1, 2, 3)}

	assert.Equal(t, webLines(0, 1), mergeLines(runs, logline.Newer, 2))
	assert.Empty(t, mergeLines(runs, logline.Newer, 0))
	assert.Empty(t, mergeLines(nil, logline.Newer, 2))
	assert.Equal(t, webLines(0, 1, 2, 3), mergeLines(runs, logline.Newer, 10))
}

// Several containers' lines merge by time. Lines stamped alike come out in the runs'
// order, which the page makes G11's, each run's in its own order (G11).
func TestTheMergeOfSeveralContainersIsByTimeThenRun(t *testing.T) {
	t.Parallel()
	runs := [][]logline.Record{
		{line("web-1", "app", 0, "a"), nth("web-1", "app", 2*time.Second, 0, "b"), nth("web-1", "app", 2*time.Second, 1, "c")},
		{line("web-1", "sidecar", time.Second, "d"), line("web-1", "sidecar", 2*time.Second, "e")},
		{line("web-2", "app", 0, "f"), line("web-2", "app", 3*time.Second, "g")},
	}
	messages := func(records []logline.Record) string {
		var out string
		for _, rec := range records {
			out += rec.Message
		}
		return out
	}

	assert.Equal(t, "afdbceg", messages(mergeLines(runs, logline.Newer, 10)))
	assert.Equal(t, "afdb", messages(mergeLines(runs, logline.Newer, 4)))

	// Going older, each run comes newest first, and the merge is the reverse.
	older := make([][]logline.Record, len(runs))
	for i, run := range runs {
		older[i] = slices.Clone(run)
		slices.Reverse(older[i])
	}
	assert.Equal(t, "gecbdfa", messages(mergeLines(older, logline.Older, 10)))
}

// A page no reader stopped Cut or Replaced keeps every line.
func TestAPageNoReaderCutIsNotCut(t *testing.T) {
	t.Parallel()
	results := []readerResult{{stop: stop{kind: stopFull}}, {stop: stop{kind: stopFar}}, {stop: stop{kind: stopEnd}}}

	records, at := cutAtStops(webLines(0, 1), results, logline.Newer)
	assert.Equal(t, webLines(0, 1), records)
	assert.Nil(t, at)
}

// cutAt is rr stopped Cut at the last line it read.
func cutAt(rr readerResult) readerResult {
	rr.stop = stop{kind: stopCut, edge: &rr.last.Pos}
	return rr
}

// A reader stopped Cut cuts the page at its edge: no instance keeps a line past it,
// and a line of a later instance at the edge's timestamp is past it (G11).
func TestAPageIsCutAtAReadersStop(t *testing.T) {
	t.Parallel()
	results := []readerResult{cutAt(readerRead(webStream, stopCut, 0, 3)), readerRead(web2Stream, stopFull, 1, 3, 5)}
	merged := mergeLines([][]logline.Record{results[0].records, results[1].records}, logline.Newer, 10)

	records, at := cutAtStops(merged, results, logline.Newer)
	assert.Equal(t, []int{0, 1, 3}, secondsOf(records))
	assert.Equal(t, "web-1", records[2].Stream.PodName)
	assert.Equal(t, &mergePlace{rank: 0, pos: passedAt(3).Pos}, at)
}

// Of two readers stopped Cut, the page is cut at the nearer edge.
func TestAPageIsCutAtTheNearestStop(t *testing.T) {
	t.Parallel()
	results := []readerResult{cutAt(readerRead(webStream, stopCut, 0, 4)), cutAt(readerRead(web2Stream, stopCut, 1, 3))}
	merged := mergeLines([][]logline.Record{results[0].records, results[1].records}, logline.Newer, 10)

	records, at := cutAtStops(merged, results, logline.Newer)
	assert.Equal(t, []int{0, 1, 3}, secondsOf(records))
	assert.Equal(t, &mergePlace{rank: 1, pos: passedAt(3).Pos}, at)
}
