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

package logsync

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"context"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// forward reads gap newer from d.At for h's caller: one GET from d.At's second, oldest line
// first, written a batch at a time as it arrives and stopped at d.Far.
//
//   - A chunk claims coverage only from the first line the read returned: sinceTime is
//     whole seconds, and the lines before d.At are dropped.
//   - The read joins the line it went on from when the GET returned a line at that
//     position with the same message: the message the file holds of it, or where the
//     file no longer holds the line, d.From's sum. An empty message is a message. With
//     neither, the position alone joins. Joined, the first batch links down to that
//     line where the file holds it.
//   - Not joined, the read cannot tell which of its lines at that timestamp were
//     delivered: it writes them all in a chunk linked to nothing and marked replaced,
//     in place of every line the file holds at that timestamp. A reader that went on
//     from one of those lines finds the mark, and gives the timestamp again (G47).
//   - The last batch links up only when the read reached the chunk past the gap. A
//     read cut short leaves the rest a live gap.
//   - A read that returned no line ends Covered, with Proved the range it read.
//   - A read that went on from a saved line and began past that line's second proves
//     the line rotated away: it writes an at-beginning chunk, linked to nothing.
//   - A finished instance read to its last line marks its newest chunk at-end.
func (s *syncer) forward(ctx context.Context, h *Handle, d Demand, gap logstore.Gap) (Outcome, error) {
	panic("not implemented: step 4")
}
