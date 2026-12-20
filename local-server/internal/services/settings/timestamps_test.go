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

package settings

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/systemtimezone"
)

var defaultTimestampSettings = TimestampSettings{Timezone: "UTC", Format: TimestampISO8601, Precision: 3}

func timestampSettingsOf(t *testing.T, s *Store) TimestampSettings {
	t.Helper()
	ts, err := s.GetTimestampSettings(t.Context())
	require.NoError(t, err)
	return ts
}

// Out of the box, a time is ISO 8601 in UTC, to the millisecond.
func TestTimestampSettingsDefaultToISO8601InUTC(t *testing.T) {
	t.Parallel()
	assert.Equal(t, defaultTimestampSettings, timestampSettingsOf(t, newStore(t)))
}

// Each write changes its setting alone and answers the settings it left.
func TestATimestampSettingWriteLeavesTheOthersAlone(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()

	ts, err := s.SetTimezone(ctx, "Europe/Istanbul")
	require.NoError(t, err)
	assert.Equal(t, TimestampSettings{Timezone: "Europe/Istanbul", Format: TimestampISO8601, Precision: 3}, ts)

	ts, err = s.SetTimestampFormat(ctx, TimestampRFC3339)
	require.NoError(t, err)
	assert.Equal(t, TimestampSettings{Timezone: "Europe/Istanbul", Format: TimestampRFC3339, Precision: 3}, ts)

	ts, err = s.SetTimestampPrecision(ctx, 9)
	require.NoError(t, err)
	want := TimestampSettings{Timezone: "Europe/Istanbul", Format: TimestampRFC3339, Precision: 9}
	assert.Equal(t, want, ts)
	assert.Equal(t, want, timestampSettingsOf(t, s))

	// Whole seconds.
	ts, err = s.SetTimestampPrecision(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(0), ts.Precision)
	ts, err = s.SetTimestampPrecision(ctx, 9)
	require.NoError(t, err)
	assert.Equal(t, want, ts)

	ts, err = s.SetTimezone(ctx, SystemTimezone)
	require.NoError(t, err)
	assert.Equal(t, SystemTimezone, ts.Timezone)
}

// A value Kubetail cannot use is refused, and nothing is written.
func TestATimestampSettingKubetailCannotUseIsRefused(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	ctx := t.Context()

	for _, tz := range []string{"", "Local", "localtime", "Etc/GMT-3", "posix/Europe/Paris", "Europe//Paris", "Europe/./Paris", "Europe/", "Mars/Olympus_Mons", "Europe/Nowhere", "../etc/passwd"} {
		_, err := s.SetTimezone(ctx, tz)
		var refusal SettingRefusal
		require.ErrorAs(t, err, &refusal, "zone %q", tz)
		assert.ErrorIs(t, err, errTimezone)
	}
	_, err := s.SetTimestampFormat(ctx, "rfc1123")
	assert.ErrorIs(t, err, errTimestampFormat)
	for _, digits := range []int64{-3, 1, 4, 12} {
		_, err := s.SetTimestampPrecision(ctx, digits)
		assert.ErrorIs(t, err, errTimestampPrecision, "%d digits", digits)
	}
	assert.Equal(t, 0, settingsCount(t, db), "nothing was written")
}

// A stored value Kubetail cannot use reads as its default.
func TestAStoredTimestampSettingKubetailCannotUseReadsAsItsDefault(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	for _, row := range [][2]any{
		{"timestamps.timezone", "Nowhere/Here"},
		{"timestamps.format", "rfc1123"},
		{"timestamps.precision", 4},
	} {
		exec(t, db, `INSERT INTO settings (key, cluster_id, value, created_at, updated_at) VALUES (?, NULL, ?, 0, 0)`, row[0], row[1])
	}
	assert.Equal(t, defaultTimestampSettings, timestampSettingsOf(t, s))
}

// Each write notifies its watchers after its commit; a refused one, none.
func TestATimestampSettingWriteNotifies(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	changes := s.ListenForTimestampSettingsChanges()
	t.Cleanup(changes.Close)

	_, err := s.SetTimestampFormat(t.Context(), TimestampUnix)
	require.NoError(t, err)
	testutil.Recv(t, changes.Chan(), "the write")

	_, err = s.SetTimestampPrecision(t.Context(), 5)
	require.Error(t, err)
	// A negative assertion: a refused write commits nothing.
	testutil.NoRecv(t, changes.Chan(), 20*time.Millisecond, "a refused write's notice")
}

// A read that fails is an error, never the defaults.
func TestATimestampSettingsReadThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	exec(t, db, `DROP TABLE settings`)

	_, err := s.GetTimestampSettings(t.Context())
	assert.Error(t, err)
	_, err = s.SetTimezone(t.Context(), "UTC")
	assert.Error(t, err)
}

// A zone resolves to its location and its name; a zone Check would refuse is UTC.
func TestTimestampSettingsLocation(t *testing.T) {
	t.Parallel()
	for _, tz := range []string{"UTC", "Europe/Istanbul"} {
		loc, name := TimestampSettings{Timezone: tz}.Location()
		assert.Equal(t, tz, loc.String())
		assert.Equal(t, tz, name)
	}
	loc, name := TimestampSettings{Timezone: "Nowhere/Land"}.Location()
	assert.Equal(t, time.UTC, loc)
	assert.Equal(t, "UTC", name)
}

// fakeSystemTimezone is a machine whose zone a test sets, and whose change it
// sends.
type fakeSystemTimezone struct {
	zone    atomic.Pointer[systemtimezone.Zone]
	changes chan systemtimezone.Zone
}

// newFakeSystemTimezone is a machine whose zone is named name, or has no name
// or location for "".
func newFakeSystemTimezone(name string) *fakeSystemTimezone {
	f := &fakeSystemTimezone{changes: make(chan systemtimezone.Zone)}
	f.set(name)
	return f
}

func (f *fakeSystemTimezone) set(name string) {
	z := systemtimezone.Zone{Name: name}
	if name != "" {
		z.Location, _ = time.LoadLocation(name)
	}
	f.zone.Store(&z)
}

func (f *fakeSystemTimezone) Zone() systemtimezone.Zone {
	return *f.zone.Load()
}

func (f *fakeSystemTimezone) ListenForChanges() (<-chan systemtimezone.Zone, func()) {
	return f.changes, func() { close(f.changes) }
}

// Every read and every write answers the machine's zone, read then, and
// Location resolves system to it.
func TestTheTimestampSettingsCarryTheSystemTimezone(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	machine := newFakeSystemTimezone("Asia/Tokyo")
	s.systemTimezone = machine

	assert.Equal(t, "Asia/Tokyo", timestampSettingsOf(t, s).SystemTimezone)
	machine.set("Europe/Lisbon")
	ts, err := s.SetTimezone(t.Context(), SystemTimezone)
	require.NoError(t, err)
	assert.Equal(t, "Europe/Lisbon", ts.SystemTimezone)
	loc, name := ts.Location()
	assert.Equal(t, "Europe/Lisbon", loc.String())
	assert.Equal(t, "Europe/Lisbon", name)
}

// Each change of the machine's zone notifies the timestamp settings'
// listeners, until the watch's stop.
func TestAChangeOfTheSystemTimezoneNotifies(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	machine := newFakeSystemTimezone("Asia/Tokyo")
	s.systemTimezone = machine
	changes := s.ListenForTimestampSettingsChanges()
	t.Cleanup(changes.Close)

	stop, err := s.StartSystemTimezoneWatch(t.Context())
	require.NoError(t, err)
	machine.changes <- machine.Zone()
	testutil.Recv(t, changes.Chan(), "the change")
	require.NoError(t, stop(t.Context()))
}

// WithSystemTimezone reads the machine's zone through the reader.
func TestWithSystemTimezone(t *testing.T) {
	t.Parallel()
	r := systemtimezone.New()
	s, err := Open(appdbtest.Open(t), WithSystemTimezone(r))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	assert.Same(t, r, s.systemTimezone)
}
