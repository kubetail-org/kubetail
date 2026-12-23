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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
)

var cloudPlatforms = []permissions.Target{permissions.AWS, permissions.GitHub, permissions.GCP, permissions.Azure}

func TestEachCloudPlatformStartsOn(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	sw, err := s.GetCloudPlatformSwitches(t.Context())
	require.NoError(t, err)
	for _, target := range cloudPlatforms {
		assert.True(t, sw.On(target), target)
	}
	assert.False(t, sw.On(permissions.Kubernetes), "the cluster has no switch")
}

// A write turns one switch, and leaves the others.
func TestSetCloudPlatformSwitchWritesOneSwitch(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	for i, target := range cloudPlatforms {
		require.NoError(t, s.SetCloudPlatformSwitch(ctx, target, false))
		sw, err := s.GetCloudPlatformSwitches(ctx)
		require.NoError(t, err)
		for j, other := range cloudPlatforms {
			assert.Equal(t, j > i, sw.On(other), "%s after %s is off", other, target)
		}
	}
	require.NoError(t, s.SetCloudPlatformSwitch(ctx, permissions.GitHub, true))
	require.NoError(t, s.SetCloudPlatformSwitch(ctx, permissions.GitHub, true), "a write of the value it holds")
	sw, err := s.GetCloudPlatformSwitches(ctx)
	require.NoError(t, err)
	assert.Equal(t, CloudPlatformSwitches{GitHub: true}, sw)
}

func TestTheClusterHasNoCloudPlatformSwitch(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	assert.ErrorIs(t, s.SetCloudPlatformSwitch(t.Context(), permissions.Kubernetes, false), ErrNoCloudPlatformSwitch)
	sw, err := s.GetCloudPlatformSwitches(t.Context())
	require.NoError(t, err)
	assert.Equal(t, CloudPlatformSwitches{AWS: true, GitHub: true, GCP: true, Azure: true}, sw, "nothing was written")
}

// A read that fails is an error, never a default: each caller decides what it
// reads as.
func TestACloudPlatformSwitchReadThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	exec(t, db, `DROP TABLE settings`)

	_, err := s.GetCloudPlatformSwitches(t.Context())
	assert.Error(t, err)
	assert.Error(t, s.SetCloudPlatformSwitch(t.Context(), permissions.AWS, false))
}

// The switches' read takes their four rows through the index, so a run's
// start reads no other setting.
func TestTheSwitchesReadTheirRowsAlone(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	exec(t, db, `INSERT INTO settings (key, value, created_at, updated_at) VALUES ('sandbox.path', '~/bin:$PATH', 0, 0)`)
	plan := queryPlan(t, db, statements[stmtSelectCloudPlatformSwitches].Text, cloudPlatformSwitchKeys()...)
	assert.Contains(t, plan, "USING INDEX settings_cluster_key")

	rows, err := db.Read.Query(statements[stmtSelectCloudPlatformSwitches].Text, cloudPlatformSwitchKeys()...)
	require.NoError(t, err)
	stored, err := scanSettings[string](rows)
	require.NoError(t, err)
	assert.Empty(t, stored, "the PATH is not a switch")
}

// A switch whose stored value Kubetail cannot use is off; the others keep
// theirs, and a NULL is the default, on.
func TestASwitchValueKubetailCannotUseIsOff(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	exec(t, db, `INSERT INTO settings (key, value, created_at, updated_at) VALUES ('sandbox.aws.enabled', 'yes', 0, 0), ('sandbox.gcp.enabled', NULL, 0, 0)`)

	sw, err := s.GetCloudPlatformSwitches(t.Context())
	require.NoError(t, err)
	assert.Equal(t, CloudPlatformSwitches{GitHub: true, GCP: true, Azure: true}, sw)
}

// The watch sends every switch at once, then again on each write, and ends
// without an error once its caller leaves.
func TestTheSwitchesWatchSendsEveryOneOnEachWrite(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	st := s.WatchCloudPlatformSwitchesState(ctx)
	assert.Equal(t, CloudPlatformSwitches{AWS: true, GitHub: true, GCP: true, Azure: true}, testutil.Recv(t, st.Frames, "the first frame"))

	require.NoError(t, s.SetCloudPlatformSwitch(t.Context(), permissions.AWS, false))
	assert.Equal(t, CloudPlatformSwitches{GitHub: true, GCP: true, Azure: true}, testutil.Recv(t, st.Frames, "the write's frame"))

	cancel()
	testutil.WaitClosed(t, st.Frames, "the watch to end")
	assert.NoError(t, st.Err())
}

// A caller that leaves before its first frame is read ends the watch too.
func TestTheSwitchesWatchEndsWithItsCaller(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	st := newStore(t).WatchCloudPlatformSwitchesState(ctx)
	testutil.WaitClosed(t, st.Frames, "the watch to end")
	assert.NoError(t, st.Err())
}

func TestTheSwitchesWatchEndsWithAFailedRead(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	exec(t, db, `DROP TABLE settings`)
	st := s.WatchCloudPlatformSwitchesState(t.Context())
	testutil.WaitClosed(t, st.Frames, "the watch to end")
	assert.Error(t, st.Err())
}
