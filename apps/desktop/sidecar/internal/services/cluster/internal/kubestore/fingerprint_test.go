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
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

// testKey is the key every fixed vector below was computed under, outside Go.
func testKey() []byte { return countingKey(0) }

// otherKey is a second key, for what changes when the key does.
func otherKey() []byte { return countingKey(1) }

// countingKey is 32 bytes counting up from first.
func countingKey(first byte) []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = first + byte(i)
	}
	return key
}

// The vectors pin the scheme: a change to the label, the hash, the length or what is
// hashed fails here, so a fingerprint stored today stays comparable with one written later.
func TestAFingerprintIsTheKeyedHashOfTheValueAlone(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey()).forBody()
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"a string is its UTF-8 bytes", "hunter2", "[redacted-70dc2fc656fc]"},
		{"a number is its JSON", int64(5), "[redacted-f9bbf9a7aef7]"},
		{"a boolean is its JSON", true, "[redacted-eb2aa20ef056]"},
		{"an object is its JSON, keys sorted", map[string]any{"b": "x", "a": int64(1)}, "[redacted-115e6d156bf9]"},
		{"a list is its JSON", []any{int64(1), "two"}, "[redacted-f76df4c6b597]"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, fp.fingerprintValue(c.value), c.name)
	}
}

func TestAnObjectsFingerprintDoesNotDependOnTheOrderItWasBuiltIn(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey()).forBody()
	ab := map[string]any{}
	ab["a"], ab["b"] = int64(1), "x"
	ba := map[string]any{}
	ba["b"], ba["a"] = "x", int64(1)

	assert.Equal(t, fp.fingerprintValue(ab), fp.fingerprintValue(ba))
}

func TestASecretValueIsFingerprintedAsTheBytesItsBase64DecodesTo(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey()).forBody()

	assert.Equal(t, "[redacted-70dc2fc656fc]", fp.fingerprintSecretValue("aHVudGVyMg=="))
	assert.Equal(t, fp.fingerprintValue("hunter2"), fp.fingerprintSecretValue("aHVudGVyMg=="))
}

// The decoder hands over "hunter" before it finds the bad bytes: none of it may reach the
// fingerprint, which is the fingerprint of the whole text.
func TestASecretValueThatIsNotBase64IsFingerprintedAsItsWholeText(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey()).forBody()

	assert.Equal(t, "[redacted-147d20b74997]", fp.fingerprintSecretValue("aHVudGVy!!!"))
	assert.Equal(t, fp.fingerprintValue("aHVudGVy!!!"), fp.fingerprintSecretValue("aHVudGVy!!!"))
}

func TestDifferentValuesGetDifferentFingerprints(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey()).forBody()

	assert.NotEqual(t, fp.fingerprintValue("hunter2"), fp.fingerprintValue("hunter3"))
}

func TestTheSameValueUnderTwoKeysGetsTwoFingerprints(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "[redacted-dbd743e6a9e3]", NewFingerprinter(otherKey()).forBody().fingerprintValue("hunter2"))
	assert.NotEqual(t,
		NewFingerprinter(testKey()).forBody().fingerprintValue("hunter2"),
		NewFingerprinter(otherKey()).forBody().fingerprintValue("hunter2"))
}

// The fingerprinter is built per body, and builds its HMAC only for a body that has a value to
// fingerprint.
func TestABodyFingerprinterBuildsItsHashOnlyWhenItFingerprints(t *testing.T) {
	t.Parallel()

	fp := NewFingerprinter(testKey()).forBody()
	assert.Nil(t, fp.mac)

	fp.fingerprintValue("hunter2")
	assert.NotNil(t, fp.mac)
}

// A nil fingerprinter is the one sanitize gets with no key: its body fingerprinter is nil too.
func TestANilFingerprinterFingerprintsNothing(t *testing.T) {
	t.Parallel()

	var fp *Fingerprinter
	assert.Nil(t, fp.forBody())
}

// NewFingerprinter keeps only the derived key, so the key it was handed is not held twice.
func TestAFingerprinterHoldsTheDerivedKeyNotTheKey(t *testing.T) {
	t.Parallel()

	key := testKey()
	fp := NewFingerprinter(key)

	assert.False(t, bytes.Equal(key, fp.derivedKey))
	assert.Len(t, fp.derivedKey, 32)
}
