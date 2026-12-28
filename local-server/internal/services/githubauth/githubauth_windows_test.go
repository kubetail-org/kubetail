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

package githubauth

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/run/outside/outsidetest"
)

// TestMain answers the starter TestAGhEndsWithTheServer ends.
func TestMain(m *testing.M) {
	outsidetest.Main(map[string]func(string){
		"gh": func(program string) {
			_, _ = ghToken(program, time.Hour)(context.Background())
		},
	})
	os.Exit(m.Run())
}

// A gh auth token outlives no Local-Server: ended mid-run, Local-Server leaves
// nothing gh started running.
func TestAGhEndsWithTheServer(t *testing.T) {
	outsidetest.RequireEndsWithItsStarter(t, "gh")
}
