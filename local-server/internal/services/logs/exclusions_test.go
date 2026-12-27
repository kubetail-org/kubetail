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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// web1Excluded is web-1's instance, excluded after its tries.
var web1Excluded = Exclusion{
	Stream:   refusal.Stream{Namespace: "default", PodName: "web-1", ContainerName: "app"},
	Instance: "containerd://abc", Reason: refusal.CodeReadFailed, Message: "the node answered 503 three times",
}

// An exclusion decodes from its string to itself but for its message and its stream's
// Previous, which a token does not carry, whatever its reason. (G31)
func TestAnExclusionDecodesToItsInstanceAndReason(t *testing.T) {
	t.Parallel()
	denied := web1Excluded
	denied.Reason, denied.Message = refusal.CodeDenied, "pods \"web-1\" is forbidden"
	previous := web1Excluded
	previous.Stream.Previous = true
	for name, e := range map[string]Exclusion{"read-failed": web1Excluded, "denied": denied, "previous": previous} {
		t.Run(name, func(t *testing.T) {
			got, err := decodeExclusion(e.Encode())
			require.NoError(t, err)
			e.Message, e.Stream.Previous = "", false
			assert.Equal(t, e, got)
		})
	}
}

// One instance has one token, whatever message the cluster gave, and whether it was
// read as the previous instance or the current one.
func TestAnInstanceHasOneToken(t *testing.T) {
	t.Parallel()
	other := web1Excluded
	other.Message = "dial https://user:hunter2@node/logs"
	assert.Equal(t, web1Excluded.Encode(), other.Encode())
	other.Stream.Previous = true
	assert.Equal(t, web1Excluded.Encode(), other.Encode())
}

// An exclusion's string is its versioned JSON, its keys in the order written.
func TestAnExclusionEncodesItsJSON(t *testing.T) {
	t.Parallel()
	raw, err := base64.RawURLEncoding.DecodeString(web1Excluded.Encode())
	require.NoError(t, err)
	assert.Equal(t, `{"schemaVersion":1,"ns":"default","pod":"web-1","c":"app","id":"containerd://abc",`+
		`"reason":"read-failed"}`, string(raw))
}

// An exclusion the service could not have written is cursor-invalid. (G31)
func TestAnExclusionTheServiceDidNotWriteIsRefused(t *testing.T) {
	t.Parallel()
	encoded := func(json string) string { return base64.RawURLEncoding.EncodeToString([]byte(json)) }
	with := func(fields string) string {
		return encoded(`{"schemaVersion":1,"ns":"default","pod":"web-1","c":"app","id":"containerd://abc",` + fields + `}`)
	}
	named := func(ns, pod, c string) string {
		return encoded(`{"schemaVersion":1,"ns":"` + ns + `","pod":"` + pod + `","c":"` + c + `","id":"containerd://abc","reason":"denied"}`)
	}
	for name, s := range map[string]string{
		"not base64":              "not base64!",
		"not JSON":                encoded("web-1"),
		"no stamp":                encoded(`{"ns":"default"}`),
		"another version":         encoded(`{"schemaVersion":2}`),
		"unknown field":           with(`"reason":"read-failed","extra":1`),
		"a message":               with(`"reason":"denied","message":""`),
		"no reason":               encoded(`{"schemaVersion":1,"ns":"default","pod":"web-1","c":"app","id":"containerd://abc"}`),
		"a null reason":           with(`"reason":null`),
		"a reason of a type":      with(`"reason":1`),
		"another reason":          with(`"reason":"too-loud"`),
		"keys out of order":       encoded(`{"schemaVersion":1,"pod":"web-1","ns":"default","c":"app","id":"containerd://abc","reason":"denied"}`),
		"bad name":                encoded(`{"schemaVersion":1,"ns":"Default","pod":"web-1","c":"app","id":"x","reason":"denied"}`),
		"a namespace of a dot":    named(".", "web-1", "app"),
		"a long namespace":        named(strings.Repeat("a", 64), "web-1", "app"),
		"a pod name's empty part": named("default", "pod..name", "app"),
		"a container led by '-'":  named("default", "web-1", "-bad"),
		"a container with a dot":  named("default", "web-1", "a.b"),
		"a previous field":        with(`"previous":true,"reason":"denied"`),
		"no instance":             encoded(`{"schemaVersion":1,"ns":"default","pod":"web-1","c":"app","id":"","reason":"denied"}`),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeExclusion(s)
			r, ok := refusal.As(err)
			require.True(t, ok)
			assert.Equal(t, refusal.CodeCursorInvalid, r.Code)
		})
	}
}
