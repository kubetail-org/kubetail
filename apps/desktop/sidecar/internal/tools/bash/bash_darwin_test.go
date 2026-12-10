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

package bash

import (
	"testing"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside/outsidetest"
)

// A command outside the sandbox holds none of Kubetail's privacy permissions.
func TestACommandOutsideTheSandboxIsDisclaimed(t *testing.T) {
	outsidetest.RequireDisclaimed(t, "command")
}

// bash --version holds none of Kubetail's privacy permissions.
func TestTheVersionReadIsDisclaimed(t *testing.T) {
	outsidetest.RequireDisclaimed(t, "version")
}
