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

// Package filelock takes an exclusive lock on a file, without waiting. The
// kernel drops the lock when its holder exits, a crash included, so none is
// left stale.
//
// Never delete a lock file. A second process would lock a new file under the
// same name while the first still holds the old one.
package filelock

import (
	"errors"
	"os"
)

// ErrLocked is TryLock's answer when the file is locked, by this process or
// another.
var ErrLocked = errors.New("file is locked")

// Lock is a held lock on a file.
type Lock struct {
	f *os.File
}

// TryLock opens path, creating it if missing, and locks it.
func TryLock(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lock(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &Lock{f: f}, nil
}

// Close releases the lock, then closes the file. It unlocks first because a
// child process forked but not yet exec'd holds a copy of the descriptor:
// closing alone would leave the file locked until that child execs.
func (l *Lock) Close() error {
	return errors.Join(unlock(l.f), l.f.Close())
}
