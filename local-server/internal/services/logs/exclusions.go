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
	"encoding/base64"
	"encoding/json"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/schemaversion"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// An Exclusion is a container instance a view has stopped reading, and why. No later
// page or tail of the view reads it, from the kubelet or from the file, even once it
// works: only a fresh first page tries it again. A restart, or a pod that replaces its
// pod, is another instance and is read.
type Exclusion struct {
	Stream refusal.Stream
	// Instance is the runtime's id of the instance.
	Instance string
	// Reason is read-failed or denied.
	Reason refusal.Code
	// Message is why, for people: cluster text, which the wire cleans. Only the page
	// that excludes the instance has it: a token carries none, so an exclusion a
	// request or a cursor sent has none.
	Message string
}

// exclusionVersion is the schemaVersion an exclusion's JSON carries.
const exclusionVersion = 1

// errBadExclusion refuses an exclusion the service could not have written.
var errBadExclusion = refusal.New(refusal.CodeCursorInvalid, "this is not an exclusion a page handed back")

// exclusionJSON is an exclusion as JSON, its keys in the order written.
type exclusionJSON struct {
	SchemaVersion int          `json:"schemaVersion"`
	Namespace     string       `json:"ns"`
	PodName       string       `json:"pod"`
	ContainerName string       `json:"c"`
	ID            string       `json:"id"`
	Reason        refusal.Code `json:"reason"`
}

// excludes is whether e is the exclusion of the instance st reads.
func (e Exclusion) excludes(st stream) bool {
	panic("not implemented: step 8")
}

// Encode is e as the opaque string a caller sends back: its JSON, base64url with no
// padding. It leaves out the message, so a token holds no cluster text, and the
// stream's Previous, which a restart turns on for the same instance: one instance
// has one token. decodeExclusion takes every string it writes.
func (e Exclusion) Encode() string {
	b, err := json.Marshal(exclusionJSON{
		SchemaVersion: exclusionVersion,
		Namespace:     e.Stream.Namespace, PodName: e.Stream.PodName, ContainerName: e.Stream.ContainerName,
		ID: e.Instance, Reason: e.Reason,
	})
	if err != nil { // coverage:ignore a struct of strings, a bool and an int always marshals
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeExclusion is the exclusion s encodes, with no message and its stream's Previous
// false. One the service could not have written is cursor-invalid: another version's,
// one naming a container Kubernetes could not hold, or any string Encode does not give
// back for what it decodes to, one missing a field or holding a null among them.
func decodeExclusion(s string) (Exclusion, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return Exclusion{}, errBadExclusion
	}
	switch schemaversion.Of(b) {
	case exclusionVersion:
	case 0:
		return Exclusion{}, errBadExclusion
	default:
		return Exclusion{}, errCursorVersion
	}
	var j exclusionJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return Exclusion{}, errBadExclusion
	}
	switch {
	case !validContainerName(j.Namespace, j.PodName, j.ContainerName),
		!logline.ValidContainerID(j.ID),
		j.Reason != refusal.CodeReadFailed && j.Reason != refusal.CodeDenied:
		return Exclusion{}, errBadExclusion
	}
	e := Exclusion{
		Stream:   refusal.Stream{Namespace: j.Namespace, PodName: j.PodName, ContainerName: j.ContainerName},
		Instance: j.ID, Reason: j.Reason,
	}
	if e.Encode() != s {
		return Exclusion{}, errBadExclusion
	}
	return e, nil
}

// validContainerName is whether Kubernetes could hold a container so named: its
// namespace and its own name DNS-1123 labels, its pod's a DNS-1123 subdomain.
func validContainerName(namespace, pod, container string) bool {
	return len(validation.IsDNS1123Label(namespace)) == 0 &&
		len(validation.IsDNS1123Subdomain(pod)) == 0 &&
		len(validation.IsDNS1123Label(container)) == 0
}

// mergeExclusions is the union of a request's exclusions and its cursor's: an instance
// in either is excluded.
func mergeExclusions(a, b []Exclusion) []Exclusion {
	panic("not implemented: step 8")
}
