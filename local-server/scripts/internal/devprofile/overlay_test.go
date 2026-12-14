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

package devprofile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The overlay moves the identifier and the dev server's address, and nothing
// else, over the real tauri.conf.json.
func TestOverlayMovesTheIdentifierAndTheDevServer(t *testing.T) {
	conf, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "apps", "desktop", "src-tauri", "tauri.conf.json"))
	require.NoError(t, err)

	b, err := Overlay(conf, "abc1234", 50123)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, map[string]any{
		"identifier": "com.kubetail.desktop.dev-abc1234",
		"build":      map[string]any{"devUrl": "http://localhost:50123"},
		"app": map[string]any{"security": map[string]any{"devCsp": map[string]any{
			"connect-src": "'self' ipc: http://ipc.localhost ws://localhost:50123 http://localhost:50123",
		}}},
	}, got)
}

func TestOverlayRefusesAConfigWithNoDevServer(t *testing.T) {
	_, err := Overlay([]byte(`{"identifier":"x","build":{}}`), "abc1234", 50123)
	assert.ErrorContains(t, err, "devUrl")

	_, err = Overlay([]byte(`not json`), "abc1234", 50123)
	assert.Error(t, err)
}
