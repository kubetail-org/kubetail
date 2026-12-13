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
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
)

// commandTree returns a root with the root's flags and the commands named,
// each a child of the one before, and the last of them.
func commandTree(names ...string) (root, leaf *cobra.Command) {
	root = &cobra.Command{Use: "kubetail"}
	addRootCmdFlags(root)
	leaf = root
	for _, name := range names {
		child := &cobra.Command{Use: name, Run: func(*cobra.Command, []string) {}}
		leaf.AddCommand(child)
		leaf = child
	}
	return root, leaf
}

func channel(name string) func() (string, error) {
	return func() (string, error) { return name, nil }
}

func TestUpdateCheckWanted_RunsOnlyOnADirectInstall(t *testing.T) {
	setHome(t, t.TempDir())
	_, logs := commandTree("logs")

	assert.True(t, updateCheckWanted(logs, channel(updatecheck.Direct), true))
	assert.False(t, updateCheckWanted(logs, channel("homebrew"), true))
	assert.False(t, updateCheckWanted(logs, channel("unknown"), true))
	assert.False(t, updateCheckWanted(logs, func() (string, error) { return updatecheck.Direct, errors.New("lookup failed") }, true))
}

func TestUpdateCheckWanted_RunsOnlyWithATerminalOnStderr(t *testing.T) {
	setHome(t, t.TempDir())
	_, logs := commandTree("logs")

	assert.False(t, updateCheckWanted(logs, channel(updatecheck.Direct), false))
	assert.Nil(t, newUpdateCheck(logs, "0.12.1", channel(updatecheck.Direct), false))
}

func TestUpdateCheckWanted_SkipsVersionAndCompletion(t *testing.T) {
	setHome(t, t.TempDir())
	for _, names := range [][]string{
		{"version"},
		{"completion", "bash"},
		{"completion"},
		{cobra.ShellCompRequestCmd},
		{cobra.ShellCompNoDescRequestCmd},
	} {
		_, cmd := commandTree(names...)
		assert.False(t, updateCheckWanted(cmd, channel(updatecheck.Direct), true), names)
	}
}

func TestUpdateCheckWanted_RunsOnlyWhenTheConfigLeavesItOn(t *testing.T) {
	setHome(t, t.TempDir())
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		return path
	}

	tests := []struct {
		name   string
		config string
		want   bool
	}{
		{"on", write("on.yaml", "general:\n  update-check: true\n"), true},
		{"off", write("off.yaml", "general:\n  update-check: false\n"), false},
		{"not parsed", write("bad.yaml", "general: [\n"), false},
		{"not read", filepath.Join(dir, "missing.yaml"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, logs := commandTree("logs")
			require.NoError(t, root.PersistentFlags().Set("config", tt.config))
			assert.Equal(t, tt.want, updateCheckWanted(logs, channel(updatecheck.Direct), true))
		})
	}
}

func TestNewUpdateCheck_MakesNoCheckForADevBuild(t *testing.T) {
	setHome(t, t.TempDir())
	_, logs := commandTree("logs")

	assert.Nil(t, newUpdateCheck(logs, "dev", channel(updatecheck.Direct), true))
	assert.Nil(t, newUpdateCheck(logs, "0.12.1", channel("homebrew"), true))
	assert.NotNil(t, newUpdateCheck(logs, "0.12.1", channel(updatecheck.Direct), true))
}

func TestNewUpdateCheck_MakesNoCheckWithoutAHome(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, nil, 0o600))
	setHome(t, "")
	root, logs := commandTree("logs")
	require.NoError(t, root.PersistentFlags().Set("config", config))

	require.True(t, updateCheckWanted(logs, channel(updatecheck.Direct), true))
	assert.Nil(t, newUpdateCheck(logs, "0.12.1", channel(updatecheck.Direct), true))
}

func TestNewUpdateCheck_RemovesTheLegacyCache(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	legacyCache := filepath.Join(home, ".kubetail", "cache")
	require.NoError(t, os.MkdirAll(legacyCache, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(legacyCache, "update-check.json"), nil, 0o600))
	_, logs := commandTree("logs")

	require.NotNil(t, newUpdateCheck(logs, "0.12.1", channel(updatecheck.Direct), true))
	assert.NoDirExists(t, legacyCache)
	assert.DirExists(t, filepath.Join(home, ".kubetail"))
}

func TestIsTerminal_AFileIsNotATerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	require.NoError(t, err)
	defer f.Close()
	assert.False(t, isTerminal(f))
}

// fakeUpdateCheck records what Execute asks of it.
type fakeUpdateCheck struct {
	started  bool
	finished []bool
}

func (c *fakeUpdateCheck) Start()                { c.started = true }
func (c *fakeUpdateCheck) Finish(commandOK bool) { c.finished = append(c.finished, commandOK) }

func TestExecuteWithUpdateCheck_StartsForTheResolvedCommandAndFinishesWithItsResult(t *testing.T) {
	commandErr := errors.New("command failed")
	for _, fails := range []bool{false, true} {
		root, logs := commandTree("logs")
		logs.RunE = func(*cobra.Command, []string) error {
			if fails {
				return commandErr
			}
			return nil
		}
		root.SetArgs([]string{"logs"})
		root.SilenceErrors, root.SilenceUsage = true, true

		check := &fakeUpdateCheck{}
		var resolved *cobra.Command
		err := executeWithUpdateCheck(root, func(cmd *cobra.Command) updateCheck {
			resolved = cmd
			return check
		})

		assert.Same(t, logs, resolved)
		assert.True(t, check.started)
		assert.Equal(t, []bool{!fails}, check.finished)
		if fails {
			assert.ErrorIs(t, err, commandErr)
		} else {
			assert.NoError(t, err)
		}
	}
}

func TestExecuteWithUpdateCheck_FinishesNoCheckThatDidNotStart(t *testing.T) {
	root, _ := commandTree("logs")
	root.SetArgs([]string{"logs"})
	assert.NoError(t, executeWithUpdateCheck(root, func(*cobra.Command) updateCheck { return nil }))

	root, _ = commandTree("logs")
	root.SetArgs([]string{"unknown"})
	root.SilenceErrors, root.SilenceUsage = true, true
	called := false
	err := executeWithUpdateCheck(root, func(*cobra.Command) updateCheck {
		called = true
		return &fakeUpdateCheck{}
	})
	assert.Error(t, err)
	assert.False(t, called)
}
