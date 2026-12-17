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

package providercredentials

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Anthropic's key page is the Console's key settings, the one address the
// security record approves; a provider with none, and an unknown one, have no
// address.
func TestKeysURL(t *testing.T) {
	url, ok := KeysURL("anthropic")
	assert.True(t, ok)
	assert.Equal(t, "https://console.anthropic.com/settings/keys", url)

	for _, id := range []string{"openai", "nope", ""} {
		url, ok := KeysURL(id)
		assert.False(t, ok, id)
		assert.Empty(t, url, id)
	}
}
