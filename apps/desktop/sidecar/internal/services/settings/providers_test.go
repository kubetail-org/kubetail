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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
)

func TestEveryProviderStartsOn(t *testing.T) {
	t.Parallel()
	off, err := newStore(t).OffProviders(t.Context())
	require.NoError(t, err)
	assert.Empty(t, off)
}

// A provider named to start off is off until a row turns it on: with no row,
// and with a NULL, which is the default.
func TestAProviderCanStartOff(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	ctx := t.Context()
	exec(t, db, `INSERT INTO settings (key, value, created_at, updated_at) VALUES ('model_providers.lmstudio.enabled', NULL, 0, 0)`)

	off, err := s.OffProviders(ctx, "ollama", "lmstudio")
	require.NoError(t, err)
	assert.Equal(t, []string{"lmstudio", "ollama"}, off)

	require.NoError(t, s.SetProviderEnabled(ctx, "ollama", true))
	off, err = s.OffProviders(ctx, "ollama", "lmstudio")
	require.NoError(t, err)
	assert.Equal(t, []string{"lmstudio"}, off)
}

// A write turns one provider off or back on; turning it on keeps its row.
func TestSetProviderEnabledWritesOneProvider(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	ctx := t.Context()
	require.NoError(t, s.SetProviderEnabled(ctx, "openai", false))
	require.NoError(t, s.SetProviderEnabled(ctx, "anthropic", false))
	require.NoError(t, s.SetProviderEnabled(ctx, "anthropic", true))

	off, err := s.OffProviders(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"openai"}, off)
	var n int
	require.NoError(t, db.Read.QueryRow(`SELECT count(*) FROM settings WHERE key = 'model_providers.anthropic.enabled' AND value = 1`).Scan(&n))
	assert.Equal(t, 1, n)
}

// A value Kubetail cannot use turns its provider off. A NULL is the default,
// on; a cluster's row and a key outside the providers are not a provider's
// switch.
func TestAProviderValueKubetailCannotUseIsOff(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	seedCluster(t, db, "dev", "dev-eks")
	exec(t, db, `INSERT INTO settings (key, cluster_id, value, created_at, updated_at) VALUES
		('model_providers.groq.enabled', NULL, 'yes', 0, 0),
		('model_providers.xai.enabled', NULL, NULL, 0, 0),
		('model_providers.mistral.enabled', 'dev', 0, 0, 0),
		('model_providers.openai.extra', NULL, 0, 0, 0),
		('tools.Bash.enabled', NULL, 0, 0, 0)`)

	off, err := s.OffProviders(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"groq"}, off)
}

// A read that fails is an error, never a default.
func TestAProviderSwitchReadThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	s := openStore(t, db)
	exec(t, db, `DROP TABLE settings`)

	_, err := s.OffProviders(t.Context())
	assert.Error(t, err)
	assert.Error(t, s.SetProviderEnabled(t.Context(), "openai", false))
}

// The providers' read takes the index.
func TestTheProviderSwitchesReadUsesTheIndex(t *testing.T) {
	t.Parallel()
	assert.Contains(t, queryPlan(t, appdbtest.Open(t), statements[stmtSelectProviderSwitches].Text), "USING INDEX settings_cluster_key")
}
