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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testType    = "application/vnd.example+json"
	testPayload = `{"hello":"world"}`
)

// testSigner is a signer and the name its key goes by.
type testSigner struct {
	keyID string
	key   *ecdsa.PrivateKey
}

func newTestSigner(t *testing.T, keyID string) testSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	return testSigner{keyID, key}
}

func (s testSigner) dsseKey(t *testing.T) dsseKey {
	return dsseKey{keyID: s.keyID, verify: verifierECDSAP384(marshalPublicKey(t, &s.key.PublicKey))}
}

// signature is the signer's entry in an envelope's signatures, over the
// payload.
func (s testSigner) signature(t *testing.T) map[string]any {
	t.Helper()
	digest := sha512.Sum384(pae(testType, []byte(testPayload)))
	sig, err := ecdsa.SignASN1(rand.Reader, s.key, digest[:])
	require.NoError(t, err)
	return map[string]any{"keyid": s.keyID, "sig": base64.StdEncoding.EncodeToString(sig)}
}

func testEnvelope(signatures ...map[string]any) map[string]any {
	return map[string]any{
		"payloadType": testType,
		"payload":     base64.StdEncoding.EncodeToString([]byte(testPayload)),
		"signatures":  signatures,
	}
}

func checkDSSE(t *testing.T, envelope map[string]any, keys ...dsseKey) error {
	t.Helper()
	payloadType, payload, err := verifyDSSE(encode(t, envelope), keys)
	if err == nil {
		assert.Equal(t, testType, payloadType)
		assert.Equal(t, testPayload, string(payload))
	}
	return err
}

// The specification's own vector.
func TestPAE_EncodesTheSpecificationsExample(t *testing.T) {
	assert.Equal(t, "DSSEv1 29 http://example.com/HelloWorld 11 hello world",
		string(pae("http://example.com/HelloWorld", []byte("hello world"))))
	assert.Equal(t, "DSSEv1 2 é 0 ", string(pae("é", nil)))
}

func TestVerifyDSSE_AcceptsAnEnvelopeEveryKeySignedInEitherOrder(t *testing.T) {
	a, b := newTestSigner(t, "a"), newTestSigner(t, "b")
	assert.NoError(t, checkDSSE(t, testEnvelope(a.signature(t), b.signature(t)), a.dsseKey(t), b.dsseKey(t)))
	assert.NoError(t, checkDSSE(t, testEnvelope(b.signature(t), a.signature(t)), a.dsseKey(t), b.dsseKey(t)))
}

func TestVerifyDSSE_RefusesAnEnvelopeATrustedKeyDidNotSign(t *testing.T) {
	a, b := newTestSigner(t, "a"), newTestSigner(t, "b")
	for name, signatures := range map[string][]map[string]any{
		"none":   nil,
		"a only": {a.signature(t)},
		"b only": {b.signature(t)},
		// One key's signature counts once, however often it comes.
		"a twice": {a.signature(t), a.signature(t)},
	} {
		err := checkDSSE(t, testEnvelope(signatures...), a.dsseKey(t), b.dsseKey(t))
		assert.ErrorIs(t, err, ErrSignature, name)
	}
	assert.ErrorIs(t, checkDSSE(t, testEnvelope(a.signature(t))), ErrSignature, "no key")
}

func TestVerifyDSSE_RefusesAPayloadOrTypeChangedAfterSigning(t *testing.T) {
	a := newTestSigner(t, "a")
	payload := testEnvelope(a.signature(t))
	payload["payload"] = base64.StdEncoding.EncodeToString([]byte(`{"hello":"there"}`))
	payloadType := testEnvelope(a.signature(t))
	payloadType["payloadType"] = "application/vnd.other+json"
	for _, changed := range []map[string]any{payload, payloadType} {
		assert.ErrorIs(t, checkDSSE(t, changed, a.dsseKey(t)), ErrSignature)
	}
}

func TestVerifyDSSE_SkipsASignatureNoTrustedKeyMade(t *testing.T) {
	a, b, other := newTestSigner(t, "a"), newTestSigner(t, "b"), newTestSigner(t, "other")
	junk := other.signature(t)
	junk["keyid"] = "a"
	envelope := testEnvelope(other.signature(t), junk, a.signature(t), b.signature(t))
	assert.NoError(t, checkDSSE(t, envelope, a.dsseKey(t), b.dsseKey(t)))
}

// keyid only narrows the keys a signature is tried against.
func TestVerifyDSSE_TakesKeyIDAsAHint(t *testing.T) {
	a, b := newTestSigner(t, "a"), newTestSigner(t, "b")
	keys := []dsseKey{a.dsseKey(t), b.dsseKey(t)}

	for name, unname := range map[string]func(map[string]any){
		"empty":  func(s map[string]any) { s["keyid"] = "" },
		"absent": func(s map[string]any) { delete(s, "keyid") },
	} {
		signatures := []map[string]any{a.signature(t), b.signature(t)}
		for _, s := range signatures {
			unname(s)
		}
		assert.NoError(t, checkDSSE(t, testEnvelope(signatures...), keys...), name)
	}

	// serde takes a missing keyid as empty, but refuses one that is null or
	// not a string.
	for _, keyID := range []any{nil, 1} {
		signatures := []map[string]any{a.signature(t), b.signature(t)}
		signatures[0]["keyid"] = keyID
		assert.ErrorIs(t, checkDSSE(t, testEnvelope(signatures...), keys...), ErrEnvelope, "keyid %v", keyID)
	}

	// A signature is not tried against a key its keyid does not name.
	misnamed := a.signature(t)
	misnamed["keyid"] = "b"
	assert.ErrorIs(t, checkDSSE(t, testEnvelope(misnamed, b.signature(t)), keys...), ErrSignature)

	// A trusted name on another key's signature verifies nothing.
	forged := newTestSigner(t, "other").signature(t)
	forged["keyid"] = "a"
	assert.ErrorIs(t, checkDSSE(t, testEnvelope(forged, b.signature(t)), keys...), ErrSignature)
}

func TestVerifyDSSE_AcceptsAnEnvelopeInURLSafeBase64(t *testing.T) {
	a := newTestSigner(t, "a")
	// A signature whose base64 differs between the alphabets.
	signature := a.signature(t)
	for !strings.ContainsAny(signature["sig"].(string), "+/") {
		signature = a.signature(t)
	}
	urlSafe := strings.NewReplacer("+", "-", "/", "_")
	signature["sig"] = urlSafe.Replace(signature["sig"].(string))
	envelope := testEnvelope(signature)
	envelope["payload"] = urlSafe.Replace(envelope["payload"].(string))
	assert.NoError(t, checkDSSE(t, envelope, a.dsseKey(t)))
}

func TestVerifyDSSE_RefusesAMalformedEnvelope(t *testing.T) {
	a := newTestSigner(t, "a")
	key := a.dsseKey(t)
	for _, bad := range []string{"not json", "[]", "null", "{}"} {
		_, _, err := verifyDSSE([]byte(bad), []dsseKey{key})
		assert.ErrorIs(t, err, ErrEnvelope, bad)
	}

	notBase64 := testEnvelope(a.signature(t))
	notBase64["payload"] = "not base64!"
	assert.ErrorIs(t, checkDSSE(t, notBase64, key), ErrEnvelope)

	// A signature that does not decode spoils the envelope, even beside one
	// that verifies.
	for _, sig := range []string{"not base64!", "abc"} {
		bad := testEnvelope(a.signature(t), map[string]any{"keyid": "a", "sig": sig})
		assert.ErrorIs(t, checkDSSE(t, bad, key), ErrEnvelope, sig)
	}
	missingSig := testEnvelope(a.signature(t), map[string]any{"keyid": "a"})
	assert.ErrorIs(t, checkDSSE(t, missingSig, key), ErrEnvelope)

	for _, field := range []string{"payload", "payloadType", "signatures"} {
		absent := testEnvelope(a.signature(t))
		delete(absent, field)
		assert.ErrorIs(t, checkDSSE(t, absent, key), ErrEnvelope, field)

		null := testEnvelope(a.signature(t))
		null[field] = nil
		assert.ErrorIs(t, checkDSSE(t, null, key), ErrEnvelope, field)
	}
}

// DSSE has a consumer ignore fields it does not know.
func TestVerifyDSSE_IgnoresAnUnknownField(t *testing.T) {
	a := newTestSigner(t, "a")
	signature := a.signature(t)
	signature["later"] = true
	extended := testEnvelope(signature)
	extended["later"] = true
	assert.NoError(t, checkDSSE(t, extended, a.dsseKey(t)))
}

// The desktop's serde matches names exactly and refuses one of its fields
// named twice, in the envelope or in a signature.
func TestVerifyDSSE_RefusesAFieldNamedTwiceOrInAnotherCase(t *testing.T) {
	a := newTestSigner(t, "a")
	data := string(encode(t, testEnvelope(a.signature(t))))
	for _, bad := range []string{
		strings.Replace(data, "{", `{"payload":"",`, 1),
		strings.Replace(data, `"payload"`, `"Payload"`, 1),
		strings.Replace(data, `"keyid"`, `"keyid":"a","keyid"`, 1),
		strings.Replace(data, `"sig"`, `"sig":"","sig"`, 1),
	} {
		_, _, err := verifyDSSE([]byte(bad), []dsseKey{a.dsseKey(t)})
		assert.ErrorIs(t, err, ErrEnvelope, bad)
	}
}

// serde skips a field it does not know however often it comes.
func TestVerifyDSSE_SkipsAnUnknownFieldNamedTwice(t *testing.T) {
	a := newTestSigner(t, "a")
	data := string(encode(t, testEnvelope(a.signature(t))))
	for _, repeated := range []string{
		strings.Replace(data, "{", `{"later":1,"later":{"x":1,"x":2},`, 1),
		strings.Replace(data, `"keyid"`, `"later":1,"later":2,"keyid"`, 1),
	} {
		_, _, err := verifyDSSE([]byte(repeated), []dsseKey{a.dsseKey(t)})
		assert.NoError(t, err, repeated)
	}
}

func TestDecodeBase64_TakesPaddedBase64InEitherAlphabet(t *testing.T) {
	for text, want := range map[string]string{"QQ==": "A", "+/8=": "\xfb\xff", "-_8=": "\xfb\xff"} {
		got, err := decodeBase64(text)
		require.NoError(t, err, text)
		assert.Equal(t, []byte(want), got, text)
	}

	// What the desktop's base64 crate refuses.
	for _, bad := range []string{"QR==", "QQ", "QQ==\n", "Q\r\nQ==", " QQ==", "QQ==QQ==", "+_8="} {
		_, err := decodeBase64(bad)
		assert.Error(t, err, "%q", bad)
	}
}
