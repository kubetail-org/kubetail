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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeItem is one item of fakeItems. foreign is an access list that trusts
// another program, which no call can see.
type fakeItem struct {
	value   []byte
	foreign bool
}

// fakeItems is a keychain in memory whose calls fail on request.
type fakeItems struct {
	items map[string]fakeItem
	// fail answers the status for every call of the named method.
	fail  map[string]osStatus
	calls []string
}

func newFakeItems() *fakeItems {
	return &fakeItems{items: map[string]fakeItem{}, fail: map[string]osStatus{}}
}

func (f *fakeItems) call(method string) error {
	f.calls = append(f.calls, method)
	if s, ok := f.fail[method]; ok {
		return s
	}
	return nil
}

func (f *fakeItems) copyItem(account string) ([]byte, error) {
	if err := f.call("copy"); err != nil {
		return nil, err
	}
	item, ok := f.items[account]
	if !ok {
		return nil, errSecItemNotFound
	}
	return item.value, nil
}

func (f *fakeItems) addItem(account string, value []byte) error {
	if err := f.call("add"); err != nil {
		return err
	}
	if _, ok := f.items[account]; ok {
		return errSecDuplicateItem
	}
	f.items[account] = fakeItem{value: value}
	return nil
}

func (f *fakeItems) deleteItem(account string) error {
	if err := f.call("delete"); err != nil {
		return err
	}
	if _, ok := f.items[account]; !ok {
		return errSecItemNotFound
	}
	delete(f.items, account)
	return nil
}

// The keychain stores a value's bytes as they are, adds or updates on Set,
// answers ErrNoEntry for an empty account and deletes one that holds nothing
// without an error.
func TestTheKeychain(t *testing.T) {
	t.Parallel()
	f := newFakeItems()
	k := keychain{items: f}

	_, err := k.Get("account")
	assert.ErrorIs(t, err, ErrNoEntry)
	require.NoError(t, k.Set("account", "v"))
	require.NoError(t, k.Set("account", "w"))
	assert.Equal(t, fakeItem{value: []byte("w")}, f.items["account"], "no go-keyring encoding")
	got, err := k.Get("account")
	require.NoError(t, err)
	assert.Equal(t, "w", got)
	require.NoError(t, k.Delete("account"))
	require.NoError(t, k.Delete("account"))
	assert.Equal(t, []string{"copy", "delete", "add", "delete", "add", "copy", "delete", "delete"}, f.calls)
}

// A missing keychain or one that cannot ask the user is unavailable, which the
// gate retries; a dismissed prompt is not, so the user is not asked again.
func TestKeychainErrors(t *testing.T) {
	t.Parallel()
	for _, s := range []osStatus{errSecNotAvailable, errSecNoSuchKeychain, errSecNoDefaultKeychain, errSecInteractionNotAllowed} {
		f := newFakeItems()
		f.fail["copy"], f.fail["add"], f.fail["delete"] = s, s, s
		k := keychain{items: f}
		_, err := k.Get("a")
		assert.ErrorIs(t, err, ErrUnavailable)
		assert.ErrorIs(t, err, s)
		assert.ErrorIs(t, k.Set("a", "v"), ErrUnavailable)
		assert.ErrorIs(t, k.Delete("a"), ErrUnavailable)
	}

	const userCanceled = osStatus(-128)
	f := newFakeItems()
	f.fail["copy"], f.fail["delete"] = userCanceled, userCanceled
	f.items["a"] = fakeItem{value: []byte("v")}
	k := keychain{items: f}
	_, err := k.Get("a")
	assert.Equal(t, userCanceled, err)
	assert.Equal(t, userCanceled, k.Set("a", "w"))
	assert.Equal(t, "keychain: OSStatus -128", userCanceled.Error())
}

// A save never updates an item in place, so an item whose access list trusts
// another program never receives a credential: it is deleted, and the sidecar
// adds its own.
func TestASaveNeverUpdatesAnItemInPlace(t *testing.T) {
	t.Parallel()
	f := newFakeItems()
	f.items["a"] = fakeItem{value: []byte("old"), foreign: true}
	require.NoError(t, keychain{items: f}.Set("a", "token"))
	assert.Equal(t, fakeItem{value: []byte("token")}, f.items["a"])
	assert.Equal(t, []string{"delete", "add"}, f.calls)
}

// A save whose delete fails adds nothing and answers the failure.
func TestAFailedReplacementAddsNothing(t *testing.T) {
	t.Parallel()
	f := newFakeItems()
	f.items["a"] = fakeItem{value: []byte("old"), foreign: true}
	f.fail["delete"] = -128
	err := keychain{items: f}.Set("a", "token")
	assert.Equal(t, osStatus(-128), err)
	assert.Equal(t, fakeItem{value: []byte("old"), foreign: true}, f.items["a"])
}
