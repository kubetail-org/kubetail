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

// The browser opener holds none of Kubetail's privacy permissions: it is
// charged to itself, it is given the URL, and OpenURL returns once it exits.
func TestTheBrowserOpenerIsDisclaimed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out, release := filepath.Join(dir, "out"), filepath.Join(dir, "release")
	require.NoError(t, unix.Mkfifo(release, 0o600))
	// Held open both ways, so neither the opener's open nor the test's write
	// waits, and its close ends the opener's read.
	fifo, err := os.OpenFile(release, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fifo.Close() })
	opener := filepath.Join(dir, "open")
	require.NoError(t, os.WriteFile(opener, []byte("#!/bin/sh\necho $$ \"$1\" > '"+out+".tmp' && mv '"+out+".tmp' '"+out+"'\nread _ < '"+release+"'\n"), 0o700))

	opened := make(chan error, 1)
	go func() { opened <- runDisclaimed(opener, []string{"https://example.invalid/"}) }()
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
	_, err = fifo.WriteString("\n")
	require.NoError(t, err)
	assert.NoError(t, testutil.Recv(t, opened, "the opener to exit"))
}

// An opener that cannot start, or fails, is OpenURL's error, with its line,
// so a sign-in reports it rather than wait for a browser that never opened.
func TestABrowserOpenerThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	err := runDisclaimed(filepath.Join(dir, "gone"), []string{"https://example.invalid/"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), disclaimSubcommand+": cannot start ")

	failing := filepath.Join(dir, "open")
	require.NoError(t, os.WriteFile(failing, []byte("#!/bin/sh\necho 'no browser' >&2\nexit 3\n"), 0o700))
	err = runDisclaimed(failing, []string{"https://example.invalid/"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no browser")
}
