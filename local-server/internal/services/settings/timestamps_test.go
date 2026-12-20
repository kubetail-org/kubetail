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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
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
