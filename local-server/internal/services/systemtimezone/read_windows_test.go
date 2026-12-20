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
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"
)

// testKey makes a key under HKEY_CURRENT_USER that holds keyName as its
// TimeZoneKeyName, deleted when the test ends, and returns its path.
func testKey(t *testing.T, keyName string) string {
	t.Helper()
	path := fmt.Sprintf(`Software\kubetail-%s-%d`, t.Name(), time.Now().UnixNano())
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, registry.DeleteKey(registry.CURRENT_USER, path)) })
	defer k.Close()
	require.NoError(t, k.SetStringValue("TimeZoneKeyName", keyName))
	return path
}

// A Windows zone CLDR maps is named by its IANA name.
func TestReadZoneKeyMapsTheWindowsZone(t *testing.T) {
	z := readZoneKey(registry.CURRENT_USER, testKey(t, "W. Europe Standard Time"))
	assert.Equal(t, "Europe/Berlin", z.Name)
	assert.Equal(t, "Europe/Berlin", z.Location.String())
}

// A Windows zone CLDR lacks has no name, and still has a source that moves
// with it.
func TestReadZoneKeyOfAnUnmappedZone(t *testing.T) {
	z := readZoneKey(registry.CURRENT_USER, testKey(t, "Nowhere Standard Time"))
	assert.Empty(t, z.Name)
	assert.Equal(t, time.Local, z.Location)
	assert.Equal(t, "Nowhere Standard Time", z.source)
}

// A key or value that is not there names no zone.
func TestReadZoneKeyThatIsNotThere(t *testing.T) {
	z := readZoneKey(registry.CURRENT_USER, `Software\kubetail-systemtimezone-missing`)
	assert.Empty(t, z.Name)
	assert.Equal(t, time.Local, z.Location)

	path := testKey(t, "UTC")
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	require.NoError(t, err)
	require.NoError(t, k.DeleteValue("TimeZoneKeyName"))
	require.NoError(t, k.Close())
	assert.Empty(t, readZoneKey(registry.CURRENT_USER, path).Name)
}

// The machine's zone is read, whichever it is.
func TestReadMachineZoneReadsAZone(t *testing.T) {
	t.Parallel()
	assert.NotNil(t, readMachineZone().Location)
}

// With daylight saving turned off, the zone is its standard offset all year,
// has no name, and moves when the setting does.
func TestReadZoneKeyWithDaylightSavingOff(t *testing.T) {
	path := testKey(t, "Pacific Standard Time")
	on := readZoneKey(registry.CURRENT_USER, path)
	assert.Equal(t, "America/Los_Angeles", on.Name)

	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	require.NoError(t, err)
	defer k.Close()
	require.NoError(t, k.SetDWordValue("DynamicDaylightTimeDisabled", 1))
	require.NoError(t, k.SetDWordValue("Bias", 480))
	noBias := readZoneKey(registry.CURRENT_USER, path)
	assert.Empty(t, noBias.Name)
	assert.Equal(t, time.Local, noBias.Location, "without StandardBias")

	require.NoError(t, k.SetDWordValue("StandardBias", 0))
	off := readZoneKey(registry.CURRENT_USER, path)
	assert.NotEqual(t, noBias.source, off.source, "StandardBias read at last, at zero")
	assert.Empty(t, off.Name)
	_, offset := time.Date(2026, 7, 1, 0, 0, 0, 0, off.Location).Zone()
	assert.Equal(t, -8*60*60, offset, "July, with no daylight saving")
	assert.NotEqual(t, on.source, off.source)

	// A bias is signed: east of UTC is a negative one.
	require.NoError(t, k.SetDWordValue("Bias", uint32(0xFFFFFDE4))) // -540
	_, offset = time.Date(2026, 7, 1, 0, 0, 0, 0, readZoneKey(registry.CURRENT_USER, path).Location).Zone()
	assert.Equal(t, 9*60*60, offset)
}

// Every IANA name in the table loads.
func TestEveryIANANameInTheTableLoads(t *testing.T) {
	t.Parallel()
	for keyName, name := range ianaNames {
		_, err := time.LoadLocation(name)
		assert.NoError(t, err, keyName)
	}
}
