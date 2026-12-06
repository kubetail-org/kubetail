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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// keysRepo builds a checkout whose cli/v0.1.0 holds release-keys.json with
// current ML-DSA-87 "a", ECDSA P-384 "c" and gpg keyA, and whose HEAD holds
// "b", "d" and keyB. The keys are base64 of short strings: releaseKeys hashes
// the bytes and reads no key. Its tools/ holds a README, as the release-notes skill runs
// the tool from tools/.
func keysRepo(t *testing.T) tool {
	t.Helper()
	dir := t.TempDir()
	gitT(t, dir, nil, "init", "-q", "-b", "main")
	write := func(mlDSA87, ecdsaP384, gpg, tag string) {
		t.Helper()
		body := `{"current": {"ml_dsa_87": "` + mlDSA87 + `", "ecdsa_p384": "` + ecdsaP384 + `"}, "gpg": "` + gpg + `"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, releaseKeysFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gitT(t, dir, nil, "add", "-A")
		gitT(t, dir, nil, "commit", "-q", "-m", "keys")
		if tag != "" {
			gitT(t, dir, nil, "tag", tag)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tools", "README"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, nil, "add", "-A")
	gitT(t, dir, nil, "commit", "-q", "-m", "init")
	gitT(t, dir, nil, "tag", "cli/v0.0.1")
	write("", "", "", "cli/v0.0.2")
	write("YQ==", "Yw==", keyA, "cli/v0.1.0")
	write("Yg==", "ZA==", keyB, "")
	return tool{dir: dir, repo: testRepo, run: execRun}
}

// The SHA-512 of "a" and of "c", and two GPG fingerprints.
const (
	fingerprintOfA = "1f40fc92da241694750979ee6cf582f2d5d7d28e18335de05abc54d0560e0f5302860c652bf08d560252aa5e74210546f369fbbbce8c12cfc7957b2652fe9a75"
	fingerprintOfC = "acc28db2beb7b42baa1cb0243d401ccb4e3fce44d7b02879a52799aadff541522d8822598b2fa664f9d5156c00c924805d75c3868bd56c2acb81d37e98e35adc"
	keyA           = "AAAA0000AAAA0000AAAA0000AAAA0000AAAA0000"
	keyB           = "BBBB0000BBBB0000BBBB0000BBBB0000BBBB0000"
)

// keysAtV010 are the fingerprints keysRepo pins at cli/v0.1.0.
var keysAtV010 = fingerprints{MLDSA87: fingerprintOfA, ECDSAP384: fingerprintOfC, GPG: keyA}

func TestReleaseKeysReadsTheKeysAtTheTag(t *testing.T) {
	got, err := keysRepo(t).releaseKeys(context.Background(), "cli/v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if got != keysAtV010 {
		t.Errorf("releaseKeys = %+v; want the keys at the tag, not at HEAD", got)
	}
}

func TestReleaseKeysReadsTheRootFileFromASubdirectory(t *testing.T) {
	tl := keysRepo(t)
	tl.dir = filepath.Join(tl.dir, "tools")
	got, err := tl.releaseKeys(context.Background(), "cli/v0.1.0")
	if err != nil || got != keysAtV010 {
		t.Errorf("releaseKeys from tools/ = %+v, %v; want the root release-keys.json's keys", got, err)
	}
}

func TestReleaseKeysIsEmptyWithoutAKey(t *testing.T) {
	tl := keysRepo(t)
	for _, tag := range []string{"cli/v0.0.1", "cli/v0.0.2"} { // no file; placeholders
		got, err := tl.releaseKeys(context.Background(), tag)
		if err != nil || got != (fingerprints{}) {
			t.Errorf("%s: releaseKeys = %+v, %v; want none", tag, got, err)
		}
	}
}

func TestReleaseKeysFailsOnAMalformedFile(t *testing.T) {
	tl := keysRepo(t)
	for _, body := range []string{"not json", `{"current": {"ml_dsa_87": "not base64!"}}`, `{"current": {"ecdsa_p384": "not base64!"}}`} {
		if err := os.WriteFile(filepath.Join(tl.dir, releaseKeysFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gitT(t, tl.dir, nil, "commit", "-q", "-am", "bad")
		gitT(t, tl.dir, nil, "tag", "-f", "cli/v9.9.9")
		if _, err := tl.releaseKeys(context.Background(), "cli/v9.9.9"); err == nil || !strings.Contains(err.Error(), releaseKeysFile) {
			t.Errorf("%q: err = %v", body, err)
		}
	}
}

func TestReleaseKeysFailsOnAnUnknownTag(t *testing.T) {
	if _, err := keysRepo(t).releaseKeys(context.Background(), "cli/v8.0.0"); err == nil {
		t.Error("releaseKeys of an unknown tag succeeded")
	}
}
