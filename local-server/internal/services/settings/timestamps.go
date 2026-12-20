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

package settings

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
	// The zone check needs a zone database, and Windows has none.
	_ "time/tzdata"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/drain"
)

// TimestampFormat is how an absolute time is written.
type TimestampFormat string

const (
	TimestampISO8601    TimestampFormat = "iso8601"
	TimestampRFC3339    TimestampFormat = "rfc3339"
	TimestampUnix       TimestampFormat = "unix"
	TimestampUnixMillis TimestampFormat = "unix_ms"
	TimestampLocale     TimestampFormat = "locale"
)

// timestampFormats is every format.
var timestampFormats = []TimestampFormat{TimestampISO8601, TimestampRFC3339, TimestampUnix, TimestampUnixMillis, TimestampLocale}

// SystemTimezone names the machine's zone, read each time a time is written.
const SystemTimezone = "system"

// TimestampSettings is how the app writes an absolute time, one value each for
// every cluster.
type TimestampSettings struct {
	// Timezone is an IANA zone name, or SystemTimezone.
	Timezone string
	Format   TimestampFormat
	// Precision is the fraction's digits.
	Precision int64
	// SystemTimezone is the IANA name of the machine's zone, read with the
	// settings: "" when nothing names it.
	SystemTimezone string
	// systemLocation is the machine's zone, read with the settings.
	systemLocation *time.Location
}

var (
	errTimezone           = errors.New("a time zone is UTC, system or an IANA name for a place, such as Europe/Berlin")
	errTimestampFormat    = errors.New("a timestamp format is iso8601, rfc3339, unix, unix_ms or locale")
	errTimestampPrecision = errors.New("a timestamp's precision is 0, 3, 6 or 9 digits")
)

// timezoneName is a place's IANA name: an area, then parts of letters, digits,
// `_`, `-` and `+`. LoadLocation also reads Etc/'s fixed offsets, any file of
// the machine's zone database (localtime, posix/...) and other spellings of a
// path (Europe//Paris), none of which the webview can draw. The webview's
// picker offers by the same rule (isPlaceTimezone).
var timezoneName = regexp.MustCompile(`^(Africa|America|Antarctica|Arctic|Asia|Atlantic|Australia|Europe|Indian|Pacific)(/[A-Za-z0-9_+-]+)+$`)

var timezoneEntry = Entry[string]{
	Key:     "timestamps.timezone",
	Default: "UTC",
	Check: func(tz string) error {
		if tz == SystemTimezone || tz == "UTC" {
			return nil
		}
		if !timezoneName.MatchString(tz) {
			return errTimezone
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return errTimezone
		}
		return nil
	},
}

var timestampFormatEntry = Entry[string]{
	Key:     "timestamps.format",
	Default: string(TimestampISO8601),
	Check: func(f string) error {
		if !slices.Contains(timestampFormats, TimestampFormat(f)) {
			return errTimestampFormat
		}
		return nil
	},
}

var timestampPrecisionEntry = Entry[int64]{
	Key:     "timestamps.precision",
	Default: 3,
	Check: func(digits int64) error {
		if !slices.Contains([]int64{0, 3, 6, 9}, digits) {
			return errTimestampPrecision
		}
		return nil
	},
}

// Location is the zone the settings name, and its IANA name: for
// SystemTimezone, the machine's zone as read with the settings, and "" when
// nothing names it. A zone the database cannot load, which Check refuses, is
// UTC.
func (ts TimestampSettings) Location() (*time.Location, string) {
	if ts.Timezone == SystemTimezone {
		return ts.systemLocation, ts.SystemTimezone
	}
	loc, err := time.LoadLocation(ts.Timezone)
	if err != nil {
		return time.UTC, "UTC"
	}
	return loc, loc.String()
}

// GetTimestampSettings reads the three settings in one read.
func (s *Store) GetTimestampSettings(ctx context.Context) (TimestampSettings, error) {
	ts, err := readTimestampSettings(ctx, s.stmts.Stmts())
	s.addSystemTimezone(&ts)
	return ts, err
}

// SetTimezone writes the zone, an IANA name or SystemTimezone, and answers the
// settings it left: a SettingRefusal for any other value.
func (s *Store) SetTimezone(ctx context.Context, tz string) (TimestampSettings, error) {
	return writeTimestampSetting(ctx, s, timezoneEntry, tz)
}

// SetTimestampFormat writes the format and answers the settings it left: a
// SettingRefusal for a format not in timestampFormats.
func (s *Store) SetTimestampFormat(ctx context.Context, format TimestampFormat) (TimestampSettings, error) {
	return writeTimestampSetting(ctx, s, timestampFormatEntry, string(format))
}

// SetTimestampPrecision writes the fraction's digits and answers the settings
// it left: a SettingRefusal for any but 0, 3, 6 or 9.
func (s *Store) SetTimestampPrecision(ctx context.Context, digits int64) (TimestampSettings, error) {
	return writeTimestampSetting(ctx, s, timestampPrecisionEntry, digits)
}

// writeTimestampSetting writes v as e's value and reads back the settings it
// left, in one transaction, so the answer is the write's.
func writeTimestampSetting[T any](ctx context.Context, s *Store, e Entry[T], v T) (TimestampSettings, error) {
	var ts TimestampSettings
	err := s.write(ctx, appdb.KeyTimestampSettings, func(st stmts) error {
		if err := writeSetting(ctx, st, e, "", v, s.now().UnixMilli()); err != nil {
			return err
		}
		var err error
		ts, err = readTimestampSettings(ctx, st)
		return err
	})
	s.addSystemTimezone(&ts)
	return ts, err
}

// addSystemTimezone reads the machine's zone into ts.
func (s *Store) addSystemTimezone(ts *TimestampSettings) {
	z := s.systemTimezone.Zone()
	ts.SystemTimezone, ts.systemLocation = z.Name, z.Location
}

func readTimestampSettings(ctx context.Context, st stmts) (TimestampSettings, error) {
	rows, err := st.Query(ctx, stmtSelectTimestampSettings, timezoneEntry.Key, timestampFormatEntry.Key, timestampPrecisionEntry.Key)
	if err != nil {
		return TimestampSettings{}, fmt.Errorf("select timestamp settings: %w", err)
	}
	stored, err := scanSettings[string](rows)
	if err != nil { // coverage:ignore scanSettings fails only on a scan or an I/O error, each exempt there
		return TimestampSettings{}, err
	}
	return TimestampSettings{
		Timezone:  timezoneEntry.valueIn(stored),
		Format:    TimestampFormat(timestampFormatEntry.valueIn(stored)),
		Precision: timestampPrecisionEntry.valueIn(stored),
	}, nil
}

// ListenForTimestampSettingsChanges notifies after each write of a timestamp
// setting, and on each change of the machine's zone. Listen before the first
// read.
func (s *Store) ListenForTimestampSettingsChanges() ChangeNotifications {
	return s.db.ListenForChanges(appdb.KeyTimestampSettings)
}

// StartSystemTimezoneWatch notifies appdb.KeyTimestampSettings on each change
// of the machine's zone, until the stop it returns, which waits for it,
// bounded by its own context.
func (s *Store) StartSystemTimezoneWatch(context.Context) (func(context.Context) error, error) {
	changes, cancel := s.systemTimezone.ListenForChanges()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range changes {
			s.db.Notify(appdb.KeyTimestampSettings)
		}
	}()
	return func(ctx context.Context) error {
		cancel()
		return drain.WithContext(ctx, func() { <-done })
	}, nil
}
