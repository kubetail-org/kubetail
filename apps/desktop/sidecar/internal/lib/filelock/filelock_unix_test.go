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

//go:build !windows

package filelock

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// A copy of the descriptor, as a child forked but not yet exec'd holds, does
// not keep the file locked once the lock closes.
func TestCloseReleasesTheLockWhileACopyOfTheDescriptorIsOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	l, err := TryLock(path)
	require.NoError(t, err)
	dup, err := unix.Dup(int(l.f.Fd()))
	require.NoError(t, err)
	defer unix.Close(dup)

	require.NoError(t, l.Close())
	second, err := TryLock(path)
	require.NoError(t, err)
	require.NoError(t, second.Close())
}
