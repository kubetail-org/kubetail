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
	"slices"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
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

// mergePlace is where a line stands in a page's merge: its reader's rank in the
// readers' order, and its place in its stream.
type mergePlace struct {
	rank int
	pos  logstore.Pos
}

// compareMergePlaces orders two places as the merge orders lines going newer: by
// timestamp, then by reader, then by ordinal (G11). logline.CompareCursors ranks the
// ordinal before the instance, so it would misplace two instances of one container at
// one timestamp.
func compareMergePlaces(a, b mergePlace) int {
	return cmp.Or(cmp.Compare(a.pos.TS, b.pos.TS), cmp.Compare(a.rank, b.rank), cmp.Compare(a.pos.Ord, b.pos.Ord))
}

// compareMergePlacesIn orders two places as a merge read dir meets them.
func compareMergePlacesIn(dir logline.Direction, a, b mergePlace) int {
	if dir == logline.Older {
		return compareMergePlaces(b, a)
	}
	return compareMergePlaces(a, b)
}

// ranksOf is each instance's rank in readerResults.
func ranksOf(readerResults []readerResult) map[instanceKey]int {
	out := make(map[instanceKey]int, len(readerResults))
	for i, rr := range readerResults {
		out[keyOf(rr.st)] = i
	}
	return out
}

// mergePlaceOf is where rec stands in the merge of the readers ranked by ranks.
func mergePlaceOf(ranks map[instanceKey]int, rec logline.Record) mergePlace {
	return mergePlace{rank: ranks[keyOfRecord(rec)], pos: logline.CursorOf(rec).Pos()}
}

// cutAtStops is records, merged in dir's order, cut at the nearest edge where a reader
// stopped Cut, and that edge, nil when no reader was cut. The page keeps no line of
// any instance past it: the cut instance is read on, and its lines must not land
// behind ones already shown. An exclusion does not cut the page.
func cutAtStops(records []logline.Record, readerResults []readerResult, dir logline.Direction) ([]logline.Record, *mergePlace) {
	var cut *mergePlace
	for rank, rr := range readerResults {
		switch rr.stop.kind {
		case stopReplaced:
			panic("not implemented: step 11") // coverage:ignore step 11 builds a replaced instance
		case stopCut:
			if rr.stop.edge == nil {
				panic("not implemented: step 9") // coverage:ignore step 9 builds a read cut before its first line
			}
			edge := mergePlace{rank: rank, pos: *rr.stop.edge}
			if cut == nil || compareMergePlacesIn(dir, edge, *cut) < 0 {
				cut = &edge
			}
		}
	}
	if cut == nil {
		return records, nil
	}
	ranks := ranksOf(readerResults)
	past := slices.IndexFunc(records, func(rec logline.Record) bool {
		return compareMergePlacesIn(dir, mergePlaceOf(ranks, rec), *cut) > 0
	})
	if past >= 0 {
		records = records[:past]
	}
	return records, cut
}
