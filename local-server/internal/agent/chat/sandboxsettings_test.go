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

package chat

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A record is written whole, its version beside it, and reads back as it was.
func TestASandboxRecordIsWrittenWholeAndReadBack(t *testing.T) {
	t.Parallel()

	for want, stored := range map[SandboxSettings]string{
		{}:              `{"schemaVersion":1,"enabled":false,"capabilities":{"network":false}}`,
		{Enabled: true}: `{"schemaVersion":1,"enabled":true,"capabilities":{"network":false}}`,
		{Enabled: true, Capabilities: SandboxCapabilities{Network: true}}: `{"schemaVersion":1,"enabled":true,"capabilities":{"network":true}}`,
		{Capabilities: SandboxCapabilities{Network: true}}:                `{"schemaVersion":1,"enabled":false,"capabilities":{"network":true}}`,
	} {
		assert.JSONEq(t, stored, marshalSandbox(want))
		assert.Equal(t, want, storedSandbox(marshalSandbox(want)))
	}
}

// Every stored object reads as a whole value, and one Kubetail cannot use reads
// as the narrower: in the sandbox, with the capability off.
func TestAnyStoredSandboxRecordReadsWhole(t *testing.T) {
	t.Parallel()

	network := SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{Network: true}}
	for name, tc := range map[string]struct {
		stored string
		want   SandboxSettings
	}{
		"no network key":          {`{"schemaVersion":1,"enabled":false,"capabilities":{}}`, SandboxSettings{}},
		"no capabilities":         {`{"schemaVersion":1,"enabled":false}`, SandboxSettings{}},
		"network of a wrong type": {`{"schemaVersion":1,"enabled":true,"capabilities":{"network":"true"}}`, inSandbox},
		"a null network":          {`{"schemaVersion":1,"enabled":true,"capabilities":{"network":null}}`, inSandbox},
		"capabilities not a map":  {`{"schemaVersion":1,"enabled":false,"capabilities":[true]}`, SandboxSettings{}},
		"a key the build lacks":   {`{"schemaVersion":1,"enabled":true,"capabilities":{"gpu":1,"network":true},"color":"red"}`, network},
		"a key in another case":   {`{"schemaVersion":1,"enabled":true,"capabilities":{"Network":true}}`, inSandbox},
		"no enabled":              {`{"schemaVersion":1,"capabilities":{"network":true}}`, network},
		"enabled of a wrong type": {`{"schemaVersion":1,"enabled":0,"capabilities":{"network":true}}`, network},
		"a null enabled":          {`{"schemaVersion":1,"enabled":null,"capabilities":{"network":true}}`, network},
		"no version":              {`{"enabled":false,"capabilities":{"network":true}}`, inSandbox},
		"a version past this one": {`{"schemaVersion":2,"enabled":false,"capabilities":{"network":true}}`, inSandbox},
		"a version not a number":  {`{"schemaVersion":"1","enabled":false,"capabilities":{"network":true}}`, inSandbox},
		"an empty object":         {`{}`, inSandbox},
		"not an object":           {`[]`, inSandbox},
	} {
		assert.Equal(t, tc.want, storedSandbox(tc.stored), name)
	}
}

// A record that lacks a capability's key reads as its declared default, and one
// of a wrong type as off, whatever the default.
func TestAMissingCapabilityIsItsDefault(t *testing.T) {
	t.Parallel()

	on := sandboxCapability{key: "network", byDefault: true}
	assert.True(t, on.stored(nil))
	assert.False(t, on.stored([]byte(`"yes"`)))
	assert.False(t, on.stored([]byte(`null`)))
}
