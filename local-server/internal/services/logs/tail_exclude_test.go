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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// web-1 is excluded live with three lines saved, and its follow, which reads on, saves
// two more before the reader's turn. The turn sends the three and the notice: a line
// saved after the reads settled is past the exclusion.
func TestAnExcludedReaderSendsNothingSavedAfterItsReadsSettled(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	commit(t, file, row, 0, 2)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveCoverer{}, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	tr.state = readerLeaving
	tr.exclusion = Exclusion{Stream: tr.r.st.lineKey(), Reason: refusal.CodeReadFailed}
	demandDone := make(chan struct{})
	close(demandDone)
	tr.settled = tl.settle(t.Context(), tr, nil, demandDone)
	<-tr.settled
	commit(t, file, row, 3, 4)
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.sendLeaving(t.Context(), out, tr, true))

	close(out)
	var records []logline.Record
	var last TailFrame
	for f := range out {
		if f.Record != nil {
			records = append(records, *f.Record)
		}
		last = f
	}
	assert.Equal(t, []int{0, 1, 2}, secondsOf(records))
	require.NotNil(t, last.Notice)
	assert.Equal(t, refusal.CodeStreamExcluded, last.Notice.Code)
}

// An excluded reader's settle cannot read the newest line the file holds of it. Its
// turn fails with that error.
func TestAnExcludedReaderWhoseSettleCannotReadTheFileFailsItsTurn(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveCoverer{}, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	tr.state = readerLeaving
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	demandDone := make(chan struct{})
	close(demandDone)
	tr.settled = tl.settle(ctx, tr, nil, demandDone)

	err := tl.sendLeaving(t.Context(), make(chan TailFrame, 10), tr, true)

	assert.ErrorIs(t, err, context.Canceled)
}
