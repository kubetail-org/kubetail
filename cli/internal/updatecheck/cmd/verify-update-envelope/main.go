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

// Command verify-update-envelope checks an envelope before publication uploads
// it, with the CLI's own verifier: a pair <update-keys.json> lists must verify
// it, and it must offer <version>.
//
//	verify-update-envelope <envelope> <update-keys.json> <version>
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/Masterminds/semver/v3"

	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
)

func main() { // coverage:ignore the process's entry point; run is tested
	os.Exit(run(os.Args[1:], os.Stderr))
}

// run returns the exit code: 2 for a usage error, 1 for an envelope refused.
func run(args []string, stderr io.Writer) int {
	if len(args) != 3 {
		fmt.Fprintln(stderr, "usage: verify-update-envelope <envelope> <update-keys.json> <version>")
		return 2
	}
	if err := verify(args[0], args[1], args[2]); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func verify(envelopePath, keysPath, version string) error {
	// Equal ignores build metadata, so only a final is compared.
	want, err := semver.StrictNewVersion(version)
	if err != nil || want.Prerelease() != "" || want.Metadata() != "" {
		return fmt.Errorf("not a final: %s", version)
	}
	keysJSON, err := os.ReadFile(keysPath)
	if err != nil {
		return err
	}
	keys, err := updatecheck.ParseKeys(keysJSON)
	if err != nil {
		return fmt.Errorf("%s: %w", keysPath, err)
	}
	envelope, err := os.ReadFile(envelopePath)
	if err != nil {
		return err
	}
	manifest, err := updatecheck.Verify(envelope, keys.Pairs)
	if err != nil {
		return fmt.Errorf("%s: %w", envelopePath, err)
	}
	if !manifest.Version.Equal(want) {
		return fmt.Errorf("%s: offers %s, not %s", envelopePath, manifest.Version, want)
	}
	return nil
}
