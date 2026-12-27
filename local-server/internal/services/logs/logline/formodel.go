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

package logline

import (
	"strings"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/safe"
)

// MaxLine is the longest message Local-Server hands out, in bytes: maxMessage and
// the ellipsis that ends a cut one.
const MaxLine = MaxMessage + len("…")

// ForModel is a log line as the model may read it: every control stripped, its
// colours among them, then redacted, as a Bash result is. The file and the viewer
// keep the line unredacted; this runs at read time, on every line a model reads.
func ForModel(s string) string {
	out := safe.Redact(StripControl(s))
	// A cut line is about MaxMessage long. A shorter one wrote its own ellipsis.
	if len(s) > MaxMessage/2 {
		out = dropCutAuthority(out)
	}
	return out
}

// dropCutAuthority removes the authority of a URL that the line's cut ended inside
// it. The cut may have taken the @ that closes a userinfo, which then reads as a
// host.
func dropCutAuthority(s string) string {
	body, cut := strings.CutSuffix(s, "…")
	i := strings.LastIndex(body, "://")
	if !cut || i < 0 {
		return s
	}
	i += len("://")
	if strings.ContainsAny(body[i:], "/?# \t\"<>\\") {
		return s
	}
	return body[:i] + "…"
}
