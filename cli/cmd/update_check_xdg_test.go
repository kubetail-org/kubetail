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

//go:build !windows && !darwin && !ios

package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
)

func TestNewUpdateCheck_MakesNoCheckWithoutAStateDirectory(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, nil, 0o600))
	setHome(t, "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root, logs := commandTree("logs")
	require.NoError(t, root.PersistentFlags().Set("config", config))

	assert.Nil(t, newUpdateCheck(logs, "0.12.1", channel(updatecheck.Direct), true))
}
