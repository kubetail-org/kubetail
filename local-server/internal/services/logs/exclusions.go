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

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"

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
	// or tail that excludes the instance has it: a token carries none, so an exclusion
	// a request or a cursor sent has none.
	Message string
}

// exclusionVersion is the schemaVersion an exclusion's JSON carries.
const exclusionVersion = 1

// errBadExclusion refuses an exclusion the service could not have written.
var errBadExclusion = refusal.New(refusal.CodeCursorInvalid, "this is not an exclusion a page handed back")

// exclusionJSON is an exclusion as JSON, its keys in the order written. A page cursor
// carries it as it is; Encode stamps it with its version (exclusionToken).
type exclusionJSON struct {
	Namespace     string       `json:"ns"`
	PodName       string       `json:"pod"`
	ContainerName string       `json:"c"`
	ID            string       `json:"id"`
	Reason        refusal.Code `json:"reason"`
}

// exclusionToken is an exclusion's JSON as a caller sends it back, stamped first.
type exclusionToken struct {
	SchemaVersion int `json:"schemaVersion"`
	exclusionJSON
}

// exclusionJSONOf is e as JSON, which leaves out its message and its stream's Previous.
func exclusionJSONOf(e Exclusion) exclusionJSON {
	return exclusionJSON{
		Namespace: e.Stream.Namespace, PodName: e.Stream.PodName, ContainerName: e.Stream.ContainerName,
		ID: e.Instance, Reason: e.Reason,
	}
}

// exclusion is the exclusion j spells, checked: one the service could not have written
// is errBadExclusion.
func (j exclusionJSON) exclusion() (Exclusion, error) {
	switch {
	case !validContainerName(j.Namespace, j.PodName, j.ContainerName),
		!logline.ValidContainerID(j.ID),
		j.Reason != refusal.CodeReadFailed && j.Reason != refusal.CodeDenied:
		return Exclusion{}, errBadExclusion
	}
	return Exclusion{
		Stream:   refusal.Stream{Namespace: j.Namespace, PodName: j.PodName, ContainerName: j.ContainerName},
		Instance: j.ID, Reason: j.Reason,
	}, nil
}

// Key is the instance e names, the identity of an exclusion. Its Previous takes no
// part: it says only which request served the instance when it was excluded.
func (e Exclusion) Key() InstanceKey {
	return InstanceKey{
		Namespace: e.Stream.Namespace, PodName: e.Stream.PodName, ContainerName: e.Stream.ContainerName,
		ContainerID: e.Instance,
	}
}

// excludes is whether e is the exclusion of the instance st reads.
func (e Exclusion) excludes(st stream) bool {
	return e.Key() == keyOf(st)
}

// Encode is e as the opaque string a caller sends back: its JSON, base64url with no
// padding. It leaves out the message, so a token holds no cluster text, and the
// stream's Previous, which a restart turns on for the same instance: one instance
// has one token. decodeExclusion takes every string it writes.
func (e Exclusion) Encode() string {
	b, err := json.Marshal(exclusionToken{SchemaVersion: exclusionVersion, exclusionJSON: exclusionJSONOf(e)})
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
	var j exclusionToken
	if err := json.Unmarshal(b, &j); err != nil {
		return Exclusion{}, errBadExclusion
	}
	e, err := j.exclusionJSON.exclusion()
	if err != nil || e.Encode() != s {
		return Exclusion{}, errBadExclusion
	}
	return e, nil
}

// decodeExclusions is each of ss decoded (decodeExclusion).
func decodeExclusions(ss []string) ([]Exclusion, error) {
	excluded := make([]Exclusion, len(ss))
	for i, s := range ss {
		var err error
		if excluded[i], err = decodeExclusion(s); err != nil {
			return nil, err
		}
	}
	return excluded, nil
}

// validContainerName is whether Kubernetes could hold a container so named: its
// namespace and its own name DNS-1123 labels, its pod's a DNS-1123 subdomain.
func validContainerName(namespace, pod, container string) bool {
	return len(validation.IsDNS1123Label(namespace)) == 0 &&
		len(validation.IsDNS1123Subdomain(pod)) == 0 &&
		len(validation.IsDNS1123Label(container)) == 0
}

// mergeExclusions is the union of a request's exclusions and its cursor's: an instance
// in either is excluded, once, by its first exclusion in a then b. It is in the order
// of instances, so one set has one cursor string, and nil for none.
func mergeExclusions(a, b []Exclusion) []Exclusion {
	out := slices.Concat(a, b)
	// Stable, so an instance's first exclusion is the one compacting keeps.
	slices.SortStableFunc(out, func(x, y Exclusion) int { return compareInstances(x.Key(), y.Key()) })
	return slices.CompactFunc(out, func(x, y Exclusion) bool { return x.Key() == y.Key() })
}

// exclusionsIn is those of excluded whose instance one of streams reads. An exclusion of
// an instance the view no longer reads is dropped, so a cursor's exclusions are never
// more than its view's instances.
func exclusionsIn(excluded []Exclusion, streams []stream) []Exclusion {
	var out []Exclusion
	for _, e := range excluded {
		if slices.ContainsFunc(streams, e.excludes) {
			out = append(out, e)
		}
	}
	return out
}

// excludedRefusal is the refusal of a view whose every instance is excluded, by
// excluded: unauthorized where the cluster denied each, else read-failed, naming each
// container once, in G11's order, as a stream filter spells it. A page's error and a
// tail's ending are the same refusal (G35, G42).
func excludedRefusal(excluded []Exclusion) refusal.Refusal {
	failed := func(e Exclusion) bool { return e.Reason != refusal.CodeDenied }
	if !slices.ContainsFunc(excluded, failed) {
		return refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view")
	}
	var names []string
	for _, e := range slices.SortedFunc(slices.Values(excluded), func(a, b Exclusion) int { return compareInstances(a.Key(), b.Key()) }) {
		names = append(names, e.Stream.Namespace+"/"+e.Stream.PodName+"/"+e.Stream.ContainerName)
	}
	return refusal.New(refusal.CodeReadFailed, "no container of this view could be read: "+strings.Join(slices.Compact(names), ", "))
}

// exclusion is the exclusion rr's stop makes of its instance, false for none: a
// Failed stop's is read-failed, an End the cluster denied is denied (G27). Its
// message is the stop's cause, which Encode leaves out of the token.
func (rr readerResult) exclusion() (Exclusion, bool) {
	var reason refusal.Code
	r, refused := refusal.As(rr.stop.cause)
	switch {
	case rr.stop.kind == stopFailed:
		reason = refusal.CodeReadFailed
	case rr.stop.kind == stopEnd && refused && r.Code == refusal.CodeDenied:
		reason = refusal.CodeDenied
	default:
		return Exclusion{}, false
	}
	message := "its reads failed"
	if rr.stop.cause != nil {
		message = rr.stop.cause.Error()
	}
	return Exclusion{Stream: rr.st.lineKey(), Instance: rr.st.gen.instance, Reason: reason, Message: message}, true
}

// excludedNotice is the stream-excluded notice of e, an exclusion a page or a tail
// made.
func excludedNotice(e Exclusion) Notice {
	return Notice{
		Code:      refusal.CodeStreamExcluded,
		Message:   "this container is left out of this view: " + e.Message,
		Stream:    new(e.Stream),
		Exclusion: new(e),
	}
}

// excludes is whether c holds the exclusion of the instance st reads.
func (c pageCursor) excludes(st stream) bool {
	_, ok := c.exclusionOf(st)
	return ok
}

// exclusionOf is c's exclusion of the instance st reads, false with none.
func (c pageCursor) exclusionOf(st stream) (Exclusion, bool) {
	i := slices.IndexFunc(c.excluded, func(e Exclusion) bool { return e.excludes(st) })
	if i < 0 {
		return Exclusion{}, false
	}
	return c.excluded[i], true
}
