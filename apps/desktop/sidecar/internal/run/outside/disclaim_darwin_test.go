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
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/outside/outsidetest"
)

// firstFields reads r's first line as fields, failing the test if none comes.
func firstFields(t *testing.T, r *bufio.Reader) []string {
	t.Helper()
	return strings.Fields(nextLine(t, r))
}

// nextLine is r's next line, without its newline.
func nextLine(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	line := make(chan string, 1)
	go func() {
		s, _ := r.ReadString('\n')
		line <- strings.TrimSuffix(s, "\n")
	}()
	return testutil.Recv(t, line, "the command's next line")
}

// pidOf is s as a pid.
func pidOf(t *testing.T, s string) int {
	t.Helper()
	pid, err := strconv.Atoi(s)
	require.NoError(t, err)
	return pid
}

// The forwarder's command holds none of Kubetail's privacy permissions: macOS
// charges it to itself. The forwarder stays charged as its starter is.
func TestTheForwardersCommandIsDisclaimed(t *testing.T) {
	t.Parallel()
	o := startOutside(t, "", "/bin/sh", "-c", "echo $$ $PPID; exec sleep 300")
	// Before startOutside's cleanup, which kills the forwarder: the control
	// pipe's end is a kill only a living forwarder lands on the group, and
	// waiting for it keeps the sleep from outliving the test.
	t.Cleanup(func() {
		_ = o.control.Close()
		o.wait(t)
	})
	require.Equal(t, "\x00", o.startedLine(t))
	f := firstFields(t, bufio.NewReader(o.stdout))
	require.Len(t, f, 2)
	pid, parent := pidOf(t, f[0]), pidOf(t, f[1])

	assert.Equal(t, pid, outsidetest.ResponsibleFor(t, pid))
	require.Equal(t, o.cmd.Process.Pid, parent, "the forwarder starts the command")
	assert.Equal(t, outsidetest.ResponsibleFor(t, os.Getpid()), outsidetest.ResponsibleFor(t, parent))
}

// The disclaim subcommand becomes the program, disclaimed, and the program
// gets the pid, the environment, the directory and the descriptors its
// starter gave the subcommand: client-go waits for and reads it as its own.
func TestTheDisclaimSubcommandBecomesTheProgramDisclaimed(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir()) // macOS's temporary folder is under a link
	require.NoError(t, err)
	cmd := exec.Command(os.Args[0], disclaimArgs("sh", []string{"-c", `echo $$ "$KUBETAIL_DISCLAIM_TEST"; pwd; read _; exit 7`}, nil)...)
	cmd.Env = append(os.Environ(), "KUBETAIL_DISCLAIM_TEST=given")
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	r := bufio.NewReader(stdout)
	f := firstFields(t, r)
	require.Len(t, f, 2)
	pid := pidOf(t, f[0])
	assert.Equal(t, cmd.Process.Pid, pid)
	assert.Equal(t, "given", f[1])
	// On its own line: the folder's path may hold a space.
	assert.Equal(t, dir, nextLine(t, r))
	assert.Equal(t, pid, outsidetest.ResponsibleFor(t, pid))

	require.NoError(t, stdin.Close())
	err = cmd.Wait()
	exit, ok := errors.AsType[*exec.ExitError](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, 7, exit.ExitCode())
}

// A signal the starter ignores stays ignored in the program, as exec leaves
// it: a plugin started with SIGHUP ignored survives a hangup.
func TestTheDisclaimSubcommandKeepsAnIgnoredSignal(t *testing.T) {
	t.Parallel()
	args := append([]string{"-c", `trap "" HUP; exec "$0" "$@"`, os.Args[0]}, disclaimArgs("/bin/sh", []string{"-c", "kill -HUP $$; echo alive"}, nil)...)
	out, err := exec.Command("/bin/sh", args...).Output()
	require.NoError(t, err)
	assert.Equal(t, "alive\n", string(out))
}
