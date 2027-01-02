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
	"testing"

	"github.com/stretchr/testify/assert"
)

// Each case sets the factor, since a stress run sets one for every test.
func TestSeedsMultipliesByTheFactor(t *testing.T) { // serial: t.Setenv
	want := 50
	if testing.Short() {
		want = 5
	}
	for factor, want := range map[string]int{"": want, "1": want, "10": want * 10} {
		t.Setenv(SeedFactorEnv, factor)
		assert.Equal(t, want, Seeds(50, 5), "factor %q", factor)
	}
}

func TestSeedsPanicsOnAFactorThatIsNotAPositiveNumber(t *testing.T) { // serial: t.Setenv
	for _, factor := range []string{"0", "-1", "x", "1.5", " 2"} {
		t.Setenv(SeedFactorEnv, factor)
		assert.PanicsWithValue(t, `KUBETAIL_SEED_FACTOR must be a positive number, not "`+factor+`"`, func() { Seeds(50, 5) })
	}
}
