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

package logline

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/safe"
)

func TestForModelStripsControlSequences(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "red alert", ForModel("\x1b[31mred\x1b[0m alert"))
}

// Serial: a registered secret is process state.
func TestForModelRedacts(t *testing.T) {
	t.Cleanup(safe.ResetSecrets)
	safe.AddSecret("sk-live-provider-0123456789")

	assert.Equal(t, "Authorization: "+safe.Redacted, ForModel("Authorization: Bearer abc.def.ghi"))
	assert.Equal(t, "key="+safe.Redacted+" rejected", ForModel("key=sk-live-provider-0123456789 rejected"))
}

// Each input hides a URL's userinfo from a redaction of the stripped line.
func TestForModel_RedactsAURLsUserinfoTheCutOrTheStripHides(t *testing.T) {
	t.Parallel()
	pad := strings.Repeat("x", MaxMessage)
	cases := map[string]struct {
		in   string
		want string
	}{
		"a long line cut before the @":          {in: "https://user:12345" + pad + "@example.org/", want: "https://…"},
		"a stored line cut before the @":        {in: KeepColor("https://user:12345" + pad + "@example.org/"), want: "https://…"},
		"a stored line cut inside the password": {in: KeepColor("\x1b[31mhttps://user:p@ss" + pad + "@example.org/"), want: "https://…"},
		"a newline joining two URLs":            {in: "GET https://host/a\nhttps://user:12345@example.org/", want: "GET https://host/ahttps://[redacted]@example.org/"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, ForModel(c.in))
		})
	}
}

// A cut that ends a URL past its authority has taken no @ from it, a cut line that ends
// in no URL has none to lose, and a short line that ends in an ellipsis was not cut.
func TestForModel_KeepsAHostNoCutEndedIn(t *testing.T) {
	t.Parallel()
	pad := strings.Repeat("x", MaxMessage)
	assert.Equal(t, "GET https://node.example/"+pad[:MaxMessage-len("GET https://node.example/")]+"…", ForModel("GET https://node.example/"+pad))
	assert.Equal(t, pad+"…", ForModel(pad+"x"))
	assert.Equal(t, "Waiting for http://localhost:3000…", ForModel("Waiting for http://localhost:3000…"))
}
