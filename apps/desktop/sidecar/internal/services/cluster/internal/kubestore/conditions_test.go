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

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// withConditions is a body of any kind whose status.conditions is conditions.
func withConditions(conditions ...any) map[string]any {
	return map[string]any{
		"apiVersion": "example.com/v1", "kind": "Backup",
		"status": map[string]any{"conditions": conditions},
	}
}

func TestConditionsOfReadsEachCondition(t *testing.T) {
	t.Parallel()

	got := conditionsOf(obj(withConditions(
		map[string]any{"type": "Ready", "status": "False", "reason": "Unhealthy",
			"message": "not saved", "lastTransitionTime": "2026-09-27T10:00:00Z"},
		map[string]any{"type": "Synced", "status": "True"},
	)))

	assert.Equal(t, []conditionRow{
		{Type: "Ready", Status: new("False"), Reason: new("Unhealthy"), TransitionedAt: new(int64(1790503200000))},
		{Type: "Synced", Status: new("True")},
	}, got)
}

// Only a map with a non-empty string type is a condition. A status or reason that is not
// a string, as some custom resources report, and a time that will not parse, read as none.
func TestConditionsOfSkipsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	got := conditionsOf(obj(withConditions(
		"Ready",
		map[string]any{"status": "True"},
		map[string]any{"type": "", "status": "True"},
		map[string]any{"type": true},
		map[string]any{"type": "Done", "status": true, "reason": int64(3), "lastTransitionTime": "yesterday"},
	)))

	assert.Equal(t, []conditionRow{{Type: "Done"}}, got)
}

// A type listed twice keeps its last entry, in the place of its first, so the table's key
// on the type holds.
func TestConditionsOfKeepsTheLastOfARepeatedType(t *testing.T) {
	t.Parallel()

	got := conditionsOf(obj(withConditions(
		map[string]any{"type": "Ready", "status": "False"},
		map[string]any{"type": "Synced", "status": "True"},
		map[string]any{"type": "Ready", "status": "True"},
	)))

	assert.Equal(t, []conditionRow{{Type: "Ready", Status: new("True")}, {Type: "Synced", Status: new("True")}}, got)
}

func TestConditionsOfAnObjectWithNone(t *testing.T) {
	t.Parallel()

	assert.Empty(t, conditionsOf(obj(map[string]any{"apiVersion": "v1", "kind": "ConfigMap"})))
	assert.Empty(t, conditionsOf(obj(map[string]any{"status": map[string]any{"conditions": "Ready"}})))
}

// backup is a custom resource with uid at resourceVersion rv carrying conditions.
func backup(uid, rv string, conditions ...any) *unstructured.Unstructured {
	u := obj(withConditions(conditions...))
	u.Object["metadata"] = map[string]any{"uid": uid, "name": "nightly", "namespace": "prod", "resourceVersion": rv}
	return u
}

var backupKind = Kind{APIVersion: "example.com/v1", Kind: "Backup", Resource: "backups"}

// The table holds the object's current conditions, rewritten with every write: a condition
// the object dropped goes, and a time that moved is moved.
func TestTheConditionsTableHoldsAnObjectsCurrentConditions(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	applyAll(t, s, backupKind,
		backup("uid-1", "1",
			map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": "2026-09-27T10:00:00Z"},
			map[string]any{"type": "Synced", "status": "False", "reason": "OutOfSync"}),
		backup("uid-1", "2",
			map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": "2026-09-27T11:00:00Z"}))

	assert.Equal(t, [][]any{{"Ready", "True", nil, int64(1790506800000)}},
		rowsOf(t, s, `SELECT type, status, reason, transitioned_at FROM conditions WHERE object_uid = 'uid-1'`))
}
