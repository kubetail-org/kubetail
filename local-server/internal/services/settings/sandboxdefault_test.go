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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// sandboxDefaultReader is a Store or a Service.
type sandboxDefaultReader interface {
	GetSandboxDefault(ctx context.Context, cluster apimeta.ClusterID) (SandboxDefault, error)
}

func sandboxDefaultOf(t *testing.T, s sandboxDefaultReader, cluster apimeta.ClusterID) SandboxDefault {
	t.Helper()
	d, err := s.GetSandboxDefault(t.Context(), cluster)
	require.NoError(t, err)
	return d
}

// builtInDefault is every default as Kubetail declares it.
var builtInDefault = SandboxDefault{
	Enabled:     SettingDefault{true, SourceBuiltIn},
	FullNetwork: SettingDefault{false, SourceBuiltIn},
	AWS:         SettingDefault{true, SourceBuiltIn},
	GitHub:      SettingDefault{true, SourceBuiltIn},
	GCP:         SettingDefault{true, SourceBuiltIn},
	Azure:       SettingDefault{true, SourceBuiltIn},
}

// builtInBut is builtInDefault with change made to it.
func builtInBut(change func(*SandboxDefault)) SandboxDefault {
	d := builtInDefault
	change(&d)
	return d
}

// outsideBy is new chats started outside the sandbox by source.
func outsideBy(source SettingSource) SandboxDefault {
	return builtInBut(func(d *SandboxDefault) { d.Enabled = SettingDefault{false, source} })
}

// enabledDefault names the sandbox switch's default alone.
func enabledDefault(on bool) SandboxDefaultPatch { return SandboxDefaultPatch{Enabled: &on} }

// setDefault writes what patch names of cluster's defaults through s and answers
// the defaults it left.
func setDefault(t *testing.T, s *Store, cluster apimeta.ClusterID, patch SandboxDefaultPatch) SandboxDefault {
	t.Helper()
	d, err := s.SetSandboxDefault(t.Context(), cluster, patch)
	require.NoError(t, err)
	return d
}

// clearDefault clears what expected names of cluster's defaults through s, and
// answers the defaults it left.
func clearDefault(t *testing.T, s *Store, cluster apimeta.ClusterID, expected SandboxDefaultPatch) SandboxDefault {
	t.Helper()
	d, err := s.ClearSandboxDefault(t.Context(), cluster, expected)
	require.NoError(t, err)
	return d
}

// Out of the box, a new chat starts in the sandbox with network off and each
// cloud platform on, on every cluster.
func TestANewChatStartsAtTheDeclaredDefaults(t *testing.T) {
	t.Parallel()
	s, _ := storeWithClusters(t)
	assert.Equal(t, builtInDefault, sandboxDefaultOf(t, s, ""))
	assert.Equal(t, builtInDefault, sandboxDefaultOf(t, s, "dev"))
}

// A cluster's value wins, then every cluster's, then the declared one, for each
// default alone, and each says which it is.
func TestAClustersSandboxDefaultOverridesEveryClusters(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		patch func(*bool) SandboxDefaultPatch
		field func(*SandboxDefault) *SettingDefault
	}{
		"sandbox.default.enabled":                  {func(v *bool) SandboxDefaultPatch { return SandboxDefaultPatch{Enabled: v} }, func(d *SandboxDefault) *SettingDefault { return &d.Enabled }},
		"sandbox.default.capabilities.fullNetwork": {func(v *bool) SandboxDefaultPatch { return SandboxDefaultPatch{FullNetwork: v} }, func(d *SandboxDefault) *SettingDefault { return &d.FullNetwork }},
		"sandbox.default.capabilities.aws":         {func(v *bool) SandboxDefaultPatch { return SandboxDefaultPatch{AWS: v} }, func(d *SandboxDefault) *SettingDefault { return &d.AWS }},
		"sandbox.default.capabilities.github":      {func(v *bool) SandboxDefaultPatch { return SandboxDefaultPatch{GitHub: v} }, func(d *SandboxDefault) *SettingDefault { return &d.GitHub }},
		"sandbox.default.capabilities.gcp":         {func(v *bool) SandboxDefaultPatch { return SandboxDefaultPatch{GCP: v} }, func(d *SandboxDefault) *SettingDefault { return &d.GCP }},
		"sandbox.default.capabilities.azure":       {func(v *bool) SandboxDefaultPatch { return SandboxDefaultPatch{Azure: v} }, func(d *SandboxDefault) *SettingDefault { return &d.Azure }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, db := storeWithClusters(t)
			with := func(value bool, source SettingSource) SandboxDefault {
				return builtInBut(func(d *SandboxDefault) { *tc.field(d) = SettingDefault{value, source} })
			}
			builtIn := builtInDefault
			declared := tc.field(&builtIn).Value

			assert.Equal(t, with(!declared, SourceGlobal), setDefault(t, s, "", tc.patch(new(!declared))))
			assert.Equal(t, with(!declared, SourceGlobal), sandboxDefaultOf(t, s, "dev"))
			assert.Equal(t, with(declared, SourceCluster), setDefault(t, s, "dev", tc.patch(&declared)), "the write answers what it left")
			assert.Equal(t, with(declared, SourceCluster), sandboxDefaultOf(t, s, "dev"))
			assert.Equal(t, with(!declared, SourceGlobal), sandboxDefaultOf(t, s, "prod"))
			assert.Equal(t, with(!declared, SourceGlobal), sandboxDefaultOf(t, s, ""))
			var stored int
			require.NoError(t, db.Read.QueryRow(`SELECT count(*) FROM settings WHERE key = ?`, name).Scan(&stored))
			assert.Equal(t, 2, stored)

			assert.Equal(t, with(!declared, SourceGlobal), clearDefault(t, s, "dev", tc.patch(new(!declared))), "a clear takes it back")
			assert.Equal(t, with(!declared, SourceGlobal), sandboxDefaultOf(t, s, "dev"))
		})
	}
}

// One set writes the switch's default and a capability's, and answers both.
func TestOneSetWritesEveryDefaultItNames(t *testing.T) {
	t.Parallel()
	s, _ := storeWithClusters(t)
	d := setDefault(t, s, "dev", SandboxDefaultPatch{Enabled: new(false), AWS: new(false)})
	assert.Equal(t, builtInBut(func(d *SandboxDefault) {
		d.Enabled = SettingDefault{false, SourceCluster}
		d.AWS = SettingDefault{false, SourceCluster}
	}), d)
}

// A clear that would land any default elsewhere than its caller saw writes
// nothing: the caller decided whether to confirm on what it saw.
func TestASandboxDefaultClearThatLandsElsewhereIsRefused(t *testing.T) {
	t.Parallel()
	s, _ := storeWithClusters(t)
	setDefault(t, s, "", SandboxDefaultPatch{FullNetwork: new(true)})
	own := setDefault(t, s, "dev", SandboxDefaultPatch{FullNetwork: new(false), AWS: new(false)})
	changes := s.ListenForSandboxDefaultChanges()
	t.Cleanup(changes.Close)

	_, err := s.ClearSandboxDefault(t.Context(), "dev", SandboxDefaultPatch{FullNetwork: new(false), AWS: new(true)})
	assert.ErrorIs(t, err, ErrSandboxDefaultChanged)
	assert.Equal(t, own, sandboxDefaultOf(t, s, "dev"), "the cluster keeps its own, AWS included")
	// A negative assertion: a notice is sent after the commit, and a refused
	// clear commits nothing.
	testutil.NoRecv(t, changes.Chan(), 20*time.Millisecond, "a refused clear's notice")
}

// A value Kubetail cannot use is the confined one, whichever scope holds it: in
// the sandbox, with the capability off.
func TestASandboxDefaultKubetailCannotUseIsConfined(t *testing.T) {
	t.Parallel()
	s, db := storeWithClusters(t)
	setDefault(t, s, "", enabledDefault(false))
	exec(t, db, `INSERT INTO settings (key, cluster_id, value, created_at, updated_at) VALUES
		('sandbox.default.enabled', 'dev', 'yes', 0, 0), ('sandbox.default.capabilities.fullNetwork', 'dev', 'on', 0, 0), ('sandbox.default.capabilities.aws', 'dev', 7, 0, 0)`)

	assert.Equal(t, builtInBut(func(d *SandboxDefault) {
		d.Enabled = SettingDefault{true, SourceCluster}
		d.FullNetwork = SettingDefault{false, SourceCluster}
		d.AWS = SettingDefault{false, SourceCluster}
	}), sandboxDefaultOf(t, s, "dev"))

	exec(t, db, `UPDATE settings SET value = 7 WHERE key = 'sandbox.default.enabled' AND cluster_id IS NULL`)
	assert.Equal(t, builtInBut(func(d *SandboxDefault) { d.Enabled.Source = SourceGlobal }), sandboxDefaultOf(t, s, ""))
}

// The defaults' read takes their rows through the index.
func TestTheSandboxDefaultsReadTheirRowsAlone(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	assert.Contains(t, queryPlan(t, db, statements[stmtSelectSandboxDefaults].Text, "dev"), "USING INDEX settings_cluster_key")
	for _, e := range sandboxDefaultEntries {
		assert.True(t, e.Key >= "sandbox.default." && e.Key < "sandbox.default/", e.Key)
	}
}

// A cluster that is gone, or awaiting deletion, takes no value.
func TestASandboxDefaultForAGoneClusterIsRefused(t *testing.T) {
	t.Parallel()
	s, db := storeWithClusters(t)
	ctx := t.Context()
	exec(t, db, `UPDATE clusters SET delete_requested_at = 1 WHERE id = 'prod'`)

	_, err := s.SetSandboxDefault(ctx, "gone", enabledDefault(false))
	assert.ErrorIs(t, err, ErrClusterGone)
	_, err = s.SetSandboxDefault(ctx, "prod", enabledDefault(false))
	assert.ErrorIs(t, err, ErrClusterGone)
	_, err = s.ClearSandboxDefault(ctx, "gone", enabledDefault(true))
	assert.ErrorIs(t, err, ErrClusterGone)
	assert.Equal(t, 0, settingsCount(t, db), "nothing was written")
}

// Each write notifies its watchers, after its commit.
func TestASandboxDefaultWriteNotifies(t *testing.T) {
	t.Parallel()
	s, _ := storeWithClusters(t)
	changes := s.ListenForSandboxDefaultChanges()
	t.Cleanup(changes.Close)

	setDefault(t, s, "", enabledDefault(false))
	testutil.Recv(t, changes.Chan(), "the write of every cluster's")
	clearDefault(t, s, "dev", enabledDefault(false))
	testutil.Recv(t, changes.Chan(), "the clear")
}

// A read that fails is an error, never a default: a caller that starts a chat must
// not start it on a guess.
func TestASandboxDefaultReadThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	s, db := storeWithClusters(t)
	exec(t, db, `DROP TABLE settings`)

	_, err := s.GetSandboxDefault(t.Context(), "")
	assert.Error(t, err)
	_, err = s.SetSandboxDefault(t.Context(), "", enabledDefault(false))
	assert.Error(t, err)
	_, err = s.ClearSandboxDefault(t.Context(), "dev", enabledDefault(true))
	assert.Error(t, err)
}

// A machine with no sandbox has no default to keep: every scope's is the
// declared one, a stored value is ignored and a change is refused.
func TestASandboxDefaultWithoutASandbox(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	seedCluster(t, db, "dev", "dev-eks")
	store := openStore(t, db)
	assert.Equal(t, outsideBy(SourceGlobal), setDefault(t, store, "", enabledDefault(false)))
	s := NewService(store, nil, nil, nil, "")

	assert.Equal(t, builtInDefault, sandboxDefaultOf(t, s, "dev"))
	_, err := s.SetSandboxDefault(t.Context(), "dev", enabledDefault(false))
	assert.ErrorIs(t, err, ErrNoSandbox)
	_, err = s.ClearSandboxDefault(t.Context(), "dev", enabledDefault(true))
	assert.ErrorIs(t, err, ErrNoSandbox)
}
