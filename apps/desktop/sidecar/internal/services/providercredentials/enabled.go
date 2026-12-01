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

package providercredentials

import (
	"context"
	"net/http"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
)

// Settings keeps each provider's switch: *settings.Store.
type Settings interface {
	// OffProviders is the ids of the providers turned off. Each of startOff
	// is off until it is turned on.
	OffProviders(ctx context.Context, startOff ...string) ([]string, error)
	SetProviderEnabled(ctx context.Context, id string, enabled bool) error
}

// SetEnabled turns the provider id on or off. Off, it keeps its credentials,
// its catalog empties, and nothing signs its requests: a binding made before
// ends for good. The switch is written before it takes effect, so a write
// the settings refuse changes nothing.
func (s *Service) SetEnabled(ctx context.Context, id string, enabled bool) error {
	p, ok := s.byID[id]
	if !ok {
		return ErrUnknownProvider
	}
	// writes keeps memory in the order the settings were written.
	s.writes.Lock()
	defer s.writes.Unlock()
	if err := s.settings.SetProviderEnabled(ctx, id, enabled); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !enabled && !p.disabled {
		p.disabledGen++
	}
	p.disabled = !enabled
	s.publishLocked(p)
	return nil
}

// enabledBinding is a binding made while its provider was enabled. It signs
// until the provider is disabled, then never again.
type enabledBinding struct {
	s     *Service
	p     *provider
	gen   uint64 // the provider's disabledGen at the bind
	bound llm.Signer
}

func (b enabledBinding) Sign(req *http.Request) error {
	return b.s.signWhileEnabled(b.p, b.gen, req, b.bound.Sign)
}

// signWhileEnabled signs req with sign while p's disabledGen is gen and p is
// enabled. sign can wait out a restore or refresh a token, so a disable that
// lands meanwhile refuses what it signed: a refused signature sends nothing.
func (s *Service) signWhileEnabled(p *provider, gen uint64, req *http.Request, sign func(*http.Request) error) error {
	if s.disabledSince(p, gen) {
		return llm.ErrSignedOut
	}
	if err := sign(req); err != nil {
		return err
	}
	if s.disabledSince(p, gen) {
		return llm.ErrSignedOut
	}
	return nil
}

// disabledSince says p is disabled, or was since its disabledGen was gen.
func (s *Service) disabledSince(p *provider, gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return p.disabled || p.disabledGen != gen
}

func (b enabledBinding) Refused(req *http.Request) { b.bound.Refused(req) }
