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

package layout

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsDevIDTakesSevenLowercaseHexDigits(t *testing.T) {
	assert.True(t, IsDevID("abc1234"))
	for _, id := range []string{"", "abc123", "abc12345", "ABC1234", "abc123g", "../x/yz", "abc 123"} {
		assert.False(t, IsDevID(id), id)
	}
}

func TestProfileNamesTheBuildsLeaf(t *testing.T) {
	assert.Equal(t, "", Profile(false, ""))
	assert.Equal(t, "", Profile(false, "abc1234"))
	assert.Equal(t, "dev", Profile(true, ""))
	assert.Equal(t, "dev-abc1234", Profile(true, "abc1234"))
}

func TestKeyringServiceIsTheProductNamedLeaf(t *testing.T) {
	assert.Equal(t, "Kubetail", KeyringService(""))
	assert.Equal(t, "Kubetail-dev", KeyringService("dev"))
	assert.Equal(t, "Kubetail-dev-abc1234", KeyringService("dev-abc1234"))
}
