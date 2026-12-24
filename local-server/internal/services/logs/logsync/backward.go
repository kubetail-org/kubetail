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

// backward reads gap older from d.At for h's caller, in windows: each one GET over a stretch of
// time, newest window first, sized from the rate of the saved lines above the gap. A
// read that needs the rate and cannot sample it fails: it does not guess. The first
// window off the log's end reads with tailLines. The read goes on, window by window,
// until the file holds d.Want kept lines past d.At, plus one, or the gap ends. It
// locates the instance before every GET, a window's probe and a replacement window
// included.
//
//   - A window is written when it completes. It links up, and counts, only then.
//   - A window cut part way is an island: a chunk linked to nothing.
//   - An empty window writes nothing, and the window older than it links up over it.
//   - The read's link down is written once it ends.
//   - The read stops between two windows, never inside one: a cancel, a limit and a
//     restart all wait for the window to end.
//   - A finished instance's first window, read whole from the end, marks its newest
//     chunk at-end. A read that reaches the log's first line marks its oldest chunk
//     at-beginning.
func (s *syncer) backward(ctx context.Context, h *Handle, d Demand, gap logstore.Gap) (Outcome, error) {
	panic("not implemented: step 7")
}
