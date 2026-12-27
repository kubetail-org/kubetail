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
	"fmt"
	"unicode/utf8"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// capMessage is rec with its message cut to at most max bytes at a character
// boundary, saying in TruncatedBytes how many were cut (G8). With forModel, the message
// goes through logline.ForModel before the cut, and TruncatedBytes counts from what
// that left: a cut could leave part of a secret the redaction no longer knows.
func capMessage(rec logline.Record, max int, forModel bool) logline.Record {
	if forModel {
		rec.Message = logline.ForModel(rec.Message)
	}
	msg := rec.Message
	if len(msg) <= max {
		return rec
	}
	end := 0
	for end < len(msg) {
		_, size := utf8.DecodeRuneInString(msg[end:])
		next := end + size
		// A stored line's only control is a kept SGR sequence, ESC [ to its final byte.
		// It is never split: one that does not fit whole is cut off with what follows.
		if msg[end] == 0x1b {
			next = logline.SkipCSI(msg, end+2)
		}
		if next > max {
			break
		}
		end = next
	}
	rec.Message, rec.TruncatedBytes = msg[:end], len(msg)-end
	return rec
}

// capPage is records, from the page's starting edge, each with its message capped
// (capMessage), kept while their messages fit maxPageBytes. A message is capped only
// once the lines before it fit, so a page redacts no line past the one that overflows
// it. The first line is
// always kept, with a page-byte-limit-exceeded notice when it alone is over (G9). A
// line the cap dropped is where the next page starts.
func capPage(records []logline.Record, maxMessageBytes, maxPageBytes int, forModel bool) ([]logline.Record, []Notice) {
	total := 0
	for i, rec := range records {
		records[i] = capMessage(rec, maxMessageBytes, forModel)
		total += len(records[i].Message)
		if total <= maxPageBytes {
			continue
		}
		if i == 0 {
			return records[:1], []Notice{{Code: refusal.CodePageByteLimitExceeded, Message: fmt.Sprintf("the page's first line alone is over its %d bytes", maxPageBytes)}}
		}
		return records[:i], nil
	}
	return records, nil
}
