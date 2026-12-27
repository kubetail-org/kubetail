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

// A window that cannot be read is refused with the code that says why (G1, G3, G34).
func TestAWindowThatCannotBeReadIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		w    Window
		code refusal.Code
	}{
		{"since after until", Window{Since: timeAt(5 * time.Second), Until: timeAt(3 * time.Second)}, refusal.CodeInvalidRange},
		{"lines and a span", Window{Before: Padding{Lines: 1, Span: time.Second}}, refusal.CodeConflictingParameters},
		{"a negative count", Window{After: Padding{Lines: -1}}, refusal.CodeBadPadding},
		{"too many lines", Window{After: Padding{Lines: MaxPageSize + 1}}, refusal.CodeBadPadding},
		{"a negative span", Window{Before: Padding{Span: -time.Second}}, refusal.CodeBadPadding},
		{"too long a span", Window{Before: Padding{Span: MaxPaddingSpan + time.Second}}, refusal.CodeBadPadding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, ok := refusal.As(checkWindow(tc.w))
			require.True(t, ok)
			assert.Equal(t, tc.code, r.Code)
		})
	}
	assert.NoError(t, checkWindow(Window{Since: timeAt(time.Second), Until: timeAt(time.Second)}), "one moment is a range")
	assert.NoError(t, checkWindow(Window{Before: Padding{Lines: MaxPageSize}, After: Padding{Span: MaxPaddingSpan}}))
}

// A window with no padding starts and ends at its bounds, each including its moment,
// and is open where they are.
func TestAWindowWithNoPaddingIsItsBounds(t *testing.T) {
	t.Parallel()
	w := resolvedWindow{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)}
	assert.Equal(t, logline.Bound{At: logline.MomentAt(at(3 * time.Second)), Inclusive: true}, w.start())
	assert.Equal(t, logline.Bound{At: logline.MomentAt(at(5 * time.Second)), Inclusive: true}, w.end())

	open := resolvedWindow{}
	assert.Equal(t, logline.Bound{}, open.start())
	assert.Equal(t, logline.Bound{}, open.end())
}

// A read going newer leaves the window's start behind it, one going older its end.
func TestTheEdgeBehindAReadIsWhereItStarts(t *testing.T) {
	t.Parallel()
	w := resolvedWindow{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)}
	assert.Equal(t, w.start(), w.edgeBehind(logline.Newer))
	assert.Equal(t, w.end(), w.edgeBehind(logline.Older))
}

// A bound no line can be stamped at is brought to the nearest moment one can, so its
// place in the file does not wrap. One a line can be stamped at, and an open one, stay.
func TestABoundOutsideALinesTimesIsBroughtInside(t *testing.T) {
	t.Parallel()
	early := time.Date(1500, 1, 1, 0, 0, 0, 0, time.UTC)
	late := time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, minBound, *clampBound(&early))
	assert.Equal(t, minBound, *clampBound(&time.Time{}), "the zero time is a bound, not an open one")
	assert.Equal(t, maxBound, *clampBound(&late))
	assert.Equal(t, at(0), *clampBound(timeAt(0)))
	assert.Nil(t, clampBound(nil))
	assert.NotSame(t, &minBound, clampBound(&early), "a caller's write to its bound is not a write to the package's")
	assert.NotSame(t, &maxBound, clampBound(&late))

	c, err := firstCursor(FetchRequest{PageFrom: PageFromFirst, Since: &early, Until: timeAt(0)}, at(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, minBound, *c.window.Since)
	assert.Less(t, c.startOf(webStream).at.TS, c.far().TS, "the page starts before its far bound")

	for _, since := range []time.Time{early, late} {
		until := since.Add(-time.Hour)
		_, err = firstCursor(FetchRequest{PageFrom: PageFromFirst, Since: &since, Until: &until}, at(time.Minute))
		r, ok := refusal.As(err)
		require.True(t, ok, "%v", err)
		assert.Equal(t, refusal.CodeInvalidRange, r.Code, "a range is checked as it was sent")
	}
}
