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

package main

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
)

// fixture is the path of a file of updatecheck's testdata/.
func fixture(name string) string {
	return filepath.Join("..", "..", "testdata", name)
}

// writeKeys writes an update-keys.json listing the named pairs of testdata/.
func writeKeys(t *testing.T, names ...string) string {
	t.Helper()
	keys := updatecheck.Keys{Pairs: []updatecheck.Pair{}}
	for _, name := range names {
		ml, err := os.ReadFile(fixture(name + ".ml_dsa_87.der"))
		require.NoError(t, err)
		ec, err := os.ReadFile(fixture(name + ".ecdsa_p384.der"))
		require.NoError(t, err)
		keys.Pairs = append(keys.Pairs, updatecheck.Pair{MLDSA87: ml, ECDSAP384: ec})
	}
	data, err := json.Marshal(keys)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "update-keys.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

func TestRun_AcceptsAnEnvelopeAListedPairSignedForTheVersion(t *testing.T) {
	var stderr bytes.Buffer
	code := run([]string{fixture("first-0.13.0.json"), writeKeys(t, "second", "first"), "0.13.0"}, &stderr)
	assert.Equal(t, 0, code, stderr.String())
}

func TestRun_RefusesAnEnvelopeNoListedPairSigned(t *testing.T) {
	var stderr bytes.Buffer
	code := run([]string{fixture("first-0.13.0.json"), writeKeys(t, "second"), "0.13.0"}, &stderr)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), updatecheck.ErrSignature.Error())
}

func TestRun_RefusesAnEnvelopeForAnotherVersion(t *testing.T) {
	var stderr bytes.Buffer
	code := run([]string{fixture("first-0.13.0.json"), writeKeys(t, "first"), "0.14.0"}, &stderr)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "offers 0.13.0, not 0.14.0")
}

func TestRun_RefusesWhatItCannotRead(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	notKeys := filepath.Join(t.TempDir(), "update-keys.json")
	require.NoError(t, os.WriteFile(notKeys, []byte(`{"pairs": null}`), 0o600))
	tests := map[string][]string{
		"a version that is not semver": {fixture("first-0.13.0.json"), writeKeys(t, "first"), "v0.13.0"},
		"a final with build metadata":  {fixture("first-0.13.0.json"), writeKeys(t, "first"), "0.13.0+build.2"},
		"a pre-release":                {fixture("first-0.13.0.json"), writeKeys(t, "first"), "0.13.0-rc.1"},
		"a missing keys file":          {fixture("first-0.13.0.json"), missing, "0.13.0"},
		"a keys file with no pairs":    {fixture("first-0.13.0.json"), notKeys, "0.13.0"},
		"a missing envelope":           {missing, writeKeys(t, "first"), "0.13.0"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			assert.Equal(t, 1, run(args, &stderr))
			assert.NotEmpty(t, stderr.String())
		})
	}
}

func TestRun_TakesThreeArguments(t *testing.T) {
	var stderr bytes.Buffer
	assert.Equal(t, 2, run([]string{fixture("first-0.13.0.json")}, &stderr))
	assert.Contains(t, stderr.String(), "usage:")
}
