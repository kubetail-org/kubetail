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

package notifications

import (
	"context"
	"fmt"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
)

// Settings is the notification settings: the OS switch, and how many days a
// read notification is kept.
type Settings = settings.NotificationSettings

// SetOSEnabled writes the OS switch, and answers the settings as the watch
// then sends them.
func (s *Service) SetOSEnabled(ctx context.Context, enabled bool) (Settings, error) {
	return s.writeSetting(ctx, settings.NotificationOSEnabledValues(enabled, s.clock().UnixMilli()), false)
}

// SetRetentionDays writes the retention, sweeps under it at once rather than
// at the next tick, and answers the settings as the watch then sends them;
// ErrInvalid for days outside the setting's range.
func (s *Service) SetRetentionDays(ctx context.Context, days int) (Settings, error) {
	values, err := settings.NotificationRetentionDaysValues(int64(days), s.clock().UnixMilli())
	if err != nil {
		return Settings{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return s.writeSetting(ctx, values, true)
}

// writeSetting upserts one setting's row and reads both back in one
// transaction, then notifies the settings key. With sweep set, the same
// transaction sweeps under the retention it read back, so a concurrent write
// cannot change the retention between the two.
func (s *Service) writeSetting(ctx context.Context, values []any, sweep bool) (Settings, error) {
	var out Settings
	var deleted bool
	err := s.set.InTx(ctx, func(st stmts) error {
		if _, err := st.Exec(ctx, stmtUpsertSetting, values...); err != nil { // coverage:ignore a write on the writer fails only on a closed pool, which outlives the service
			return fmt.Errorf("write notification setting: %w", err)
		}
		var err error
		if out, err = s.readSettings(ctx, st); err != nil || !sweep {
			return err
		}
		deleted, err = s.deleteExpired(ctx, st, out.RetentionDays)
		return err
	})
	if err != nil { // coverage:ignore the write, the read back and the sweep fail only on a closed pool, which outlives the service
		return Settings{}, err
	}
	s.db.Notify(appdb.KeySettings)
	if deleted {
		s.db.Notify(appdb.KeyNotifications)
	}
	return out, nil
}
