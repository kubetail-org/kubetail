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

package kubestore

import "context"

// recordHistory adds a row to each history whose value differs from what the cache holds.
// Each statement compares the new values with the stored object and side tables, so it
// must run before the write that replaces them.
func recordHistory(ctx context.Context, st stmts, row objectRow, stamp writeStamp) error {
	if _, err := st.Exec(ctx, stmtRecordPhase, row.UID, stamp.seq, stamp.wall, nullIfEmpty(row.status.Phase)); err != nil {
		return err
	}
	if _, err := st.Exec(ctx, stmtRecordConditions, row.UID, stamp.seq, stamp.wall, row.conditionsJSON); err != nil {
		return err
	}
	if !row.Pod {
		return nil
	}
	_, err := st.Exec(ctx, stmtRecordContainerStatuses, row.UID, stamp.seq, stamp.wall, row.containersJSON)
	return err
}
