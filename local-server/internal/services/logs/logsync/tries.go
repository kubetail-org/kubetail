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
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// Tries is how a caller's read is tried again after a transient failure. A server's
// Retry-After replaces a wait; one longer than the waits left fails the demand at
// once. A try starts from the last place proved, not the last line received.
type Tries struct {
	// AnswerWait is how long a try waits for its response to start.
	AnswerWait time.Duration
	// StallWait is how long an open response may send nothing while lines are owed.
	StallWait time.Duration
	// Waits are the waits between tries, one fewer than the tries.
	Waits []time.Duration
}

// PageTries are a page's tries: three, so a page waits at most about 10 seconds on a
// container that sends nothing.
var PageTries = Tries{
	AnswerWait: 3 * time.Second,
	StallWait:  3 * time.Second,
	Waits:      []time.Duration{250 * time.Millisecond, 500 * time.Millisecond},
}

// tried runs read under t. A transient failure is tried again after the next wait,
// from the last place proved: forward the last line written, backward the last window
// that completed. A try that waits AnswerWait for its response, or StallWait on an
// open one while lines are owed, has failed. The tries spent, the demand ends Failed
// with the edge the reads reached. A failure that is not transient is not tried again:
// a 403 or a gone pod ends Ended, a 401 or a revoked claim is an error. A read sending
// lines is not failing, however long it takes.
func (s *syncer) tried(ctx context.Context, t Tries, read func(ctx context.Context, from logstore.Pos) (Outcome, error)) (Outcome, error) {
	panic("not implemented: step 8")
}
