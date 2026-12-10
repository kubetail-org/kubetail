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

package shellread

import (
	"context"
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

// The login shell holds none of Kubetail's privacy permissions: macOS charges
// it to itself, so a startup file that reads ~/Documents prompts under the
// shell's name.
func TestTheLoginShellIsDisclaimed(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	q := outsidetest.ShellQuote
	shell := writeScript(t, "shell", "#!/bin/sh\necho $$ > "+q(pidFile+".tmp")+" && mv "+q(pidFile+".tmp")+" "+q(pidFile)+"\nsleep 300\n")
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	read := make(chan struct{})
	go func() {
		defer close(read)
		Read(ctx, Command{Shell: shell, Limit: maxOutputBytes, Done: func([]byte, int) bool { return false }})
	}()

	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	}, testutil.Timeout, 10*time.Millisecond, "the shell to start")
	assert.Equal(t, pid, outsidetest.ResponsibleFor(t, pid))

	cancel()
	testutil.Wait(t, read, "the read to end")
}
