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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside/outsidetest"
)

// The browser opener holds none of Kubetail's privacy permissions: it is the
// process OpenURL starts, charged to itself, and it is given the URL.
func TestTheBrowserOpenerIsDisclaimed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	opener := filepath.Join(dir, "open")
	require.NoError(t, os.WriteFile(opener, []byte("#!/bin/sh\necho $$ \"$1\" > '"+out+".tmp' && mv '"+out+".tmp' '"+out+"'\nexec sleep 300\n"), 0o700))

	cmd, err := startDisclaimed(opener, []string{"https://example.invalid/"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	var fields []string
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(out)
		fields = strings.Fields(string(b))
		return err == nil && len(fields) == 2
	}, testutil.Timeout, 10*time.Millisecond, "the opener to start")
	pid, err := strconv.Atoi(fields[0])
	require.NoError(t, err)

	assert.Equal(t, cmd.Process.Pid, pid)
	assert.Equal(t, "https://example.invalid/", fields[1])
	assert.Equal(t, pid, outsidetest.ResponsibleFor(t, pid))
}

// An opener that cannot start is OpenURL's error, with the subcommand's line,
// so a sign-in reports it rather than wait for a browser that never opened.
func TestABrowserOpenerThatCannotStartIsAnError(t *testing.T) {
	t.Parallel()
	_, err := startDisclaimed(filepath.Join(t.TempDir(), "gone"), []string{"https://example.invalid/"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), disclaimSubcommand+": cannot start ")
}
