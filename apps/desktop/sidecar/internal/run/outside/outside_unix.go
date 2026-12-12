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

package outside

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Cmd is a command outside the sandbox, under its forwarder. The
// command runs in a process group of its own; the forwarder kills the group
// once the command exits, once ctx ends, and once this process ends, even by
// SIGKILL. Stop and Kill reach the group through the forwarder's control pipe:
// only the forwarder knows the group is still the command's.
//
// Run it only through Cmd's own Start or StartContext, then Wait, never
// exec.Cmd's: Start makes the forwarder's pipes, and returns once the command
// has started, with the forwarder's reason when it could not. WaitDelay
// bounds only the copy of the output a descendant that left the group holds,
// as ctx ending does: unlike exec.Cmd's, it never kills the forwarder, which
// alone can end the group.
type Cmd struct {
	*exec.Cmd
	ctx     context.Context
	control *os.File // the control pipe's write end, from Start
	started *os.File // the started pipe's read end, from Start

	waitDelay time.Duration // the exec.Cmd's, taken at Start
	copies    []*outputCopy

	exitedFirst bool // the forwarder said the command exited before a stop or kill reached it

	failed chan struct{} // closed once a failed start's forwarder is reaped
}

// outputCopy is the copy of Stdout or Stderr off a pipe of Cmd's own.
type outputCopy struct {
	r    *os.File
	done chan struct{} // closed once the copy ends, r closed
	err  error         // the copy's, set before done closes
}

// Command is the command that runs name with args in dir, "" for the
// sidecar's own, or the error looking name up.
//
// A caller replacing SysProcAttr keeps the forwarder in a group of its own
// (Setpgid or Setsid), apart from the sidecar's terminal signals. It leaves
// Dir unset: the forwarder changes into dir. The Env and standard streams it
// sets are the command's; Stdin is nil or a file, since a reader's copy has no
// bound on the wait. The command's core size is zero.
func Command(ctx context.Context, dir, name string, args ...string) (*Cmd, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil { // coverage:ignore the kernel always knows a running process's own executable
		return nil, err
	}
	cmd := exec.CommandContext(ctx, self, append(append(forwarderArgs(dir), path), args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c := &Cmd{Cmd: cmd, ctx: ctx}
	cmd.Cancel = c.Kill
	return c, nil
}

// Start starts the forwarder and returns once it has started the command. A
// command the forwarder cannot start is the forwarder's line as an error.
// The command's ctx ending first runs its Cancel, once however many see the
// end, or Kill when it has none, and Start still waits for the forwarder's
// answer: a command that started is started.
// After an error the caller calls nothing on c but Wait, which waits for the
// forwarder's reap and returns nil.
func (c *Cmd) Start() error { return c.StartContext(context.Background()) }

// StartContext is Start with ctx, too, bounding the start alone: a start ctx
// outlasts is ctx's error, at once, and the command is killed, and its
// forwarder reaped, once it has started.
func (c *Cmd) StartContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.waitDelay, c.Cmd.WaitDelay = c.Cmd.WaitDelay, 0
	// The start and exec can both see the command's ctx end: one call of a
	// Cancel that records a stop, its answer shared.
	if c.Cancel != nil {
		c.Cancel = sync.OnceValue(c.Cancel)
	}
	theirs, err := c.pipe()
	if err == nil {
		err = c.Cmd.Start()
	}
	// The forwarder has its own copies.
	for _, f := range theirs {
		_ = f.Close()
	}
	if err != nil {
		_ = c.control.Close()
		_ = c.started.Close()
		// Each copy ends with the write end closed above.
		c.joinCopies()
		return err
	}
	// The forwarder answers once it writes or ends, which a start held in an
	// exec on a stalled mount puts off. A started command's zero byte leaves
	// the pipe open for what its exit writes, which wait reads.
	read := make(chan []byte, 1)
	go func() {
		b := make([]byte, 1)
		n, _ := c.started.Read(b)
		if n == 1 && b[0] == 0 {
			read <- b
			return
		}
		rest, _ := io.ReadAll(c.started)
		read <- append(b[:n], rest...)
	}()
	var line []byte
	var cut error
	select {
	case line = <-read:
	case <-ctx.Done():
		cut = ctx.Err()
	case <-c.ctx.Done():
		c.cancelStart()
		select {
		case line = <-read:
		case <-ctx.Done(): // coverage:ignore only a start ctx ending after the command's reaches it
			cut = ctx.Err()
		}
	}
	if cut != nil {
		// An answer already read outranks the end that came with it.
		select {
		case line = <-read: // coverage:ignore only an answer read as ctx ends reaches it
		default:
			return c.abandon(read, cut)
		}
	}
	if string(line) == "\x00" {
		return nil
	}
	err = c.wait()
	c.failed = make(chan struct{})
	close(c.failed)
	if len(line) > 0 {
		return errors.New(strings.TrimSpace(string(line)))
	}
	// A forwarder that ended with no line was killed: by ctx, if it ended.
	return cmp.Or(ctx.Err(), c.ctx.Err(), err)
}

// cancelStart ends a start the command's ctx outlasted through the caller's
// Cancel, which can record the stop: exec's own call can come once the
// forwarder has exited, or not at all. With no Cancel it kills the command.
func (c *Cmd) cancelStart() {
	if c.Cancel != nil {
		_ = c.Cancel()
		return
	}
	_ = c.Kill()
}

// abandon answers err for a start ctx outlasted, and leaves the forwarder to
// end: the kill reaches the command once its pid is known, and the forwarder
// is reaped once it exits. The output's copies end first, so nothing writes
// to the caller's writers once Start has returned.
func (c *Cmd) abandon(read <-chan []byte, err error) error {
	_ = c.Kill()
	for _, cp := range c.copies {
		_ = cp.r.Close()
	}
	c.joinCopies()
	c.failed = make(chan struct{})
	go func() {
		<-read
		_ = c.wait()
		close(c.failed)
	}()
	return err
}

// joinCopies waits for every copy of the output to end.
func (c *Cmd) joinCopies() {
	for _, cp := range c.copies {
		<-cp.done
	}
}

// pipe makes the control and started pipes and, where Stdout or Stderr is a
// writer other than a file, a pipe of Cmd's own copied to the writer, so exec
// has no copy to wait for. It answers the ends the forwarder inherits.
func (c *Cmd) pipe() ([]*os.File, error) {
	controlR, controlW, err := os.Pipe()
	if err != nil { // coverage:ignore only a failed pipe(2) reaches it
		return nil, err
	}
	c.control = controlW
	startedR, startedW, err := os.Pipe()
	if err != nil { // coverage:ignore only a failed pipe(2) reaches it
		return []*os.File{controlR}, err
	}
	c.started = startedR
	// In the order controlFD and startedFD name.
	c.ExtraFiles = []*os.File{controlR, startedW}
	theirs := []*os.File{controlR, startedW}

	same := c.Stdout != nil && sameWriter(c.Stdout, c.Stderr)
	for _, w := range []*io.Writer{&c.Stdout, &c.Stderr} {
		if *w == nil {
			continue
		}
		if _, ok := (*w).(*os.File); ok {
			continue
		}
		if w == &c.Stderr && same {
			// One pipe for both, as exec makes.
			c.Stderr = c.Stdout
			continue
		}
		r, pw, err := os.Pipe()
		if err != nil { // coverage:ignore only a failed pipe(2) reaches it
			return theirs, err
		}
		cp := &outputCopy{r: r, done: make(chan struct{})}
		go func(dst io.Writer) {
			_, cp.err = io.Copy(dst, r)
			// A writer the copy gave up on gets EPIPE, not a full pipe.
			_ = r.Close()
			close(cp.done)
		}(*w)
		*w = pw
		theirs = append(theirs, pw)
		c.copies = append(c.copies, cp)
	}
	return theirs, nil
}

// sameWriter is a == b, false where the two cannot be compared, as exec reads
// them.
func sameWriter(a, b io.Writer) (same bool) {
	defer func() { _ = recover() }()
	return a == b
}

// Run starts the command and waits for it.
func (c *Cmd) Run() error {
	if err := c.Start(); err != nil {
		return err
	}
	return c.Wait()
}

// CombinedOutput runs the command and answers its stdout and stderr, through
// Start: exec's would start the forwarder with none of its pipes.
func (c *Cmd) CombinedOutput() ([]byte, error) {
	if c.Stdout != nil {
		return nil, errors.New("exec: Stdout already set")
	}
	if c.Stderr != nil {
		return nil, errors.New("exec: Stderr already set")
	}
	var out bytes.Buffer
	c.Stdout = &out
	c.Stderr = &out
	err := c.Run()
	return out.Bytes(), err
}

// Output runs the command and answers its stdout.
func (c *Cmd) Output() ([]byte, error) {
	if c.Stdout != nil {
		return nil, errors.New("exec: Stdout already set")
	}
	var out bytes.Buffer
	c.Stdout = &out
	err := c.Run()
	return out.Bytes(), err
}

// Wait waits for the forwarder, as exec.Cmd.Wait does, closes the control
// pipe, then waits for the output's copies. Its error is the forwarder's,
// else a copy's. After a start ctx outlasted, it waits for the forwarder's
// reap and answers nil.
func (c *Cmd) Wait() error {
	if c.failed != nil {
		<-c.failed
		return nil
	}
	return c.wait()
}

// wait is Wait's. The forwarder gone, the started pipe holds all it will.
func (c *Cmd) wait() error {
	err := c.Cmd.Wait()
	exit, _ := io.ReadAll(c.started)
	_ = c.started.Close()
	c.exitedFirst = len(exit) == 1 && exit[0] == exitedFirst
	_ = c.control.Close()
	if drained := c.drain(); err == nil {
		err = drained
	}
	return err
}

// drain waits for the output's copies, and answers the first one's error. A
// descendant that left the group can hold the output open: past WaitDelay,
// when set, or once ctx has ended, drain closes the copies' pipes and answers
// exec.ErrWaitDelay or ctx's error.
func (c *Cmd) drain() error {
	if len(c.copies) == 0 {
		return nil
	}
	all := make(chan struct{})
	go func() {
		for _, cp := range c.copies {
			<-cp.done
		}
		close(all)
	}()
	var timeout <-chan time.Time
	if c.waitDelay > 0 {
		timer := time.NewTimer(c.waitDelay)
		defer timer.Stop()
		timeout = timer.C
	}
	var cut error
	select {
	case <-all:
	case <-timeout:
		cut = exec.ErrWaitDelay
	case <-c.ctx.Done():
		cut = c.ctx.Err()
	}
	if cut != nil {
		// Copies done as ctx ended are not cut short.
		select {
		case <-all: // coverage:ignore only copies ending as ctx ends reach it, by timing
			cut = nil
		default:
		}
	}
	if cut != nil {
		for _, cp := range c.copies {
			_ = cp.r.Close()
		}
		<-all
		return cut
	}
	for _, cp := range c.copies {
		if cp.err != nil {
			return cp.err
		}
	}
	return nil
}

// ExitedFirst reports whether the command had exited when its forwarder took
// the first Stop or Kill, or exited with none: a stop sent as it exits signals
// only what it left in its group. Read it once Wait has returned. It is false
// when the forwarder never said, as when it was killed itself.
func (c *Cmd) ExitedFirst() bool { return c.exitedFirst }

// Stop asks the forwarder to send SIGTERM to the command's group.
func (c *Cmd) Stop() error { return c.send(controlStop) }

// Kill asks the forwarder to kill the command's group. It is the command's
// Cancel.
func (c *Cmd) Kill() error { return c.send(controlKill) }

// send writes b on the control pipe. A pipe Wait closed, or one with no
// forwarder left to read it, is os.ErrProcessDone, so a cancel that comes
// once the forwarder has exited leaves its exit status standing.
func (c *Cmd) send(b byte) error {
	if _, err := c.control.Write([]byte{b}); err != nil {
		return os.ErrProcessDone
	}
	return nil
}
