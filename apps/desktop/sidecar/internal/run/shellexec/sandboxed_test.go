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

//go:build unix

package shellexec

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// With no sandbox the shell is a plain command in the home, with the
// environment as given and never nil, and Launch leaves the command's
// environment and directory as start set them.
func TestWithoutASandboxTheShellRunsAsBefore(t *testing.T) {
	start := plainStart
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	cmd, cleanup, err := start(t.Context(), "/bin/sh", []string{"-c", "true"}, []string{"GIVEN=yes"})
	require.NoError(t, err)
	cleanup()
	assert.Equal(t, []string{"/bin/sh", "-c", "true"}, cmd.Args)
	assert.Equal(t, home, cmd.Dir)
	assert.Equal(t, []string{"GIVEN=yes"}, cmd.Env)
	assert.Nil(t, cmd.SysProcAttr)

	cmd, cleanup, err = start(t.Context(), "/bin/sh", nil, nil)
	require.NoError(t, err)
	cleanup()
	assert.NotNil(t, cmd.Env)
	assert.Empty(t, cmd.Env)

	dir := t.TempDir()
	cleaned := false
	own := func(_ context.Context, name string, args, _ []string) (*exec.Cmd, func(), error) {
		c := exec.Command(name, args...)
		c.Dir, c.Env = dir, []string{"OWN=yes"}
		return c, func() { cleaned = true }, nil
	}
	shell := writeScript(t, "shell", "#!/bin/sh\nprintf '%s|%s|%s|' \"$(/bin/pwd)\" \"$OWN\" \"$GIVEN\"\nprintf END\nsleep 300\n")
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	out, f := launch(ctx, own, shell, nil, []string{"GIVEN=yes"}, maxOutputBytes, func(buf []byte, _ int) bool {
		return bytes.HasSuffix(buf, []byte("END"))
	})
	require.Nil(t, f)
	assert.Equal(t, resolvedDir(t, dir)+"|yes||END", string(out))
	assert.True(t, cleaned, "Launch cleans up once the shell has exited")
}

// resolvedDir is dir as /bin/pwd prints it: macOS's temporary directories sit
// under a link.
func resolvedDir(t *testing.T, dir string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return r
}

// fakeCommander records each Run it is handed and builds it unconfined, or
// answers err, or, with cancel set, calls it, waits for ctx to end and answers
// its error: a deadline that passes while the sandbox builds the run.
type fakeCommander struct {
	err     error
	cancel  context.CancelFunc
	runs    []sandbox.Run
	system  sandbox.System
	startup []string
	shells  []string // the shell each System was asked for

	holdsHomes bool
}

func (f *fakeCommander) System(_, shell string) sandbox.System {
	f.shells = append(f.shells, shell)
	return f.system
}

func (f *fakeCommander) HomeReads(string, []string, []string) ([]string, []string) {
	return f.startup, nil
}

func (f *fakeCommander) LinkFolders(string, string, []string, []string) []string { return nil }

func (f *fakeCommander) HoldsOtherHomes(string) bool { return f.holdsHomes }

func (f *fakeCommander) Never(string) []string { return nil }

func (f *fakeCommander) Command(ctx context.Context, r sandbox.Run) (*exec.Cmd, error) {
	f.runs = append(f.runs, r)
	if f.cancel != nil {
		f.cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.err != nil {
		return nil, f.err
	}
	cmd := exec.CommandContext(ctx, r.Shell, r.Args...)
	cmd.Dir, cmd.Env = r.Dir, r.Env
	return cmd, nil
}

// neverCommander is a fakeCommander whose Never list is never.
type neverCommander struct {
	fakeCommander
	never []string
}

func (n *neverCommander) Never(string) []string { return n.never }

// stallingCommander's Never is a stalled mount: it closes started, then
// blocks until release closes.
type stallingCommander struct {
	fakeCommander
	started, release chan struct{}
}

func (s *stallingCommander) Never(string) []string {
	close(s.started)
	<-s.release
	return nil
}

// stallingSystem is a fakeCommander whose System blocks until release.
type stallingSystem struct {
	fakeCommander
	started, release chan struct{}
}

func (s *stallingSystem) System(string, string) sandbox.System {
	close(s.started)
	<-s.release
	return sandbox.System{}
}

// Reads not built before the deadline are a timeout.
func TestStartupReadsPastTheDeadlineAreATimeout(t *testing.T) {
	t.Parallel()

	sb := &stallingSystem{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(sb.release) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	answered := make(chan error, 1)
	go func() {
		_, err := startupReads(sb, "/home/ana", nil, nil, nil, nil)(ctx, "/bin/sh")
		answered <- err
	}()
	// The deadline passes while System is stalled, which it stays until cleanup.
	testutil.Wait(t, sb.started, "System's read")
	cancel()
	require.ErrorIs(t, testutil.Recv(t, answered, "the reads' answer while System is stalled"), errReadsTimeout)
}

// The start shuts the denied-always list and Kubetail's directories.
func TestConfinedShutsTheNeverList(t *testing.T) {
	t.Parallel()

	sb := &neverCommander{err: errors.New("refused"), never: []string{"/never"}}
	kubetailDirs := []string{t.TempDir()}
	start, f := confinedStart(t.Context(), sb, kubetailDirs, nil, nil, t.TempDir())
	require.Nil(t, f)

	_, _, err := start(t.Context(), "/bin/sh", nil, nil)
	require.Error(t, err)
	require.Len(t, sb.runs, 1)
	assert.Equal(t, []string{"/never"}, sb.runs[0].Policy.Always.Deny)
	assert.Equal(t, kubetailDirs, sb.runs[0].Policy.Always.Kubetail)
}

// The start reads the System folders, the shell's startup files and the
// grants, each built for the shell it runs, and this executable; it denies
// what System denies.
func TestConfinedReadsTheSystemStartupAndGrants(t *testing.T) {
	t.Parallel()

	sb := &neverCommander{fakeCommander: fakeCommander{
		err:     errors.New("refused"),
		system:  sandbox.System{Files: sandbox.FilePolicy{Read: []string{"/usr"}, Deny: []string{"/usr/var"}}},
		startup: []string{"/home/ana/.zshrc"},
	}}
	scripts := testutil.GrantableDir(t)
	startupFolders := func(context.Context) ([]string, error) { return []string{scripts}, nil }
	start, f := confinedStart(t.Context(), sb, nil, startupFolders, nil, t.TempDir())
	require.Nil(t, f)

	_, _, err := start(t.Context(), "/bin/zsh", nil, nil)
	require.Error(t, err)
	require.Len(t, sb.runs, 1)
	files := sb.runs[0].Policy.Files
	assert.Equal(t, []string{"/usr", "/home/ana/.zshrc", scripts}, files.Read[:3])
	assert.Equal(t, []string{"/usr/var"}, files.Deny)
	assert.Equal(t, []string{"/bin/zsh"}, sb.shells)
}

// A grant the stored grant's check refuses is left out, as a run leaves it
// out: one that became a link would read wherever the link leads, and one
// under a denied-always path names what no rule opens. The folder the users'
// homes sit in would read every home.
func TestConfinedLeavesOutAGrantTheStoredCheckRefuses(t *testing.T) {
	t.Parallel()

	base := testutil.GrantableDir(t)
	kept, target, never := filepath.Join(base, "kept"), filepath.Join(base, "target"), filepath.Join(base, "never")
	for _, d := range []string{kept, target, filepath.Join(never, "keys")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	link := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(target, link))
	sb := &neverCommander{fakeCommander: fakeCommander{err: errors.New("refused")}, never: []string{never}}
	startupFolders := func(context.Context) ([]string, error) {
		return []string{kept, link, filepath.Join(never, "keys"), filepath.Join(base, "gone"), sandbox.HomesParent()}, nil
	}
	start, f := confinedStart(t.Context(), sb, nil, startupFolders, nil, t.TempDir())
	require.Nil(t, f)

	_, _, err := start(t.Context(), "/bin/zsh", nil, nil)
	require.Error(t, err)
	require.Len(t, sb.runs, 1)
	read := sb.runs[0].Policy.Files.Read
	assert.Contains(t, read, kept)
	assert.NotContains(t, read, link)
	assert.NotContains(t, read, filepath.Join(never, "keys"))
	assert.NotContains(t, read, filepath.Join(base, "gone"))
	assert.NotContains(t, read, sandbox.HomesParent())
}

// Grants that cannot be read are no start, as a run's are.
func TestConfinedNeedsItsGrants(t *testing.T) {
	t.Parallel()

	sb := &neverCommander{}
	startupFolders := func(context.Context) ([]string, error) { return nil, errors.New("locked") }
	start, f := confinedStart(t.Context(), sb, nil, startupFolders, nil, t.TempDir())
	require.Nil(t, start)
	require.Equal(t, fault(ReasonGrantsUnread), f)
}

// A denied-always list that does not come before the deadline is no start.
func TestConfinedGivesUpOnAStalledDenyList(t *testing.T) {
	t.Parallel()

	sb := &stallingCommander{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(sb.release) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	type answer struct {
		start startFunc
		f     *Fault
	}
	answered := make(chan answer, 1)
	go func() {
		start, f := confinedStart(ctx, sb, nil, nil, nil, t.TempDir())
		answered <- answer{start, f}
	}()
	// The deadline passes while Never is stalled, which it stays until cleanup.
	testutil.Wait(t, sb.started, "the deny list's read")
	cancel()
	a := testutil.Recv(t, answered, "the start's answer while Never is stalled")
	require.Nil(t, a.start)
	require.Equal(t, fault(ReasonTimeout), a.f)
}

// A home that does not resolve is no start: the denied-always list would lack
// the home's own denials.
func TestConfinedNeedsAHome(t *testing.T) {
	for _, home := range []string{"", "relative"} {
		t.Run(home, func(t *testing.T) {
			// It sets HOME, process state, so it stays serial.
			t.Setenv("HOME", home)
			sb := &neverCommander{}

			start, f := confinedStart(t.Context(), sb, nil, nil, nil, t.TempDir())
			require.Nil(t, start)
			require.Equal(t, fault(ReasonNoHome), f)
			assert.Empty(t, sb.runs)
		})
	}
}

// launchMarker launches a shell through start that leaves a file behind when
// it runs, and answers the fault and whether the file is there.
func launchMarker(t *testing.T, ctx context.Context, start startFunc) (*Fault, bool) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	shell := writeScript(t, "shell", "#!/bin/sh\n: > '"+marker+"'\necho END\n")
	_, f := launch(ctx, start, shell, nil, nil, maxOutputBytes, func(buf []byte, _ int) bool {
		return bytes.Contains(buf, []byte("END"))
	})
	_, err := os.Stat(marker)
	return f, err == nil
}

// A policy the sandbox refuses fails the run: the shell never starts.
func TestAPolicyTheSandboxRefusesIsAFault(t *testing.T) {
	start := startIn(&fakeCommander{err: errors.New("refused")}, everything, nil, nil, t.TempDir())

	f, ran := launchMarker(t, t.Context(), start)

	require.NotNil(t, f)
	assert.Equal(t, ReasonSandboxRefused, f.Reason)
	assert.Equal(t, -1, f.ExitCode)
	assert.False(t, ran)
}

// A TMPDIR that cannot be made fails the run before the sandbox is asked.
func TestAScratchThatCannotBeMadeIsAFault(t *testing.T) {
	sb := &fakeCommander{}
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	start := startIn(sb, everything, nil, nil, filepath.Join(file, "tmp"))

	f, ran := launchMarker(t, t.Context(), start)

	require.NotNil(t, f)
	assert.Equal(t, ReasonNoScratch, f.Reason)
	assert.False(t, ran)
	assert.Empty(t, sb.runs)
}

// A sandbox that answers the context's error once it has ended is a shell
// that ran out of time, not a refused policy.
func TestAStartCutShortIsATimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	sb := &fakeCommander{cancel: cancel}
	start := startIn(sb, everything, nil, nil, t.TempDir())

	f, ran := launchMarker(t, ctx, start)

	require.NotNil(t, f)
	assert.Equal(t, ReasonTimeout, f.Reason)
	assert.False(t, ran)
	assert.Len(t, sb.runs, 1, "the context ended in the sandbox, past the TMPDIR")
}

// Reads not built before the deadline start no shell.
func TestReadsNotBuiltAreATimeout(t *testing.T) {
	sb := &fakeCommander{}
	reads := func(context.Context, string) (sandbox.FilePolicy, error) {
		return sandbox.FilePolicy{}, errReadsTimeout
	}

	f, ran := launchMarker(t, t.Context(), startIn(sb, reads, nil, nil, t.TempDir()))

	require.Equal(t, fault(ReasonTimeout), f)
	assert.False(t, ran)
	assert.Empty(t, sb.runs)
}

// The shell starts in its TMPDIR, the one folder its sandbox always holds.
func TestTheShellStartsInItsTempDir(t *testing.T) {
	t.Parallel()

	sb := &fakeCommander{}
	start := startIn(sb, everything, nil, nil, t.TempDir())

	_, cleanup, err := start(t.Context(), "/bin/sh", nil, nil)
	require.NoError(t, err)
	cleanup()
	require.Len(t, sb.runs, 1)
	assert.Equal(t, []string{sb.runs[0].Dir}, sb.runs[0].Policy.Always.Write)
}

func TestMain(m *testing.M) {
	// A sandboxed run's forwarder and shell launcher are this binary.
	if code, ok := sandbox.Main(os.Args); ok {
		testutil.ExitHelper(code)
	}
	os.Exit(m.Run())
}

// confining is this machine's sandbox, or testutil.RequireSandbox's verdict.
func confining(t *testing.T) *sandbox.Sandbox {
	t.Helper()
	sb, status, err := sandbox.Probe(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Close() })
	if sb == nil || !sb.Confines() {
		testutil.RequireSandbox(t, "no sandbox: "+status.Reason)
	}
	return sb
}

// fixture is a fake home and Kubetail's three directories, outside /tmp: every
// Linux run mounts a private /tmp, so a fixture under it would be invisible
// inside the run whatever the policy said.
type fixture struct {
	root, home, tmpDir string
	kubetail           []string // data, cache, runtime
}

// newFixture makes the fixture and sets HOME to its home, whose ~/.profile
// /bin/sh reads as a login shell.
func newFixture(t *testing.T) fixture {
	t.Helper()
	root := testutil.GrantableDir(t)
	f := fixture{root: root, home: filepath.Join(root, "home")}
	for _, name := range []string{"data", "cache", "runtime"} {
		f.kubetail = append(f.kubetail, filepath.Join(root, name))
	}
	f.tmpDir = filepath.Join(f.kubetail[1], "tmp")
	for _, dir := range append([]string{f.home, f.tmpDir}, f.kubetail...) {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	t.Setenv("HOME", f.home)
	return f
}

// write writes contents to name under the fixture's root, making its folder.
func (f fixture) write(t *testing.T, name, contents string) string {
	t.Helper()
	path := filepath.Join(f.root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}

// profile makes script the home's ~/.profile.
func (f fixture) profile(t *testing.T, script string) {
	t.Helper()
	f.write(t, "home/.profile", script)
}

// everything is the reads of the whole machine.
func everything(context.Context, string) (sandbox.FilePolicy, error) {
	return sandbox.FilePolicy{Read: []string{"/"}}, nil
}

// start is startIn over sb reading everything but deny, with the fixture's
// directories.
func (f fixture) start(sb commander, deny []string) startFunc {
	return startIn(sb, everything, deny, f.kubetail, f.tmpDir)
}

// snapshot is snapshotStart over sb with grants and the fixture's
// directories.
func (f fixture) snapshot(t *testing.T, sb Sandboxer, grants ...string) startFunc {
	t.Helper()
	start, flt := snapshotStart(t.Context(), sb, f.kubetail, func(context.Context) ([]string, error) { return grants, nil }, nil, f.tmpDir)
	require.Nil(t, flt)
	return start
}

// confined is confinedStart over sb with grants and the fixture's
// directories.
func (f fixture) confined(t *testing.T, sb Sandboxer, grants ...string) startFunc {
	t.Helper()
	start, flt := confinedStart(t.Context(), sb, f.kubetail, func(context.Context) ([]string, error) { return grants, nil }, nil, f.tmpDir)
	require.Nil(t, flt)
	return start
}

// resolvedPath is the PATH /bin/sh ends with as a login shell through start,
// in the fixture's home.
func resolvedPath(t *testing.T, start startFunc) []string {
	t.Helper()
	return resolvedPathIn(t, start, "/bin/sh")
}

// resolvedPathIn is resolvedPath for shell.
func resolvedPathIn(t *testing.T, start startFunc, shell string) []string {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	out := launchOutputIn(t, start, shell, []string{"HOME=" + home, "PATH=" + DefaultPath}, `printf %s "$PATH"`)
	return strings.Split(out, ":")
}

// appendContents is a line of ~/.profile that appends to PATH a folder named
// for what file holds, or for nothing when it cannot be read. file is expanded
// by the shell.
func appendContents(file string) string {
	return "PATH=\"$PATH:/read-$(cat \"" + file + "\" 2>/dev/null)\"\n"
}

// launchOutput launches /bin/sh as an interactive login shell through start
// with env, as the snapshot does, and answers what command printed between
// the markers. The machine's own profile may print first.
func launchOutput(t *testing.T, start startFunc, env []string, command string) string {
	t.Helper()
	return launchOutputIn(t, start, "/bin/sh", env, command)
}

// launchOutputIn is launchOutput for shell.
func launchOutputIn(t *testing.T, start startFunc, shell string, env []string, command string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	const begin, end = "KUBETAIL_BEGIN\n", "KUBETAIL_END\n"
	out, f := launch(ctx, start, shell, InteractiveLogin("echo KUBETAIL_BEGIN; "+command+"; echo KUBETAIL_END"), env, maxOutputBytes, func(buf []byte, _ int) bool {
		return bytes.Contains(buf, []byte(end))
	})
	require.Nil(t, f)
	_, text, _ := strings.Cut(string(out), begin)
	text, _, _ = strings.Cut(text, end)
	return text
}

// The login shell reads nothing in Kubetail's directories, and does read a file
// beside them, so the script is shown to have run.
func TestTheLoginShellCannotReadKubetailsDirectories(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	var script strings.Builder
	for i, dir := range f.kubetail {
		script.WriteString(appendContents(f.write(t, filepath.Base(dir)+"/secret", "kubetail"+strconv.Itoa(i))))
	}
	script.WriteString(appendContents(f.write(t, "control", "control")))
	f.profile(t, script.String())

	path := resolvedPath(t, f.start(sb, nil))

	assert.Contains(t, path, "/read-control")
	for i := range f.kubetail {
		assert.NotContains(t, path, "/read-kubetail"+strconv.Itoa(i))
	}
}

// The resolution's shell reads nothing on the denied-always list, even
// through a grant of the home, which opens the rest of it.
func TestTheResolutionCannotReadTheNeverList(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	f.profile(t, appendContents(f.write(t, "home/.ssh/id_ed25519", "key"))+appendContents(f.write(t, "home/notes", "notes")))

	path := resolvedPath(t, f.confined(t, sb, f.home))

	assert.Contains(t, path, "/read-notes")
	assert.NotContains(t, path, "/read-key")
}

// The resolution's shell reads its startup file and a granted folder, and
// nothing else of the home or beside it.
func TestTheResolutionReadsOnlyItsStartupAndGrants(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	granted := filepath.Dir(f.write(t, "scripts/env.sh", "granted"))
	f.profile(t, appendContents(filepath.Join(granted, "env.sh"))+appendContents(f.write(t, "home/notes", "notes"))+appendContents(f.write(t, "beside", "beside")))

	path := resolvedPath(t, f.confined(t, sb, granted))

	assert.Contains(t, path, "/read-granted")
	assert.NotContains(t, path, "/read-notes")
	assert.NotContains(t, path, "/read-beside")
	assert.NotContains(t, resolvedPath(t, f.confined(t, sb)), "/read-granted")
}

// A home with no startup file the shell reads is not in its sandbox, so the
// shell starts in its own TMPDIR and still resolves its PATH.
func TestAHomeWithNoStartupFileStillResolves(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)

	assert.NotEmpty(t, resolvedPath(t, f.confined(t, sb)))
}

// The snapshot's shell reads the whole home, the denied-always list included,
// and a granted folder, but nothing else beside them.
func TestTheSnapshotsShellReadsTheHome(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	key := f.write(t, "home/.ssh/id_ed25519", "key")
	granted := f.write(t, "scripts/env.sh", "granted")
	beside := f.write(t, "beside", "beside")
	f.profile(t, "")

	out := launchOutput(t, f.snapshot(t, sb, filepath.Dir(granted)), []string{"HOME=" + f.home},
		"cat '"+key+"' '"+granted+"' '"+beside+"' 2>/dev/null")

	assert.Equal(t, "keygranted", out)
}

// The snapshot reads what the launch reads and the home, and denies nothing
// more; a home that holds other users' homes it leaves to its startup files.
func TestTheSnapshotReadsTheHomeUnlessItHoldsOtherHomes(t *testing.T) {
	home, scripts := t.TempDir(), testutil.GrantableDir(t)
	// It sets HOME, process state, so it stays serial.
	t.Setenv("HOME", home)
	for _, holds := range []bool{false, true} {
		sb := &fakeCommander{
			err:        errors.New("refused"),
			system:     sandbox.System{Files: sandbox.FilePolicy{Read: []string{"/usr"}, Deny: []string{"/usr/var"}}},
			startup:    []string{filepath.Join(home, ".zshrc")},
			holdsHomes: holds,
		}
		startupFolders := func(context.Context) ([]string, error) { return []string{scripts}, nil }
		start, f := snapshotStart(t.Context(), sb, nil, startupFolders, nil, t.TempDir())
		require.Nil(t, f)

		_, _, err := start(t.Context(), "/bin/zsh", nil, nil)
		require.Error(t, err)
		p := sb.runs[0].Policy
		assert.Empty(t, p.Always.Deny)
		assert.Equal(t, []string{"/usr/var"}, p.Files.Deny)
		read := []string{"/usr", filepath.Join(home, ".zshrc"), scripts}
		if !holds {
			read = append(read, home)
		}
		assert.Equal(t, read, p.Files.Read[:len(read)], "holds other homes: %v", holds)
		assert.NotContains(t, p.Files.Read, "/")
	}

	_, f := snapshotStart(t.Context(), &fakeCommander{}, nil, func(context.Context) ([]string, error) { return nil, errors.New("locked") }, nil, t.TempDir())
	require.Equal(t, fault(ReasonGrantsUnread), f)

	// With no home it reads what every run reads and the startup files alone.
	t.Setenv("HOME", "")
	sb := &fakeCommander{err: errors.New("refused"), startup: []string{"/etc/zshrc"}}
	start, f := snapshotStart(t.Context(), sb, nil, nil, nil, t.TempDir())
	require.Nil(t, f)
	_, _, err := start(t.Context(), "/bin/zsh", nil, nil)
	require.Error(t, err)
	assert.Equal(t, "/etc/zshrc", sb.runs[0].Policy.Files.Read[0])
	assert.NotContains(t, sb.runs[0].Policy.Files.Read, home)
}

// What the sandbox refuses to pass is dropped from the shell's environment,
// so the shell still starts.
func TestANeverListVariableIsDropped(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	f.profile(t, "")
	env := []string{"HOME=" + f.home, "SSH_AUTH_SOCK=/tmp/agent.sock", "AWS_PROFILE=work", "ENV=" + f.write(t, "env.sh", ""), "KEPT=yes"}

	out := launchOutput(t, f.start(sb, nil), env, "/usr/bin/env")

	assert.Contains(t, out, "KEPT=yes\n")
	for _, name := range []string{"SSH_AUTH_SOCK=", "AWS_PROFILE=", "ENV="} {
		assert.NotContains(t, "\n"+out, "\n"+name)
	}
}

// recordingCommander builds each run through the real sandbox and keeps the
// Run and the command it built.
type recordingCommander struct {
	sb   *sandbox.Sandbox
	runs []sandbox.Run
	cmds []*exec.Cmd
}

func (r *recordingCommander) Command(ctx context.Context, run sandbox.Run) (*exec.Cmd, error) {
	cmd, err := r.sb.Command(ctx, run)
	r.runs = append(r.runs, run)
	r.cmds = append(r.cmds, cmd)
	return cmd, err
}

// The login shell has no network, so on macOS no trust daemon either: the
// profile names none.
func TestTheLoginShellLooksUpNoTrustDaemon(t *testing.T) {
	f := newFixture(t)
	rec := &recordingCommander{sb: confining(t)}
	f.profile(t, "")

	resolvedPath(t, f.start(rec, nil))

	require.Len(t, rec.runs, 1)
	assert.Zero(t, rec.runs[0].Policy.Network)
	for _, arg := range rec.cmds[0].Args {
		assert.NotContains(t, arg, "com.apple.trustd.agent")
	}
}

// The login shell writes its TMPDIR, and the folder is gone once the shell has
// exited.
func TestTheLoginShellWritesItsScratch(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	f.profile(t, "echo scratch > \"$TMPDIR/f\"\n"+appendContents("$TMPDIR/f"))

	path := resolvedPath(t, f.start(sb, nil))

	assert.Contains(t, path, "/read-scratch")
	t.Run("TestTheLoginShellsScratchIsGone", func(t *testing.T) {
		entries, err := os.ReadDir(f.tmpDir)
		require.NoError(t, err)
		// The sidecar's lock stays for the life of the process.
		entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return !e.IsDir() })
		assert.Empty(t, entries)
	})
}

// The login shell writes nothing in the home.
func TestTheLoginShellCannotWriteTheHome(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	written := filepath.Join(f.home, "written")
	f.profile(t, "echo x > '"+written+"' 2>/dev/null\nPATH=\"$PATH:/marker\"\n")

	path := resolvedPath(t, f.start(sb, nil))

	assert.Contains(t, path, "/marker")
	assert.NoFileExists(t, written)
}

// A profile line that redirects into the read-only home does not end the
// login shell, which a POSIX sh does to a non-interactive one: the shell runs
// interactive, so the resolution keeps what the profile set before it. A POSIX
// sh still abandons the rest of the file, so nothing after it is asserted.
func TestAProfileThatWritesTheHomeStillResolves(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	f.profile(t, "PATH=\"$PATH:/before\"\n: > \"$HOME/.local/state/marker\" 2>/dev/null || true\n")

	path := resolvedPath(t, f.start(sb, nil))

	assert.Contains(t, path, "/before")
	assert.NoDirExists(t, filepath.Join(f.home, ".local"))
}

// The login shell cannot reach a listener on the machine's loopback.
func TestTheLoginShellHasNoNetwork(t *testing.T) {
	sb := confining(t)
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("no /bin/bash to dial with")
	}
	f := newFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan struct{}, 1)
	go func() {
		if conn, err := ln.Accept(); err == nil {
			conn.Close()
			accepted <- struct{}{}
		}
	}()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	f.profile(t, "PATH=\"$PATH:/tried\"\n"+
		"/bin/bash -c 'exec 3<>/dev/tcp/127.0.0.1/"+port+"' 2>/dev/null && PATH=\"$PATH:/connected\"\n")

	path := resolvedPath(t, f.start(sb, nil))

	assert.Contains(t, path, "/tried")
	assert.NotContains(t, path, "/connected")
	assert.Empty(t, accepted)
}

// Launch puts the sandboxed shell in a session of its own, and its kill
// reaches a child the script left behind.
func TestLaunchSetsTheSession(t *testing.T) {
	f := newFixture(t)
	rec := &recordingCommander{sb: confining(t)}
	f.profile(t, "")
	marker := strconv.Itoa(100000 + rand.IntN(900000))

	out := launchOutput(t, f.start(rec, nil), []string{"HOME=" + f.home}, "sleep "+marker+" & echo started")

	assert.Equal(t, "started\n", out)
	require.Len(t, rec.cmds, 1)
	require.NotNil(t, rec.cmds[0].SysProcAttr)
	assert.True(t, rec.cmds[0].SysProcAttr.Setsid)
	require.Eventually(t, func() bool {
		return exec.Command("pgrep", "-f", "sleep "+marker).Run() != nil
	}, testutil.Timeout, 10*time.Millisecond, "the child outlived the kill")
}

// A shell that cannot write its state under a read-only home exits, and the
// launch answers that, within its time.
func TestAShellThatCannotWriteItsStateFallsBack(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	nu := f.write(t, "bin/nu", "#!/bin/sh\n"+
		"mkdir -p \"$HOME/.config/nushell\" 2>/dev/null && : > \"$HOME/.config/nushell/history.txt\" 2>/dev/null || exit 1\n"+
		"echo 'unexpected'\n")
	require.NoError(t, os.Chmod(nu, 0o700))

	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	_, fault := launch(ctx, f.start(sb, nil), nu, []string{"-l"}, []string{"HOME=" + f.home}, maxOutputBytes, func([]byte, int) bool { return false })

	require.NotNil(t, fault)
	assert.Equal(t, ReasonShellExited, fault.Reason)
	assert.Equal(t, 1, fault.ExitCode)
}

// The shell starts with no Azure credential, but keeps AZURE_CONFIG_DIR,
// which says where the user's az keeps its login.
func TestTheShellKeepsAzuresConfigDir(t *testing.T) {
	got := sandboxedEnv([]string{
		"AZURE_CONFIG_DIR=/home/ana/.azure-work", "AZURE_CLIENT_SECRET=s", "ARM_CLIENT_SECRET=s", "KEPT=yes",
	}, "/scratch")
	assert.Equal(t, []string{"AZURE_CONFIG_DIR=/home/ana/.azure-work", "KEPT=yes", "TMPDIR=/scratch"}, got)
}

// The sandboxed shell starts from the process's environment, so a real AWS key
// the user exported stays out of it, though a cloud platform's mount may set
// the same names in a command's run.
func TestTheSandboxedShellDropsAWSCredentials(t *testing.T) {
	env := sandboxedEnv([]string{
		"PATH=/usr/bin", "AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE",
		"AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "AWS_REGION=eu-west-1",
	}, "/tmp/scratch")

	assert.Equal(t, []string{"PATH=/usr/bin", "TMPDIR=/tmp/scratch"}, env)
}

// A startup file that links into a folder of the home loads, and what it
// sources beside its target loads only once that folder is granted. A link
// into a path no run reads loads nothing.
func TestALinkedStartupFileLoadsWithoutItsFolder(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	helper := f.write(t, "home/dotfiles/helper.sh", "PATH=\"$PATH:/helper\"\n")
	linked := f.write(t, "home/dotfiles/profile", "PATH=\"$PATH:/linked\"\n. '"+helper+"' 2>/dev/null\n")
	require.NoError(t, os.Symlink(linked, filepath.Join(f.home, ".profile")))

	path := resolvedPath(t, f.confined(t, sb))
	assert.Contains(t, path, "/linked")
	assert.NotContains(t, path, "/helper")
	assert.Contains(t, resolvedPath(t, f.confined(t, sb, filepath.Dir(helper))), "/helper")

	hidden := f.write(t, "home/.ssh/profile", "PATH=\"$PATH:/hidden\"\n")
	require.NoError(t, os.Remove(filepath.Join(f.home, ".profile")))
	require.NoError(t, os.Symlink(hidden, filepath.Join(f.home, ".profile")))
	assert.NotContains(t, resolvedPath(t, f.confined(t, sb, filepath.Dir(helper))), "/hidden")
}

// A login bash reads the first of its three login files that exists, and
// the sandbox opens each: removing one falls back to the next.
func TestALoginBashReadsItsFirstLoginFile(t *testing.T) {
	sb := confining(t)
	f := newFixture(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash on this machine")
	}
	files := []string{".bash_profile", ".bash_login", ".profile"}
	for _, name := range files {
		f.write(t, "home/"+name, "PATH=\"$PATH:/"+strings.TrimPrefix(name, ".")+"\"\n")
	}

	for i, name := range files {
		path := resolvedPathIn(t, f.confined(t, sb), bash)
		for j, other := range files {
			marker := "/" + strings.TrimPrefix(other, ".")
			if j == i {
				assert.Contains(t, path, marker, "with %s first", name)
			} else {
				assert.NotContains(t, path, marker, "with %s first", name)
			}
		}
		require.NoError(t, os.Remove(filepath.Join(f.home, name)))
	}
}
