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

package app

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A KUBETAIL_FAULTS spec the build cannot honour stops the start naming the variable,
// which run prints as FATAL for the start screen.
func TestAFaultSpecTheBuildCannotHonourFailsNew(t *testing.T) {
	t.Parallel()

	_, err := New(t.Context(), withDirs(t, Config{Faults: "get pods=teapot"}))

	require.ErrorContains(t, err, "KUBETAIL_FAULTS: ")
}
