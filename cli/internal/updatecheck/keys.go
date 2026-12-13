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
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
)

//go:embed update-keys.json
var updateKeysJSON []byte

// Pair is a pair of keys the CLI trusts, as update-keys.json holds it: each
// key's DER SubjectPublicKeyInfo. An empty key is a placeholder, which
// verifies nothing.
type Pair struct {
	MLDSA87   []byte `json:"ml_dsa_87"`
	ECDSAP384 []byte `json:"ecdsa_p384"`
}

// keys returns the pair's keys as DSSE verifies with them, each named by its
// id.
func (p Pair) keys() []dsseKey {
	return []dsseKey{
		{keyID: keyID(p.MLDSA87), verify: verifierMLDSA87(p.MLDSA87)},
		{keyID: keyID(p.ECDSAP384), verify: verifierECDSAP384(p.ECDSAP384)},
	}
}

// Keys are the pairs the CLI is built with, any one of which may sign an
// update. An installed CLI keeps the list it was built with.
type Keys struct {
	Pairs []Pair `json:"pairs"`
}

// TrustedKeys returns the pairs of the embedded update-keys.json. Until the
// keys exist each is a placeholder, which the release refuses
// (scripts/check-update-keys.sh).
func TrustedKeys() Keys {
	keys, err := ParseKeys(updateKeysJSON)
	if err != nil {
		panic(fmt.Sprintf("update-keys.json: %v", err)) // coverage:ignore the embedded file parses, as TestTrustedKeys_IsAListOfPairs checks
	}
	return keys
}

// ParseKeys reads an update-keys.json as TrustedKeys reads the embedded one,
// refusing a field it does not know and a missing or null list, as the
// desktop's serde does.
func ParseKeys(data []byte) (Keys, error) {
	var keys struct {
		Pairs *[]Pair `json:"pairs"`
	}
	if err := json.Unmarshal(data, &keys, json.RejectUnknownMembers(true)); err != nil {
		return Keys{}, err
	}
	if keys.Pairs == nil {
		return Keys{}, fmt.Errorf("pairs: %w", errMissingField)
	}
	return Keys{Pairs: *keys.Pairs}, nil
}

// keyID is a key's id: the SHA-256 of its DER, in lowercase hex. It is what
// an envelope's keyid calls the key; trust comes from the key.
func keyID(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// verifierMLDSA87 returns a check of an ML-DSA-87 signature by the key in
// der, which refuses every signature when der is not an ML-DSA-87 key.
func verifierMLDSA87(der []byte) func(message, sig []byte) bool {
	key, err := x509.ParsePKIXPublicKey(der)
	pub, ok := key.(*mldsa.PublicKey)
	if err != nil || !ok || pub.Parameters() != mldsa.MLDSA87() {
		return func([]byte, []byte) bool { return false }
	}
	return func(message, sig []byte) bool {
		return mldsa.Verify(pub, message, sig, nil) == nil
	}
}

// verifierECDSAP384 returns a check of an ASN.1 ECDSA P-384 signature over
// SHA-384 by the key in der, which refuses every signature when der is not a
// P-384 key.
func verifierECDSAP384(der []byte) func(message, sig []byte) bool {
	key, err := x509.ParsePKIXPublicKey(der)
	pub, ok := key.(*ecdsa.PublicKey)
	if err != nil || !ok || pub.Curve != elliptic.P384() {
		return func([]byte, []byte) bool { return false }
	}
	return func(message, sig []byte) bool {
		digest := sha512.Sum384(message)
		return ecdsa.VerifyASN1(pub, digest[:], sig)
	}
}
