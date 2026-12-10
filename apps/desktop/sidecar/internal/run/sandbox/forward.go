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

// The forwarder, kubetail-sidecar sandbox-init: a sandboxed run's first process.
// It listens on loopback where the run's kubeconfig points, relays each
// connection to the run's socket, and runs the shell as its child. It reads
// nothing it relays and checks nothing: every check is the proxy's. Relaying
// and running the child are forward_unix.go; Windows has no sandbox and
// refuses in forward_windows.go.
package sandbox

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
)

// initSubcommand is the subcommand that makes this executable a run's forwarder.
const initSubcommand = "sandbox-init"

// ForwarderArgs is the forwarder's command line for relay r, after the
// executable: initSubcommand, where r has a socket the socket and either its
// listener on listenerFD or its port, and the -- the child's command follows.
// The zero Relay relays nothing.
func ForwarderArgs(r Relay) []string {
	args := []string{initSubcommand}
	if r.Socket != "" {
		args = append(args, "--socket", r.Socket)
		if r.Listener != nil {
			args = append(args, listenerFlag, strconv.Itoa(listenerFD))
		} else {
			args = append(args, "--port", strconv.Itoa(r.Port))
		}
	}
	return append(args, "--")
}

// OutsideArgs is the forwarder's command line, after the executable, for a
// command outside the sandbox: initSubcommand, the control pipe's read end on
// ControlFD and the started pipe's write end on StartedFD, the directory dir
// unless it is empty, and the -- the command follows. internal/run/outside is
// its one caller.
func OutsideArgs(dir string) []string {
	args := []string{initSubcommand, controlFlag, strconv.Itoa(ControlFD), startedFlag, strconv.Itoa(StartedFD)}
	if dir != "" {
		args = append(args, dirFlag, dir)
	}
	return append(args, "--")
}

// InitFailed is the forwarder's or the shell launcher's own failure, clear of
// the shell's 126 and 127. A command can exit 125 itself, so the subcommand's
// line on stderr is what tells the two apart.
const InitFailed = 125

// initArgs is sandbox-init's command line.
type initArgs struct {
	socket string // the run's proxy socket, empty for a run with no cluster
	port   int    // the loopback port to listen on, beside socket
	// listener is the descriptor of a listener the forwarder inherits and
	// accepts on in place of port, -1 for none.
	listener int
	// stderrOnStdin is set under sandbox-pasta, which passes the run's stderr
	// on stdin.
	stderrOnStdin bool
	// control and started are a command outside the sandbox's pipes
	// (initOutside), -1 for none.
	control, started int
	lifeline         int      // the lifeline's descriptor, -1 for none
	dir              string   // the child's directory, empty for the forwarder's
	argv             []string // the command to run as the child
}

// lifelineFlag names the descriptor the lifeline (Sandbox.lifeline) arrives
// on: lifelineFD, the first of exec.Cmd.ExtraFiles.
const (
	lifelineFlag = "--lifeline"
	lifelineFD   = 3
)

// listenerFlag names the descriptor a relay's listener arrives on:
// listenerFD, the second of exec.Cmd.ExtraFiles, after the lifeline's slot.
const (
	listenerFlag = "--listener"
	listenerFD   = 4
)

// stderrOnStdinFlag is the flag that sets initArgs.stderrOnStdin.
const stderrOnStdinFlag = "--stderr-on-stdin"

// controlFlag and startedFlag name the descriptors a command outside the
// sandbox's pipes arrive on: ControlFD and StartedFD, the first and second of
// exec.Cmd.ExtraFiles.
const (
	controlFlag = "--control"
	ControlFD   = 3
	startedFlag = "--started"
	StartedFD   = 4
)

// ControlStop and ControlKill are what the control pipe carries: a stop
// (SIGTERM) and a kill (SIGKILL) of the command's group. Its EOF is a kill.
const (
	ControlStop = 's'
	ControlKill = 'k'
)

// runStarted is what sandbox-init writes on the stderr sandbox-pasta gave
// pasta once it holds the run's own: pasta's and bwrap's output before it is
// theirs, and the run has started.
const runStarted = "\x00sandbox-init: started\x00"

// dirFlag names the child's directory, which the forwarder changes into for
// it, so a stalled mount holds the forwarder and never a fork of the sidecar.
const dirFlag = "--dir"

// parseInitArgs reads [--stderr-on-stdin] [--lifeline <fd>] [--control <fd>
// --started <fd>] [--dir <path>] [--socket <path> (--port <n> | --listener
// <fd>)] -- <argv…>, a socket with one of the two or neither; flag stops at the
// --, so argv is never read as flags.
func parseInitArgs(args []string) (initArgs, error) {
	var a initArgs
	fs := flag.NewFlagSet(initSubcommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&a.socket, "socket", "", "")
	fs.IntVar(&a.port, "port", 0, "")
	fs.IntVar(&a.listener, listenerFlag[2:], -1, "")
	fs.BoolVar(&a.stderrOnStdin, stderrOnStdinFlag[2:], false, "")
	fs.IntVar(&a.control, controlFlag[2:], -1, "")
	fs.IntVar(&a.started, startedFlag[2:], -1, "")
	lifelineVar(fs, &a.lifeline)
	fs.StringVar(&a.dir, dirFlag[2:], "", "")
	if err := fs.Parse(args); err != nil {
		return initArgs{}, err
	}
	if err := checkLifeline(fs, a.lifeline); err != nil {
		return initArgs{}, err
	}
	a.argv = fs.Args()
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	hasPort, hasListener := set["port"], set[listenerFlag[2:]]
	switch {
	case a.socket == "" && (set["socket"] || hasPort || hasListener):
		return initArgs{}, errors.New("no --socket")
	case hasPort && hasListener:
		return initArgs{}, errors.New("both --port and --listener")
	case hasListener && (a.listener < 3 || a.listener == a.lifeline):
		return initArgs{}, errors.New("no --listener above the standard streams and apart from the lifeline")
	case a.socket != "" && !hasListener && (a.port < 1 || a.port > 65535):
		return initArgs{}, errors.New("no --port from 1 to 65535")
	case set[controlFlag[2:]] != set[startedFlag[2:]]:
		return initArgs{}, errors.New("--control without --started, or --started without --control")
	case set[controlFlag[2:]] && (a.control < 3 || a.started < 3 || a.control == a.started):
		return initArgs{}, errors.New("no --control and --started above the standard streams and apart")
	case set[dirFlag[2:]] && !filepath.IsAbs(a.dir):
		return initArgs{}, errors.New("no absolute --dir")
	case len(a.argv) == 0:
		return initArgs{}, errors.New("no command")
	}
	return a, nil
}

// lifelineVar binds --lifeline in fs to fd, -1 when absent.
func lifelineVar(fs *flag.FlagSet, fd *int) {
	fs.IntVar(fd, lifelineFlag[2:], -1, "")
}

// checkLifeline is --lifeline's check once fs parsed: given, it names a
// descriptor above the standard streams.
func checkLifeline(fs *flag.FlagSet, fd int) error {
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == lifelineFlag[2:] })
	if given && fd < 3 {
		return errors.New("no --lifeline above the standard streams")
	}
	return nil
}

// count reads a limit: a non-negative decimal integer.
func count(v string) (int, error) {
	n, err := strconv.Atoi(v)
	if err == nil && n < 0 {
		err = fmt.Errorf("negative: %d", n)
	}
	return n, err
}

// fail writes the subcommand's one line on stderr, which is the run's output,
// so the model reads why, and answers InitFailed.
func fail(stderr io.Writer, command, what string, err error) int {
	fmt.Fprintf(stderr, "%s: %s: %v\n", command, what, err)
	return InitFailed
}
