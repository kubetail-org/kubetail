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

package logs

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/safe"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A message within its cap is kept whole.
func TestAMessageWithinItsCapIsWhole(t *testing.T) {
	t.Parallel()
	rec := webLines(12)[0]

	assert.Equal(t, rec, capMessage(rec, 2, false))
}

// A page whose messages fit its byte cap keeps every line, and says nothing.
func TestAPageWithinItsByteCapKeepsEveryLine(t *testing.T) {
	t.Parallel()
	records := webLines(10, 11)

	kept, notices := capPage(records, 100, 4, false)
	assert.Equal(t, records, kept)
	assert.Empty(t, notices)
}

// A message over its cap is cut at a character boundary, never inside a color
// sequence, and says how many bytes were cut (G8).
func TestAMessageOverItsCapIsCutAtACharacter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, message, kept string
		max                 int
	}{
		{"ten bytes under six", "0123456789", "012345", 6},
		{"inside a character", "abcdé", "abcd", 5},
		{"inside a color sequence", "ab\x1b[31mred", "ab", 6},
		{"after a color sequence", "ab\x1b[31mred", "ab\x1b[31mr", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := webLines(0)[0]
			rec.Message = tc.message

			got := capMessage(rec, tc.max, false)
			assert.Equal(t, tc.kept, got.Message)
			assert.Equal(t, len(tc.message)-len(tc.kept), got.TruncatedBytes)
		})
	}
}

// A message the file cut at 16 KiB ends with its ellipsis, and fits the service's own
// cap whole. Under a smaller cap, the record counts the bytes of that cut alone: none
// of the file's (G8).
func TestAMessageTheFileCutCountsNoByteOfThatCut(t *testing.T) {
	t.Parallel()
	rec := webLines(0)[0]
	rec.Message = logline.KeepColor(strings.Repeat("a", 2*logline.MaxMessage))
	require.True(t, strings.HasSuffix(rec.Message, "…"))

	assert.Equal(t, rec, capMessage(rec, MaxMessageBytesCap, false))

	cut := capMessage(rec, 6, false)
	assert.Equal(t, "aaaaaa", cut.Message)
	assert.Equal(t, len(rec.Message)-6, cut.TruncatedBytes)
}

// With ForModel, a secret that straddles the cap is redacted whole before the cut, so
// no part of it is left (G8).
func TestAMessageForTheModelIsRedactedBeforeItsCut(t *testing.T) {
	t.Parallel()
	rec := webLines(0)[0]
	rec.Message = "\x1b[31mAuthorization: Bearer abc.def.ghi\x1b[0m"

	got := capMessage(rec, 20, true)
	redacted := "Authorization: " + safe.Redacted
	assert.True(t, strings.HasPrefix(redacted, got.Message), "%q is a cut of the redacted message", got.Message)
	assert.NotContains(t, got.Message, "abc")
	assert.Equal(t, len(redacted)-len(got.Message), got.TruncatedBytes)

	whole := capMessage(rec, 100, true)
	assert.Equal(t, redacted, whole.Message)
	assert.Zero(t, whole.TruncatedBytes)
}

// A page keeps lines from its starting edge while their messages fit its byte cap,
// and drops the rest (G9).
func TestAPageOverItsByteCapKeepsTheLinesThatFit(t *testing.T) {
	t.Parallel()
	records := webLines(0, 3, 5)
	for i := range records {
		records[i].Message = strings.Repeat("x", 60)
	}

	kept, notices := capPage(records, 100, 100, false)
	assert.Equal(t, records[:1], kept)
	assert.Empty(t, notices)
}

// A first line over the page's byte cap is kept alone, and the page says so (G9).
func TestAFirstLineOverTheByteCapIsKeptAlone(t *testing.T) {
	t.Parallel()
	records := webLines(0, 3)
	records[0].Message = strings.Repeat("x", 120)

	kept, notices := capPage(records, 200, 100, false)
	assert.Equal(t, records[:1], kept)
	assert.Equal(t, []refusal.Code{refusal.CodePageByteLimitExceeded}, codesOf(notices))

	alone, notices := capPage(records[:1], 200, 100, false)
	assert.Equal(t, records[:1], alone)
	assert.Equal(t, []refusal.Code{refusal.CodePageByteLimitExceeded}, codesOf(notices))
}

// A page caps and redacts each message it keeps before it counts its bytes, and stops
// at the line that overflows: no line after it is redacted.
func TestAPageCapsOnlyTheMessagesItKeeps(t *testing.T) {
	t.Parallel()
	records := webLines(0, 3, 5, 7)
	records[0].Message = strings.Repeat("x", 120)
	records[1].Message = "Authorization: Bearer abc.def.ghi"
	records[2].Message = strings.Repeat("z", 30)
	records[3].Message = "Authorization: Bearer jkl.mno.pqr"

	kept, notices := capPage(records, 50, 100, true)
	require.Len(t, kept, 2)
	assert.Equal(t, strings.Repeat("x", 50), kept[0].Message)
	assert.Equal(t, 70, kept[0].TruncatedBytes)
	assert.Equal(t, "Authorization: "+safe.Redacted, kept[1].Message)
	assert.Empty(t, notices)
	assert.Equal(t, "Authorization: Bearer jkl.mno.pqr", records[3].Message)
}

// codesOf is each notice's code.
func codesOf(notices []Notice) []refusal.Code {
	out := make([]refusal.Code, len(notices))
	for i, n := range notices {
		out[i] = n.Code
	}
	return out
}
