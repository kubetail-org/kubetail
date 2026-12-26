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

// A message within its cap is kept whole.
func TestAMessageWithinItsCapIsWhole(t *testing.T) {
	t.Parallel()
	rec := webLines(12)[0]

	assert.Equal(t, rec, capMessage(rec, 2, false))
}

// A page whose messages fit its byte cap keeps every line, and says nothing.
func TestAPageWithinItsByteCapKeepsEveryLine(t *testing.T) {
	t.Parallel()
	records := webLines(10, 11)

	kept, notices := capPage(records, 4)
	assert.Equal(t, records, kept)
	assert.Empty(t, notices)
}
