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

//go:build unix

package userenv

import (
	"context"
	"time"
)

// A Reader reads the user's environment from the account's login shell, run
// outside the sandbox with the access the user's terminal gives the same files.
type Reader struct {
	findShell ShellLookup
	timeout   time.Duration // bounds Resolve and Environ; defaultTimeout but in a test
}

// New is the Reader whose shell is the one findShell answers, AccountShell but
// in a test.
func New(findShell ShellLookup) *Reader {
	return &Reader{findShell: findShell, timeout: defaultTimeout}
}

// Resolve runs the account's login shell once and reads its PATH, the
// allowlist and the keys named, variables holding secrets the caller wants.
// defaultTimeout bounds the whole run. Resolve never touches the process's
// environment, so a failure leaves the inherited one exactly as it was.
func (r *Reader) Resolve(ctx context.Context, keys []string) (Result, *Fault) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return resolveThrough(ctx, r.findShell, keys)
}

// Environ runs the account's login shell once and answers every variable it
// exports, but those it was handed (scrubbedEnv) and those a shell sets for
// itself. Every value is the user's and may be a secret: the caller keeps it
// only for the request and never logs it. defaultTimeout bounds the whole run.
func (r *Reader) Environ(ctx context.Context) (map[string]string, *Fault) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return environThrough(ctx, r.findShell)
}
