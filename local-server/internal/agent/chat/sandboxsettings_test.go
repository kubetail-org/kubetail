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
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// platformsOn is a record's capabilities with every cloud platform on, and network
// as given.
func platformsOn(network bool) SandboxCapabilities {
	return SandboxCapabilities{FullNetwork: network, AWS: true, GitHub: true, GCP: true, Azure: true}
}

// A record is written whole, its version beside it and a key for each capability,
// and reads back as it was.
func TestASandboxRecordIsWrittenWholeAndReadBack(t *testing.T) {
	t.Parallel()

	for want, stored := range map[SandboxSettings]string{
		{}: `{"schemaVersion":1,"enabled":false,"capabilities":{"fullNetwork":false,"aws":false,"github":false,"gcp":false,"azure":false}}`,
		{Enabled: true, Capabilities: platformsOn(true)}:                 `{"schemaVersion":1,"enabled":true,"capabilities":{"fullNetwork":true,"aws":true,"github":true,"gcp":true,"azure":true}}`,
		{Capabilities: SandboxCapabilities{FullNetwork: true}}:           `{"schemaVersion":1,"enabled":false,"capabilities":{"fullNetwork":true,"aws":false,"github":false,"gcp":false,"azure":false}}`,
		{Enabled: true, Capabilities: SandboxCapabilities{AWS: true}}:    `{"schemaVersion":1,"enabled":true,"capabilities":{"fullNetwork":false,"aws":true,"github":false,"gcp":false,"azure":false}}`,
		{Enabled: true, Capabilities: SandboxCapabilities{GitHub: true}}: `{"schemaVersion":1,"enabled":true,"capabilities":{"fullNetwork":false,"aws":false,"github":true,"gcp":false,"azure":false}}`,
		{Enabled: true, Capabilities: SandboxCapabilities{GCP: true}}:    `{"schemaVersion":1,"enabled":true,"capabilities":{"fullNetwork":false,"aws":false,"github":false,"gcp":true,"azure":false}}`,
		{Enabled: true, Capabilities: SandboxCapabilities{Azure: true}}:  `{"schemaVersion":1,"enabled":true,"capabilities":{"fullNetwork":false,"aws":false,"github":false,"gcp":false,"azure":true}}`,
	} {
		assert.JSONEq(t, stored, marshalSandbox(want))
		assert.Equal(t, want, storedSandbox(marshalSandbox(want)))
	}
}

// A patch sets each capability it names, on or off, and leaves the others.
func TestASandboxPatchSetsWhatItNames(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		patch func(*bool) SandboxCapabilitiesPatch
		want  SandboxCapabilities
	}{
		"fullNetwork": {func(v *bool) SandboxCapabilitiesPatch { return SandboxCapabilitiesPatch{FullNetwork: v} }, SandboxCapabilities{FullNetwork: true}},
		"aws":         {func(v *bool) SandboxCapabilitiesPatch { return SandboxCapabilitiesPatch{AWS: v} }, SandboxCapabilities{AWS: true}},
		"github":      {func(v *bool) SandboxCapabilitiesPatch { return SandboxCapabilitiesPatch{GitHub: v} }, SandboxCapabilities{GitHub: true}},
		"gcp":         {func(v *bool) SandboxCapabilitiesPatch { return SandboxCapabilitiesPatch{GCP: v} }, SandboxCapabilities{GCP: true}},
		"azure":       {func(v *bool) SandboxCapabilitiesPatch { return SandboxCapabilitiesPatch{Azure: v} }, SandboxCapabilities{Azure: true}},
	} {
		on := SandboxSettingsPatch{Capabilities: tc.patch(new(true))}.appliedTo(SandboxSettings{})
		assert.Equal(t, SandboxSettings{Capabilities: tc.want}, on, name)
		off := SandboxSettingsPatch{Capabilities: tc.patch(new(false))}
		assert.Equal(t, SandboxSettings{}, off.appliedTo(on), name)
	}
}

// Every stored object reads as a whole value, and one Kubetail cannot use reads
// as the narrower: in the sandbox, with every capability off. A usable record that
// lacks a cloud platform's key has it on.
func TestAnyStoredSandboxRecordReadsWhole(t *testing.T) {
	t.Parallel()

	network := SandboxSettings{Enabled: true, Capabilities: platformsOn(true)}
	noNetwork := SandboxSettings{Enabled: true, Capabilities: platformsOn(false)}
	for name, tc := range map[string]struct {
		stored string
		want   SandboxSettings
	}{
		"no full network key":        {`{"schemaVersion":1,"enabled":false,"capabilities":{}}`, SandboxSettings{Capabilities: platformsOn(false)}},
		"no capabilities":            {`{"schemaVersion":1,"enabled":false}`, SandboxSettings{Capabilities: platformsOn(false)}},
		"network of a wrong type":    {`{"schemaVersion":1,"enabled":true,"capabilities":{"fullNetwork":"true"}}`, noNetwork},
		"the key's old name":         {`{"schemaVersion":1,"enabled":true,"capabilities":{"network":true}}`, noNetwork},
		"a null network":             {`{"schemaVersion":1,"enabled":true,"capabilities":{"fullNetwork":null}}`, noNetwork},
		"a platform off":             {`{"schemaVersion":1,"enabled":true,"capabilities":{"aws":false}}`, SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{GitHub: true, GCP: true, Azure: true}}},
		"a platform of a wrong type": {`{"schemaVersion":1,"enabled":true,"capabilities":{"aws":1,"gcp":null}}`, SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{GitHub: true, Azure: true}}},
		"capabilities not a map":     {`{"schemaVersion":1,"enabled":false,"capabilities":[true]}`, SandboxSettings{}},
		"a key the build lacks":      {`{"schemaVersion":1,"enabled":true,"capabilities":{"gpu":1,"fullNetwork":true},"color":"red"}`, network},
		"a key in another case":      {`{"schemaVersion":1,"enabled":true,"capabilities":{"FullNetwork":true}}`, noNetwork},
		"no enabled":                 {`{"schemaVersion":1,"capabilities":{"fullNetwork":true}}`, network},
		"enabled of a wrong type":    {`{"schemaVersion":1,"enabled":0,"capabilities":{"fullNetwork":true}}`, network},
		"a null enabled":             {`{"schemaVersion":1,"enabled":null,"capabilities":{"fullNetwork":true}}`, network},
		"no version":                 {`{"enabled":false,"capabilities":{"fullNetwork":true}}`, inSandbox},
		"a version past this one":    {`{"schemaVersion":2,"enabled":false,"capabilities":{"fullNetwork":true}}`, inSandbox},
		"a version not a number":     {`{"schemaVersion":"1","enabled":false,"capabilities":{"fullNetwork":true}}`, inSandbox},
		"an empty object":            {`{}`, inSandbox},
		"not an object":              {`[]`, inSandbox},
	} {
		assert.Equal(t, tc.want, storedSandbox(tc.stored), name)
	}
}

// A record that lacks a capability's key reads as its declared default, and one
// of a wrong type as off, whatever the default.
func TestAMissingCapabilityIsItsDefault(t *testing.T) {
	t.Parallel()

	on := sandboxCapability{key: "fullNetwork", byDefault: true}
	assert.True(t, on.stored(nil))
	assert.False(t, on.stored([]byte(`"yes"`)))
	assert.False(t, on.stored([]byte(`null`)))
}

// A call's record names each capability the call had, by why it had it, as the
// session spells it; it reads back as it was.
func TestACallsRecordIsWrittenWholeAndReadBack(t *testing.T) {
	t.Parallel()

	setting, approved := new(session.CapabilityFromSetting), new(session.CapabilityFromApproval)
	for stored, want := range map[string]*ToolCallSandbox{
		`{"schemaVersion":1}`: {},
		`{"schemaVersion":1,"fullNetwork":"setting","aws":"setting","azure":"setting"}`:   {FullNetwork: setting, AWS: setting, Azure: setting},
		`{"schemaVersion":1,"fullNetwork":"approved","github":"setting","gcp":"setting"}`: {FullNetwork: approved, GitHub: setting, GCP: setting},
	} {
		assert.JSONEq(t, stored, marshalCallSandbox(want))
		assert.Equal(t, want, storedCallSandbox(sql.NullString{String: stored, Valid: true}))
	}
	assert.Empty(t, marshalCallSandbox(nil))
	assert.Nil(t, storedCallSandbox(sql.NullString{}))
}

// A call's record Kubetail cannot use reads as confined with no capability, and
// a capability whose source no record names as one the call did not have.
func TestACallsRecordKubetailCannotUseIsConfinedWithNothing(t *testing.T) {
	t.Parallel()

	setting, approved := new(session.CapabilityFromSetting), new(session.CapabilityFromApproval)
	for stored, want := range map[string]*ToolCallSandbox{
		`{`:  {},
		`[]`: {},
		`{}`: {},
		`{"schemaVersion":2,"fullNetwork":"setting","aws":"setting"}`:                   {},
		`{"schemaVersion":"1","fullNetwork":"setting","aws":"setting"}`:                 {},
		`{"schemaVersion":1,"fullNetwork":"console"}`:                                   {},
		`{"schemaVersion":1,"fullNetwork":"Approved"}`:                                  {},
		`{"schemaVersion":1,"fullNetwork":true,"aws":true,"gcp":1}`:                     {},
		`{"schemaVersion":1,"AWS":"setting","kubernetes":"setting"}`:                    {},
		`{"schemaVersion":1,"fullNetwork":"approved","aws":"approved","gcp":"setting"}`: {FullNetwork: approved, AWS: approved, GCP: setting},
	} {
		assert.Equal(t, want, storedCallSandbox(sql.NullString{String: stored, Valid: true}), stored)
	}
}

// A call's record is its gate's sandbox: nil for a call no sandbox confined,
// each platform the run's setting gave it, and no source for one no call's
// record names.
func TestACallsRecordIsItsGates(t *testing.T) {
	t.Parallel()

	assert.Nil(t, callSandboxOf(tools.CallSandbox{}))
	assert.Nil(t, callSandboxOf(tools.CallSandbox{Platforms: buildPlatforms}), "a sandbox that confines nothing")
	assert.Equal(t, &ToolCallSandbox{}, callSandboxOf(tools.CallSandbox{Confined: true}))

	setting, approved := new(session.CapabilityFromSetting), new(session.CapabilityFromApproval)
	gate := tools.CallSandbox{Confined: true, FullNetwork: session.CapabilityFromApproval, Platforms: []permissions.Target{permissions.GitHub}}
	assert.Equal(t, &ToolCallSandbox{FullNetwork: approved, GitHub: setting}, callSandboxOf(gate))

	gate.FullNetwork = session.CapabilityFromConsole
	assert.Equal(t, &ToolCallSandbox{GitHub: setting}, callSandboxOf(gate), "the console's")
}
