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
	"context"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// holeBefore is the hole a record at at carries: every lost gap of cov between it and
// prev, the line of its stream before it that the caller was given, nil with none. A
// hole between two lines goes to the later, whichever way the walk reads.
func holeBefore(cov logstore.Coverage, prev *logstore.Pos, at logstore.Pos) *logline.Gap {
	panic("not implemented: step 11")
}

// lookBack is the hole just before the reader's first line, past where it started: it
// reads back at most r.lookBytes, through lines the grep fails, and stops at a
// live gap with what it found.
func (r *reader) lookBack(ctx context.Context, from logstore.Pos) (*logline.Gap, error) {
	panic("not implemented: step 11")
}
