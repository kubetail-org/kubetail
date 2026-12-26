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
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// A first page's reader starts at the window's edge it reads from, every line of that
// moment included, and reads up to the far edge, every line of its moment included
// (G1).
func TestAFirstPagesReaderReadsItsWholeRange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		from       PageFrom
		start, far logstore.Pos
	}{
		{PageFromFirst, logstore.Pos{TS: at(3 * time.Second).UnixNano(), Ord: -1}, logstore.Pos{TS: at(5 * time.Second).UnixNano(), Ord: math.MaxInt}},
		{PageFromLast, logstore.Pos{TS: at(5 * time.Second).UnixNano(), Ord: math.MaxInt}, logstore.Pos{TS: at(3 * time.Second).UnixNano(), Ord: -1}},
	} {
		c, err := firstCursor(FetchRequest{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second), PageFrom: tc.from}, at(time.Minute))
		require.NoError(t, err)

		assert.Equal(t, readerStart{at: tc.start}, c.startOf(webStream), tc.from)
		assert.Equal(t, &tc.far, c.far(), tc.from)
	}
}

// An open window's reader starts at its stream's oldest line, and has no far bound.
func TestAnOpenWindowsReaderHasNoFarBound(t *testing.T) {
	t.Parallel()
	c, err := firstCursor(FetchRequest{PageFrom: PageFromFirst}, at(time.Minute))
	require.NoError(t, err)

	assert.Equal(t, readerStart{at: logstore.Oldest}, c.startOf(webStream))
	assert.Nil(t, c.far())
}

// A first page whose reader read to the end of a closed window hands out no cursor
// (G19).
func TestAFirstPageReadToTheEndOfItsWindowHandsOutNoCursor(t *testing.T) {
	t.Parallel()
	c, err := firstCursor(FetchRequest{Until: timeAt(9 * time.Second), PageFrom: PageFromFirst}, at(time.Minute))
	require.NoError(t, err)
	results := []readerResult{{st: webStream, records: webLines(0, 9), stop: stop{kind: stopFar}}}

	assert.Equal(t, Page{}, c.nextCursors(results, webLines(0, 9), nil, false, at(time.Minute)))
}
