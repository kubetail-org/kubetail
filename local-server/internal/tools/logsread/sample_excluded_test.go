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

package logsread

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// A page that excluded an instance tells the model which container it left out and
// why, and the action keeps the notice with its container, stripped, and no
// exclusion string. (G26, G31)
func TestAnExcludedInstanceIsNamedToTheModel(t *testing.T) {
	t.Parallel()
	web1 := refusal.Stream{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	excluded := logs.Exclusion{Stream: web1, Instance: "containerd://a", Reason: refusal.CodeDenied, Message: "pods \"web-1\" is \x1b[1mforbidden\x1b[0m"}
	resp := logs.FetchResponse{
		Request:  logs.FetchRequest{Scope: logs.Scope{Sources: []logs.ScopeSource{{Namespace: "prod", Kind: logs.SourcePod, Name: "web-1"}}}},
		Notices:  []logs.Notice{{Code: refusal.CodeStreamExcluded, Message: "left out \x1b[1mweb-1\x1b[0m", Stream: &web1, Exclusion: &excluded}},
		Excluded: []logs.Exclusion{excluded},
	}
	s := sampleOf(resp)

	text := s.output(s.header(input{cursor: new("token")}, nil))
	assert.Contains(t, text, "\nnotice: stream-excluded: left out web-1\nexcluded: prod/web-1/app: denied: pods \"web-1\" is forbidden")
	assert.Equal(t, []tools.LogsNotice{{
		Code: "stream-excluded", Message: "left out web-1",
		Stream: &tools.LogsStream{Namespace: "prod", PodName: "web-1", ContainerName: "app"},
	}}, s.action().Notices)
}
