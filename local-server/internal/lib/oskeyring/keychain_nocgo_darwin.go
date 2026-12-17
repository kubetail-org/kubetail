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

//go:build darwin && !cgo

package oskeyring

import "fmt"

// errNoCgo answers every call of a macOS Local-Server built without cgo, which
// cannot reach Security.framework. Never fall back to go-keyring here: every
// process of the user reads an entry saved through the security command. The
// release builds every macOS target with cgo (scripts/build-server.go).
var errNoCgo = fmt.Errorf("%w: this macOS build has no cgo, so no keychain", ErrUnavailable)

func newOSKeyring(string) Keyring { return noKeychain{} }

type noKeychain struct{}

func (noKeychain) Get(string) (string, error) { return "", errNoCgo }
func (noKeychain) Set(string, string) error   { return errNoCgo }
func (noKeychain) Delete(string) error        { return errNoCgo }
