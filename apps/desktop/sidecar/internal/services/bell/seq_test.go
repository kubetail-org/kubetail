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

package bell

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
)

// Each take returns the next position, which LastSeqSQL then reads; a raise
// lifts the last to its value, never lowers it, and a NULL changes nothing.
func TestTheCounterTakesAndRaisesItsPositions(t *testing.T) {
	db := appdbtest.Open(t)
	last := func() Position {
		t.Helper()
		var p Position
		require.NoError(t, db.Write.QueryRow(`SELECT `+LastSeqSQL).Scan(&p))
		return p
	}
	take := func() Position {
		t.Helper()
		var p Position
		require.NoError(t, db.Write.QueryRow(TakeSeqSQL).Scan(&p))
		return p
	}
	raise := func(highest string) {
		t.Helper()
		_, err := db.Write.Exec(RaiseSeqSQL(highest))
		require.NoError(t, err)
	}

	raise(`(SELECT NULL)`)
	assert.Equal(t, Position(0), last(), "a NULL raise on a fresh app.db adds no row")
	assert.Equal(t, Position(1), take())
	assert.Equal(t, Position(2), take())
	assert.Equal(t, Position(2), last())

	raise(`(SELECT 5)`)
	assert.Equal(t, Position(5), last())
	raise(`(SELECT 3)`)
	raise(`(SELECT NULL)`)
	assert.Equal(t, Position(5), last(), "a raise never lowers it")
	assert.Equal(t, Position(6), take())
}
