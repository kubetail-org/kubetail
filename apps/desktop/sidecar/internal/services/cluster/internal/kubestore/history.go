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
	rv := nullIfEmpty(row.ResourceVersion)
	if _, err := st.Exec(ctx, stmtRecordPhase, row.UID, stamp.seq, stamp.wall, nullIfEmpty(row.status.Phase), rv); err != nil {
		return err
	}
	if _, err := st.Exec(ctx, stmtRecordConditions, row.UID, stamp.seq, stamp.wall, row.conditionsJSON, rv); err != nil {
		return err
	}
	if !row.Pod {
		return nil
	}
	_, err := st.Exec(ctx, stmtRecordContainerStatuses, row.UID, stamp.seq, stamp.wall, row.containersJSON, rv,
		runningImageWriterVersion)
	return err
}

// historyTables are the history tables, each with the statements that clear and trim it. A
// history outlives its object: it goes when the object's deleted_objects row does, when the
// uid comes back as a new object, or when its kind is cleared. A new history table joins this
// list, and every clear and limit reaches it from here.
var historyTables = []struct {
	table string
	// byUIDs deletes the rows of a bound uid list.
	byUIDs                       stmtID
	ageLimit, rowLimit, endLimit stmtID
	// keepsNewest says the age limit keeps each history's newest row, so its batches resume
	// past the last row taken. A spec change keeps none: the current spec is the object's body.
	keepsNewest bool
	// ends says the table has an end limit. A container never goes away and a spec change is
	// not a thing that can, so their tables have none.
	ends bool
}{
	{
		table:       "phase_history",
		byUIDs:      stmtDeletePhaseHistoryOfObjects,
		ageLimit:    stmtTrimPhaseHistoryByAge,
		rowLimit:    stmtTrimPhaseHistoryByRows,
		endLimit:    stmtTrimEndedPhaseHistory,
		keepsNewest: true,
		ends:        true,
	},
	{
		table:       "condition_history",
		byUIDs:      stmtDeleteConditionHistoryOfObjects,
		ageLimit:    stmtTrimConditionHistoryByAge,
		rowLimit:    stmtTrimConditionHistoryByRows,
		endLimit:    stmtTrimEndedConditionHistory,
		keepsNewest: true,
		ends:        true,
	},
	{
		table:       "container_status_history",
		byUIDs:      stmtDeleteContainerStatusHistoryOfPods,
		ageLimit:    stmtTrimContainerStatusHistoryByAge,
		rowLimit:    stmtTrimContainerStatusHistoryByRows,
		keepsNewest: true,
	},
	{
		table:    "spec_changes",
		byUIDs:   stmtDeleteSpecChangesOfObjects,
		ageLimit: stmtTrimSpecChangesByAge,
		rowLimit: stmtTrimSpecChangesByRows,
	},
}

// historyByUIDs is each history table's delete of a bound uid list.
func historyByUIDs() []stmtID {
	ids := make([]stmtID, len(historyTables))
	for i, h := range historyTables {
		ids[i] = h.byUIDs
	}
	return ids
}

// deleteHistories deletes the history of every uid in uids.
func deleteHistories(ctx context.Context, st stmts, uids []string) error {
	return deleteByUIDs(ctx, st, historyByUIDs(), uids)
}
