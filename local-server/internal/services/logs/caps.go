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

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// capMessage is rec with its message cut to max bytes at a character boundary, never
// inside a color sequence, saying in TruncatedBytes how many were cut. With forModel,
// the message goes through logline.ForModel before the cut, so a cut never leaves part
// of a secret.
func capMessage(rec logline.Record, max int, forModel bool) logline.Record {
	if !forModel && len(rec.Message) <= max {
		return rec
	}
	panic("not implemented: step 5") // coverage:ignore step 5 builds the cut of a message
}

// capPage is records, from the page's starting edge, kept while their messages fit
// maxBytes. The first line is always kept, with a page-byte-limit-exceeded notice when
// it alone is over. A line the cap dropped is where the next page starts.
func capPage(records []logline.Record, maxBytes int) ([]logline.Record, []Notice) {
	total := 0
	for _, rec := range records {
		total += len(rec.Message)
	}
	if total <= maxBytes {
		return records, nil
	}
	panic("not implemented: step 5") // coverage:ignore step 5 builds the cut of a page
}
