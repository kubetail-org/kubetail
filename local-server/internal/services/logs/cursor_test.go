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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A first page's cursor holds the scope and the window, the page's clock, and reads
// from PageFrom's end.
func TestAFirstPagesCursorReadsFromItsEnd(t *testing.T) {
	t.Parallel()
	w := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)}

	c, err := firstCursor(FetchRequest{Scope: web1Scope, Window: w, PageFrom: PageFromFirst}, at(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, web1Scope, c.scope)
	assert.Equal(t, resolvedWindow{Window: w, resolvedAt: at(time.Minute)}, c.window)
	assert.Equal(t, logline.Newer, c.dir)
	assert.Equal(t, c.window.start(), c.start)
	assert.Empty(t, c.positions)

	c, err = firstCursor(FetchRequest{Scope: web1Scope, Window: w, PageFrom: PageFromLast}, at(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, logline.Older, c.dir)
	assert.Equal(t, c.window.end(), c.start)
}

// A first page's window is checked before it runs (G1).
func TestAFirstPagesWindowIsChecked(t *testing.T) {
	t.Parallel()
	_, err := firstCursor(FetchRequest{Since: timeAt(time.Second), Until: timeAt(0), PageFrom: PageFromFirst}, at(time.Minute))
	r, ok := refusal.As(err)
	require.True(t, ok)
	assert.Equal(t, refusal.CodeInvalidRange, r.Code)
}

// A window whose end has passed, with no counted After, is not live (G5).
func TestAWindowWhoseEndHasPassedIsNotLive(t *testing.T) {
	t.Parallel()
	c := pageCursor{window: resolvedWindow{Window: Window{Until: timeAt(time.Second)}}}

	assert.False(t, c.live(at(time.Second)))
	assert.False(t, c.live(at(time.Minute)))
}
