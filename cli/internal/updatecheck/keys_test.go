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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// marshalPublicKey is a key's DER SubjectPublicKeyInfo.
func marshalPublicKey(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	require.NoError(t, err)
	return der
}

func TestTrustedKeys_IsAListOfPairs(t *testing.T) {
	keys := TrustedKeys()
	require.NotEmpty(t, keys.Pairs)
	for i, pair := range keys.Pairs {
		assert.Equal(t, len(pair.MLDSA87) == 0, len(pair.ECDSAP384) == 0, "pair %d is both keys or a placeholder", i)
	}
}

func TestParseKeys_RefusesAnythingButAListOfPairs(t *testing.T) {
	keys, err := ParseKeys([]byte(`{"pairs": []}`))
	require.NoError(t, err)
	assert.Empty(t, keys.Pairs)

	for _, bad := range []string{
		`{}`,
		`{"pairs": null}`,
		`{"pairs": [], "current": {"ml_dsa_87": "", "ecdsa_p384": ""}}`,
		`{"pairs": [], "pairs": []}`,
		`{"pairs": [{"ml_dsa_87": "!", "ecdsa_p384": ""}]}`,
	} {
		_, err := ParseKeys([]byte(bad))
		assert.Error(t, err, bad)
	}
}

func TestKeyID_IsTheSHA256OfTheDER(t *testing.T) {
	// make-fixtures.sh wrote each keyid with `openssl dgst -sha256`.
	pair := fixturePair(t, "first")
	envelope := envelopeOf(t, "first-0.13.0.json")
	assert.Equal(t, keyID(pair.MLDSA87), signatureAt(envelope, 0)["keyid"])
	assert.Equal(t, keyID(pair.ECDSAP384), signatureAt(envelope, 1)["keyid"])
	assert.Equal(t, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", keyID(nil))
}

// resigned returns a fixture envelope whose signature at i is replaced by one
// sign makes over the same bytes, under the keyid of der.
func resigned(t *testing.T, name string, i int, der []byte, sign func(message []byte) ([]byte, error)) []byte {
	t.Helper()
	envelope := envelopeOf(t, name)
	sig, err := sign(pae(envelope["payloadType"].(string), payloadOf(t, name)))
	require.NoError(t, err)
	signatures(envelope)[i] = map[string]any{"keyid": keyID(der), "sig": base64.StdEncoding.EncodeToString(sig)}
	return encode(t, envelope)
}

func TestPair_RefusesAKeyThatIsNotOfItsAlgorithm(t *testing.T) {
	first := fixturePair(t, "first")
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	p256DER := marshalPublicKey(t, &p256.PublicKey)
	mlDSA44, err := mldsa.GenerateKey(mldsa.MLDSA44())
	require.NoError(t, err)
	mlDSA44DER := marshalPublicKey(t, mlDSA44.PublicKey())

	signedByP256 := resigned(t, "first-0.13.0.json", 1, p256DER, func(message []byte) ([]byte, error) {
		digest := sha512.Sum384(message)
		return ecdsa.SignASN1(rand.Reader, p256, digest[:])
	})
	signedByMLDSA44 := resigned(t, "first-0.13.0.json", 0, mlDSA44DER, func(message []byte) ([]byte, error) {
		return mlDSA44.Sign(rand.Reader, message, crypto.Hash(0))
	})
	envelope := fixture(t, "first-0.13.0.json")
	notDER := []byte("not der")
	// The ECDSA signature names the malformed key, so its slot's check runs.
	namingNotDER := envelopeOf(t, "first-0.13.0.json")
	signatureAt(namingNotDER, 1)["keyid"] = keyID(notDER)

	tests := []struct {
		name     string
		envelope []byte
		pair     Pair
	}{
		{"keys swapped", envelope, Pair{MLDSA87: first.ECDSAP384, ECDSAP384: first.MLDSA87}},
		{"not DER in the ecdsa_p384 slot", encode(t, namingNotDER), Pair{MLDSA87: first.MLDSA87, ECDSAP384: notDER}},
		{"ML-DSA-87 in the ecdsa_p384 slot", envelope, Pair{MLDSA87: first.MLDSA87, ECDSAP384: first.MLDSA87}},
		// The key below signed the envelope under its own keyid, so only the
		// check of its slot's algorithm refuses it.
		{"ML-DSA-44 in the ml_dsa_87 slot", signedByMLDSA44, Pair{MLDSA87: mlDSA44DER, ECDSAP384: first.ECDSAP384}},
		{"P-256 in the ecdsa_p384 slot", signedByP256, Pair{MLDSA87: first.MLDSA87, ECDSAP384: p256DER}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Verify(tt.envelope, []Pair{tt.pair})
			assert.ErrorIs(t, err, ErrSignature)
		})
	}
}

func TestPair_APlaceholderVerifiesNothing(t *testing.T) {
	keys, err := ParseKeys([]byte(`{"pairs": [{"ml_dsa_87": "", "ecdsa_p384": ""}]}`))
	require.NoError(t, err)
	_, err = Verify(fixture(t, "first-0.13.0.json"), keys.Pairs)
	assert.ErrorIs(t, err, ErrSignature)
}
