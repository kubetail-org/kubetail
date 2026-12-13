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
	"slices"
	"sync"
)

// Settings keeps each provider's switch in memory.
type Settings struct {
	mu sync.Mutex
	// set is each switch written, by provider id.
	set map[string]bool
	err error
}

// NewSettings is every provider at its default but those in off, which are
// off.
func NewSettings(off ...string) *Settings {
	s := &Settings{set: map[string]bool{}}
	for _, id := range off {
		s.set[id] = false
	}
	return s
}

func (s *Settings) OffProviders(_ context.Context, startOff ...string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	var off []string
	for id, enabled := range s.set {
		if !enabled {
			off = append(off, id)
		}
	}
	for _, id := range startOff {
		if _, set := s.set[id]; !set {
			off = append(off, id)
		}
	}
	slices.Sort(off)
	return off, nil
}

func (s *Settings) SetProviderEnabled(_ context.Context, id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.set[id] = enabled
	return nil
}

// Fail makes every later call answer err.
func (s *Settings) Fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}
