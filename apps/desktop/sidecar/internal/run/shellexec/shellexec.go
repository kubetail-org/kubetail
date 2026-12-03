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

// Package shellexec runs a shell once for what it prints, in the sandbox
// where the machine has one: it reads the shell's stdout until the caller says
// the answer is complete, then kills the shell's session. Its callers run the
// shell as a login shell, to read what the user's startup files set.
package shellexec

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"syscall"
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
	// A start that failed: the TMPDIR, or the sandbox's policy.
	ReasonNoScratch      = "no scratch"
	ReasonSandboxRefused = "sandbox refused"
	// A start that was never built, for want of the home's denials or of
	// the user's folder grants.
	ReasonNoHome       = "no home folder"
	ReasonGrantsUnread = "folder grants not read"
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

// A startFunc builds the command that runs the login shell, and a cleanup
// launch calls once the shell has exited. The command's Env is never nil, and
// its SysProcAttr is unset: launch sets it.
type startFunc func(ctx context.Context, name string, args, env []string) (cmd *exec.Cmd, cleanup func(), err error)

// launch runs shell with args in env, through start, and returns its stdout as
// read up to the moment done says it is complete. done is handed the whole read
// so far and where the latest read began. Each of the shell's two streams is
// capped at limit. The deadline is ctx's, and the shell's session is killed and
// reaped before launch returns, whatever happened.
func launch(ctx context.Context, start startFunc, shell string, args, env []string, limit int, done func(buf []byte, from int) bool) ([]byte, *Fault) {
	cmd, cleanup, err := start(ctx, shell, args, env)
	if err != nil {
		return nil, startFault(ctx, err)
	}
	defer cleanup()
	// nil stdin is /dev/null: a startup file that reads it gets EOF, not a hang.
	cmd.Stdin = nil
	cmd.SysProcAttr = shellProcAttr()

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fault(ReasonNoShell)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fault(ReasonNoShell)
	}
	if err := cmd.Start(); err != nil {
		return nil, fault(ReasonNoShell)
	}

	// Buffered to each goroutine's send, so neither blocks after launch returns.
	results := make(chan outcome, 2)
	go func() { results <- readMarked(stdout, limit, done) }()
	go func() {
		// Draining stderr at all is what keeps a chatty startup file from
		// filling the pipe and blocking the shell forever. The bytes are never
		// read back: shell output must not reach a log line.
		if overflowed(stderr, limit) {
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
	// ignores this. Wait then closes our pipe ends, which unblocks the reader
	// goroutines even if a grandchild that left the group keeps the far ends open.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	code := exitCode(cmd.Wait())

	if res.reason == "" {
		return res.out, nil
	}
	// The shell's status gates only when nothing usable was captured, and a
	// nonzero one names the failure better than the empty output it caused.
	if res.reason == ReasonBadOutput && code > 0 {
		res.reason = ReasonShellExited
	}
	return nil, &Fault{Reason: res.reason, ExitCode: code}
}

// startFault is the Fault of a start that failed. Any failure once ctx has
// ended is a shell that ran out of time: a sandbox answers ctx's error when the
// deadline passes while it builds the run.
func startFault(ctx context.Context, err error) *Fault {
	switch {
	case ctx.Err() != nil:
		return fault(ReasonTimeout)
	case errors.Is(err, errNoScratch):
		return fault(ReasonNoScratch)
	case errors.Is(err, errReadsTimeout):
		return fault(ReasonTimeout)
	}
	return fault(ReasonSandboxRefused)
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
