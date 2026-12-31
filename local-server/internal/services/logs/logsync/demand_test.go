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

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// A demand's own read tells its caller after each batch of lines it writes, newer or
// older. A read that writes no line says nothing.
func TestADemandsReadTellsOfEachBatchItSaves(t *testing.T) {
	t.Parallel()
	noLine := older(fromHalfPast(20), 100)
	noLine.Far = &logstore.Pos{TS: posAt(20).TS + int64(200*time.Millisecond), Ord: -1}
	for name, tc := range map[string]struct {
		d     Demand
		saves bool
	}{
		"newer":   {Demand{At: from(10), Want: 10, Keep: keepAll}, true},
		"older":   {older(logstore.Newest, 10), true},
		"no line": {noLine, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := testRegistry(t, noJanitor, servesWeb1)
			var batches atomic.Int32
			tc.d.Saved = func() { batches.Add(1) }

			_, err := handleOn(t, reg, row, web1Backend()).Cover(t.Context(), tc.d)

			require.NoError(t, err)
			assert.Equal(t, tc.saves, batches.Load() > 0, "batches %d", batches.Load())
		})
	}
}
