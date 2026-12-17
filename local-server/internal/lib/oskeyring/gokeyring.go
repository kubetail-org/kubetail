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

//go:build !darwin || (debug && cgo)

package oskeyring

import (
	"errors"

	"github.com/zalando/go-keyring"
)

// newOSKeyring is the OS keyring through go-keyring: the Secret Service on
// Linux, the Credential Manager on Windows. A debug macOS build with cgo uses
// it too, through the security command, so a rebuilt dev Local-Server, signed ad
// hoc under a new hash, is not prompted for each entry.
func newOSKeyring(service string) Keyring { return goKeyring{service: service} }

type goKeyring struct {
	service string
}

func (k goKeyring) Get(account string) (string, error) {
	v, err := keyring.Get(k.service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNoEntry
	}
	return v, unavailable(err)
}

func (k goKeyring) Set(account, value string) error {
	return unavailable(keyring.Set(k.service, account, value))
}

func (k goKeyring) Delete(account string) error {
	if err := keyring.Delete(k.service, account); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return unavailable(err)
	}
	return nil
}
