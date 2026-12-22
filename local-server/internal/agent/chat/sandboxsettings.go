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
	"encoding/json"
	"strconv"
)

// SandboxSettings is a sandbox record: its switch and its capabilities.
type SandboxSettings struct {
	// Enabled is whether commands run in the sandbox. Off, each runs outside
	// it, asking first.
	Enabled bool
	// Capabilities is kept whatever Enabled says; it applies only in the sandbox.
	Capabilities SandboxCapabilities
}

// SandboxCapabilities is what the sandboxed commands reach beyond the sandbox:
// a field per capability, never a map, so a Chat stays comparable by value.
type SandboxCapabilities struct {
	// Network is the internet.
	Network bool
}

// SandboxSettingsPatch is a change to a sandbox record: nil leaves a field as it
// is.
type SandboxSettingsPatch struct {
	Enabled      *bool
	Capabilities SandboxCapabilitiesPatch
}

// SandboxCapabilitiesPatch is a change to a record's capabilities: nil leaves one
// as it is.
type SandboxCapabilitiesPatch struct {
	Network *bool
}

// appliedTo is s with the fields p names changed.
func (p SandboxSettingsPatch) appliedTo(s SandboxSettings) SandboxSettings {
	if p.Enabled != nil {
		s.Enabled = *p.Enabled
	}
	if p.Capabilities.Network != nil {
		s.Capabilities.Network = *p.Capabilities.Network
	}
	return s
}

// sandboxCapability is a capability as a stored record holds it.
type sandboxCapability struct {
	key string
	// byDefault is its value in a record that lacks the key.
	byDefault bool
	field     func(*SandboxCapabilities) *bool
}

// sandboxCapabilities is every capability, each declared once: the write and
// the read both range over it.
var sandboxCapabilities = []sandboxCapability{
	{key: "network", byDefault: false, field: func(c *SandboxCapabilities) *bool { return &c.Network }},
}

// sandboxSchemaVersion is the version every write stamps. It moves up with a
// change that would read a stored record differently, which a capability added
// with a default does not.
const sandboxSchemaVersion = 1

// marshalSandbox is the record as chats.sandbox_json holds it.
func marshalSandbox(s SandboxSettings) string {
	capabilities := make(map[string]bool, len(sandboxCapabilities))
	for _, c := range sandboxCapabilities {
		capabilities[c.key] = *c.field(&s.Capabilities)
	}
	raw, _ := json.Marshal(struct { // an int and bools: it cannot fail
		SchemaVersion int             `json:"schemaVersion"`
		Enabled       bool            `json:"enabled"`
		Capabilities  map[string]bool `json:"capabilities"`
	}{sandboxSchemaVersion, s.Enabled, capabilities})
	return string(raw)
}

// stored is what a record says of c, given its key's value, nil when the record
// lacks it. A value that is no boolean is off.
func (c sandboxCapability) stored(value json.RawMessage) bool {
	if value == nil {
		return c.byDefault
	}
	return string(value) == "true"
}

// storedSandbox is the record a chat's row holds. Any value reads whole, and one
// Kubetail cannot use as the narrower side: an enabled that is no boolean is in
// the sandbox, and a record of a version this build does not know, or of none,
// is in it with every capability off.
func storedSandbox(stored string) SandboxSettings {
	// Maps, whose keys match exactly: a struct's match in any case.
	var record, capabilities map[string]json.RawMessage
	if json.Unmarshal([]byte(stored), &record) != nil || string(record["schemaVersion"]) != strconv.Itoa(sandboxSchemaVersion) {
		return SandboxSettings{Enabled: true}
	}
	s := SandboxSettings{Enabled: string(record["enabled"]) != "false"}
	if value, ok := record["capabilities"]; ok && (json.Unmarshal(value, &capabilities) != nil || capabilities == nil) {
		return s // no object, a null included: every capability is off
	}
	for _, c := range sandboxCapabilities {
		*c.field(&s.Capabilities) = c.stored(capabilities[c.key])
	}
	return s
}
