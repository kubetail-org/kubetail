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
	"bytes"
	"errors"
	"regexp"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunVersion_PrintsTheVersionAndTheInstallChannel(t *testing.T) {
	var out bytes.Buffer

	err := runVersion(&out, "0.13.0", func() (string, error) { return "homebrew", nil })

	require.NoError(t, err)
	assert.Equal(t, "Version: 0.13.0\nInstall channel: homebrew\n", out.String())
}

func TestRunVersion_ALookupThatFailsIsAnError(t *testing.T) {
	wantErr := errors.New("lookup failed")
	var out bytes.Buffer

	err := runVersion(&out, "0.13.0", func() (string, error) { return "", wantErr })

	require.ErrorIs(t, err, wantErr)
	assert.Equal(t, "Version: 0.13.0\n", out.String())
}

// failingWriter refuses every write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

var errWrite = errors.New("write failed")

func TestRunVersion_AWriteThatFailsIsAnError(t *testing.T) {
	err := runVersion(failingWriter{}, "0.13.0", func() (string, error) { return "homebrew", nil })

	require.ErrorIs(t, err, errWrite)
}

// The channel checks and users' scripts parse --version.
func TestRootCmd_VersionFlagPrintsTheVersionAlone(t *testing.T) {
	tmpl := template.Must(template.New("version").Parse(rootCmd.VersionTemplate()))
	var out bytes.Buffer

	require.NoError(t, tmpl.Execute(&out, rootCmd))

	assert.Equal(t, "kubetail version "+version+"\n", out.String())
}

func TestVersionCmd_IsKubetailVersion(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"version"})
	require.NoError(t, err)
	require.Same(t, versionCmd, cmd)
	var out bytes.Buffer
	cmd.SetOut(&out)
	t.Cleanup(func() { cmd.SetOut(nil) })

	cmd.Run(cmd, nil)

	assert.Regexp(t, `^Version: `+regexp.QuoteMeta(version)+`\nInstall channel: \S+\n$`, out.String())
}
