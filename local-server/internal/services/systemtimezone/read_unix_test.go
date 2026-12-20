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

//go:build !windows

package systemtimezone

import (
	"cmp"
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tzif is zone data for a zone hours east of UTC, with no transitions.
func tzif(hours int) []byte {
	b := append([]byte("TZif"), make([]byte, 16)...)
	// isutcnt, isstdcnt, leapcnt, timecnt, typecnt, charcnt
	for _, n := range []uint32{0, 0, 0, 0, 1, 4} {
		b = binary.BigEndian.AppendUint32(b, n)
	}
	b = binary.BigEndian.AppendUint32(b, uint32(int32(hours*60*60)))
	b = append(b, 0, 0) // isdst, abbreviation index
	return append(b, "ZZZ\x00"...)
}

// offset is loc's offset from UTC, in hours.
func offset(loc *time.Location) int {
	_, secs := time.Date(2026, 1, 1, 0, 0, 0, 0, loc).Zone()
	return secs / 3600
}

// machine is a root folder holding etc/, where a test lays out a machine's
// zone, and the zone files it links to.
type machine string

func newMachine(t *testing.T) machine {
	t.Helper()
	m := machine(t.TempDir())
	require.NoError(t, os.Mkdir(m.etc(), 0o700))
	return m
}

func (m machine) etc() string { return filepath.Join(string(m), "etc") }

// write writes zone data hours east of UTC at rel, under the root.
func (m machine) write(t *testing.T, rel string, hours int) string {
	t.Helper()
	path := filepath.Join(string(m), rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, tzif(hours), 0o600))
	return path
}

// link points etc/localtime at target, replacing what is there.
func (m machine) link(t *testing.T, target string) {
	t.Helper()
	localtime := filepath.Join(m.etc(), "localtime")
	_ = os.Remove(localtime)
	require.NoError(t, os.Symlink(target, localtime))
}

// The target of the localtime link names the zone, past any posix/ or right/
// variant, and the file it links to is the zone.
func TestReadZoneFromTheLocaltimeLink(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ file, target, want string }{
		{"usr/share/zoneinfo/Asia/Tokyo", "", "Asia/Tokyo"},
		{"var/db/timezone/zoneinfo/Asia/Tokyo", "", "Asia/Tokyo"},
		{"usr/share/zoneinfo/posix/Asia/Tokyo", "../usr/share/zoneinfo/posix/Asia/Tokyo", "Asia/Tokyo"},
		{"usr/share/zoneinfo/right/Asia/Tokyo", "", "Asia/Tokyo"},
		{"usr/share/zoneinfo/posixrules", "", ""},
		{"opt/my-zone", "", ""},
		{"opt/notzoneinfo/Asia/Tokyo", "", ""},
	} {
		m := newMachine(t)
		path := m.write(t, c.file, 9)
		m.link(t, cmp.Or(c.target, path))
		z := readZone(m.etc())
		assert.Equal(t, c.want, z.Name, c.file)
		assert.Equal(t, 9, offset(z.Location), c.file)
	}
}

// A relative target resolves as the OS resolves it: a ".." after a linked
// folder climbs out of the folder it links to, and a trailing "/" names none.
func TestReadZoneResolvesARelativeTargetAsTheOSDoes(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(t, "var/v1/zoneinfo/Asia/Tokyo", 9)
	require.NoError(t, os.MkdirAll(filepath.Join(string(m), "var/v1/sub"), 0o700))
	require.NoError(t, os.Symlink("v1/sub", filepath.Join(string(m), "var/current")))

	m.link(t, "../var/current/../zoneinfo/Asia/Tokyo")
	z := readZone(m.etc())
	assert.Equal(t, "Asia/Tokyo", z.Name)
	assert.Equal(t, 9, offset(z.Location))

	m.link(t, "../var/v1/zoneinfo/Asia/Tokyo/")
	assert.Equal(t, time.UTC, readZone(m.etc()).Location)
}

// The location is the data the link reaches, not the zone its name loads.
func TestReadZoneTrustsTheFileOverItsName(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.link(t, m.write(t, "usr/share/zoneinfo/Europe/Paris", 9))
	z := readZone(m.etc())
	assert.Equal(t, "Europe/Paris", z.Name)
	assert.Equal(t, 9, offset(z.Location))
}

// Where localtime is a copy, the timezone file names the zone when the zone
// database holds the same data under that name; else the zone has no name.
// The copy's data is the zone either way.
func TestReadZoneWhereLocaltimeIsACopy(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		timezone string
		stored   int // hours of the database's Asia/Tokyo, 0 for none
		want     string
	}{
		{"", 9, ""},
		{"Asia/Tokyo\n", 9, "Asia/Tokyo"},
		{"Asia/Tokyo\n", 1, ""}, // stale: the database's Tokyo is another zone
		{"Asia/Tokyo\n", 0, ""},
		{"Nowhere/Land\n", 9, ""},
		{"Local\n", 9, ""},
		{"not a zone\n", 9, ""},
	} {
		m := newMachine(t)
		m.write(t, "etc/localtime", 9)
		if c.stored != 0 {
			m.write(t, "usr/share/zoneinfo/Asia/Tokyo", c.stored)
		}
		if c.timezone != "" {
			require.NoError(t, os.WriteFile(filepath.Join(m.etc(), "timezone"), []byte(c.timezone), 0o600))
		}
		z := readZone(m.etc())
		assert.Equal(t, c.want, z.Name, c.timezone)
		assert.Equal(t, 9, offset(z.Location), c.timezone)
	}
}

// A link outside a zoneinfo folder names no zone, so the timezone file does.
func TestReadZoneFallsBackToTheTimezoneFileForAnUnnamedLink(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(t, "usr/share/zoneinfo/Asia/Tokyo", 9)
	m.link(t, m.write(t, "opt/system-zone", 9))
	require.NoError(t, os.WriteFile(filepath.Join(m.etc(), "timezone"), []byte("Asia/Tokyo\n"), 0o600))
	assert.Equal(t, "Asia/Tokyo", readZone(m.etc()).Name)
}

// A zone file that is a FIFO, a folder or too large is no zone, and reading
// one never blocks.
func TestReadZoneRefusesAFileThatIsNoZone(t *testing.T) {
	t.Parallel()
	fifo := func(t *testing.T, path string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, syscall.Mkfifo(path, 0o600))
	}

	m := newMachine(t)
	fifo(t, filepath.Join(m.etc(), "localtime"))
	assert.Equal(t, time.UTC, readZone(m.etc()).Location, "a FIFO")

	m = newMachine(t)
	require.NoError(t, os.Mkdir(filepath.Join(m.etc(), "localtime"), 0o700))
	assert.Equal(t, time.UTC, readZone(m.etc()).Location, "a folder")

	m = newMachine(t)
	big := append(tzif(9), make([]byte, maxZoneFileSize)...)
	require.NoError(t, os.WriteFile(filepath.Join(m.etc(), "localtime"), big, 0o600))
	assert.Equal(t, time.UTC, readZone(m.etc()).Location, "too large")

	m = newMachine(t)
	m.write(t, "etc/localtime", 9)
	fifo(t, filepath.Join(m.etc(), "timezone"))
	z := readZone(m.etc())
	assert.Empty(t, z.Name, "a FIFO for the timezone file")
	assert.Equal(t, 9, offset(z.Location))

	m = newMachine(t)
	m.write(t, "etc/localtime", 9)
	fifo(t, filepath.Join(string(m), "usr/share/zoneinfo/Asia/Tokyo"))
	require.NoError(t, os.WriteFile(filepath.Join(m.etc(), "timezone"), []byte("Asia/Tokyo\n"), 0o600))
	assert.Empty(t, readZone(m.etc()).Name, "a FIFO in the zone database")
}

// With no localtime, or one that holds no zone, the zone is UTC.
func TestReadZoneWithNoneIsUTC(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	assert.Equal(t, time.UTC, readZone(m.etc()).Location)

	require.NoError(t, os.WriteFile(filepath.Join(m.etc(), "localtime"), []byte("not zone data"), 0o600))
	z := readZone(m.etc())
	assert.Equal(t, "UTC", z.Name)
	assert.Equal(t, time.UTC, z.Location)
}

// A zone's source moves when its name or its data does, and only then.
func TestAZonesSourceMovesWithIt(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	paris := m.write(t, "usr/share/zoneinfo/Europe/Paris", 1)
	m.link(t, paris)
	first := readZone(m.etc()).source
	assert.Equal(t, first, readZone(m.etc()).source)

	m.link(t, m.write(t, "usr/share/zoneinfo/Europe/Berlin", 1))
	assert.NotEqual(t, first, readZone(m.etc()).source, "another name, the same data")

	m.link(t, paris)
	m.write(t, "usr/share/zoneinfo/Europe/Paris", 2)
	assert.NotEqual(t, first, readZone(m.etc()).source, "the same name, new data")
}

// Only a portable IANA name is a zone's name.
func TestIANAName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Europe/Paris":       "Europe/Paris",
		"right/Europe/Paris": "Europe/Paris",
		"posix/Etc/GMT+3":    "Etc/GMT+3",
		"UTC":                "UTC",
		"localtime":          "",
		"posixrules":         "",
		"Factory":            "",
		"Local":              "",
		"Europe//Paris":      "",
		"../Europe/Paris":    "",
		"":                   "",
	} {
		assert.Equal(t, want, ianaName(name), name)
	}
}
