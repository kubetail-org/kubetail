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

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var validCLIConfig = `
general:
  kubeconfig: "/path/to/kubeconfig"
  update-check: false
commands:
  logs:
    kube-context: "my-context"
    head: 20
    tail: 30
    columns: ["timestamp", "dot", "pod"]
  serve:
    port: 8080
    host: "0.0.0.0"
    skip-open: true
dashboard:
  columns: ["timestamp", "dot", "pod"]
`

var invalidCLIConfig = `
general:
  kubeconfig: "/path/to/kubeconfig"
commands:
  logs:
    kube-context: "my-context"
    head: "invalid"  # This should be an int
    tail: 30
`

// setHome points the home directory and every platform directory derived
// from it at dir, on every OS. An empty dir leaves the process without any.
func setHome(t *testing.T, dir string) {
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	var appData, localAppData string
	if dir != "" {
		appData = filepath.Join(dir, "AppData", "Roaming")
		localAppData = filepath.Join(dir, "AppData", "Local")
	}
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", localAppData)
}

func TestDefaultDirs_AreKubetailInThePlatformsDirectories(t *testing.T) {
	setHome(t, t.TempDir())
	userConfigDir, err := os.UserConfigDir()
	require.NoError(t, err)
	userCacheDir, err := os.UserCacheDir()
	require.NoError(t, err)

	dir, err := DefaultConfigDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userConfigDir, "kubetail-cli"), dir)
	path, err := DefaultConfigPath("toml")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userConfigDir, "kubetail-cli", "config.toml"), path)
	dir, err = DefaultCacheDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userCacheDir, "kubetail-cli"), dir)
}

func TestDefaultDirs_FailWithoutAHome(t *testing.T) {
	setHome(t, "")
	for name, dir := range map[string]func() (string, error){
		"config": DefaultConfigDir,
		"cache":  DefaultCacheDir,
		"state":  DefaultStateDir,
		"legacy": LegacyDir,
	} {
		_, err := dir()
		assert.Error(t, err, name)
	}
	_, err := DefaultConfigPath("yaml")
	assert.Error(t, err)
	cfg, err := NewConfig("", nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultCLIConfig(), cfg, "defaults with no file to read")
}

func TestStateDir_FollowsEachPlatform(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	configDir, err := DefaultConfigDir()
	require.NoError(t, err)
	cacheDir, err := DefaultCacheDir()
	require.NoError(t, err)
	xdg := filepath.Join(t.TempDir(), "state")

	tests := []struct {
		goos         string
		xdgStateHome string
		want         string
	}{
		{"windows", xdg, cacheDir},
		{"darwin", xdg, configDir},
		{"ios", xdg, configDir},
		{"linux", xdg, filepath.Join(xdg, "kubetail-cli")},
		{"freebsd", "", filepath.Join(home, ".local", "state", "kubetail-cli")},
		{"linux", "relative", filepath.Join(home, ".local", "state", "kubetail-cli")},
	}
	for _, tt := range tests {
		t.Setenv("XDG_STATE_HOME", tt.xdgStateHome)
		dir, err := stateDir(tt.goos)
		require.NoError(t, err)
		assert.Equal(t, tt.want, dir, tt.goos, tt.xdgStateHome)
	}
}

func TestNewConfig_ReadsTheLegacyConfigOnlyWhenTheDefaultOneIsMissing(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	write := func(path, text string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	}

	cfg, err := NewConfig("", nil)
	require.NoError(t, err)
	assert.Equal(t, int64(10), cfg.Commands.Logs.Head, "defaults with no file")

	write(filepath.Join(home, ".kubetail", "config.yaml"), "commands:\n  logs:\n    head: 20\n")
	cfg, err = NewConfig("", nil)
	require.NoError(t, err)
	assert.Equal(t, int64(20), cfg.Commands.Logs.Head, "the legacy file alone")

	path, err := DefaultConfigPath("yaml")
	require.NoError(t, err)
	write(path, "commands:\n  logs:\n    head: 30\n")
	cfg, err = NewConfig("", nil)
	require.NoError(t, err)
	assert.Equal(t, int64(30), cfg.Commands.Logs.Head, "the default file over the legacy one")
}

func TestDefaultCLIConfig(t *testing.T) {
	cfg := DefaultCLIConfig()
	assert.NotNil(t, cfg)
	assert.Equal(t, "", cfg.Commands.Logs.KubeContext)
	assert.Equal(t, int64(10), cfg.Commands.Logs.Head)
	assert.Equal(t, int64(10), cfg.Commands.Logs.Tail)
	assert.Equal(t, []string{"timestamp", "dot"}, cfg.Commands.Logs.Columns)
	assert.Equal(t, 7500, cfg.Commands.Serve.Port)
	assert.Equal(t, "localhost", cfg.Commands.Serve.Host)
	assert.Equal(t, false, cfg.Commands.Serve.SkipOpen)
	assert.Equal(t, "", cfg.General.KubeconfigPath)
	assert.True(t, cfg.General.UpdateCheck)
	assert.Equal(t, []string{"timestamp", "dot"}, cfg.Dashboard.Columns)
}

func TestNewCLIConfigSuccess(t *testing.T) {
	t.Run("properly formatted file", func(t *testing.T) {
		tmpDir := t.TempDir()

		filePath := filepath.Join(tmpDir, "cli.yaml")
		err := os.WriteFile(filePath, []byte(validCLIConfig), 0644)
		require.NoError(t, err)

		cfg, err := NewConfig(filePath, nil)
		require.Nil(t, err)
		assert.Equal(t, "/path/to/kubeconfig", cfg.General.KubeconfigPath)
		assert.False(t, cfg.General.UpdateCheck)
		assert.Equal(t, "my-context", cfg.Commands.Logs.KubeContext)
		assert.Equal(t, int64(20), cfg.Commands.Logs.Head)
		assert.Equal(t, int64(30), cfg.Commands.Logs.Tail)
		assert.Equal(t, []string{"timestamp", "dot", "pod"}, cfg.Commands.Logs.Columns)
		assert.Equal(t, 8080, cfg.Commands.Serve.Port)
		assert.Equal(t, "0.0.0.0", cfg.Commands.Serve.Host)
		assert.Equal(t, true, cfg.Commands.Serve.SkipOpen)
		assert.Equal(t, []string{"timestamp", "dot", "pod"}, cfg.Dashboard.Columns)
	})

	t.Run("with viper override", func(t *testing.T) {
		tmpDir := t.TempDir()

		filePath := filepath.Join(tmpDir, "cli.yaml")
		err := os.WriteFile(filePath, []byte(validCLIConfig), 0644)
		require.NoError(t, err)

		// Override the value of `head` using a viper instance
		var headVal int64 = 100

		v := viper.New()
		v.Set("commands.logs.head", headVal)

		cfg, err := NewConfig(filePath, v)
		require.Nil(t, err)
		assert.Equal(t, headVal, cfg.Commands.Logs.Head)
	})
}

func TestNewCLIConfigError(t *testing.T) {
	t.Run("improperly formatted file", func(t *testing.T) {
		tmpDir := t.TempDir()

		filePath := filepath.Join(tmpDir, "cli.yaml")
		err := os.WriteFile(filePath, []byte(invalidCLIConfig), 0644)
		require.NoError(t, err)

		cfg, err := NewConfig(filePath, nil)
		require.NotNil(t, err)
		require.Nil(t, cfg)
	})

	t.Run("missing file", func(t *testing.T) {
		cfg, err := NewConfig("/does/not/exist.yaml", nil)
		require.NotNil(t, err)
		require.Nil(t, cfg)
	})

	t.Run("missing extension", func(t *testing.T) {
		tmpDir := t.TempDir()

		filePath := filepath.Join(tmpDir, "cli")
		err := os.WriteFile(filePath, []byte(validCLIConfig), 0644)
		require.NoError(t, err)

		cfg, err := NewConfig(filePath, nil)
		require.NotNil(t, err)
		require.Nil(t, cfg)
	})
}
