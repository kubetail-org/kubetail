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
	"time"

	"golang.org/x/sys/windows/registry"
)

// timeZoneKey holds the machine's zone, under HKEY_LOCAL_MACHINE.
const timeZoneKey = `SYSTEM\CurrentControlSet\Control\TimeZoneInformation`

// readMachineZone reads the machine's zone from the registry.
func readMachineZone() Zone {
	return readZoneKey(registry.LOCAL_MACHINE, timeZoneKey)
}

// readZoneKey reads the Windows zone's key name from the TimeZoneKeyName value
// of root\path, and maps it to an IANA name with CLDR's table. A zone the
// table lacks has no name, and is time.Local, which Go reads once at start.
// With daylight saving turned off, the zone is its standard offset alone.
func readZoneKey(root registry.Key, path string) Zone {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return Zone{Location: time.Local}
	}
	defer k.Close()
	keyName, _, err := k.GetStringValue("TimeZoneKeyName")
	if err != nil {
		return Zone{Location: time.Local}
	}
	if disabled, _, err := k.GetIntegerValue("DynamicDaylightTimeDisabled"); err == nil && disabled != 0 {
		return readFixedZone(k, keyName)
	}
	if name, ok := ianaNames[keyName]; ok {
		if loc, err := time.LoadLocation(name); err == nil {
			return Zone{Name: name, Location: loc, source: keyName}
		}
	}
	return Zone{Location: time.Local, source: keyName}
}

// readFixedZone reads the zone of a machine with daylight saving turned off:
// the zone's standard offset all year, which its IANA name does not have, so
// the zone has none.
func readFixedZone(k registry.Key, keyName string) Zone {
	bias, _, biasErr := k.GetIntegerValue("Bias")
	standardBias, _, standardErr := k.GetIntegerValue("StandardBias")
	if biasErr != nil || standardErr != nil {
		// A source no read biases give, so reading them later notifies.
		return Zone{Location: time.Local, source: keyName + ", daylight saving off, biases unread"}
	}
	source := fmt.Sprintf("%s, daylight saving off, %d, %d", keyName, bias, standardBias)
	// A bias is minutes west of UTC, a signed number stored as a DWORD.
	minutesWest := int(int32(uint32(bias)) + int32(uint32(standardBias)))
	return Zone{Location: time.FixedZone(keyName, -minutesWest*60), source: source}
}
