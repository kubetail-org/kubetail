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

// DSSE v1, the Dead Simple Signing Envelope
// (https://github.com/secure-systems-lab/dsse/blob/master/protocol.md): its
// JSON envelope and its multi-signature verification, with every trusted key
// required. It reads an envelope as the desktop's updater/dsse.rs does, so
// one set of bytes passes both or neither, but for malformed text in a field
// neither reads, such as an unpaired surrogate or nesting deeper than
// encoding/json/v2's limit: the CLI refuses it, and serde_json skips it.
// scripts/lib/dsse.sh is the signer's side.

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
)

// dsseKey is a key the verifier trusts.
type dsseKey struct {
	// keyID is what a signature's keyid calls the key.
	keyID  string
	verify func(message, sig []byte) bool
}

// dsseEnvelope is what an endpoint serves. A nil field was missing or null,
// which the desktop's serde refuses; an unknown field is ignored, as DSSE
// requires.
type dsseEnvelope struct {
	PayloadType *string
	Payload     *string
	Signatures  *[]dsseSignature
}

func (e *dsseEnvelope) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return decodeObject(dec, map[string]any{
		"payloadType": &e.PayloadType,
		"payload":     &e.Payload,
		"signatures":  &e.Signatures,
	})
}

// dsseSignature is one of an envelope's signatures. KeyID is read raw: the
// desktop's serde takes a missing keyid as empty but refuses a null one,
// which encoding/json/v2 would read as empty.
type dsseSignature struct {
	KeyID jsontext.Value
	Sig   *string
}

func (s *dsseSignature) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return decodeObject(dec, map[string]any{"keyid": &s.KeyID, "sig": &s.Sig})
}

// keyID returns the signature's keyid, empty when it names none.
func (s dsseSignature) keyID() (string, error) {
	if s.KeyID == nil {
		return "", nil
	}
	if s.KeyID.Kind() == 'n' {
		return "", errMissingField
	}
	var keyID string
	err := json.Unmarshal(s.KeyID, &keyID)
	return keyID, err
}

var errMissingField = errors.New("a field is missing or null")

// verifyDSSE returns the envelope's payload and type once each of keys has
// verified a signature over them. As DSSE says, an envelope with a payload or
// a signature that is not base64 is malformed (ErrEnvelope), and a signature
// no key verifies is skipped. keyid is an unauthenticated hint: a signature
// is tried against the key it names, or against every key when it names
// none. The caller checks the payload type before it parses the payload.
func verifyDSSE(data []byte, keys []dsseKey) (payloadType string, payload []byte, err error) {
	var env dsseEnvelope
	if err := unmarshal(data, &env); err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrEnvelope, err)
	}
	if env.PayloadType == nil || env.Payload == nil || env.Signatures == nil {
		return "", nil, fmt.Errorf("%w: %w", ErrEnvelope, errMissingField)
	}
	if payload, err = decodeBase64(*env.Payload); err != nil {
		return "", nil, fmt.Errorf("%w: payload: %w", ErrEnvelope, err)
	}
	type signature struct {
		keyID string
		sig   []byte
	}
	var signatures []signature
	for _, s := range *env.Signatures {
		keyID, err := s.keyID()
		if err != nil {
			return "", nil, fmt.Errorf("%w: keyid: %w", ErrEnvelope, err)
		}
		if s.Sig == nil {
			return "", nil, fmt.Errorf("%w: %w", ErrEnvelope, errMissingField)
		}
		sig, err := decodeBase64(*s.Sig)
		if err != nil {
			return "", nil, fmt.Errorf("%w: sig: %w", ErrEnvelope, err)
		}
		signatures = append(signatures, signature{keyID, sig})
	}

	signed := pae(*env.PayloadType, payload)
	accepted := func(key dsseKey) bool {
		for _, s := range signatures {
			if (s.keyID == "" || s.keyID == key.keyID) && key.verify(signed, s.sig) {
				return true
			}
		}
		return false
	}
	if len(keys) == 0 {
		return "", nil, ErrSignature
	}
	for _, key := range keys {
		if !accepted(key) {
			return "", nil, ErrSignature
		}
	}
	return *env.PayloadType, payload, nil
}

// pae is DSSE's pre-authentication encoding: the bytes each signature is
// over. Each length is in bytes.
func pae(payloadType string, payload []byte) []byte {
	signed := fmt.Appendf(nil, "DSSEv1 %d %s %d ", len(payloadType), payloadType, len(payload))
	return append(signed, payload...)
}

// decodeBase64 decodes padded base64 in either alphabet, as DSSE requires of
// a verifier. It refuses what the desktop's base64 crate refuses and
// encoding/base64 skips or allows: a line break, and nonzero trailing bits.
func decodeBase64(text string) ([]byte, error) {
	if strings.ContainsAny(text, "\r\n") {
		return nil, errors.New("base64 with a line break")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(text)
	if err != nil {
		decoded, err = base64.URLEncoding.Strict().DecodeString(text)
	}
	return decoded, err
}
