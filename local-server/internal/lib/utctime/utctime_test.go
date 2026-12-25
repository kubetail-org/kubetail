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

package utctime

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMarshalTimeNonUTCLocation(t *testing.T) {
	tokyo := time.FixedZone("Asia/Tokyo", 9*60*60)
	local := time.Date(2026, 12, 20, 18, 38, 1, 442000000, tokyo)

	var buf bytes.Buffer
	MarshalTime(local).MarshalGQL(&buf)

	var got string
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal marshaled time %q: %v", buf.String(), err)
	}
	if !strings.HasSuffix(got, "Z") {
		t.Fatalf("expected UTC Z suffix, got %q", got)
	}
	if want := "2026-12-20T09:38:01.442Z"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	parsed, err := time.Parse(time.RFC3339Nano, got)
	if err != nil {
		t.Fatalf("parse %q: %v", got, err)
	}
	if !parsed.Equal(local) {
		t.Fatalf("instant mismatch: parsed=%v local=%v", parsed, local)
	}
}

func TestMarshalTimeZero(t *testing.T) {
	var buf bytes.Buffer
	MarshalTime(time.Time{}).MarshalGQL(&buf)
	if got := buf.String(); got != "null" {
		t.Fatalf("got %q, want %q", got, "null")
	}
}
