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
	"testing"

	"github.com/stretchr/testify/assert"
)

// A tail that reaches code not built yet is an error that names the step, and the
// process goes on.
func TestATailThatReachesUnbuiltCodeIsAnError(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), newLogServer())

	_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: webScope})

	assert.EqualError(t, err, "logs: not implemented: step 13")
}
