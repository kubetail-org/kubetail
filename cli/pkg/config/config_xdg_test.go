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

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewConfig_ReadsTheLegacyConfigWithARelativeXDGConfigHome(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", "relative")
	_, err := DefaultConfigDir()
	require.Error(t, err)

	cfg, err := NewConfig("", nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultCLIConfig(), cfg)

	legacy := filepath.Join(home, ".kubetail", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("commands:\n  logs:\n    head: 20\n"), 0o600))
	cfg, err = NewConfig("", nil)
	require.NoError(t, err)
	assert.Equal(t, int64(20), cfg.Commands.Logs.Head)
}
