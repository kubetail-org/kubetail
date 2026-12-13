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

package updatecheck

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
)

// unmarshal reads data as the desktop's serde_json reads a struct: each type
// that reads itself with decodeObject refuses its own fields named twice and
// skips any other field, however often it comes. encoding/json/v2's own
// check would also refuse an unknown field named twice.
func unmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v, jsontext.AllowDuplicateNames(true))
}

// decodeObject reads a JSON object field by field. A field named in fields is
// decoded into its target, and fails when named twice; any other is skipped.
// Names match exactly.
func decodeObject(dec *jsontext.Decoder, fields map[string]any) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '{' {
		return errors.New("not a JSON object")
	}
	seen := make(map[string]bool)
	for dec.PeekKind() != '}' {
		tok, err := dec.ReadToken()
		if err != nil {
			return err
		}
		name := tok.String()
		target, known := fields[name]
		if !known {
			if err := dec.SkipValue(); err != nil {
				return err
			}
			continue
		}
		if seen[name] {
			return fmt.Errorf("the field %q is named twice", name)
		}
		seen[name] = true
		if err := json.UnmarshalDecode(dec, target); err != nil {
			return err
		}
	}
	_, err = dec.ReadToken()
	return err
}
