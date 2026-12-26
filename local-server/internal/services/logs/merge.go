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

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"iter"
	"slices"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// mergeLines is the first n lines of lines, each instance's in order, merged in dir's
// order: by timestamp, a tie going to the earlier instance, then by the line's place
// among its instance's. The caller orders the instances by namespace, pod, container
// and restart count, which a record does not carry, so two merges of the same lines
// agree. A merge that has its n lines asks no instance for more.
func mergeLines(lines []iter.Seq[logline.Record], dir logline.Direction, n int) []logline.Record {
	switch len(lines) {
	case 0:
		return nil
	case 1:
		if n <= 0 {
			return nil
		}
		var out []logline.Record
		for rec := range lines[0] {
			out = append(out, rec)
			if len(out) == n {
				break
			}
		}
		return out
	}
	panic("not implemented: step 5") // coverage:ignore step 5 builds the merge of several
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
