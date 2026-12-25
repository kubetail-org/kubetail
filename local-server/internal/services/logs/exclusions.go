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

package logs

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// An Exclusion is a container instance a view has stopped reading, and why. No later
// page or tail of the view reads it, from the kubelet or from the file, even once it
// works: only a fresh first page tries it again. A restart, or a pod that replaces its
// pod, is another instance and is read.
type Exclusion struct {
	Stream logline.StreamKey
	// Instance is the runtime's id of the instance.
	Instance string
	// Reason is read-failed or denied.
	Reason  refusal.Code
	Message string
}

// excludes is whether e is the exclusion of the instance st reads.
func (e Exclusion) excludes(st stream) bool {
	panic("not implemented: step 8")
}

// encode is e as the opaque string a caller sends back.
func (e Exclusion) encode() string {
	panic("not implemented: step 8")
}

// decodeExclusion is the exclusion s encodes. One the service did not write is
// cursor-invalid.
func decodeExclusion(s string) (Exclusion, error) {
	panic("not implemented: step 8")
}

// mergeExclusions is the union of a request's exclusions and its cursor's: an instance
// in either is excluded.
func mergeExclusions(a, b []Exclusion) []Exclusion {
	panic("not implemented: step 8")
}
