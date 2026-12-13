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
	"errors"
	"fmt"

	"github.com/Masterminds/semver/v3"
)

const (
	// PayloadType is the envelope's payload type. The signatures cover it, so
	// bytes signed for another purpose, the desktop's manifest among them,
	// cannot pass for the CLI's.
	PayloadType = "application/vnd.kubetail.cli-update.v1+json"

	// Endpoint is where the envelope is served.
	Endpoint = "https://updates.kubetail.com/cli/stable/latest.json"

	// Channel is the one channel the CLI follows.
	Channel = "stable"

	// MaxEnvelope is the most of an envelope the CLI reads.
	MaxEnvelope = 64 << 10
)

// Why Verify refused an envelope.
var (
	ErrTooLarge    = errors.New("the envelope is over 64 KiB")
	ErrEnvelope    = errors.New("the envelope is malformed")
	ErrSignature   = errors.New("the envelope is not signed by both keys of a trusted pair")
	ErrPayloadType = errors.New("the envelope's payload is of another type")
	ErrManifest    = errors.New("the signed manifest is malformed")
	ErrChannel     = errors.New("the manifest is for another channel")
	ErrNotFinal    = errors.New("the manifest offers a version that is not a final")
)

// signedManifest is the payload, read as the desktop's serde reads its own:
// each field required and not null, a repeated field refused, an unknown one
// ignored.
type signedManifest struct {
	Channel *string
	Version *string
}

func (m *signedManifest) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return decodeObject(dec, map[string]any{"channel": &m.Channel, "version": &m.Version})
}

// Manifest is a verified manifest: the channel's latest final.
type Manifest struct {
	Version *semver.Version
}

// Verify verifies an envelope and returns its manifest. Both keys of one of
// pairs must have signed the envelope, which must then name this payload
// type, and its manifest the stable channel and a final version.
func Verify(data []byte, pairs []Pair) (Manifest, error) {
	if len(data) > MaxEnvelope {
		return Manifest{}, ErrTooLarge
	}
	var payloadType string
	var payload []byte
	err := ErrSignature
	for _, pair := range pairs {
		if payloadType, payload, err = verifyDSSE(data, pair.keys()); err == nil {
			break
		}
	}
	if err != nil {
		return Manifest{}, err
	}
	if payloadType != PayloadType {
		return Manifest{}, fmt.Errorf("%w: %q", ErrPayloadType, payloadType)
	}
	return parseManifest(payload)
}

// parseManifest reads a verified payload, refusing a manifest the CLI would
// not offer.
func parseManifest(payload []byte) (Manifest, error) {
	var m signedManifest
	if err := unmarshal(payload, &m); err != nil {
		return Manifest{}, fmt.Errorf("%w: %w", ErrManifest, err)
	}
	if m.Channel == nil || m.Version == nil {
		return Manifest{}, fmt.Errorf("%w: %w", ErrManifest, errMissingField)
	}
	version, err := semver.StrictNewVersion(*m.Version)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: version %q: %w", ErrManifest, *m.Version, err)
	}
	if *m.Channel != Channel {
		return Manifest{}, fmt.Errorf("%w: %q", ErrChannel, *m.Channel)
	}
	if version.Prerelease() != "" || version.Metadata() != "" {
		return Manifest{}, fmt.Errorf("%w: %s", ErrNotFinal, version)
	}
	return Manifest{Version: version}, nil
}
