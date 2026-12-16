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

// AnthropicKeysURL is the Anthropic Console's key settings, where the user
// makes an API key.
const AnthropicKeysURL = "https://console.anthropic.com/settings/keys"

// KeysURL is the page where the user makes id's API key, and false for a
// provider Kubetail knows no such page for. Each is a constant: no caller hands
// one in.
func KeysURL(id string) (string, bool) {
	switch id {
	case "anthropic":
		return AnthropicKeysURL, true
	}
	return "", false
}
