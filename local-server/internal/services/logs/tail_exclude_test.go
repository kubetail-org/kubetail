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
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// A follow ends refused while its reader's demand is in flight, with a line saved past
// the reader's place. The notice goes out before the demand returns, and the line on
// neither side of it: not once the demand answers, nor as the tail ends (G40).
func TestAnExcludedReadersNoticeWaitsForNoDemand(t *testing.T) {
	t.Parallel()
	tl, ctx, _, tr := refusedFollowTail(t, http.StatusForbidden)
	_, err := tr.r.file.(*logstore.Store).Write(ctx, []logstore.Fill{web1Fill(tr.r.row, 3, 3)}, false)
	require.NoError(t, err)
	d := &logsync.Demand{}
	tr.demand, tl.demands = d, 1
	out := make(chan TailFrame, 8)

	excluded, err := tl.followEnded(ctx, out, tr)

	require.NoError(t, err)
	require.True(t, excluded)
	assert.Equal(t, readerExcluded, tr.state)
	require.Len(t, out, 1)
	assert.Equal(t, new(excludedNotice(tr.exclusion)), (<-out).Notice)
	go func() {
		tl.answers <- demandAnswer{reader: tr, demand: d, outcome: logsync.Outcome{Ending: logsync.Covered}}
	}()
	require.NoError(t, tl.takeAnswer(ctx, out, recvAnswer(t, tl)))
	assert.Empty(t, tl.ready)
	require.Equal(t, ErrTooMany, tl.end(ctx, out, ErrTooMany))
	assert.Empty(t, out)
}
