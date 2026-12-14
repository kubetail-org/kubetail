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

package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// sandbox-confine with no command is its own failure: 125 and one line.
func TestConfineRefusesBadArguments(t *testing.T) {
	t.Parallel()

	code, _, stderr := runInit(t, exec.Command(os.Args[0], confineSubcommand))

	assert.Equal(t, 125, code)
	assert.True(t, strings.HasPrefix(stderr, "sandbox-confine: bad arguments: "), stderr)
}

// confineMain refuses what it cannot run before it installs anything, so
// these run in the test's own process.
func TestConfineMainRefusesBeforeItFilters(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 125, confineMain(nil))
	assert.Equal(t, 125, confineMain([]string{"--", "/nonexistent/shell"}))
}

// limitOf is the soft limit /proc/<pid>/limits names on the line beginning
// with name.
func limitOf(t *testing.T, limits, name string) string {
	t.Helper()
	for line := range strings.SplitSeq(limits, "\n") {
		if rest, ok := strings.CutPrefix(line, name); ok {
			return strings.Fields(rest)[0]
		}
	}
	require.Failf(t, "no limit", "%q in %s", name, limits)
	return ""
}

// sandbox-confine sets the memory and process limits on what it execs, and
// everything that starts.
func TestConfineAppliesItsLimits(t *testing.T) {
	t.Parallel()

	p := strconv.Itoa(ownProcesses(t))
	cmd := exec.Command(os.Args[0], confineSubcommand, "--memory", "536870912", "--processes", p, "--", "/bin/sh", "-c", "cat /proc/self/limits")

	out, err := cmd.CombinedOutput()

	require.NoError(t, err, string(out))
	assert.Equal(t, "536870912", limitOf(t, string(out), "Max address space"))
	assert.Equal(t, p, limitOf(t, string(out), "Max processes"))
}

// A command the kernel will not exec under the limits is sandbox-confine's
// failure, written without allocating: the line, the errno, and 125.
func TestACommandThatCannotExecUnderLimitsSaysWhy(t *testing.T) {
	t.Parallel()

	garbage := filepath.Join(t.TempDir(), "garbage")
	require.NoError(t, os.WriteFile(garbage, []byte{0, 1, 2, 3}, 0o700))
	p := strconv.Itoa(ownProcesses(t))

	code, _, stderr := runInit(t, exec.Command(os.Args[0], confineSubcommand, "--memory", "536870912", "--processes", p, "--", garbage))

	assert.Equal(t, 125, code)
	assert.Equal(t, "sandbox-confine: cannot start "+garbage+": errno "+strconv.Itoa(int(unix.ENOEXEC))+"\n", stderr)
}
