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

package app

import "context"

// A userEnvSource is nothing: Windows runs no login shell.
type userEnvSource any

// A shellLookup is nothing: Windows runs no login shell.
type shellLookup any

// accountShell is nothing, as shellLookup is.
func accountShell(func(shell string) bool) shellLookup { return nil }

// trustedShell is nil: Windows has no sandbox to keep a shell from.
var trustedShell func(shell string) bool

// untrustedShell is nil: Windows runs no login shell.
func untrustedShell(func(shell string) bool) func(context.Context) string { return nil }

func newUserEnvSource(shellLookup) userEnvSource { return nil }

// readStartupValues reads nothing: Windows has no sandbox to resolve a PATH
// for, and a Windows launch inherits the environment the user's session
// builds.
func readStartupValues(context.Context, userEnvSource) startupValues { return startupValues{} }

// newPathResolver is nil: Windows has no sandbox, so no PATH is resolved for
// one.
func newPathResolver(userEnvSource) func(context.Context) ([]string, error) {
	return nil
}

// newEnvReader is nil: Windows runs no login shell.
func newEnvReader(userEnvSource) func(context.Context) (map[string]string, error) {
	return nil
}
