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
	"encoding/json"
	"slices"
	"strconv"

	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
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
	// FullNetwork is the internet and the local network, never this machine's own
	// loopback.
	FullNetwork bool
	// Each cloud platform is reached as the user, while its Settings switch is on.
	AWS, GitHub, GCP, Azure bool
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
	FullNetwork, AWS, GitHub, GCP, Azure *bool
}

// appliedTo is s with the fields p names changed.
func (p SandboxSettingsPatch) appliedTo(s SandboxSettings) SandboxSettings {
	if p.Enabled != nil {
		s.Enabled = *p.Enabled
	}
	for _, c := range sandboxCapabilities {
		if value := c.patched(p.Capabilities); value != nil {
			*c.field(&s.Capabilities) = *value
		}
	}
	return s
}

// sandboxCapability is a capability as a stored record holds it.
type sandboxCapability struct {
	key string
	// byDefault is its value in a record that lacks the key.
	byDefault bool
	field     func(*SandboxCapabilities) *bool
	patched   func(SandboxCapabilitiesPatch) *bool
	// source is why a call was authorized it, on the call's record.
	source func(*ToolCallSandbox) **session.CapabilitySource
	// platform is the cloud platform it reaches, "" for full network access.
	platform permissions.Target
}

// sandboxCapabilities is every capability, each declared once: the write, the
// read and the patch all range over it.
var sandboxCapabilities = []sandboxCapability{
	{
		key: "fullNetwork", byDefault: false,
		field:   func(c *SandboxCapabilities) *bool { return &c.FullNetwork },
		patched: func(p SandboxCapabilitiesPatch) *bool { return p.FullNetwork },
		source:  func(s *ToolCallSandbox) **session.CapabilitySource { return &s.FullNetwork },
	},
	platformCapability(permissions.AWS,
		func(c *SandboxCapabilities) *bool { return &c.AWS },
		func(p SandboxCapabilitiesPatch) *bool { return p.AWS },
		func(s *ToolCallSandbox) **session.CapabilitySource { return &s.AWS }),
	platformCapability(permissions.GitHub,
		func(c *SandboxCapabilities) *bool { return &c.GitHub },
		func(p SandboxCapabilitiesPatch) *bool { return p.GitHub },
		func(s *ToolCallSandbox) **session.CapabilitySource { return &s.GitHub }),
	platformCapability(permissions.GCP,
		func(c *SandboxCapabilities) *bool { return &c.GCP },
		func(p SandboxCapabilitiesPatch) *bool { return p.GCP },
		func(s *ToolCallSandbox) **session.CapabilitySource { return &s.GCP }),
	platformCapability(permissions.Azure,
		func(c *SandboxCapabilities) *bool { return &c.Azure },
		func(p SandboxCapabilitiesPatch) *bool { return p.Azure },
		func(s *ToolCallSandbox) **session.CapabilitySource { return &s.Azure }),
}

// platformCapability is a cloud platform's capability, on by default and keyed by
// its target.
func platformCapability(platform permissions.Target, field func(*SandboxCapabilities) *bool, patched func(SandboxCapabilitiesPatch) *bool, source func(*ToolCallSandbox) **session.CapabilitySource) sandboxCapability {
	return sandboxCapability{key: string(platform), byDefault: true, field: field, patched: patched, source: source, platform: platform}
}

// platformsOn is the cloud platforms c has on.
func (c SandboxCapabilities) platformsOn() []permissions.Target {
	var on []permissions.Target
	for _, capability := range sandboxCapabilities {
		if capability.platform != "" && *capability.field(&c) {
			on = append(on, capability.platform)
		}
	}
	return on
}

// Platforms is the cloud platforms p names, on or off.
func (p SandboxCapabilitiesPatch) Platforms() []permissions.Target {
	var named []permissions.Target
	for _, capability := range sandboxCapabilities {
		if capability.platform != "" && capability.patched(p) != nil {
			named = append(named, capability.platform)
		}
	}
	return named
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

// storedRecord is a stored record's keys, false for one Kubetail cannot use: no
// object, or of a version this build does not know, or of none.
func storedRecord(stored string) (map[string]json.RawMessage, bool) {
	// A map, whose keys match exactly: a struct's match in any case.
	var record map[string]json.RawMessage
	if json.Unmarshal([]byte(stored), &record) != nil || string(record["schemaVersion"]) != strconv.Itoa(sandboxSchemaVersion) {
		return nil, false
	}
	return record, true
}

// storedSandbox is the record a chat's row holds. Any value reads whole, and one
// Kubetail cannot use as the narrower side: an enabled that is no boolean is in
// the sandbox, and a record of a version this build does not know, or of none,
// is in it with every capability off.
func storedSandbox(stored string) SandboxSettings {
	record, ok := storedRecord(stored)
	if !ok {
		return SandboxSettings{Enabled: true}
	}
	s := SandboxSettings{Enabled: string(record["enabled"]) != "false"}
	var capabilities map[string]json.RawMessage
	if value, ok := record["capabilities"]; ok && (json.Unmarshal(value, &capabilities) != nil || capabilities == nil) {
		return s // no object, a null included: every capability is off
	}
	for _, c := range sandboxCapabilities {
		*c.field(&s.Capabilities) = c.stored(capabilities[c.key])
	}
	return s
}

// callSandboxOf is the record of a call running in s, nil for a call no sandbox
// confines: why it is authorized full network access, and each cloud platform,
// which only the run's sandbox gives.
func callSandboxOf(s tools.CallSandbox) *ToolCallSandbox {
	if !s.Confined {
		return nil
	}
	r := &ToolCallSandbox{}
	for _, c := range sandboxCapabilities {
		switch {
		case c.platform == "":
			*c.source(r) = recordedSource(s.FullNetwork)
		case slices.Contains(s.Platforms, c.platform):
			*c.source(r) = recordedSource(session.CapabilityFromSetting)
		}
	}
	return r
}

// recordedSource is source as a call's record holds it, nil for none and for one
// no call's record names.
func recordedSource(source session.CapabilitySource) *session.CapabilitySource {
	if source != session.CapabilityFromSetting && source != session.CapabilityFromApproval {
		return nil
	}
	return &source
}

// marshalCallSandbox is a call's record as tool_calls.sandbox_json holds it,
// "" (NULL) for nil. It names only the capabilities the call was authorized.
func marshalCallSandbox(s *ToolCallSandbox) string {
	if s == nil {
		return ""
	}
	record := map[string]any{"schemaVersion": sandboxSchemaVersion}
	for _, c := range sandboxCapabilities {
		if source := *c.source(s); source != nil {
			record[c.key] = *source
		}
	}
	raw, _ := json.Marshal(record) // an int and strings: it cannot fail
	return string(raw)
}

// storedCallSandbox is the record a call's row holds, nil for NULL. One Kubetail
// cannot use reads as confined with no capability, and a capability whose
// source no record names as one the call was not authorized.
func storedCallSandbox(stored sql.NullString) *ToolCallSandbox {
	if !stored.Valid {
		return nil
	}
	s := &ToolCallSandbox{}
	record, ok := storedRecord(stored.String)
	if !ok {
		return s
	}
	for _, c := range sandboxCapabilities {
		var source session.CapabilitySource
		_ = json.Unmarshal(record[c.key], &source) // no string: no source
		*c.source(s) = recordedSource(source)
	}
	return s
}
