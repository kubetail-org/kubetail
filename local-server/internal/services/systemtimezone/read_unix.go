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
	"bytes"
	"cmp"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// maxZoneFileSize bounds a zone file; real ones are a few KiB.
const maxZoneFileSize = 1 << 20

var errNotZoneFile = errors.New("not a zone file")

// portableName matches a zone's IANA name: parts of letters, digits, `_`, `-`
// and `+`, the first starting with a letter.
var portableName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)

// notZones are names that are no zone, files of the zone database among them.
var notZones = []string{"Local", "localtime", "posixrules", "Factory"}

// readMachineZone reads the zone from /etc.
func readMachineZone() Zone {
	return readZone("/etc")
}

// readZone reads the machine's zone from etc, not TZ: its location from the
// data in localtime. Its name is the target of the localtime link, else what
// etc's timezone file names, when the system's zone database holds the same
// data under that name. Without a readable localtime, the zone is UTC, as Go's
// time.Local has it.
func readZone(etc string) Zone {
	path, name := filepath.Join(etc, "localtime"), ""
	// The data is read from the target the name comes from, so a link replaced
	// meanwhile cannot pair one zone's name with another's data.
	if target, err := os.Readlink(path); err == nil {
		name = linkName(target)
		if !filepath.IsAbs(target) {
			// Not filepath.Join: cleaning drops a ".." before the links it
			// climbs out of resolve, and a trailing "/".
			target = etc + "/" + target
		}
		path = target
	}
	data, err := readSmallFile(path)
	if err != nil {
		return Zone{Name: "UTC", Location: time.UTC}
	}
	if name == "" {
		name = timezoneName(etc, data)
	}
	loc, err := time.LoadLocationFromTZData(cmp.Or(name, "Local"), data)
	if err != nil {
		return Zone{Name: "UTC", Location: time.UTC}
	}
	return Zone{Name: name, Location: loc, source: name + "\x00" + string(data)}
}

// linkName is the zone a link target names: its path past a zoneinfo folder.
func linkName(target string) string {
	_, name, ok := strings.Cut("/"+filepath.ToSlash(target), "/zoneinfo/")
	if !ok {
		return ""
	}
	return ianaName(name)
}

// timezoneName is the zone etc's timezone file names, when the system's zone
// database holds data under that name: a name it lacks, or a stale one, is
// none.
func timezoneName(etc string, data []byte) string {
	timezone, err := readSmallFile(filepath.Join(etc, "timezone"))
	if err != nil {
		return ""
	}
	name := ianaName(strings.TrimSpace(string(timezone)))
	if name == "" {
		return ""
	}
	stored, err := readSmallFile(filepath.Join(etc, "..", "usr", "share", "zoneinfo", name))
	if err != nil || !bytes.Equal(stored, data) {
		return ""
	}
	return name
}

// ianaName is name as an IANA zone's name, past any posix/ or right/ variant
// of the zone database, or "" when it is none.
func ianaName(name string) string {
	for _, variant := range []string{"posix/", "right/"} {
		name = strings.TrimPrefix(name, variant)
	}
	if !portableName.MatchString(name) || slices.Contains(notZones, name) {
		return ""
	}
	return name
}

// readSmallFile reads a regular file of at most maxZoneFileSize, without
// blocking on a FIFO or a device in its place.
func readSmallFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil { // coverage:ignore a file just opened answers its stat
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxZoneFileSize {
		return nil, errNotZoneFile
	}
	return io.ReadAll(io.LimitReader(f, maxZoneFileSize))
}
