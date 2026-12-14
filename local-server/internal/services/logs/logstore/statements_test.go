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

package logstore

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workload's log view reads its streams through pod_owners on every page, and the
// janitor sweeps pod_owners against streams: each finds a pod's streams off
// streams_pod_uid, and the workload's read takes them in its order, with no sort.
func TestAPodsStreamsAreFoundByIndex(t *testing.T) {
	t.Parallel()

	f := openTestFile(t)
	for _, tc := range []struct {
		id   stmtID
		args []any
	}{
		{stmtSelectOwnedStreams, []any{"owner"}},
		{stmtRemoveOrphanOwners, nil},
	} {
		rows, err := f.db.Query(`EXPLAIN QUERY PLAN `+statements[tc.id].Text, tc.args...)
		require.NoError(t, err)
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			plan = append(plan, detail)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())

		joined := strings.Join(plan, "\n")
		assert.Contains(t, joined, "streams_pod_uid")
		assert.NotRegexp(t, `(?m)^SCAN (s|streams)$`, joined)
		assert.NotContains(t, joined, "TEMP B-TREE")
	}
}
