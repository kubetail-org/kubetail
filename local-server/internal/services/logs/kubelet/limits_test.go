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

package kubelet

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A stream's budget is the smaller of c.Stream and c.Query divided among the query's
// streams. What it has spent and sent decides how far each read goes: where a wide
// window is stopped, the lines the tailLines window of a read that needs 501 asks for,
// and whether the stream is used up, cut at a window's end, or cut inside a forward read.
func TestAStreamReadsWithinItsBudget(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	wide := DefaultQuota
	wide.Stream = 32 * mib
	oneByte := DefaultQuota
	oneByte.Query = 1
	for name, tc := range map[string]struct {
		limits *Limits
		spent  int64
		gets   int

		window, tail, second          int64
		usedUp, reached, forwardSpent bool
	}{
		"one stream":                     {limits: QueryLimits(DefaultQuota, 1), window: 16 * mib, tail: 501, second: mib},
		"four streams":                   {limits: QueryLimits(DefaultQuota, 4), window: 16 * mib, tail: 501, second: mib},
		"a hundred streams":              {limits: QueryLimits(DefaultQuota, 100), window: 64 * mib / 100, tail: 40, second: mib},
		"a budget over four windows":     {limits: QueryLimits(wide, 1), window: 16 * mib, tail: 501, second: mib},
		"part of its bytes spent":        {limits: QueryLimits(DefaultQuota, 1), spent: 10 * mib, gets: 1, window: 6 * mib, tail: 384, second: mib},
		"the least window left":          {limits: QueryLimits(DefaultQuota, 1), spent: 16*mib - 64<<10, gets: 1, window: 64 << 10, tail: minBatch, second: mib},
		"under the least window left":    {limits: QueryLimits(DefaultQuota, 1), spent: 16*mib - 64<<10 + 1, gets: 1, window: 64<<10 - 1, tail: minBatch, second: mib, reached: true},
		"its bytes spent":                {limits: QueryLimits(DefaultQuota, 1), spent: 16 * mib, gets: 1, window: 0, tail: minBatch, second: mib, usedUp: true, reached: true, forwardSpent: true},
		"its GETs sent":                  {limits: QueryLimits(DefaultQuota, 1), gets: 16, window: 16 * mib, tail: 501, second: mib, usedUp: true, reached: true},
		"no byte a stream, no GET sent":  {limits: QueryLimits(oneByte, 2), window: 0, tail: minBatch, second: mib, reached: true, forwardSpent: true},
		"no byte a stream, one GET sent": {limits: QueryLimits(oneByte, 2), gets: 1, window: 0, tail: minBatch, second: mib, usedUp: true, reached: true, forwardSpent: true},
		"a follow's, one of a hundred":   {limits: FollowLimits(DefaultQuota, 100), window: 64 * mib / 100, tail: 40},
		"a follow's, of none":            {limits: FollowLimits(DefaultQuota, 0), window: 16 * mib, tail: 501},
		"no limits":                      {spent: 1 << 40, gets: 100, window: 16 * mib, tail: 501},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := tc.limits
			l.charge(tc.spent)
			for range tc.gets {
				l.get()
			}

			assert.Equal(t, tc.window, l.windowCap(), "window")
			assert.Equal(t, tc.tail, l.tailLines(501), "tailLines")
			assert.Equal(t, tc.second, l.second(), "second")
			assert.Equal(t, tc.usedUp, l.UsedUp(), "used up")
			assert.Equal(t, tc.reached, l.reached(), "reached")
			assert.Equal(t, tc.forwardSpent, l.forwardSpent(), "forward spent")
		})
	}
}
