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

package chat

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
	"github.com/kubetail-org/kubetail/local-server/internal/services/systemtimezone"
)

// isTimeBlock is whether b is a Time section's own block.
func isTimeBlock(b llm.Block) bool {
	return b.Type == llm.BlockContext && strings.HasPrefix(b.Text, timeHeading)
}

// withoutTimeBlocks is blocks less their time block, for a test about the rest
// of a message: the time in it is the clock's.
func withoutTimeBlocks(blocks []llm.Block) []llm.Block {
	return slices.DeleteFunc(slices.Clone(blocks), isTimeBlock)
}

// withoutTime is msgs with each one's time block left out.
func withoutTime(msgs []llm.Message) []llm.Message {
	out := slices.Clone(msgs)
	for i := range out {
		out[i].Blocks = withoutTimeBlocks(out[i].Blocks)
	}
	return out
}

// timeBlocksOf is each of blocks' time blocks.
func timeBlocksOf(blocks []llm.Block) []llm.Block {
	return slices.DeleteFunc(slices.Clone(blocks), func(b llm.Block) bool { return !isTimeBlock(b) })
}

// The section is now in UTC, the user's zone and its offset now, and the format
// the model writes: ISO 8601 when chosen, else RFC 3339, whatever the precision.
func TestTheTimeSectionIsNowInTheUsersZoneAndFormat(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 20, 9, 38, 1, 442_000_000, time.UTC)
	for _, c := range []struct {
		name string
		ts   settings.TimestampSettings
		want string
	}{
		{"the defaults", settings.TimestampSettings{Timezone: "UTC", Format: settings.TimestampISO8601, Precision: 3},
			`{"format":"iso8601","now":"2026-12-20T09:38:01Z","offset":"+00:00","zone":"UTC"}`},
		{"a zone east of UTC", settings.TimestampSettings{Timezone: "Europe/Istanbul", Format: settings.TimestampISO8601, Precision: 9},
			`{"format":"iso8601","now":"2026-12-20T09:38:01Z","offset":"+03:00","zone":"Europe/Istanbul"}`},
		{"RFC 3339", settings.TimestampSettings{Timezone: "America/New_York", Format: settings.TimestampRFC3339},
			`{"format":"rfc3339","now":"2026-12-20T09:38:01Z","offset":"-05:00","zone":"America/New_York"}`},
		{"Unix seconds", settings.TimestampSettings{Timezone: "UTC", Format: settings.TimestampUnix},
			`{"format":"rfc3339","now":"2026-12-20T09:38:01Z","offset":"+00:00","zone":"UTC"}`},
		{"Unix milliseconds", settings.TimestampSettings{Timezone: "UTC", Format: settings.TimestampUnixMillis},
			`{"format":"rfc3339","now":"2026-12-20T09:38:01Z","offset":"+00:00","zone":"UTC"}`},
		{"the system locale", settings.TimestampSettings{Timezone: "UTC", Format: settings.TimestampLocale},
			`{"format":"rfc3339","now":"2026-12-20T09:38:01Z","offset":"+00:00","zone":"UTC"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, timeHeading+c.want+"\n```", timeSection(now, c.ts))
		})
	}
}

// fixedSystemTimezone is a machine whose zone is zone.
type fixedSystemTimezone struct{ zone systemtimezone.Zone }

func (f fixedSystemTimezone) Zone() systemtimezone.Zone { return f.zone }

func (fixedSystemTimezone) ListenForChanges() (<-chan systemtimezone.Zone, func()) {
	return make(chan systemtimezone.Zone), func() {}
}

// System is the machine's zone as the settings read it, by its own name, and
// with no name when nothing on the machine names it.
func TestTheTimeSectionResolvesTheSystemZone(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 20, 9, 38, 1, 0, time.UTC)
	for _, c := range []struct {
		name string
		zone systemtimezone.Zone
		want string
	}{
		{"a named zone", systemtimezone.Zone{Name: "Asia/Tokyo", Location: time.FixedZone("JST", 9*60*60)},
			`{"format":"iso8601","now":"2026-12-20T09:38:01Z","offset":"+09:00","zone":"Asia/Tokyo"}`},
		{"an unnamed zone", systemtimezone.Zone{Location: time.FixedZone("", -5*60*60)},
			`{"format":"iso8601","now":"2026-12-20T09:38:01Z","offset":"-05:00"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			store, err := settings.Open(appdbtest.Open(t), settings.WithSystemTimezone(fixedSystemTimezone{c.zone}))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			ts, err := store.SetTimezone(t.Context(), settings.SystemTimezone)
			require.NoError(t, err)
			assert.Equal(t, timeHeading+c.want+"\n```", timeSection(now, ts))
		})
	}
}

// A read of the settings that fails still tells the model the time: in UTC.
func TestAnUnreadableSettingLeavesTheTimeInUTC(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.now = func() time.Time { return time.Date(2026, 12, 20, 9, 38, 1, 0, time.UTC) }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Equal(t, llm.ContextBlock(timeHeading+`{"format":"rfc3339","now":"2026-12-20T09:38:01Z","offset":"+00:00","zone":"UTC"}`+"\n```"), s.timeBlock(ctx))
}

// Every question carries the time in a block of its own, after the context
// block and ahead of the text, so the context block is still sent only when it
// changed.
func TestEveryQuestionCarriesTheTimeInABlockOfItsOwn(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	s.now = func() time.Time { return time.Date(2026, 12, 20, 9, 38, 1, 0, time.UTC) }
	first := sendAndSettle(t, s, nil, "1", "1", "one")
	s.now = func() time.Time { return time.Date(2026, 12, 20, 9, 39, 0, 0, time.UTC) }
	sendAndSettle(t, s, &first.ChatID, "1", "2", "two")

	q := questions(t, s, first.ChatID)
	require.Len(t, q, 2)
	blocks := blocksOf(t, q[0])
	require.Len(t, blocks, 3)
	assert.Equal(t, s.withWorkspace("## Cluster\n\n```json\n{}\n```", first.ChatID), blocks[0].Text)
	assert.Equal(t, llm.ContextBlock(timeHeading+`{"format":"iso8601","now":"2026-12-20T09:38:01Z","offset":"+00:00","zone":"UTC"}`+"\n```"), blocks[1])
	assert.Equal(t, llm.TextBlock("one"), blocks[2])
	assert.Equal(t, []llm.Block{
		llm.ContextBlock(timeHeading + `{"format":"iso8601","now":"2026-12-20T09:39:00Z","offset":"+00:00","zone":"UTC"}` + "\n```"),
		llm.TextBlock("two"),
	}, blocksOf(t, q[1]), "the time alone: nothing else changed")
	assert.Equal(t, blocks[0].Text, newestContextOf(t, s, first.ChatID), "a time block is never the newest context")
}

// A change of zone or format in Settings reaches the next send, with no restart.
func TestASettingsChangeReachesTheNextSend(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.now = func() time.Time { return time.Date(2026, 12, 20, 9, 38, 1, 0, time.UTC) }
	first := sendAndSettle(t, s, nil, "1", "1", "one")
	_, err := s.settings.SetTimezone(t.Context(), "Asia/Kolkata")
	require.NoError(t, err)
	_, err = s.settings.SetTimestampFormat(t.Context(), settings.TimestampRFC3339)
	require.NoError(t, err)
	sendAndSettle(t, s, &first.ChatID, "1", "2", "two")

	q := questions(t, s, first.ChatID)
	require.Len(t, q, 2)
	assert.Equal(t, []llm.Block{
		llm.ContextBlock(timeHeading + `{"format":"rfc3339","now":"2026-12-20T09:38:01Z","offset":"+05:30","zone":"Asia/Kolkata"}` + "\n```"),
	}, timeBlocksOf(blocksOf(t, q[1])))
}

// The block fits its share of the turn's context in every zone, the longest
// name's included.
func TestTheTimeSectionFitsItsShare(t *testing.T) {
	t.Parallel()

	section := timeSection(time.Now(), settings.TimestampSettings{Timezone: "America/Argentina/ComodRivadavia", Format: settings.TimestampRFC3339})
	assert.Contains(t, section, "America/Argentina/ComodRivadavia")
	assert.LessOrEqual(t, len(section), timeShare)
}
