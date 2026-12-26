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
	"iter"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// The merge of one container's lines is its first n lines, and asks for no more.
func TestTheMergeOfOneContainerIsItsFirstLines(t *testing.T) {
	t.Parallel()
	asked := 0
	run := func(yield func(logline.Record) bool) {
		for _, rec := range webLines(0, 1, 2, 3) {
			asked++
			if !yield(rec) {
				return
			}
		}
	}

	assert.Equal(t, webLines(0, 1), mergeLines([]iter.Seq[logline.Record]{run}, logline.Newer, 2))
	assert.Equal(t, 2, asked, "a merge that has its lines asks for no more")
	assert.Empty(t, mergeLines([]iter.Seq[logline.Record]{run}, logline.Newer, 0))
	assert.Equal(t, 2, asked, "a merge of no lines asks for none")
	assert.Empty(t, mergeLines(nil, logline.Newer, 2))
	assert.Equal(t, webLines(0, 1, 2, 3), mergeLines([]iter.Seq[logline.Record]{slices.Values(webLines(0, 1, 2, 3))}, logline.Newer, 10))
}

// A page no reader stopped Cut or Replaced keeps every line.
func TestAPageNoReaderCutIsNotCut(t *testing.T) {
	t.Parallel()
	results := []readerResult{{stop: stop{kind: stopFull}}, {stop: stop{kind: stopFar}}, {stop: stop{kind: stopEnd}}}

	records, at := cutAtStops(webLines(0, 1), results, logline.Newer)
	assert.Equal(t, webLines(0, 1), records)
	assert.Nil(t, at)
}
