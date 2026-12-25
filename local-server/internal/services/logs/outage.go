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
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// outage is a tail's clock for one instance whose follow fails. The syncer reports;
// the tail decides. An outage starts at the first failed try and ends when a try works
// or the instance is excluded. One that ends in recovery sends nothing.
type outage struct {
	limit time.Duration
	// began is the outage's first failed try, zero while none runs.
	began time.Time
}

// observe takes the follow's state at now and answers whether the instance is to be
// excluded: no try has worked for limit. A try with no answer yet, or a wait between
// tries, is cut short then. A try connected for less than logsync.Timing.Steady is
// left to finish it.
func (o *outage) observe(state logsync.FollowState, now time.Time) (exclude bool) {
	panic("not implemented: step 16")
}

// deadline is when the outage runs out, zero while none runs: the time the loop's timer
// is set for.
func (o *outage) deadline() time.Time {
	panic("not implemented: step 16")
}
