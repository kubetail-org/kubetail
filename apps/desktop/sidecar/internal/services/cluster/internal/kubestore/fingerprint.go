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

// fingerprintLabel names the scheme for text: a string, or a Secret value's decoded bytes. A
// build that changes what goes into the hash changes the version, so its fingerprints differ
// from these.
const fingerprintLabel = "kubetail-redaction-fingerprint/v1"

// jsonFingerprintLabel names the scheme for any other value, hashed as its JSON under a key of its
// own, so true and "true" get different fingerprints.
const jsonFingerprintLabel = "kubetail-redaction-fingerprint-json/v1"

// fingerprintBytes is how much of the hash a fingerprint keeps: 48 bits, so two different
// values share a fingerprint once in 2⁴⁸ pairs.
const fingerprintBytes = 6

// Fingerprinter fingerprints redacted values under one install's key. Equal values get equal
// fingerprints in every cache, and a fingerprint cannot be turned back into its value without
// the key. It is safe to share; each body is fingerprinted by a bodyFingerprinter of its own.
type Fingerprinter struct {
	// textKey and jsonKey are derived once from the install's key, so the key itself is not
	// held here.
	textKey []byte
	jsonKey []byte
}

// NewFingerprinter derives the keys it fingerprints under from key.
func NewFingerprinter(key []byte) *Fingerprinter {
	return &Fingerprinter{textKey: deriveKey(key, fingerprintLabel), jsonKey: deriveKey(key, jsonFingerprintLabel)}
}

func deriveKey(key []byte, label string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(label))
	return mac.Sum(nil)
}

// forBody is the fingerprinter of one body, nil for a nil Fingerprinter.
func (f *Fingerprinter) forBody() *bodyFingerprinter {
	if f == nil {
		return nil
	}
	return &bodyFingerprinter{keys: f}
}

// bodyFingerprinter fingerprints the values of one body. Workers project in parallel, so its
// HMACs are never shared; each is built on its first value and Reset between values.
type bodyFingerprinter struct {
	keys *Fingerprinter
	text hash.Hash
	json hash.Hash
	// buf is what a Secret value is decoded through, so a value costs no buffer of its own.
	buf []byte
}

// decodeBufSize is enough for a typical Secret value in one read, and small beside a large one.
const decodeBufSize = 512

// fingerprintValue is v's fingerprint: a string's UTF-8 bytes, anything else as json.Marshal
// writes it, which sorts an object's keys.
func (b *bodyFingerprinter) fingerprintValue(v any) string {
	if s, ok := v.(string); ok {
		mac := begin(&b.text, b.keys.textKey)
		io.WriteString(mac, s)
		return finish(mac)
	}
	mac := begin(&b.json, b.keys.jsonKey)
	data, _ := json.Marshal(v) // coverage:ignore a decoded JSON body always marshals
	mac.Write(data)
	return finish(mac)
}

// fingerprintSecretValue is the fingerprint of a core Secret's data value: the bytes its base64
// decodes to, streamed so a large value is not copied. A value that is not valid base64 is
// fingerprinted as its whole text; the decoder hands over the bytes before the bad part first,
// so the hash is reset before the text goes in.
func (b *bodyFingerprinter) fingerprintSecretValue(s string) string {
	mac := begin(&b.text, b.keys.textKey)
	if b.buf == nil {
		b.buf = make([]byte, decodeBufSize)
	}
	if _, err := io.CopyBuffer(mac, base64.NewDecoder(base64.StdEncoding, strings.NewReader(s)), b.buf); err != nil || !endsAtPadding(s) {
		mac.Reset()
		io.WriteString(mac, s)
	}
	return finish(mac)
}

// endsAtPadding is whether nothing but padding and line breaks follows s's first '='. The stream
// decoder, unlike DecodeString, accepts data after padding that ends one of its reads.
func endsAtPadding(s string) bool {
	i := strings.IndexByte(s, '=')
	return i < 0 || strings.Trim(s[i:], "=\r\n") == ""
}

// begin is *mac reset for the next value, built under key on first use.
func begin(mac *hash.Hash, key []byte) hash.Hash {
	if *mac == nil {
		*mac = hmac.New(sha256.New, key)
	} else {
		(*mac).Reset()
	}
	return *mac
}

// finish formats the hash written since begin. Nothing else writes the format, and nothing
// reads a string's spelling to decide that it is a fingerprint.
func finish(mac hash.Hash) string {
	return "[redacted-" + hex.EncodeToString(mac.Sum(nil)[:fingerprintBytes]) + "]"
}
