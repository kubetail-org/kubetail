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
	"io"

	"github.com/spf13/cobra"

	"github.com/kubetail-org/kubetail/cli/internal/cli"
	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
)

const versionHelp = `
This command prints the version and the install channel: the package manager
that owns this install, or "direct" when none does.
`

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the version and the install channel",
	Long:  versionHelp,
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		cli.ExitOnError(runVersion(cmd.OutOrStdout(), version, updatecheck.InstallChannel))
	},
}

// runVersion prints the version, then the channel installChannel finds, one
// per line. The version prints even when the lookup fails.
func runVersion(w io.Writer, version string, installChannel func() (string, error)) error {
	if _, err := fmt.Fprintf(w, "Version: %s\n", version); err != nil {
		return err
	}
	channel, err := installChannel()
	if err != nil {
		return fmt.Errorf("finding the install channel: %w", err)
	}
	_, err = fmt.Fprintf(w, "Install channel: %s\n", channel)
	return err
}

func init() {
	rootCmd.AddCommand(versionCmd)
}
