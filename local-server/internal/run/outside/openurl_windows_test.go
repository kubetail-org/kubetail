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

package outside

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/sys/windows"
)

// The opener leaves Local-Server's Job Object, so a browser it starts outlives
// Local-Server.
func TestTheOpenerBreaksAwayFromTheJobObject(t *testing.T) {
	t.Parallel()

	cmd := opener("https://example.com/")
	assert.Equal(t, []string{"rundll32", "url.dll,FileProtocolHandler", "https://example.com/"}, cmd.Args)
	assert.NotZero(t, cmd.SysProcAttr.CreationFlags&windows.CREATE_BREAKAWAY_FROM_JOB)
}
