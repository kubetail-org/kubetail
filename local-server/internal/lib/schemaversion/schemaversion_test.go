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

package schemaversion

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOf(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		data string
		want int
	}{
		"schemaVersion":                 {`{"schemaVersion":2,"key":"k"}`, 2},
		"the v of desktop/v0.1.2":       {`{"v":1,"key":"k"}`, 1},
		"schemaVersion before v":        {`{"v":1,"schemaVersion":2}`, 2},
		"schemaVersion before a bad v":  {`{"schemaVersion":2,"v":"invalid"}`, 2},
		"this version before a bad v":   {`{"schemaVersion":1,"v":"invalid"}`, 1},
		"a zero schemaVersion before v": {`{"schemaVersion":0,"v":1}`, 0},
		"a null schemaVersion before v": {`{"schemaVersion":null,"v":1}`, 0},
		"no stamp":                      {`{"key":"k"}`, 0},
		"a stamp that is not a number":  {`{"schemaVersion":"2"}`, 0},
		"a value that is not an object": {`"k"`, 0},
		"not JSON":                      {`not json`, 0},
		"nothing":                       {``, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, Of([]byte(tc.data)))
		})
	}
}
