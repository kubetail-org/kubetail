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

package bell

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A position rides the wire as a quoted decimal string, so a client never
// rounds one past 2^53, and one past 2^31 comes back as it went.
func TestAPositionRoundTripsAsADecimalString(t *testing.T) {
	p := Position(1<<53 + 1)
	var buf bytes.Buffer
	p.MarshalGQL(&buf)
	assert.Equal(t, `"9007199254740993"`, buf.String())

	for _, v := range []any{"9007199254740993", json.Number("9007199254740993"), int64(1<<53 + 1), 1<<53 + 1} {
		var got Position
		require.NoError(t, got.UnmarshalGQL(v), "%T", v)
		assert.Equal(t, p, got, "%T", v)
	}
}

// A malformed position is a client error, not a zero one.
func TestAPositionRefusesMalformedInput(t *testing.T) {
	for _, v := range []any{"", "nope", json.Number("1.5"), 4.2, true} {
		var p Position
		assert.Error(t, p.UnmarshalGQL(v), "%#v", v)
	}
}
