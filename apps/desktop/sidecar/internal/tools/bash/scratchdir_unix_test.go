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

package bash

import (
	"errors"
	"io/fs"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// stallScratchDirs makes tl's scratch directory stall once made, whatever its
// context, as a cache mount that stops answering does: made names it, and
// release ends the stall. The stall fires the run's setup bound, so the bound
// never ends before the directory is made.
func stallScratchDirs(t *testing.T, tl *Tool) (made <-chan string, release func()) {
	t.Helper()
	paths, gate, bound := make(chan string, 1), make(chan struct{}), make(chan time.Time)
	tl.setupAfter = func(time.Duration) <-chan time.Time { return bound }
	tl.onScratchDir = func(path string) {
		paths <- path
		close(bound)
		<-gate
	}
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return paths, release
}

// waitRemoved waits for dir to be gone.
func waitRemoved(t *testing.T, dir string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(dir)
		return errors.Is(err, fs.ErrNotExist)
	}, testutil.Timeout, time.Millisecond)
}
