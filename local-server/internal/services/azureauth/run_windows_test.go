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

package azureauth

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/run/outside/outsidetest"
)

// TestMain answers the starter TestAnAzEndsWithTheServer ends.
func TestMain(m *testing.M) {
	outsidetest.Main(map[string]func(string){
		"az": func(program string) {
			look := func(string) (string, error) { return program, nil }
			_, _ = commandRunner(look, time.Hour)(context.Background())
		},
	})
	os.Exit(m.Run())
}

// An az outlives no Local-Server: ended mid-run, Local-Server leaves nothing
// az started running.
func TestAnAzEndsWithTheServer(t *testing.T) {
	outsidetest.RequireEndsWithItsStarter(t, "az")
}
