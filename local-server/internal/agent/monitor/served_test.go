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

package monitor

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
)

// newTestMonitor is a monitor over a fresh app.db and the fake registration,
// never started: the reads serve what the tests write through its store.
func newTestMonitor(t *testing.T, regs ...Registration) *Monitor {
	t.Helper()
	if regs == nil {
		regs = []Registration{{Name: "fake", Cadence: cadence, Signals: []Signal{crash, flip}, Integration: newFake()}}
	}
	m, err := newTestMonitorOn(t, appdbtest.Open(t), func() time.Time { return t0 }, regs...)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	return m
}

// The list is every registration's signals, in registration order, each with
// its integration; a monitor with none answers an empty list.
func TestListSignalsAnswersEveryRegisteredSignal(t *testing.T) {
	other := Signal{Name: "other.down", Label: "Down", Severity: SeverityCritical}
	m := newTestMonitor(t,
		Registration{Name: "fake", Cadence: cadence, Signals: []Signal{crash, flip}, Integration: newFake()},
		Registration{Name: "other", Cadence: cadence, Signals: []Signal{other}, Integration: newFake()},
	)

	assert.Equal(t, []MonitorSignal{
		{Name: crash.Name, Integration: "fake", Label: "Crash", Severity: SeverityWarning},
		{Name: flip.Name, Integration: "fake", Label: "Flip", Severity: SeverityInfo},
		{Name: other.Name, Integration: "other", Label: "Down", Severity: SeverityCritical},
	}, m.ListSignals())

	none, err := newTestMonitorOn(t, appdbtest.Open(t), wallClock)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, none.Close()) })
	assert.Equal(t, []MonitorSignal{}, none.ListSignals())
}

// A target's read state and unknown signals are derived against the signals
// the build registers: a retired signal's entry is left out, the entries left
// decide the state, and the signals are served sorted by name.
func TestATargetsReadStateIsDerivedFromItsRegisteredSignals(t *testing.T) {
	m := newTestMonitor(t)
	for name, tc := range map[string]struct {
		read    bool
		unknown string
		state   ReadState
		served  []UnknownSignal
	}{
		"never read":         {read: false, unknown: `{}`, state: ReadStateNeverRead, served: []UnknownSignal{}},
		"judging everything": {read: true, unknown: `{}`, state: ReadStateOk, served: []UnknownSignal{}},
		"judging some":       {read: true, unknown: `{"fake.flip":"timeout"}`, state: ReadStatePartial, served: []UnknownSignal{{Name: "fake.flip", Reason: CodeTimeout}}},
		"judging nothing": {read: true, unknown: `{"fake.flip":"disabled", "fake.crash":"not_ready"}`, state: ReadStateFailed,
			served: []UnknownSignal{{Name: "fake.crash", Reason: CodeNotReady}, {Name: "fake.flip", Reason: CodeDisabled}}},
		"a retired signal": {read: true, unknown: `{"fake.gone":"invalid"}`, state: ReadStateOk, served: []UnknownSignal{}},
		"failed but retired": {read: true, unknown: `{"fake.gone":"invalid","fake.flip":"timeout","fake.crash":"timeout"}`, state: ReadStateFailed,
			served: []UnknownSignal{{Name: "fake.crash", Reason: CodeTimeout}, {Name: "fake.flip", Reason: CodeTimeout}}},
		"another integration": {read: true, unknown: `{"other.down":"timeout"}`, state: ReadStateOk, served: []UnknownSignal{}},
	} {
		got, err := m.servedTarget(storedTarget{id: "t1", integration: "fake", read: tc.read, unknown: tc.unknown})
		require.NoError(t, err, name)
		assert.Equal(t, tc.state, got.ReadState, name)
		assert.Equal(t, tc.served, got.UnknownSignals, name)
	}

	_, err := m.servedTarget(storedTarget{id: "t1", integration: "fake", unknown: `[`})
	assert.Error(t, err, "a map that does not decode fails the read")
}

// Two stored maps that differ only in a retired signal's entry serve equal
// targets, so the watch's diff sends no frame between them.
func TestARetiredSignalsEntryLeavesTheTargetEqual(t *testing.T) {
	m := newTestMonitor(t)
	a, err := m.servedTarget(storedTarget{id: "t1", integration: "fake", read: true, unknown: `{"fake.flip":"timeout","fake.gone":"invalid"}`})
	require.NoError(t, err)
	b, err := m.servedTarget(storedTarget{id: "t1", integration: "fake", read: true, unknown: `{"fake.gone":"unavailable","fake.flip":"timeout"}`})
	require.NoError(t, err)
	assert.True(t, a.Equal(b))
}

// Equal counts every field: a record that differs from another in any one is
// not equal to it, so the watch sends it.
func TestEqualCountsEveryField(t *testing.T) {
	t.Run("target", func(t *testing.T) { assertEqualCountsEveryField(t, MonitorTarget.Equal) })
	t.Run("incident", func(t *testing.T) { assertEqualCountsEveryField(t, Incident.Equal) })
}

// assertEqualCountsEveryField changes each field of a zero T in turn, and
// asserts equal tells it from the zero T.
func assertEqualCountsEveryField[T any](t *testing.T, equal func(T, T) bool) {
	var zero T
	require.True(t, equal(zero, zero))
	for i := range reflect.TypeFor[T]().NumField() {
		var changed T
		f := reflect.ValueOf(&changed).Elem().Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("x")
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Int:
			f.SetInt(1)
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		case reflect.Struct:
			if f.Type() == reflect.TypeFor[time.Time]() {
				f.Set(reflect.ValueOf(t0))
			} else {
				f.Field(0).SetString("x")
			}
		default:
			t.Fatalf("%s: a field of kind %s; teach this test to change it", f.Type(), f.Kind())
		}
		assert.False(t, equal(zero, changed), reflect.TypeFor[T]().Field(i).Name)
	}
}

func TestCollectionWatchFrameIDIsItsItems(t *testing.T) {
	t.Run("target", func(t *testing.T) {
		assert.Nil(t, MonitorTargetCollectionWatchFrame{Type: apimeta.CollectionWatchFrameBookmark}.ID())
		frame := MonitorTargetCollectionWatchFrame{Type: apimeta.CollectionWatchFrameAdded, Target: &MonitorTarget{ID: "t1"}}
		assert.Equal(t, new(MonitorTargetID("t1")), frame.ID())
	})
	t.Run("incident", func(t *testing.T) {
		assert.Nil(t, IncidentCollectionWatchFrame{Type: apimeta.CollectionWatchFrameBookmark}.ID())
		frame := IncidentCollectionWatchFrame{Type: apimeta.CollectionWatchFrameAdded, Incident: &Incident{ID: "i1"}}
		assert.Equal(t, new(IncidentID("i1")), frame.ID())
	})
}
