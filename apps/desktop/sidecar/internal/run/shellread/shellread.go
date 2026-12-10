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

// Package shellread runs a shell once for what it prints, outside the sandbox
// but under its forwarder's lifeline, so the shell ends with the sidecar: it
// reads the shell's stdout until the caller says the answer is complete, then
// kills the shell's process group. Its callers run the shell as a login shell,
// to read what the user's startup files set, with the access the user's
// terminal gives the same files.
package shellread

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// The fixed fallback reasons. They are the whole vocabulary of the warning line —
// short and closed on purpose, because the log must never carry PATH, shell
// output, or any other environment value.
const (
	ReasonNoShell     = "no shell"
	ReasonShellExited = "shell exited"
	ReasonBadOutput   = "bad output"
	ReasonOutputLimit = "output limit"
	ReasonTimeout     = "timeout"
	ReasonNoHome      = "no home folder"
)

// Fault is a failed run, carrying exactly what the caller may log.
type Fault struct {
	Reason string
	// ExitCode is -1 when the shell never ran, or never exited on its own.
	ExitCode int
}

// Error is the reason alone, so the message is as safe to log as the Fault.
func (f *Fault) Error() string { return f.Reason }

func fault(reason string) *Fault { return &Fault{Reason: reason, ExitCode: -1} }

// outcome is what one of the reader goroutines concluded. reason is empty on
// success, and is one of the fixed fallback reasons otherwise.
type outcome struct {
	out    []byte
	reason string
}

// InteractiveLogin is the arguments that run command in an interactive login
// shell, so the shell reads the startup files where a user sets PATH. The
// flags are separate because fish does not cluster them.
func InteractiveLogin(command string) []string {
	return []string{"-i", "-l", "-c", command}
}

// A Command is one run of a shell.
type Command struct {
	Shell string
	Args  []string
	Env   []string
	// Limit caps each of the shell's two streams.
	Limit int
	// Done reports whether the stdout read so far is complete. It is handed
	// the whole read and where the latest read began.
	Done func(buf []byte, from int) bool
}

// Read runs c in the home, in c.Env alone, and returns its stdout as read up to
// the moment c.Done says it is complete. The deadline is ctx's, the start
// included: a ctx already ended starts no shell, and a start that outlasts it
// is answered at once. The shell's process group is killed and the shell
// reaped, before Read returns or, for a start that outlasted the deadline, once
// it starts; a process a startup file moved out of the group (setsid, set -m)
// outlives it.
func Read(ctx context.Context, c Command) ([]byte, *Fault) {
	return read(ctx, c, (*exec.Cmd).Start)
}

// read is Read with the command's start, which a test stalls.
func read(ctx context.Context, c Command, start func(*exec.Cmd) error) ([]byte, *Fault) {
	// Without an absolute home the shell would start in the sidecar's working
	// directory, and a startup file's relative paths would land there.
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, fault(ReasonNoHome)
	}
	sh, f := startBounded(ctx, c, home, start)
	if f != nil {
		return nil, f
	}
	cmd, stdout, stderr := sh.cmd, sh.stdout, sh.stderr
	defer stdout.Close()
	defer stderr.Close()

	// Buffered to each goroutine's send, so neither blocks after Read returns.
	results := make(chan outcome, 2)
	go func() { results <- readMarked(stdout, c.Limit, c.Done) }()
	go func() {
		// Draining stderr at all is what keeps a chatty startup file from
		// filling the pipe and blocking the shell forever. The bytes are never
		// read back: shell output must not reach a log line.
		if overflowed(stderr, c.Limit) {
			results <- outcome{reason: ReasonOutputLimit}
		}
	}()

	var res outcome
	select {
	case res = <-results:
	case <-ctx.Done():
		res = outcome{reason: ReasonTimeout}
	}
	if res.reason != "" {
		// An answer already in hand outranks a drain failure or a deadline
		// that raced it: it is complete either way.
		select {
		case other := <-results: // coverage:ignore only an answer landing between a drain failure or the deadline and this check reaches it
			if other.reason == "" {
				res = other
			}
		default:
		}
	}

	// Unconditional, so a shell still running — or a grandchild holding stdout
	// open — cannot outlive the call or extend it. A group that already exited
	// ignores this. The deferred closes of the read ends then unblock the reader
	// goroutines even if a grandchild that left the group keeps the far ends open.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	code := exitCode(cmd.Wait())

	if res.reason == "" {
		return res.out, nil
	}
	// The shell's status gates only when nothing usable was captured, and a
	// nonzero one names the failure better than the empty output it caused.
	switch {
	case res.reason != ReasonBadOutput:
	case code == sandbox.InitFailed:
		// The forwarder's own failure: the shell never started, or (rarely)
		// it exited 125 itself.
		res.reason = ReasonNoShell
	case code > 0:
		res.reason = ReasonShellExited
	}
	return nil, &Fault{Reason: res.reason, ExitCode: code}
}

// startBounded starts the shell in the pool of bounded calls: the lookup of
// the shell and the forwarder's change into the home can stall on a mount, and
// a start left behind holds a slot, not a thread of its own. A shell that
// starts after the deadline is ended by whichever of the start and this call
// finishes last.
func startBounded(ctx context.Context, c Command, home string, start func(*exec.Cmd) error) (*shell, *Fault) {
	var (
		mu        sync.Mutex
		abandoned bool
		late      *shell
	)
	sh, err := sandbox.Bounded(ctx, func() (*shell, error) {
		sh, err := startShell(ctx, c, home, start)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err != nil:
		case abandoned:
			sh.end()
		default:
			late = sh
		}
		return sh, err
	})
	if err == nil {
		return sh, nil
	}
	if ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
		return nil, fault(ReasonNoShell)
	}
	mu.Lock()
	defer mu.Unlock()
	abandoned = true
	if late != nil { // coverage:ignore only a start finishing as the deadline passes reaches it
		// Not waited for: the forwarder may sit in a stalled lookup of the
		// shell, where the kill waits for the mount.
		go late.end()
	}
	return nil, fault(ReasonTimeout)
}

// shell is a started shell and the read ends of its stdout and stderr.
type shell struct {
	cmd            *exec.Cmd
	stdout, stderr *os.File
}

// end kills the shell's process group, reaps the shell and closes the read
// ends.
func (sh *shell) end() {
	_ = syscall.Kill(-sh.cmd.Process.Pid, syscall.SIGKILL)
	_ = sh.cmd.Wait()
	_ = sh.stdout.Close()
	_ = sh.stderr.Close()
}

// startShell starts c in home under the forwarder, with its stdout and stderr
// on pipes of their own, unless ctx ended while the shell was looked up. It
// closes every descriptor it made on failure.
func startShell(ctx context.Context, c Command, home string, start func(*exec.Cmd) error) (*shell, error) {
	// The forwarder would start for a shell that is missing, and answer its
	// own failure as the shell's exit.
	if _, err := exec.LookPath(c.Shell); err != nil {
		return nil, err
	}
	cmd, err := sandbox.Unconfined(home, c.Shell, c.Args...)
	if err != nil { // coverage:ignore only a failed pipe(2) or an unknown executable reaches it
		return nil, err
	}
	// Our own pipes, not StdoutPipe's, so every return closes what it made.
	stdout, stdoutW, err := os.Pipe()
	if err != nil { // coverage:ignore only a failed pipe(2) reaches it
		return nil, err
	}
	stderr, stderrW, err := os.Pipe()
	if err != nil { // coverage:ignore only a failed pipe(2) reaches it
		_ = stdout.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	// Never nil, which exec reads as the process's environment.
	cmd.Env = append([]string{}, c.Env...)
	// Stdin stays nil, which is /dev/null: a startup file that reads it gets
	// EOF, not a hang.
	cmd.Stdout, cmd.Stderr = stdoutW, stderrW
	cmd.SysProcAttr = shellProcAttr()
	err = ctx.Err()
	if err == nil {
		err = start(cmd)
	}
	// The shell holds its own copies of the write ends, if it started.
	_ = stdoutW.Close()
	_ = stderrW.Close()
	if err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	return &shell{cmd: cmd, stdout: stdout, stderr: stderr}, nil
}

// shellProcAttr puts the shell in a session of its own. One kill then reaches
// whatever the startup files spawned, and — a session leader starting with none —
// the shell has no controlling terminal to contend for. Sharing ours is what
// hangs: an interactive shell in a background process group is stopped by SIGTTIN
// the first time it touches the tty, and the answer never comes. A GUI launch has
// no terminal to inherit, so only a run from one is affected.
func shellProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// readMarked reads r until done says it holds a complete answer, it exceeds
// limit, or it ends. Stopping at done is the point: waiting for EOF would hand a
// startup file that backgrounds a daemon the power to stall every launch.
func readMarked(r io.Reader, limit int, done func([]byte, int) bool) outcome {
	buf := make([]byte, 0, 4096)
	chunk := make([]byte, 4096)
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			from := len(buf)
			buf = append(buf, chunk[:n]...)
			// Only the bytes within the cap can end the answer: the read that
			// brings the closing marker can also bring output past it.
			within := buf[:min(len(buf), limit)]
			if done(within, from) {
				return outcome{out: within}
			}
			if len(buf) > limit {
				return outcome{reason: ReasonOutputLimit}
			}
		}
		if err != nil {
			return outcome{reason: ReasonBadOutput}
		}
	}
}

// overflowed discards r, reporting whether it ran past limit.
func overflowed(r io.Reader, limit int) bool {
	n, _ := io.Copy(io.Discard, io.LimitReader(r, int64(limit)+1))
	return n > int64(limit)
}

// exitCode returns the shell's status, or -1 when it never exited on its own —
// including the kill above, which is why a success never consults it.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}
	return -1
}
