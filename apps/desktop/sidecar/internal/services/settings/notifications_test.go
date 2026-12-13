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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
)

// readNotificationSettings is the notification settings db holds.
func readNotificationSettings(t *testing.T, db *appdb.DB) NotificationSettings {
	t.Helper()
	rows, err := db.Read.Query(SelectNotificationSettings)
	require.NoError(t, err)
	s, err := NotificationSettingsOf(rows)
	require.NoError(t, err)
	return s
}

// With no rows the OS switch is on and the retention is 30 days; each write
// round-trips through its row.
func TestTheNotificationSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	assert.Equal(t, NotificationSettings{OSEnabled: true, RetentionDays: 30}, readNotificationSettings(t, db))

	exec(t, db, UpsertNotificationSetting, NotificationOSEnabledValues(false, 1)...)
	args, err := NotificationRetentionDaysValues(7, 1)
	require.NoError(t, err)
	exec(t, db, UpsertNotificationSetting, args...)
	assert.Equal(t, NotificationSettings{OSEnabled: false, RetentionDays: 7}, readNotificationSettings(t, db))
}

// A retention outside 1 to 365 days is refused. A stored value Kubetail cannot
// use reads as the strictest: the OS switch off, the retention 30 days.
func TestANotificationSettingKubetailCannotUseIsTheStrictest(t *testing.T) {
	t.Parallel()
	for _, days := range []int64{0, -1, 366} {
		_, err := NotificationRetentionDaysValues(days, 1)
		assert.ErrorAs(t, err, new(SettingRefusal), "%d", days)
	}

	db := appdbtest.Open(t)
	exec(t, db, UpsertNotificationSetting, notificationOSEnabledKey, "", "on", int64(1))
	exec(t, db, UpsertNotificationSetting, notificationRetentionDaysKey, "", int64(400), int64(1))
	assert.Equal(t, NotificationSettings{OSEnabled: false, RetentionDays: 30}, readNotificationSettings(t, db))
}
