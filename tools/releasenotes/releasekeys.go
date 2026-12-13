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

package main

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// releaseKeysFile holds the release keys' public halves: each slot's ML-DSA-87
// and ECDSA P-384 keys as base64 of their DER SubjectPublicKeyInfo, and the
// bot's GPG primary key fingerprint (scripts/check-release-keys.sh).
const releaseKeysFile = "release-keys.json"

// fingerprints are those of the keys that signed a release's checksums. The
// release key pair's are the SHA-512 of each key's DER, as 128 lowercase hex
// digits; GPG is the bot's primary key fingerprint, which signed itself or by
// a subkey. Each is "" when the tag has none.
type fingerprints struct {
	MLDSA87   string `json:"ml_dsa_87,omitempty"`
	ECDSAP384 string `json:"ecdsa_p384,omitempty"`
	GPG       string `json:"gpg,omitempty"`
}

// releaseKeys reads release-keys.json at the tag, not from the working tree,
// so notes rendered after a rotation name the keys that signed the release. A
// tag with no release-keys.json, or with placeholders, has none.
func (t tool) releaseKeys(ctx context.Context, tag string) (fingerprints, error) {
	listed, err := t.git(ctx, "ls-tree", "--full-tree", "--name-only", tag, "--", releaseKeysFile)
	if err != nil || listed == "" {
		return fingerprints{}, err
	}
	out, err := t.git(ctx, "show", tag+":"+releaseKeysFile)
	if err != nil {
		return fingerprints{}, err
	}
	var file struct {
		Current struct {
			MLDSA87   string `json:"ml_dsa_87"`
			ECDSAP384 string `json:"ecdsa_p384"`
		} `json:"current"`
		GPG string `json:"gpg"`
	}
	if err := json.Unmarshal([]byte(out), &file); err != nil {
		return fingerprints{}, fmt.Errorf("reading %s at %s: %w", releaseKeysFile, tag, err)
	}
	fp := fingerprints{GPG: file.GPG}
	if fp.MLDSA87, err = fingerprint(file.Current.MLDSA87); err != nil {
		return fingerprints{}, fmt.Errorf("reading %s at %s: current ml_dsa_87: %w", releaseKeysFile, tag, err)
	}
	if fp.ECDSAP384, err = fingerprint(file.Current.ECDSAP384); err != nil {
		return fingerprints{}, fmt.Errorf("reading %s at %s: current ecdsa_p384: %w", releaseKeysFile, tag, err)
	}
	return fp, nil
}

// fingerprint returns the SHA-512 of a key given as base64 of its DER, as 128
// lowercase hex digits, or "" for a placeholder.
func fingerprint(b64 string) (string, error) {
	if b64 == "" {
		return "", nil
	}
	der, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	sum := sha512.Sum512(der)
	return hex.EncodeToString(sum[:]), nil
}
