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
	"database/sql"
	"errors"
)

// The notification settings are two keys: notifications.os.enabled, whether a
// new notification is queued for the OS, and notifications.retention_days, how
// long a read notification is kept. services/notifications reads them inside its
// own transactions, through what this file exports.

const (
	notificationOSEnabledKey     = "notifications.os.enabled"
	notificationRetentionDaysKey = "notifications.retention_days"
)

var errRetentionDays = errors.New("a retention is from 1 to 365 days")

// Off is the strictest: a value Kubetail cannot use shows nothing through the OS.
var notificationOSEnabled = Entry[bool]{Key: notificationOSEnabledKey, Default: true, Strictest: new(false)}

var notificationRetentionDays = Entry[int64]{
	Key:     notificationRetentionDaysKey,
	Default: 30,
	Check: func(days int64) error {
		if days < 1 || days > 365 {
			return errRetentionDays
		}
		return nil
	},
}

// NotificationSettings is the notification settings' values.
type NotificationSettings struct {
	OSEnabled     bool
	RetentionDays int64
}

// SelectNotificationSettings reads both settings' rows for every cluster;
// NotificationSettingsOf reads them.
const SelectNotificationSettings = `SELECT key, value FROM settings
	WHERE ifnull(cluster_id, '') = '' AND key IN ('` + notificationOSEnabledKey + `', '` + notificationRetentionDaysKey + `')`

// NotificationSettingsOf is the values SelectNotificationSettings' rows hold,
// each setting's default for no row or a NULL. It closes rows.
func NotificationSettingsOf(rows *sql.Rows) (NotificationSettings, error) {
	stored, err := scanSettings[string](rows)
	if err != nil { // coverage:ignore scanSettings fails only past a row that read
		return NotificationSettings{}, err
	}
	return NotificationSettings{
		OSEnabled:     notificationOSEnabled.valueIn(stored),
		RetentionDays: notificationRetentionDays.valueIn(stored),
	}, nil
}

// UpsertNotificationSetting writes one notification setting; its arguments are
// NotificationOSEnabledValues or NotificationRetentionDaysValues.
const UpsertNotificationSetting = upsertSettingQuery

// NotificationOSEnabledValues is UpsertNotificationSetting's arguments for the
// OS switch.
func NotificationOSEnabledValues(enabled bool, at int64) []any {
	raw, _ := notificationOSEnabled.encode(enabled) // the switch has no check
	return []any{notificationOSEnabled.Key, "", raw, at}
}

// NotificationRetentionDaysValues is UpsertNotificationSetting's arguments for
// the retention: a SettingRefusal for days outside 1 to 365.
func NotificationRetentionDaysValues(days, at int64) ([]any, error) {
	raw, err := notificationRetentionDays.encode(days)
	if err != nil {
		return nil, err
	}
	return []any{notificationRetentionDays.Key, "", raw, at}, nil
}
