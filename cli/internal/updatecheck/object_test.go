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

package updatecheck

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testObject reads the field "known" with decodeObject.
type testObject struct {
	Known *int
}

func (o *testObject) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return decodeObject(dec, map[string]any{"known": &o.Known})
}

func TestDecodeObject_ReadsAnObjectAsSerdeReadsAStruct(t *testing.T) {
	var o testObject
	require.NoError(t, unmarshal([]byte(`{"other":[1,{"a":1,"a":2}],"known":7,"other":null}`), &o))
	require.NotNil(t, o.Known)
	assert.Equal(t, 7, *o.Known)

	for _, bad := range []string{
		``,
		`null`,
		`[]`,
		`{"known":1,"known":1}`,
		`{"known":"seven"}`,
		`{"other":}`,
		`{"known":1`,
		`{"known":1,}`,
		`{"known":1} {}`,
	} {
		var o testObject
		assert.Error(t, unmarshal([]byte(bad), &o), bad)
	}
}
