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

package oskeyring

import (
	"errors"
	"fmt"
)

// osStatus is a Security.framework result other than success.
type osStatus int32

func (s osStatus) Error() string { return fmt.Sprintf("keychain: OSStatus %d", int32(s)) }

// The results the keychain answers on.
const (
	errSecNotAvailable          osStatus = -25291
	errSecNoSuchKeychain        osStatus = -25294
	errSecDuplicateItem         osStatus = -25299
	errSecItemNotFound          osStatus = -25300
	errSecNoDefaultKeychain     osStatus = -25307
	errSecInteractionNotAllowed osStatus = -25308
)

// keychainItems is the generic passwords under one service in the default
// keychain. A failure is an osStatus.
type keychainItems interface {
	copyItem(account string) ([]byte, error)
	// addItem answers errSecDuplicateItem when an item holds the account.
	addItem(account string, value []byte) error
	deleteItem(account string) error
}

// keychain is the macOS keyring through Security.framework. An item trusts
// the signed program that created it, the Local Server: any other asking for it,
// the security command included, is shown a prompt naming that program. Each
// value's bytes are stored as they are.
//
// A save deletes the item that holds the account and adds its own, never
// updating one in place: an update keeps the item's access list, and nothing
// the Local Server can read of an item says which program that list trusts.
type keychain struct {
	items keychainItems
}

func (k keychain) Get(account string) (string, error) {
	b, err := k.items.copyItem(account)
	if err != nil {
		return "", keychainError(err)
	}
	return string(b), nil
}

// Set replaces whatever item holds the account with one the Local Server creates.
// A failed add leaves no entry, and answers its error.
func (k keychain) Set(account, value string) error {
	if err := k.Delete(account); err != nil {
		return err
	}
	return keychainError(k.items.addItem(account, []byte(value)))
}

func (k keychain) Delete(account string) error {
	if err := k.items.deleteItem(account); err != nil && !errors.Is(err, errSecItemNotFound) {
		return keychainError(err)
	}
	return nil
}

// keychainError maps a missing item to ErrNoEntry and a keychain that cannot
// be asked to ErrUnavailable. Any other failure, a dismissed prompt or a
// denied access, is kept as it is: the gate retries ErrUnavailable, and
// retrying those would prompt the user again.
func keychainError(err error) error {
	var status osStatus
	if !errors.As(err, &status) {
		return err
	}
	switch status {
	case errSecItemNotFound:
		return ErrNoEntry
	case errSecNotAvailable, errSecNoSuchKeychain, errSecNoDefaultKeychain, errSecInteractionNotAllowed:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}
