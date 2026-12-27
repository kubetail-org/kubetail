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

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// mergeLines is the first n lines of runs, one run per instance each in dir's order,
// merged in dir's order. Going newer, lines are by timestamp, a tie going to the
// earlier run; going older, the reverse. A run's own lines keep their order. The
// caller orders the runs as compareStreams does, by what a record does not carry, so
// two merges of the same lines agree (G11).
func mergeLines(runs [][]logline.Record, dir logline.Direction, n int) []logline.Record {
	// next is each run's first line not merged yet.
	next := make([]int, len(runs))
	var out []logline.Record
	for len(out) < n {
		first := -1
		for i, run := range runs {
			if next[i] == len(run) {
				continue
			}
			if first < 0 {
				first = i
				continue
			}
			// Runs are tried in their order, so going older a tie goes to the later one.
			c := run[next[i]].Timestamp.Compare(runs[first][next[first]].Timestamp)
			if c < 0 && dir == logline.Newer || c >= 0 && dir == logline.Older {
				first = i
			}
		}
		if first < 0 {
			break
		}
		out = append(out, runs[first][next[first]])
		next[first]++
	}
	return out
}

// cutAtStops is records, merged in dir's order, cut at the nearest edge where a reader
// stopped Cut or Replaced past where the page started, and that edge, nil when no reader was cut.
// The page keeps no line of any instance past it: the cut instance is read on, and its
// lines must not land behind ones already shown. A reader stopped Replaced with no edge
// cuts the page at its own start. An exclusion does not cut the page.
func cutAtStops(records []logline.Record, readerResults []readerResult, dir logline.Direction) ([]logline.Record, *logline.Cursor) {
	if slices.ContainsFunc(readerResults, func(rr readerResult) bool {
		return rr.stop.kind == stopCut || rr.stop.kind == stopReplaced
	}) {
		panic("not implemented: step 6") // coverage:ignore step 6 builds the cut at a stop
	}
	return records, nil
}
