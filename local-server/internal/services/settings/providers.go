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
	"fmt"
	"slices"
)

// A model provider's switch is the key model_providers.<id>.enabled, on until
// the user turns it off, or off until the user turns it on for one that starts
// off. Off is the strictest: a value Kubetail cannot use lists none of the
// provider's models and signs none of its requests.
// services/providercredentials reads and writes it. stmtSelectProviderSwitches
// spells the prefix out as its bounds.

const providerKeyPrefix = "model_providers."

func providerEntry(id string) Entry[bool] {
	return Entry[bool]{Key: providerKeyPrefix + id + switchKeySuffix, Default: true, Strictest: new(false)}
}

// OffProviders is the ids of the providers turned off for every cluster,
// sorted. Each of startOff is off until a row turns it on.
func (s *Store) OffProviders(ctx context.Context, startOff ...string) ([]string, error) {
	rows, err := s.stmts.Stmts().Query(ctx, stmtSelectProviderSwitches)
	if err != nil {
		return nil, fmt.Errorf("select provider switches: %w", err)
	}
	entry := func(id string) Entry[bool] {
		e := providerEntry(id)
		e.Default = !slices.Contains(startOff, id)
		return e
	}
	return offNames(rows, providerKeyPrefix, entry, startOff)
}

// SetProviderEnabled turns the provider id on or off for every cluster.
func (s *Store) SetProviderEnabled(ctx context.Context, id string, enabled bool) error {
	if err := writeSetting(ctx, s.stmts.Stmts(), providerEntry(id), "", enabled, s.now().UnixMilli()); err != nil {
		return fmt.Errorf("write provider switch: %w", err)
	}
	return nil
}
