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

package testutil

import (
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSeedsReadsTheFactorFromTheEnvironment(t *testing.T) { // serial: t.Setenv
	t.Setenv(SeedFactorEnv, "10")
	assert.Equal(t, seeds(50, 5, testing.Short(), "10"), Seeds(50, 5))
}

func TestSeedsMultipliesByTheFactor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		isShort bool
		factor  string
		want    int
	}{
		{false, "", 50},
		{false, "1", 50},
		{false, "10", 500},
		{true, "", 5},
		{true, "10", 50},
	} {
		assert.Equal(t, tc.want, seeds(50, 5, tc.isShort, tc.factor), "short %v, factor %q", tc.isShort, tc.factor)
	}
}

func TestSeedsPanicsOnAFactorThatIsNotAPositiveNumber(t *testing.T) {
	t.Parallel()
	for _, factor := range []string{"0", "-1", "x", "1.5", " 2"} {
		assert.PanicsWithValue(t, `KUBETAIL_SEED_FACTOR must be a positive number, not "`+factor+`"`, func() { seeds(50, 5, false, factor) })
	}
}

// A product past an int would wrap, to zero seeds for some factors.
func TestSeedsPanicsOnAFactorThatOverflowsTheCount(t *testing.T) {
	t.Parallel()
	for _, factor := range []string{strconv.Itoa(math.MaxInt), strconv.Itoa(math.MaxInt / 4)} {
		for _, isShort := range []bool{false, true} {
			assert.PanicsWithValue(t, `KUBETAIL_SEED_FACTOR of "`+factor+`" makes more seeds than an int holds`, func() { seeds(40, 8, isShort, factor) })
		}
	}
}
