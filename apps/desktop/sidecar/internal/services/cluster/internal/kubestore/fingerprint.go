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

package kubestore

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"hash"
	"io"
	"strings"
)

// fingerprintLabel names the scheme. A build that changes what goes into the hash changes the
// version, so its fingerprints differ from these.
const fingerprintLabel = "kubetail-redaction-fingerprint/v1"

// fingerprintBytes is how much of the hash a fingerprint keeps: 48 bits, so two different
// values share a fingerprint once in 2⁴⁸ pairs.
const fingerprintBytes = 6

// Fingerprinter fingerprints redacted values under one install's key. Equal values get equal
// fingerprints in every cache, and a fingerprint cannot be turned back into its value without
// the key. It is safe to share; each body is fingerprinted by a bodyFingerprinter of its own.
type Fingerprinter struct {
	// derivedKey is the HMAC of fingerprintLabel under the install's key, derived once so the
	// key itself is not held here.
	derivedKey []byte
}

// NewFingerprinter derives the key it fingerprints under from key.
func NewFingerprinter(key []byte) *Fingerprinter {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(fingerprintLabel))
	return &Fingerprinter{derivedKey: mac.Sum(nil)}
}

// forBody is the fingerprinter of one body, nil for a nil Fingerprinter.
func (f *Fingerprinter) forBody() *bodyFingerprinter {
	if f == nil {
		return nil
	}
	return &bodyFingerprinter{key: f.derivedKey}
}

// bodyFingerprinter fingerprints the values of one body. Workers project in parallel, so its
// HMAC is never shared; it is built on the first value and Reset between values.
type bodyFingerprinter struct {
	key []byte
	mac hash.Hash
	// buf is what a Secret value is decoded through, so a value costs no buffer of its own.
	buf []byte
}

// decodeBufSize is enough for a typical Secret value in one read, and small beside a large one.
const decodeBufSize = 512

// fingerprintValue is v's fingerprint: a string's UTF-8 bytes, anything else as json.Marshal
// writes it, which sorts an object's keys.
func (b *bodyFingerprinter) fingerprintValue(v any) string {
	mac := b.begin()
	if s, ok := v.(string); ok {
		io.WriteString(mac, s)
	} else {
		data, _ := json.Marshal(v) // coverage:ignore a decoded JSON body always marshals
		mac.Write(data)
	}
	return b.finish()
}

// fingerprintSecretValue is the fingerprint of a core Secret's data value: the bytes its base64
// decodes to, streamed so a large value is not copied. A value that is not valid base64 is
// fingerprinted as its whole text; the decoder hands over the bytes before the bad part first,
// so the hash is reset before the text goes in.
func (b *bodyFingerprinter) fingerprintSecretValue(s string) string {
	mac := b.begin()
	if b.buf == nil {
		b.buf = make([]byte, decodeBufSize)
	}
	if _, err := io.CopyBuffer(mac, base64.NewDecoder(base64.StdEncoding, strings.NewReader(s)), b.buf); err != nil {
		mac.Reset()
		io.WriteString(mac, s)
	}
	return b.finish()
}

// begin is the HMAC reset for the next value, built on first use.
func (b *bodyFingerprinter) begin() hash.Hash {
	if b.mac == nil {
		b.mac = hmac.New(sha256.New, b.key)
	} else {
		b.mac.Reset()
	}
	return b.mac
}

// finish formats the hash written since begin. Nothing else writes the format, and nothing
// reads a string's spelling to decide that it is a fingerprint.
func (b *bodyFingerprinter) finish() string {
	return "[redacted-" + hex.EncodeToString(b.mac.Sum(nil)[:fingerprintBytes]) + "]"
}
