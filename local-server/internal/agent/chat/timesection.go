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
	"log/slog"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
)

// timeHeading opens the Time section, which rides in a context block of its
// own: it changes on every message, and the rest of the context rarely does.
const timeHeading = "## Time\n\n```json\n"

// timeShare is the time block's share of a turn's context: the longest zone's.
const timeShare = 256

// timeBlock is the Time section as of now, under the timestamp settings as they
// stand, so a change in Settings reaches the next run. A failed read is UTC, in
// RFC 3339.
func (s *service) timeBlock(ctx context.Context) llm.Block {
	ts, err := s.settings.GetTimestampSettings(ctx)
	if err != nil {
		slog.Warn("timestamp settings unavailable", "err", err)
		ts = settings.TimestampSettings{}
	}
	return llm.ContextBlock(timeSection(s.now(), ts))
}

// timeSection is now, in UTC as every time Kubetail gives the model is, and how
// the user reads a time: their zone, its offset now and the format to write a
// time in. A Unix number is unreadable in prose and a locale's form is
// ambiguous, so either is RFC 3339; precision is the log columns' alone. A
// machine zone with no name leaves zone out, and its offset now is all the
// model knows of it.
func timeSection(now time.Time, ts settings.TimestampSettings) string {
	loc, zone := ts.Location()
	format := settings.TimestampRFC3339
	if ts.Format == settings.TimestampISO8601 {
		format = settings.TimestampISO8601
	}
	fields := map[string]any{
		"now":    now.UTC().Format(time.RFC3339),
		"offset": now.In(loc).Format("-07:00"),
		"format": string(format),
	}
	if zone != "" {
		fields["zone"] = zone
	}
	return withSection("", "Time", fields)
}
