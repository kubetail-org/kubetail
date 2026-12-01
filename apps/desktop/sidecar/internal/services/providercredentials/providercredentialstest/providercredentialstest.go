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

// Package providercredentialstest is a providercredentials.Settings held in
// memory, for tests.
package providercredentialstest

import (
	"context"
	"maps"
	"slices"
	"sync"
)

// Settings keeps each provider's switch in memory.
type Settings struct {
	mu  sync.Mutex
	off map[string]bool
	err error
}

// NewSettings is every provider on but those in off.
func NewSettings(off ...string) *Settings {
	s := &Settings{off: map[string]bool{}}
	for _, id := range off {
		s.off[id] = true
	}
	return s
}

func (s *Settings) OffProviders(context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return slices.Sorted(maps.Keys(s.off)), nil
}

func (s *Settings) SetProviderEnabled(_ context.Context, id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if enabled {
		delete(s.off, id)
	} else {
		s.off[id] = true
	}
	return nil
}

// Fail makes every later call answer err.
func (s *Settings) Fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}
