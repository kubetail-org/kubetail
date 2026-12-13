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

// Command check-update-envelope checks the envelope served at
// updatecheck.Endpoint against the CLI's embedded pairs: one of them must
// verify it, and it must offer <version>, the latest final. It prints what
// the envelope offers. -allow-absent passes a 404 or a 403, which the public
// origin answers alike for a missing object and a refused one, for the time
// before the first publication.
//
//	check-update-envelope [-allow-absent] <version>
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/Masterminds/semver/v3"

	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
)

func main() { // coverage:ignore the process's entry point; run is tested
	c := checker{
		client:   newClient(),
		endpoint: updatecheck.Endpoint,
		pairs:    updatecheck.TrustedKeys().Pairs,
	}
	os.Exit(c.run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func newClient() *http.Client {
	client := updatecheck.NewClient()
	client.Timeout = time.Minute
	return client
}

type checker struct {
	client   *http.Client
	endpoint string
	pairs    []updatecheck.Pair
}

// run returns the exit code: 2 for a usage error, 1 for an envelope refused
// or not read.
func (c checker) run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("check-update-envelope", flag.ContinueOnError)
	flags.SetOutput(stderr)
	allowAbsent := flags.Bool("allow-absent", false, "pass a 404 or a 403 for the envelope")
	if err := flags.Parse(args); err != nil || flags.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: check-update-envelope [-allow-absent] <version>")
		return 2
	}
	// Equal ignores build metadata, so only a final is compared.
	want, err := semver.StrictNewVersion(flags.Arg(0))
	if err != nil || want.Prerelease() != "" || want.Metadata() != "" {
		fmt.Fprintf(stderr, "not a final: %s\n", flags.Arg(0))
		return 2
	}

	manifest, err := c.check(ctx)
	switch {
	case errors.Is(err, updatecheck.ErrAbsent) && *allowAbsent:
		fmt.Fprintln(stdout, "is absent or unreadable: public reads are untested until the first publication")
		return 0
	case err != nil:
		fmt.Fprintf(stderr, "::error::%s: %v\n", c.endpoint, err)
		return 1
	case !manifest.Version.Equal(want):
		fmt.Fprintf(stderr, "::error::%s: offers %s, not %s\n", c.endpoint, manifest.Version, want)
		return 1
	}
	fmt.Fprintf(stdout, "offers %s\n", manifest.Version)
	return 0
}

// check fetches the envelope and verifies it, as an installed CLI does.
func (c checker) check(ctx context.Context) (updatecheck.Manifest, error) {
	fetched, err := updatecheck.Fetch(ctx, c.client, c.endpoint, "kubetail-channel-check", "", c.pairs)
	return fetched.Manifest, err
}
