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

package systemtimezone

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// setZone writes keyName as the TimeZoneKeyName of the key at path.
func setZone(t *testing.T, path, keyName string) {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	require.NoError(t, err)
	defer k.Close()
	require.NoError(t, k.SetStringValue("TimeZoneKeyName", keyName))
}

// A change of the key's value signals, each time.
func TestTheWatchSignalsAChangeOfTheKey(t *testing.T) {
	path := testKey(t, "W. Europe Standard Time")
	changes, stop, err := watchKey(registry.CURRENT_USER, path)
	require.NoError(t, err)
	defer stop()

	setZone(t, path, "Tokyo Standard Time")
	testutil.Recv(t, changes, "the first change")
	setZone(t, path, "GMT Standard Time")
	testutil.Recv(t, changes, "the second change")
}

// A key that is not there cannot be watched.
func TestTheWatchOfAMissingKeyFails(t *testing.T) {
	t.Parallel()
	_, _, err := watchKey(registry.CURRENT_USER, `Software\kubetail-systemtimezone-missing`)
	assert.Error(t, err)
}
