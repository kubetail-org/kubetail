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
	"os"
	"path/filepath"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
	"github.com/kubetail-org/kubetail/cli/pkg/config"
)

// updateCheck is the update check of one invocation, as Execute drives it.
type updateCheck interface {
	Start()
	Finish(commandOK bool)
}

// executeWithUpdateCheck runs root. Once cobra has resolved the command, it
// starts the check newCheck returns for it, if any, and finishes that check
// when the command returns.
func executeWithUpdateCheck(root *cobra.Command, newCheck func(cmd *cobra.Command) updateCheck) error {
	var check updateCheck
	root.PersistentPreRun = func(cmd *cobra.Command, args []string) {
		if check = newCheck(cmd); check != nil {
			check.Start()
		}
	}
	err := root.Execute()
	if check != nil {
		check.Finish(err == nil)
	}
	return err
}

// newUpdateCheck returns the update check for cmd, or nil when none runs.
// With a check it removes the legacy cache.
func newUpdateCheck(cmd *cobra.Command, version string, installChannel func() (string, error), terminal bool) updateCheck {
	if !updateCheckWanted(cmd, installChannel, terminal) {
		return nil
	}
	cacheDir, err := config.DefaultCacheDir()
	if err != nil {
		return nil
	}
	stateDir, err := config.DefaultStateDir()
	if err != nil {
		return nil
	}
	check, err := updatecheck.NewCheck(version, cacheDir, stateDir, os.Stderr)
	if err != nil {
		return nil
	}
	if legacyDir, err := config.LegacyDir(); err == nil {
		updatecheck.RemoveLegacyCache(filepath.Join(legacyDir, "cache"))
	}
	return check
}

// updateCheckWanted reports whether the update check runs around cmd: a
// command other than version and completion, with a terminal on stderr to
// print the notice to, on an install no package manager owns, whose config
// loads and leaves the check on. The package builds run `completion bash`
// from a build directory, which looks direct.
func updateCheckWanted(cmd *cobra.Command, installChannel func() (string, error), terminal bool) bool {
	if !terminal {
		return false
	}
	for c := cmd; c != nil; c = c.Parent() {
		switch c.Name() {
		case "version", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
			return false
		}
	}
	if channel, err := installChannel(); err != nil || channel != updatecheck.Direct {
		return false
	}
	var configPath string
	if flag := cmd.Flag("config"); flag != nil {
		configPath = flag.Value.String()
	}
	cfg, err := config.NewConfig(configPath, nil)
	return err == nil && cfg.General.UpdateCheck
}

func isTerminal(f *os.File) bool {
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}
