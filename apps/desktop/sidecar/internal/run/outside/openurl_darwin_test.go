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

package outside

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside/outsidetest"
)

// opener is a browser.Command that picks path.
func opener(path string) func(string, string) (string, []string) {
	return func(_, rawURL string) (string, []string) { return path, []string{rawURL} }
}

// The browser opener holds none of Kubetail's privacy permissions: it is the
// process OpenURL starts, charged to itself, and it is given the URL.
func TestTheBrowserOpenerIsDisclaimed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out, release, done := filepath.Join(dir, "out"), filepath.Join(dir, "release"), filepath.Join(dir, "done")
	require.NoError(t, unix.Mkfifo(release, 0o600))
	// Held open both ways, so neither the opener's open nor the test's write
	// waits: the opener exits on the line the test writes, and nothing
	// signals a pid it may no longer hold.
	fifo, err := os.OpenFile(release, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fifo.Close() })
	path := filepath.Join(dir, "open")
	q := outsidetest.ShellQuote
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\necho $$ \"$1\" > "+q(out+".tmp")+" && mv "+q(out+".tmp")+" "+q(out)+"\nread _ < "+q(release)+"\n: > "+q(done)+"\n"), 0o700))

	require.NoError(t, openURL(opener(path), "https://example.invalid/"))
	var fields []string
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(out)
		fields = strings.Fields(string(b))
		return err == nil && len(fields) == 2
	}, testutil.Timeout, 10*time.Millisecond, "the opener to start")
	pid, err := strconv.Atoi(fields[0])
	require.NoError(t, err)

	assert.Equal(t, "https://example.invalid/", fields[1])
	assert.Equal(t, pid, outsidetest.ResponsibleFor(t, pid))

	// Written while the test holds the FIFO, so it waits there for an opener
	// that has yet to open it.
	_, err = fifo.WriteString("\n")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := os.Stat(done)
		return err == nil
	}, testutil.Timeout, 10*time.Millisecond, "the opener to exit")
}

// An opener that cannot start is OpenURL's error, so a sign-in reports it
// rather than wait for a browser that never opened.
func TestABrowserOpenerThatCannotStartIsAnError(t *testing.T) {
	t.Parallel()
	err := openURL(opener(filepath.Join(t.TempDir(), "gone")), "https://example.invalid/")
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
