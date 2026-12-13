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
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"
)

type CLI struct {
	Config string `validate:"omitempty,file"`
}

// CLI configuration
type Config struct {
	// Global settings
	General struct {
		KubeconfigPath string `mapstructure:"kubeconfig"`
		UpdateCheck    bool   `mapstructure:"update-check"`
	} `mapstructure:"general"`

	// Settings specific to sub-commands
	Commands struct {
		// Default behavior for the 'logs' command
		Logs struct {
			KubeContext string   `mapstructure:"kube-context"`
			Head        int64    `mapstructure:"head"`
			Tail        int64    `mapstructure:"tail"`
			Columns     []string `mapstructure:"columns"`
		} `mapstructure:"logs"`

		// Default behavior for the 'serve' command
		Serve struct {
			Port     int    `mapstructure:"port"`
			Host     string `mapstructure:"host"`
			SkipOpen bool   `mapstructure:"skip-open"`
		} `mapstructure:"serve"`
	} `mapstructure:"commands"`

	// Dashboard settings for the web UI
	Dashboard struct {
		Columns []string `mapstructure:"columns"`
	} `mapstructure:"dashboard"`
}

// Validate config
func (cfg *Config) validate() error {
	return validator.New().Struct(cfg)
}

func DefaultCLIConfig() *Config {
	cfg := &Config{}

	cfg.Commands.Logs.KubeContext = ""
	cfg.Commands.Logs.Head = 10
	cfg.Commands.Logs.Tail = 10
	cfg.Commands.Logs.Columns = []string{"timestamp", "dot"}

	cfg.Commands.Serve.Port = 7500
	cfg.Commands.Serve.Host = "localhost"
	cfg.Commands.Serve.SkipOpen = false

	cfg.General.KubeconfigPath = ""
	cfg.General.UpdateCheck = true

	cfg.Dashboard.Columns = []string{"timestamp", "dot"}

	return cfg
}

// dirName is the CLI's folder in each platform directory. The desktop app
// owns kubetail, and Kubetail on macOS and Windows, which fold case.
const dirName = "kubetail-cli"

// LegacyDir returns ~/.kubetail, the CLI's one directory before it used the
// platform's. NewConfig reads its config.yaml when DefaultConfigDir has none.
func LegacyDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("get home dir: %w", err)
	}
	return filepath.Join(home, ".kubetail"), nil
}

// DefaultConfigDir returns the CLI's directory in the platform's config
// directory: $XDG_CONFIG_HOME, ~/Library/Application Support or %AppData%.
func DefaultConfigDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, dirName), nil
}

// DefaultCacheDir returns the CLI's directory in the platform's cache
// directory: $XDG_CACHE_HOME, ~/Library/Caches or %LocalAppData%. What it
// holds can be deleted at the cost of a refetch.
func DefaultCacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, dirName), nil
}

// DefaultStateDir returns the CLI's directory for state that outlives a
// cache cleaner but is no config: $XDG_STATE_HOME, by default
// ~/.local/state, on Linux and the BSDs; ~/Library/Application Support on
// macOS and %LocalAppData% on Windows, which have no state directory.
func DefaultStateDir() (string, error) {
	return stateDir(runtime.GOOS)
}

func stateDir(goos string) (string, error) {
	switch goos {
	case "windows":
		return DefaultCacheDir()
	case "darwin", "ios":
		return DefaultConfigDir()
	}
	// The XDG spec ignores a relative path.
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, dirName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("get home dir: %w", err)
	}
	return filepath.Join(home, ".local", "state", dirName), nil
}

// DefaultConfigPath returns the path of the config file in format in
// DefaultConfigDir.
func DefaultConfigPath(format string) (string, error) {
	dir, err := DefaultConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config."+format), nil
}

// defaultConfigPathToRead returns DefaultConfigPath("yaml"), or the legacy
// config.yaml when only that one exists. It returns "" when there is neither
// a config directory, such as with a relative $XDG_CONFIG_HOME, nor a legacy
// file: the defaults then stand, as for a missing file.
func defaultConfigPathToRead() string {
	path, err := DefaultConfigPath("yaml")
	if err == nil {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			return path
		}
	}
	if legacyDir, err := LegacyDir(); err == nil {
		legacy := filepath.Join(legacyDir, "config.yaml")
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return path
}

func NewConfig(configPath string, v *viper.Viper) (*Config, error) {
	// Use viper instance from user or create a new one
	if v == nil {
		v = viper.New()
	}

	// Set custom flag
	hasCustomPath := configPath != ""

	// Use default path if custom path not given
	if configPath == "" {
		configPath = defaultConfigPathToRead()
	}

	// Read contents
	var configBytes []byte
	if configPath != "" {
		var err error
		configBytes, err = os.ReadFile(configPath)
		if err != nil && (hasCustomPath || !os.IsNotExist(err)) {
			// If custom path was specified, always return error
			// If default path was used, return error only if not file-missing error
			return nil, err
		}
	}
	if len(configBytes) > 0 {
		// Expand env vars
		configBytes = []byte(os.ExpandEnv(string(configBytes)))

		// Check extension
		ext := filepath.Ext(configPath)
		if len(ext) <= 1 {
			return nil, fmt.Errorf("config file %q must have a valid extension (e.g. .yaml, .toml, .json)", configPath)
		}

		// Load into viper
		v.SetConfigType(ext[1:])
		if err := v.ReadConfig(bytes.NewBuffer(configBytes)); err != nil {
			return nil, err
		}
	}

	// Initialize config
	cfg := DefaultCLIConfig()

	// Unmarshal
	if err := v.Unmarshal(cfg); err != nil {
		return nil, err
	}

	// Validate config
	if err := cfg.validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

type OptionalInt64 struct {
	Value           int64
	IsValueProvided bool
}

func (f *OptionalInt64) String() string {
	return strconv.FormatInt(f.Value, 10)
}

func (f *OptionalInt64) Set(s string) error {
	if s == "N" {
		f.IsValueProvided = false
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	f.Value = v
	f.IsValueProvided = true
	return nil
}

func (f *OptionalInt64) Type() string { return "int64" }
