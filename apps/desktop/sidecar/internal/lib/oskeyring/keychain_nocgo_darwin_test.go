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

//go:build darwin && !cgo

package oskeyring

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A macOS build without cgo keeps no credential.
func TestAMacOSBuildWithoutCgoHasNoKeyring(t *testing.T) {
	t.Parallel()
	k := newOSKeyring("Kubetail-test")
	_, err := k.Get("a")
	assert.ErrorIs(t, err, ErrUnavailable)
	assert.ErrorIs(t, k.Set("a", "v"), ErrUnavailable)
	assert.ErrorIs(t, k.Delete("a"), ErrUnavailable)
}
