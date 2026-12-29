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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// A quoted string reaches the shell as the one word it was, whatever it holds
// but NUL, which argv cannot carry.
func TestQuoteRoundTrips(t *testing.T) {
	t.Parallel()

	var all []byte
	for b := 1; b < 256; b++ {
		all = append(all, byte(b))
	}
	for _, s := range []string{
		"", "plain", "it's", "'", "''", `"`, `\`, "a\nb", "$(id)", "`id`", "${HOME}", "*", "-n",
		"'\\''", "日本語", string(all),
	} {
		out, err := exec.Command("sh", "-c", "printf %s "+quote(s)).Output()
		require.NoError(t, err, "%q", s)
		assert.Equal(t, s, string(out), "%q", s)
	}
}

// shellTool is the tool over the named shell, skipping when the machine has none,
// with a snapshot of the test's own.
func shellTool(t *testing.T, kind, snapshot string) *Tool {
	t.Helper()
	path, err := exec.LookPath(kind)
	if err != nil {
		t.Skip("no " + kind + " on this machine")
	}
	tl := tool(t)
	tl.shell, tl.kind = path, kind
	if snapshot != "" {
		tl.snapshot = filepath.Join(t.TempDir(), "snapshot.sh")
		require.NoError(t, os.WriteFile(tl.snapshot, []byte(snapshot), 0o600))
	}
	return tl
}

// Each command sources the snapshot first and runs through eval with stdin
// closed, under either shell.
func TestTheWrapperSourcesTheSnapshot(t *testing.T) {
	t.Parallel()

	rt := testRuntime(t)
	for _, kind := range []string{"bash", "zsh"} {
		tl := shellTool(t, kind, "greet() { echo hi from $1; }\n")
		text, isError := gated(t, tl, rt, command(`greet "it's"; read x; echo "[$x]"`))
		assert.False(t, isError, kind)
		assert.Equal(t, "hi from it's\n[]\n", text, kind)
	}
}

// A profile that turns on zsh's extended globbing still leaves bash-style text
// alone: # and ~ are not glob syntax in the command.
func TestZshKeepsBashStyleGlobs(t *testing.T) {
	t.Parallel()

	rt := testRuntime(t)
	tl := shellTool(t, "zsh", "setopt extendedglob\n")
	text, isError := gated(t, tl, rt, command(`echo a#b x~y`))
	assert.False(t, isError, text)
	assert.Equal(t, "a#b x~y\n", text)
}

// Under zsh a glob matching nothing stays the word it was, and an unquoted
// variable splits into words, both as bash has it.
func TestZshKeepsBashStyleWords(t *testing.T) {
	t.Parallel()

	rt := testRuntime(t)
	tl := shellTool(t, "zsh", "")
	text, isError := gated(t, tl, rt, command(`echo {.items[*].metadata.name}; x="a b"; for w in $x; do echo "[$w]"; done`))
	assert.False(t, isError, text)
	assert.Equal(t, "{.items[*].metadata.name}\n[a]\n[b]\n", text)
}

// With no snapshot, a command runs all the same.
func TestTheWrapperRunsWithoutASnapshot(t *testing.T) {
	t.Parallel()

	rt := testRuntime(t)
	tl := shellTool(t, "bash", "")
	text, isError := gated(t, tl, rt, command(`echo ok`))
	assert.False(t, isError)
	assert.Equal(t, "ok\n", text)
}

// A file a command makes takes the umask Local-Server started with, not its
// owner-only one. It is set before the snapshot is sourced, so no function there
// stands in for it.
func TestACommandRunsUnderTheStartingUmask(t *testing.T) {
	// syscall.Umask changes the process's umask, so this test stays serial.
	prev := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(prev) })

	rt := testRuntime(t)
	for _, kind := range shells {
		t.Run(kind, func(t *testing.T) {
			tl := shellTool(t, kind, "umask() { :; }\n")
			for _, tc := range []struct{ umask, file, dir os.FileMode }{
				{0o022, 0o644, 0o755},
				{0o002, 0o664, 0o775},
				{0o027, 0o640, 0o750},
				{0o077, 0o600, 0o700},
				{0, 0o666, 0o777},
			} {
				t.Run(fmt.Sprintf("%04o", tc.umask), func(t *testing.T) {
					tl.umask = tc.umask
					file, dir := madeModes(t, tl, rt)
					assert.Equal(t, tc.file, file)
					assert.Equal(t, tc.dir, dir)
				})
			}
		})
	}
}

// madeModes is the modes of a file and a directory a command of tl's makes.
func madeModes(t *testing.T, tl *Tool, rt tools.Runtime) (file, dir os.FileMode) {
	t.Helper()
	made := t.TempDir()
	text, isError := gated(t, tl, rt, command(fmt.Sprintf("cd %s && touch file && mkdir dir", quote(made))))
	require.False(t, isError, text)
	f, err := os.Stat(filepath.Join(made, "file"))
	require.NoError(t, err)
	d, err := os.Stat(filepath.Join(made, "dir"))
	require.NoError(t, err)
	return f.Mode().Perm(), d.Mode().Perm()
}

func TestABackgroundCommandRunsUnderTheStartingUmask(t *testing.T) {
	t.Parallel()

	tl := tool(t)
	tl.umask = 0o027
	rt := testRuntime(t)
	rt.Tasks = newFakeTasks(t)
	made := filepath.Join(t.TempDir(), "file")
	text, isError := gated(t, tl, rt, background("touch "+quote(made)))
	require.False(t, isError, text)
	require.Equal(t, 0, rt.Tasks.(*fakeTasks).started[0].Wait().Code)
	info, err := os.Stat(made)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())
}

func TestAConsoleCommandRunsUnderTheStartingUmask(t *testing.T) {
	t.Parallel()

	tl, _ := consoleTool(t)
	tl.umask = 0o027
	assert.Equal(t, "0027\n", consoleEnd(t, tl, ConsoleRequest{Command: "umask"}).Output)
}
