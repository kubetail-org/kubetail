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

package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sharedcfg "github.com/kubetail-org/kubetail/libs/go-common/config"

	"github.com/kubetail-org/kubetail/cli/pkg/config"
)

func TestLoadServerConfig_Defaults(t *testing.T) {
	setHome(t, t.TempDir())

	cmd := &cobra.Command{}
	addServerCmdFlags(cmd)

	cfg, opts, err := loadServerConfig(cmd)
	assert.NoError(t, err)

	// validate config
	assert.Equal(t, "localhost:7500", cfg.Addr)
	assert.Equal(t, "info", cfg.Logging.Level)
	assert.Equal(t, sharedcfg.EnvironmentDesktop, cfg.Environment)
	assert.Equal(t, "", cfg.KubeconfigPath)
	assert.Equal(t, false, cfg.Logging.AccessLog.Enabled)
	assert.Equal(t, []string{"timestamp", "dot"}, cfg.UI.Columns)
	stateDir, err := config.DefaultStateDir()
	require.NoError(t, err)
	assert.Equal(t, stateDir, cfg.LocalStorageDir)

	// validate serveOptions
	assert.Equal(t, 7500, opts.port)
	assert.Equal(t, "localhost", opts.host)
	assert.Equal(t, false, opts.skipOpen)
}

func TestLoadServerConfig(t *testing.T) {
	cmd := &cobra.Command{}
	addServerCmdFlags(cmd)

	// adding this to test the flags added in the root command
	addRootCmdFlagsTo(cmd.Flags())

	mockFlags := []struct {
		port       int
		host       string
		logLevel   string
		skipOpen   bool
		test       bool
		kubeconfig string
		inCluster  bool
	}{
		{7500, "localhost", "info", false, false, "", false},
		{8080, "localhost", "debug", true, false, "/home/.kube/customConfig", true},
	}

	for _, val := range mockFlags {
		cmd.Flags().Set("port", fmt.Sprintf("%d", val.port))
		cmd.Flags().Set("host", val.host)
		cmd.Flags().Set("log-level", val.logLevel)
		cmd.Flags().Set("skip-open", fmt.Sprintf("%t", val.skipOpen))
		cmd.Flags().Set("test", fmt.Sprintf("%t", val.test))

		cmd.Flags().Set(InClusterFlag, fmt.Sprintf("%t", val.inCluster))
		cmd.Flags().Set(KubeconfigFlag, val.kubeconfig)

		cfg, opts, err := loadServerConfig(cmd)
		assert.NoError(t, err)

		// validate config
		assert.Equal(t, cfg.Addr, fmt.Sprintf("%s:%d", val.host, val.port))
		assert.Equal(t, cfg.Logging.Level, val.logLevel)
		assert.Equal(t, cfg.KubeconfigPath, val.kubeconfig)
		assert.Equal(t, cfg.Logging.AccessLog.Enabled, false)

		if val.inCluster {
			assert.Equal(t, cfg.Environment, sharedcfg.EnvironmentCluster)
		} else {
			assert.Equal(t, cfg.Environment, sharedcfg.EnvironmentDesktop)
		}

		// validate serveOptions
		assert.Equal(t, opts.port, val.port)
		assert.Equal(t, opts.host, val.host)
		assert.Equal(t, opts.skipOpen, val.skipOpen)
	}
}

func TestServeStorageDir_KeepsTheLegacyFilesWhereTheyAre(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	stateDir, err := config.DefaultStateDir()
	require.NoError(t, err)

	dir, err := serveStorageDir()
	require.NoError(t, err)
	assert.Equal(t, stateDir, dir)

	legacyDir := filepath.Join(home, ".kubetail")
	require.NoError(t, os.Mkdir(legacyDir, 0o700))
	for _, name := range []string{"preferences.json", "session-keys.json"} {
		path := filepath.Join(legacyDir, name)
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		dir, err = serveStorageDir()
		require.NoError(t, err)
		assert.Equal(t, legacyDir, dir, name)
		require.NoError(t, os.Remove(path))
	}
}

func TestLoadServerConfig_FailsWithoutAHomeForItsStorage(t *testing.T) {
	setHome(t, "")
	cmd := &cobra.Command{}
	addServerCmdFlags(cmd)

	_, _, err := loadServerConfig(cmd)
	assert.Error(t, err)
}

func TestLoadServerConfig_DashboardColumns(t *testing.T) {
	setHome(t, t.TempDir())

	configYAML := `
dashboard:
  columns: ["timestamp", "dot", "pod", "container"]
`
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "config.yaml")
	err := os.WriteFile(filePath, []byte(configYAML), 0644)
	require.NoError(t, err)

	cmd := &cobra.Command{}
	addServerCmdFlags(cmd)
	addRootCmdFlagsTo(cmd.Flags())
	cmd.Flags().Set("config", filePath)

	cfg, _, err := loadServerConfig(cmd)
	require.NoError(t, err)

	assert.Equal(t, []string{"timestamp", "dot", "pod", "container"}, cfg.UI.Columns)
}
