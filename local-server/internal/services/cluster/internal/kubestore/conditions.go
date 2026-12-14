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

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// conditionRow is one row of the conditions table. The JSON names are the columns, since
// the rows bind as one JSON argument; a nil is a field the body did not give as a string.
type conditionRow struct {
	Type           string  `json:"type"`
	Status         *string `json:"status"`
	Reason         *string `json:"reason"`
	TransitionedAt *int64  `json:"transitioned_at"`
}

// conditionsOf reads an object's status.conditions, of any kind. An entry is a condition
// when it is a map with a non-empty string type; a type listed twice keeps its last entry,
// so the table's key holds.
func conditionsOf(u *unstructured.Unstructured) []conditionRow {
	var rows []conditionRow
	index := map[string]int{}
	for _, c := range nestedSlice(u.Object, "status", "conditions") {
		m, ok := c.(map[string]any)
		if !ok {
			continue
		}
		conditionType, _, _ := unstructured.NestedString(m, "type")
		if conditionType == "" {
			continue
		}
		row := conditionRow{
			Type:           conditionType,
			Status:         nestedStringPtr(m, "status"),
			Reason:         nestedStringPtr(m, "reason"),
			TransitionedAt: timeAt(m, "lastTransitionTime"),
		}
		if i, ok := index[conditionType]; ok {
			rows[i] = row
			continue
		}
		index[conditionType] = len(rows)
		rows = append(rows, row)
	}
	return rows
}

// timeAt is the timestamp at fields in Unix milliseconds, or nil where there is none or it
// does not parse.
func timeAt(m map[string]any, fields ...string) *int64 {
	s, _, _ := unstructured.NestedString(m, fields...)
	ms, ok := parseMillis(s)
	if !ok {
		return nil
	}
	return &ms
}
