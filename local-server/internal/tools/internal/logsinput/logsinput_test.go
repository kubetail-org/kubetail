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

package logsinput

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// A refusal of the service reaches the model with its own code and its reason,
// stripped and redacted, bare or inside what the mirror lacked.
func TestAServiceRefusalKeepsItsCodeAndReason(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `{"error":"cursor-invalid","message":"this is not a page cursor a page handed back"}`,
		Refusal(refusal.New(refusal.CodeCursorInvalid, "this is not a page cursor a page handed back")))
	assert.Equal(t, `{"error":"bad-padding","message":"pod web [redacted] gone"}`,
		Refusal(refusal.New(refusal.CodeBadPadding, "pod web \x1b[31msk-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\x1b[0m gone")))
	assert.Equal(t, `{"error":"no-nodes","message":"no nodes"}`,
		Refusal(refusal.NoNodes{Refusal: refusal.New(refusal.CodeNoNodes, "no nodes")}))
	assert.Equal(t, `{"error":"syncing","message":"`+logs.ErrSyncing.Error()+`"}`, Refusal(logs.ErrSyncing))
	assert.Equal(t, `{"error":"read-failed","message":"no container of this view could be read: prod/web-1/app, prod/web-2/app"}`,
		Refusal(refusal.New(refusal.CodeReadFailed, "no container of this view could be read: prod/web-1/app, prod/web-2/app")))
}

// The cluster package's own errors, which Resolve answers reading the cache
// itself, are no-cache and syncing; anything else is read-failed with none of
// its text.
func TestAClusterErrorIsItsCode(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `{"error":"no-cache"}`, Refusal(cluster.ErrNoCache))
	assert.Equal(t, `{"error":"syncing"}`, Refusal(cluster.ErrSyncing))
	assert.Equal(t, `{"error":"read-failed"}`, Refusal(errors.New("open /home/user/db: disk I/O error")))
}

// A refusal for a container the object lacks lists the ones it has, all of them
// where they fit.
func TestARefusalListsTheContainersItsObjectHas(t *testing.T) {
	assert.Equal(t, `{"containers":["app","istio-proxy"],"error":"no-container","source":0}`,
		Refusal(&Refused{Code: refusal.CodeNoContainer, Source: 0, Containers: []string{"app", "istio-proxy"}}))
}

// A workload with hundreds of containers answers within a result's limit: the
// refusal lists the names that fit and counts the rest. A name is counted as it
// prints: one of control characters prints six bytes a character.
func TestARefusalListsNoMoreContainersThanFit(t *testing.T) {
	for name, char := range map[string]string{"plain names": "c", "names that print longer": "\x01"} {
		t.Run(name, func(t *testing.T) {
			refusalFits(t, char)
		})
	}
}

// refusalFits checks the refusal of 2000 containers named with char.
func refusalFits(t *testing.T, char string) {
	t.Helper()
	names := make([]string, 2000)
	for i := range names {
		names[i] = fmt.Sprintf("%s-%04d", strings.Repeat(char, 58), i)
	}

	got := Refusal(&Refused{Code: refusal.CodeNoContainer, Source: 0, Containers: names})

	assert.LessOrEqual(t, len(got), tools.InlineLimit)
	var out struct {
		Containers []string `json:"containers"`
		Omitted    int      `json:"containers_omitted"`
	}
	require.NoError(t, json.Unmarshal([]byte(got), &out))
	assert.NotEmpty(t, out.Containers)
	assert.Equal(t, names[:len(out.Containers)], out.Containers)
	assert.Equal(t, len(names)-len(out.Containers), out.Omitted)
}
