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

package bell

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

// Position orders the moments a source made a change visible: a number its own
// counter gave, never a time, so a change made after a mark always sorts past
// it. 0 is before the source's first change.
type Position int64

// MarshalGQL writes the position as the BellPosition scalar's quoted decimal
// string, which no client rounds.
func (p Position) MarshalGQL(w io.Writer) {
	io.WriteString(w, strconv.Quote(strconv.FormatInt(int64(p), 10)))
}

// UnmarshalGQL reads the BellPosition scalar from its decimal string, or from a
// number as a variable (json.Number) or an inline literal (int64, int) carries
// it, as ObjectID does.
func (p *Position) UnmarshalGQL(v any) error {
	var s string
	switch t := v.(type) {
	case string:
		s = t
	case json.Number:
		s = t.String()
	case int64:
		*p = Position(t)
		return nil
	case int:
		*p = Position(t)
		return nil
	default:
		return fmt.Errorf("BellPosition must be a decimal string, got %T", v)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid bell position %q: %w", s, err)
	}
	*p = Position(n)
	return nil
}
