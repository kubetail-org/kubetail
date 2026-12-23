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

// Package schemaversion reads the version stamp of a persisted JSON object.
package schemaversion

import "encoding/json"

// Of is the version data's `schemaVersion` names, 0 when it names none or data does not parse. It
// reads the stamp alone, so a newer shape shows its version though it fails to decode as this
// build's. desktop/v0.1.0 to v0.1.2 wrote the stamp as `v`, which is read only when the
// `schemaVersion` key is absent.
func Of(data []byte) int {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return 0
	}
	stamp, ok := fields["schemaVersion"]
	if !ok {
		stamp = fields["v"]
	}
	var version int
	if json.Unmarshal(stamp, &version) != nil {
		return 0
	}
	return version
}
