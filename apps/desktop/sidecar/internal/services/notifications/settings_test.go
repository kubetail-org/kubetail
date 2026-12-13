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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// The settings watch sends the defaults at once, and each write returns what
// the watch then sends. A write of one setting leaves the other as stored.
func TestEachSettingWriteReturnsWhatTheWatchSends(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	st, err := s.WatchSettingsState(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Settings{OSEnabled: true, RetentionDays: 30}, testutil.Recv(t, st.Frames, "the defaults"))

	got, err := s.SetOSEnabled(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, Settings{OSEnabled: false, RetentionDays: 30}, got)
	assert.Equal(t, got, testutil.Recv(t, st.Frames, "the switch off"))

	got, err = s.SetRetentionDays(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, Settings{OSEnabled: false, RetentionDays: 7}, got)
	assert.Equal(t, got, testutil.Recv(t, st.Frames, "the days"))
}

// Days outside the setting's range are refused, and write nothing.
func TestRetentionDaysOutsideTheRangeAreRefused(t *testing.T) {
	t.Parallel()
	s, _ := newTestService(t, maxNotifications)
	for _, days := range []int{0, 366} {
		_, err := s.SetRetentionDays(t.Context(), days)
		assert.ErrorIs(t, err, ErrInvalid, days)
	}
	st, err := s.WatchSettingsState(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(30), testutil.Recv(t, st.Frames, "the stored days").RetentionDays)
}

// A retention lowered under a read notification's age deletes it at once.
func TestALowerRetentionDeletesAtOnce(t *testing.T) {
	t.Parallel()
	s, c := newTestService(t, maxNotifications)
	id := appdb.NewID()
	insert(t, s, alerted(id))
	markRead(t, s, id, t0)
	c.now = t0.Add(10 * 24 * time.Hour)
	rx := s.db.ListenForChanges(appdb.KeyNotifications)
	defer rx.Close()

	_, err := s.SetRetentionDays(t.Context(), 7)
	require.NoError(t, err)

	testutil.Recv(t, rx.Chan(), "the sweep's notice")
	assert.Empty(t, stored(t, s))
}
