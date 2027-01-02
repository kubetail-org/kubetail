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
	"fmt"
	"os"
	"strconv"
	"testing"
)

// SeedFactorEnv names the variable that multiplies every seeded test's seeds, for a
// stress run: unset or empty is 1.
const SeedFactorEnv = "KUBETAIL_SEED_FACTOR"

// Seeds is how many random worlds a seeded test generates: full, or short under
// -short, times SeedFactorEnv. A value that is not a positive number panics, so a
// stress run never passes by running fewer seeds than it asked for.
func Seeds(full, short int) int {
	n := full
	if testing.Short() {
		n = short
	}
	v := os.Getenv(SeedFactorEnv)
	if v == "" {
		return n
	}
	factor, err := strconv.Atoi(v)
	if err != nil || factor < 1 {
		panic(fmt.Sprintf("%s must be a positive number, not %q", SeedFactorEnv, v))
	}
	return n * factor
}
