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
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixture reads a file of testdata/, which the desktop's
// src/updater/testdata/make-fixtures.sh writes.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return data
}

// fixturePair is a pair of testdata/.
func fixturePair(t *testing.T, name string) Pair {
	t.Helper()
	return Pair{
		MLDSA87:   fixture(t, name+".ml_dsa_87.der"),
		ECDSAP384: fixture(t, name+".ecdsa_p384.der"),
	}
}

func fixturePairs(t *testing.T, names ...string) []Pair {
	t.Helper()
	var pairs []Pair
	for _, name := range names {
		pairs = append(pairs, fixturePair(t, name))
	}
	return pairs
}

// envelopeOf decodes a fixture envelope.
func envelopeOf(t *testing.T, name string) map[string]any {
	t.Helper()
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(fixture(t, name), &envelope))
	return envelope
}

func encode(t *testing.T, envelope map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(envelope)
	require.NoError(t, err)
	return data
}

// signatures returns an envelope's signatures.
func signatures(envelope map[string]any) []any {
	return envelope["signatures"].([]any)
}

// signatureAt returns one of an envelope's signatures.
func signatureAt(envelope map[string]any, i int) map[string]any {
	return signatures(envelope)[i].(map[string]any)
}

// editBase64 changes the bytes of a base64 field.
func editBase64(t *testing.T, fields map[string]any, field string, change func([]byte) []byte) {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(fields[field].(string))
	require.NoError(t, err)
	fields[field] = base64.StdEncoding.EncodeToString(change(decoded))
}

// payloadOf is a fixture envelope's payload.
func payloadOf(t *testing.T, name string) []byte {
	t.Helper()
	payload, err := base64.StdEncoding.DecodeString(envelopeOf(t, name)["payload"].(string))
	require.NoError(t, err)
	return payload
}

func TestVerify_AcceptsAManifestSignedByBothKeysOfAPair(t *testing.T) {
	for _, name := range []string{"first", "second"} {
		manifest, err := Verify(fixture(t, name+"-0.13.0.json"), fixturePairs(t, name))
		require.NoError(t, err, name)
		assert.Equal(t, "0.13.0", manifest.Version.String(), name)
	}
}

// Any pair in the list verifies, whatever its place in it.
func TestVerify_AcceptsAnEnvelopeAnyListedPairSigned(t *testing.T) {
	trusted := fixturePairs(t, "first", "second")
	for _, name := range []string{"first-0.13.0.json", "second-0.13.0.json"} {
		_, err := Verify(fixture(t, name), trusted)
		assert.NoError(t, err, name)
	}
	_, err := Verify(fixture(t, "third-0.13.0.json"), trusted)
	assert.ErrorIs(t, err, ErrSignature)
	_, err = Verify(fixture(t, "first-0.13.0.json"), nil)
	assert.ErrorIs(t, err, ErrSignature)

	three := fixturePairs(t, "third", "second", "first")
	for _, name := range []string{"first-0.13.0.json", "second-0.13.0.json", "third-0.13.0.json"} {
		_, err := Verify(fixture(t, name), three)
		assert.NoError(t, err, name)
	}
}

// DSSE skips a signature no trusted key made, so one envelope may carry more
// signers than the pair: the live envelope carries each signing pair's.
func TestVerify_SkipsASignatureByAnotherPair(t *testing.T) {
	both := envelopeOf(t, "first-0.13.0.json")
	both["signatures"] = append(signatures(both), signatures(envelopeOf(t, "second-0.13.0.json"))...)
	for _, name := range []string{"first", "second"} {
		_, err := Verify(encode(t, both), fixturePairs(t, name))
		assert.NoError(t, err, name)
	}
}

func TestVerify_RefusesAManifestNotSignedByBothKeysOfAPair(t *testing.T) {
	first := fixturePairs(t, "first")

	_, err := Verify(fixture(t, "second-0.13.0.json"), first)
	assert.ErrorIs(t, err, ErrSignature)

	for i := range 2 {
		absent := envelopeOf(t, "first-0.13.0.json")
		absent["signatures"] = append(signatures(absent)[:i:i], signatures(absent)[i+1:]...)
		_, err := Verify(encode(t, absent), first)
		assert.ErrorIs(t, err, ErrSignature, "signature %d absent", i)

		cut := envelopeOf(t, "first-0.13.0.json")
		editBase64(t, signatureAt(cut, i), "sig", func(sig []byte) []byte { return sig[:len(sig)-1] })
		_, err = Verify(encode(t, cut), first)
		assert.ErrorIs(t, err, ErrSignature, "signature %d cut by a byte", i)

		empty := envelopeOf(t, "first-0.13.0.json")
		signatureAt(empty, i)["sig"] = ""
		_, err = Verify(encode(t, empty), first)
		assert.ErrorIs(t, err, ErrSignature, "signature %d empty", i)
	}

	changed := envelopeOf(t, "first-0.13.0.json")
	editBase64(t, changed, "payload", func(signed []byte) []byte {
		return bytes.Replace(signed, []byte("0.13.0"), []byte("9.13.0"), 1)
	})
	_, err = Verify(encode(t, changed), first)
	assert.ErrorIs(t, err, ErrSignature)
}

func TestVerify_RefusesSignaturesFromTwoPairs(t *testing.T) {
	for _, signers := range [][2]string{{"first", "second"}, {"second", "first"}} {
		other := envelopeOf(t, signers[1]+"-0.13.0.json")
		for i := range 2 {
			// The other pair's signature, under its own keyid and under the
			// keyid it replaces.
			mixed := envelopeOf(t, signers[0]+"-0.13.0.json")
			signatures(mixed)[i] = signatureAt(other, i)
			renamed := envelopeOf(t, signers[0]+"-0.13.0.json")
			signatureAt(renamed, i)["sig"] = signatureAt(other, i)["sig"]
			for _, envelope := range []map[string]any{mixed, renamed} {
				// Trusting both pairs pools no keys between them.
				for _, names := range [][]string{{"first"}, {"second"}, {"first", "second"}} {
					_, err := Verify(encode(t, envelope), fixturePairs(t, names...))
					assert.ErrorIs(t, err, ErrSignature, names)
				}
			}
		}
	}

	// A pair made of one key from each verifies neither envelope.
	firstPair, secondPair := fixturePair(t, "first"), fixturePair(t, "second")
	for _, pair := range []Pair{
		{MLDSA87: firstPair.MLDSA87, ECDSAP384: secondPair.ECDSAP384},
		{MLDSA87: secondPair.MLDSA87, ECDSAP384: firstPair.ECDSAP384},
	} {
		for _, name := range []string{"first-0.13.0.json", "second-0.13.0.json"} {
			_, err := Verify(fixture(t, name), []Pair{pair})
			assert.ErrorIs(t, err, ErrSignature, name)
		}
	}
}

func TestVerify_RefusesAnotherPayloadType(t *testing.T) {
	first := fixturePairs(t, "first")
	for name, payloadType := range map[string]string{
		"first-desktop.json":             "application/vnd.kubetail.desktop-update.v1+json",
		"first-v2.json":                  "application/vnd.kubetail.cli-update.v2+json",
		"first-type-with-parameter.json": PayloadType + "; charset=utf-8",
	} {
		_, err := Verify(fixture(t, name), first)
		assert.ErrorIs(t, err, ErrPayloadType, name)
		assert.ErrorContains(t, err, payloadType, name)
	}
}

// The signatures cover the payload type: a type changed after signing fails
// on the signature, even when it is the CLI's own.
func TestVerify_RefusesAPayloadTypeChangedAfterSigning(t *testing.T) {
	first := fixturePairs(t, "first")
	changed := envelopeOf(t, "first-0.13.0.json")
	changed["payloadType"] = "application/vnd.kubetail.desktop-update.v1+json"
	_, err := Verify(encode(t, changed), first)
	assert.ErrorIs(t, err, ErrSignature)

	desktop := envelopeOf(t, "first-desktop.json")
	desktop["payloadType"] = PayloadType
	_, err = Verify(encode(t, desktop), first)
	assert.ErrorIs(t, err, ErrSignature)
}

func TestVerify_RefusesAManifestForAnotherChannelOrAPrerelease(t *testing.T) {
	first := fixturePairs(t, "first")
	for name, want := range map[string]error{
		"first-beta.json":       ErrChannel,
		"first-prerelease.json": ErrNotFinal,
		"first-build.json":      ErrNotFinal,
		"first-v-prefix.json":   ErrManifest,
		// The desktop's serde reads these bytes not at all.
		"first-repeated-version.json":        ErrManifest,
		"first-version-in-another-case.json": ErrManifest,
	} {
		_, err := Verify(fixture(t, name), first)
		assert.ErrorIs(t, err, want, name)
	}
}

// parseManifest reads a payload as the desktop's serde reads its manifest.
func TestParseManifest_ReadsThePayloadAsTheDesktopDoes(t *testing.T) {
	manifest, err := parseManifest([]byte(`{"later":1,"version":"0.13.0","later":2,"channel":"stable"}`))
	require.NoError(t, err)
	assert.Equal(t, "0.13.0", manifest.Version.String())

	for _, bad := range []string{
		`{"version":"0.13.0","channel":"stable","channel":"stable"}`,
		`{"version":null,"channel":"stable"}`,
		`{"version":"0.13.0"}`,
		`{"version":"0.13.0","channel":"stable"} {}`,
		`["0.13.0","stable"]`,
	} {
		_, err := parseManifest([]byte(bad))
		assert.ErrorIs(t, err, ErrManifest, bad)
	}
}

func TestVerify_RefusesAnEnvelopeOverTheSizeLimitBeforeParsingIt(t *testing.T) {
	first := fixturePairs(t, "first")
	padded := append(fixture(t, "first-0.13.0.json"), bytes.Repeat([]byte(" "), MaxEnvelope)...)

	_, err := Verify(padded[:MaxEnvelope], first)
	assert.NoError(t, err)

	_, err = Verify(padded[:MaxEnvelope+1], first)
	assert.ErrorIs(t, err, ErrTooLarge)

	// Not JSON, it is refused for its size alone.
	_, err = Verify(bytes.Repeat([]byte("x"), MaxEnvelope+1), first)
	assert.ErrorIs(t, err, ErrTooLarge)
}

func TestVerify_ReadsNothingBeforeTheSignaturesVerify(t *testing.T) {
	// Signed, the bytes fail as a manifest.
	_, err := Verify(fixture(t, "first-not-json.json"), fixturePairs(t, "first"))
	assert.ErrorIs(t, err, ErrManifest)

	// Signed by a pair the CLI does not trust, they fail on the signature.
	_, err = Verify(fixture(t, "first-not-json.json"), fixturePairs(t, "third"))
	assert.ErrorIs(t, err, ErrSignature)

	// The ML-DSA-87 signature verifies and the ECDSA one does not.
	half := Pair{MLDSA87: fixturePair(t, "first").MLDSA87, ECDSAP384: fixturePair(t, "second").ECDSAP384}
	_, err = Verify(fixture(t, "first-not-json.json"), []Pair{half})
	assert.ErrorIs(t, err, ErrSignature)

	// Every check of the payload fails; the signature is still the refusal.
	for _, name := range []string{"first-beta.json", "first-prerelease.json", "first-desktop.json", "first-v2.json"} {
		_, err = Verify(fixture(t, name), fixturePairs(t, "second"))
		assert.ErrorIs(t, err, ErrSignature, name)
	}
}

func TestVerify_RefusesAMalformedEnvelope(t *testing.T) {
	first := fixturePairs(t, "first")
	for _, bad := range []string{"not json", "[]", "{}", `{"payload": 1}`} {
		_, err := Verify([]byte(bad), first)
		assert.ErrorIs(t, err, ErrEnvelope, bad)
	}
}

// DSSE defines an object. make-fixtures.sh writes the same refusals for the
// desktop's verifier, whose serde would otherwise read a struct from an array.
func TestVerify_RefusesAnEnvelopeOrSignatureWrittenAsAnArray(t *testing.T) {
	first := fixturePairs(t, "first")
	for _, name := range []string{"first-array.json", "first-signature-array.json"} {
		_, err := Verify(fixture(t, name), first)
		assert.ErrorIs(t, err, ErrEnvelope, name)
	}
}

// schema compiles the CLI manifest's schema, with the fields every product's
// manifest shares, from the desktop updater's schemas/.
func schema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "apps", "desktop", "src-tauri", "src", "updater", "schemas")
	compiler := jsonschema.NewCompiler()
	for url, file := range map[string]string{
		"urn:kubetail:update-manifest": "update-manifest.schema.json",
		"urn:kubetail:cli-update:v1":   "cli-update.v1.schema.json",
	} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		require.NoError(t, err)
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		require.NoError(t, err)
		require.NoError(t, compiler.AddResource(url, doc))
	}
	compiled, err := compiler.Compile("urn:kubetail:cli-update:v1")
	require.NoError(t, err)
	return compiled
}

// fixtureEnvelope is an envelope's payload and type, read as Verify reads
// them, whatever its signatures.
type fixtureEnvelope struct {
	PayloadType string
	Payload     string
}

func (e *fixtureEnvelope) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return decodeObject(dec, map[string]any{"payloadType": &e.PayloadType, "payload": &e.Payload})
}

// Each fixture of the CLI's payload type matches the schema, but for those
// that carry what the signer refuses to write.
func TestFixtures_MatchTheSchemaButWhatTheSignerRefuses(t *testing.T) {
	manifest := schema(t)
	refused := []string{
		"first-beta.json",
		"first-build.json",
		"first-not-json.json",
		"first-prerelease.json",
		"first-repeated-version.json",
		"first-v-prefix.json",
		"first-version-in-another-case.json",
	}
	// Envelopes the verifier cannot read, which name no payload type.
	entries, err := os.ReadDir("testdata")
	require.NoError(t, err)
	var checked []string
	for _, entry := range entries {
		name := entry.Name()
		// first-array.json is an array, which names no payload type.
		if !strings.HasSuffix(name, ".json") || name == "first-array.json" {
			continue
		}
		var envelope fixtureEnvelope
		require.NoError(t, unmarshal(fixture(t, name), &envelope), name)
		if envelope.PayloadType != PayloadType {
			continue
		}
		signed, err := base64.StdEncoding.DecodeString(envelope.Payload)
		require.NoError(t, err, name)
		// Unmarshalled with encoding/json/v2, which refuses a repeated name,
		// as the signer's jq never writes one.
		var payload any
		matches := json.Unmarshal(signed, &payload) == nil && manifest.Validate(payload) == nil
		assert.Equal(t, !slices.Contains(refused, name), matches, name)
		checked = append(checked, name)
	}
	assert.Greater(t, len(checked), len(refused), "checked only %v", checked)
}
