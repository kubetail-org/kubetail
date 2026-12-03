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

//go:build linux && (amd64 || arm64)

// The prototype observer for issue #1928, step 1: it runs the login shell
// under the restricted read policy ordinary commands get, and reports each
// path the shell or a process under it looked up that the sandbox hid. A
// seccomp filter that returns SECCOMP_RET_USER_NOTIF for every path lookup is
// stacked over sandbox-shell's own, and this process answers each
// notification with SECCOMP_USER_NOTIF_FLAG_CONTINUE once it has read the
// path out of the caller's memory and checked it in the caller's root.

package loginshell

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
)

// observeCommand makes this binary the observed shell's launcher, between
// sandbox-shell and the shell: it stacks the lookup filter, hands its
// listener out on listenerFD and execs the shell.
const observeCommand = "loginshell-observe"

// listenerFD is the run's descriptor after the lifeline's, where the
// launcher finds the socket it sends the listener over.
const listenerFD = 4

// openatCommand opens a name relative to a folder's descriptor, given
// `<folder> <name>`: a lookup no shell builtin makes.
const openatCommand = "loginshell-openat"

func init() {
	testHelpers[observeCommand] = observeMain
	testHelpers[openatCommand] = openatMain
}

// openatMain opens args[1] relative to args[0]'s descriptor. Whether the name
// is there is the observer's to see, so it answers 0 either way.
func openatMain(args []string) int {
	dir, err := unix.Open(args[0], unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0
	}
	if fd, err := unix.Openat(dir, args[1], unix.O_RDONLY|unix.O_CLOEXEC, 0); err == nil {
		_ = unix.Close(fd)
	}
	_ = unix.Close(dir)
	return 0
}

// noArg marks a lookupCall argument the syscall does not have.
const noArg = -1

// lookupCall is a syscall that looks a path up, and which of its arguments
// hold the folder descriptor, the path, the open flags, openat2's open_how
// and execve's environment.
type lookupCall struct {
	nr                            uint32
	dirfd, path, flags, how, envp int
}

// lookupCalls is every syscall the filter reports, on this architecture.
var lookupCalls = append([]lookupCall{
	{nr: unix.SYS_OPENAT, dirfd: 0, path: 1, flags: 2, how: noArg, envp: noArg},
	{nr: unix.SYS_OPENAT2, dirfd: 0, path: 1, flags: noArg, how: 2, envp: noArg},
	{nr: unix.SYS_NEWFSTATAT, dirfd: 0, path: 1, flags: noArg, how: noArg, envp: noArg},
	{nr: unix.SYS_STATX, dirfd: 0, path: 1, flags: noArg, how: noArg, envp: noArg},
	{nr: unix.SYS_FACCESSAT, dirfd: 0, path: 1, flags: noArg, how: noArg, envp: noArg},
	{nr: unix.SYS_FACCESSAT2, dirfd: 0, path: 1, flags: noArg, how: noArg, envp: noArg},
	{nr: unix.SYS_EXECVE, dirfd: noArg, path: 0, flags: noArg, how: noArg, envp: 2},
	{nr: unix.SYS_EXECVEAT, dirfd: 0, path: 1, flags: noArg, how: noArg, envp: 3},
}, archLookupCalls...)

// The kernel's seccomp_data, seccomp_notif and seccomp_notif_resp, which
// golang.org/x/sys does not define.
type seccompData struct {
	Nr   int32
	Arch uint32
	IP   uint64
	Args [6]uint64
}

type seccompNotif struct {
	ID    uint64
	Pid   uint32
	Flags uint32
	Data  seccompData
}

type seccompNotifResp struct {
	ID    uint64
	Val   int64
	Error int32
	Flags uint32
}

// lookupFilter answers SECCOMP_RET_USER_NOTIF for each of lookupCalls and
// allows everything else, leaving every refusal to sandbox-shell's filter,
// which the kernel runs as well and whose stricter answer wins.
func lookupFilter() []bpf.Instruction {
	allow := bpf.RetConstant{Val: unix.SECCOMP_RET_ALLOW}
	prog := []bpf.Instruction{
		bpf.LoadAbsolute{Off: 4, Size: 4},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: observedArch, SkipTrue: 1},
		allow,
		bpf.LoadAbsolute{Off: 0, Size: 4},
	}
	for _, c := range lookupCalls {
		prog = append(prog, bpf.JumpIf{Cond: bpf.JumpEqual, Val: c.nr, SkipFalse: 1}, bpf.RetConstant{Val: unix.SECCOMP_RET_USER_NOTIF})
	}
	return append(prog, allow)
}

// observeMain is the launcher, given `-- <shell> <args…>`. sandbox-shell has
// set no_new_privs already, and exec keeps it.
func observeMain(args []string) int {
	if len(args) < 2 || args[0] != "--" {
		fmt.Fprintln(os.Stderr, "observe: no command after --")
		return 125
	}
	raw, err := bpf.Assemble(lookupFilter())
	if err != nil {
		fmt.Fprintln(os.Stderr, "observe:", err)
		return 125
	}
	filters := make([]unix.SockFilter, len(raw))
	for i, r := range raw {
		filters[i] = unix.SockFilter{Code: r.Op, Jt: r.Jt, Jf: r.Jf, K: r.K}
	}
	// The filter holds this thread alone, which is the one that execs, so
	// nothing the runtime does on another thread waits on a listener that
	// is not out yet.
	runtime.LockOSThread()
	fprog := unix.SockFprog{Len: uint16(len(filters)), Filter: &filters[0]}
	listener, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_NEW_LISTENER, uintptr(unsafe.Pointer(&fprog)))
	if errno != 0 {
		fmt.Fprintln(os.Stderr, "observe: install:", errno)
		return 125
	}
	if err := unix.Sendmsg(listenerFD, []byte{0}, unix.UnixRights(int(listener)), nil, 0); err != nil {
		fmt.Fprintln(os.Stderr, "observe: send:", err)
		return 125
	}
	_ = unix.Close(int(listener))
	_ = unix.Close(listenerFD)
	err = unix.Exec(args[1], args[1:], os.Environ())
	fmt.Fprintln(os.Stderr, "observe: exec:", err)
	return 125
}

// observer is what one observed run looked up.
type observer struct {
	mu     sync.Mutex
	calls  int      // notifications answered
	hidden []Lookup // the lookups the run's root did not hold
	search []string // every PATH entry a process was started with
}

// serve answers the notifications of the listener the launcher sends over
// conn until stop reads EOF or the listener has no process left.
func (o *observer) serve(conn, stop *os.File) {
	listener, err := receiveFD(conn)
	if err != nil {
		return
	}
	defer unix.Close(listener)
	for {
		fds := []unix.PollFd{{Fd: int32(listener), Events: unix.POLLIN}, {Fd: int32(stop.Fd()), Events: unix.POLLIN}}
		if _, err := unix.Poll(fds, -1); err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return
		}
		if fds[1].Revents != 0 || fds[0].Revents&unix.POLLIN == 0 {
			return
		}
		var n seccompNotif
		if err := ioctl(listener, unix.SECCOMP_IOCTL_NOTIF_RECV, unsafe.Pointer(&n)); err != nil {
			// ENOENT: the caller died before it was read.
			continue
		}
		o.handle(listener, &n)
	}
}

// receiveFD is the one descriptor sent over conn.
func receiveFD(conn *os.File) (int, error) {
	oob := make([]byte, unix.CmsgSpace(4))
	_, oobn, _, _, err := unix.Recvmsg(int(conn.Fd()), make([]byte, 1), oob, 0)
	if err != nil {
		return -1, err
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(msgs) != 1 {
		return -1, errors.New("no descriptor")
	}
	fds, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		return -1, errors.New("no descriptor")
	}
	return fds[0], nil
}

// handle records n's lookup and lets the syscall run.
func (o *observer) handle(listener int, n *seccompNotif) {
	defer func() {
		resp := seccompNotifResp{ID: n.ID, Flags: unix.SECCOMP_USER_NOTIF_FLAG_CONTINUE}
		_ = ioctl(listener, unix.SECCOMP_IOCTL_NOTIF_SEND, unsafe.Pointer(&resp))
	}()
	o.mu.Lock()
	o.calls++
	o.mu.Unlock()
	i := slices.IndexFunc(lookupCalls, func(c lookupCall) bool { return int32(c.nr) == n.Data.Nr })
	if i < 0 {
		return
	}
	call, args := lookupCalls[i], n.Data.Args
	mem, err := os.Open("/proc/" + strconv.Itoa(int(n.Pid)) + "/mem")
	if err != nil {
		return
	}
	defer mem.Close()
	path := readString(mem, args[call.path])
	if path == "" {
		return
	}
	flags := uint64(0)
	switch {
	case call.flags != noArg:
		flags = args[call.flags]
	case call.how != noArg:
		var how [8]byte
		if _, err := mem.ReadAt(how[:], int64(args[call.how])); err == nil {
			flags = binary.NativeEndian.Uint64(how[:])
		}
	}
	var search []string
	if call.envp != noArg {
		search = readSearch(mem, args[call.envp])
	}
	abs, ok := absolute(n.Pid, call, args, path)
	// What was read belongs to the caller only while its notification is
	// still pending: a pid reused since names another process.
	id := n.ID
	if !ok || ioctl(listener, idValid, unsafe.Pointer(&id)) != nil {
		return
	}
	hidden := hiddenIn(n.Pid, abs)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.search = append(o.search, search...)
	if hidden {
		o.hidden = append(o.hidden, Lookup{Path: abs, Write: flags&(unix.O_WRONLY|unix.O_RDWR|unix.O_CREAT|unix.O_TRUNC) != 0})
	}
}

func ioctl(fd int, req uint, arg unsafe.Pointer) error {
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// readString is the NUL-terminated string at addr in mem, at most
// PATH_MAX, or "" when it cannot be read.
func readString(mem *os.File, addr uint64) string {
	var out []byte
	buf := make([]byte, 256)
	for len(out) < unix.PathMax {
		n, _ := mem.ReadAt(buf, int64(addr)+int64(len(out)))
		if n == 0 {
			return ""
		}
		if i := slices.Index(buf[:n], 0); i >= 0 {
			return string(append(out, buf[:i]...))
		}
		out = append(out, buf[:n]...)
	}
	return ""
}

// readSearch is the PATH entries of the environment array at addr in mem.
func readSearch(mem *os.File, addr uint64) []string {
	var ptr [8]byte
	for i := range 4096 {
		if _, err := mem.ReadAt(ptr[:], int64(addr)+int64(8*i)); err != nil {
			return nil
		}
		p := binary.NativeEndian.Uint64(ptr[:])
		if p == 0 {
			return nil
		}
		if value, ok := strings.CutPrefix(readString(mem, p), "PATH="); ok {
			return filepath.SplitList(value)
		}
	}
	return nil
}

// absolute is path made absolute against the caller's working folder or the
// descriptor the call names, as the caller's root names them, which are the
// host's names wherever bwrap binds a folder at its own path.
func absolute(pid uint32, call lookupCall, args [6]uint64, path string) (string, bool) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), true
	}
	base := "/proc/" + strconv.Itoa(int(pid)) + "/cwd"
	if call.dirfd != noArg {
		if fd := int32(args[call.dirfd]); fd != unix.AT_FDCWD {
			base = "/proc/" + strconv.Itoa(int(pid)) + "/fd/" + strconv.Itoa(int(fd))
		}
	}
	dir, err := os.Readlink(base)
	if err != nil || !filepath.IsAbs(dir) {
		return "", false
	}
	return filepath.Join(dir, path), true
}

// hiddenIn reports whether the root of process pid holds nothing at abs,
// resolving any link in it inside that root.
func hiddenIn(pid uint32, abs string) bool {
	root, err := unix.Open("/proc/"+strconv.Itoa(int(pid))+"/root", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(root)
	fd, err := unix.Openat2(root, abs, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_IN_ROOT})
	if err == nil {
		_ = unix.Close(fd)
	}
	return errors.Is(err, unix.ENOENT)
}

// observed is a Start that runs the login shell as an ordinary command runs,
// under the System read policy, with ~/.profile and grants readable besides,
// and o watching every path it looks up. A nil o runs it unobserved.
func (f fixture) observed(t *testing.T, sb *sandbox.Sandbox, o *observer, grants ...string) Start {
	self, err := os.Executable()
	require.NoError(t, err)
	return func(ctx context.Context, name string, args, env []string) (*exec.Cmd, func(), error) {
		scratch, removeScratch, err := tempDirIn(f.tmpDir)(ctx)
		if err != nil {
			return nil, nil, err
		}
		files := sb.System(f.home, name).Files
		files.Read = slices.Concat(files.Read, []string{filepath.Join(f.home, ".profile")}, grants)
		shell, shellArgs := self, slices.Concat([]string{observeCommand, "--", name}, args)
		if o == nil {
			shell, shellArgs = name, args
		}
		cmd, err := sb.Command(ctx, sandbox.Run{
			Shell: shell, Args: shellArgs,
			Dir: f.home, Env: sandboxedEnv(env, scratch),
			Policy: sandbox.Policy{
				Files:  files,
				Always: sandbox.AlwaysPolicy{Deny: sb.Never(f.home), Kubetail: f.kubetail, Write: []string{scratch}},
			},
		})
		if err != nil {
			removeScratch()
			return nil, nil, err
		}
		if o == nil {
			return cmd, removeScratch, nil
		}
		if len(cmd.ExtraFiles) != listenerFD-3 {
			removeScratch()
			return nil, nil, errors.New("the lifeline is not the run's only extra descriptor")
		}
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			removeScratch()
			return nil, nil, err
		}
		ours, theirs := os.NewFile(uintptr(pair[0]), "observer"), os.NewFile(uintptr(pair[1]), "launcher")
		stopRead, stopWrite, err := os.Pipe()
		if err != nil {
			removeScratch()
			return nil, nil, err
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, theirs)
		served := make(chan struct{})
		go func() {
			defer close(served)
			o.serve(ours, stopRead)
		}()
		return cmd, func() {
			_ = theirs.Close()
			_ = stopWrite.Close()
			<-served
			_ = ours.Close()
			_ = stopRead.Close()
			removeScratch()
		}, nil
	}
}

// resolveObserved is the PATH the login shell resolves under the observed
// Start with grants readable, and the folders it would offer.
func (f fixture) resolveObserved(t *testing.T, sb *sandbox.Sandbox, grants ...string) (path, folders []string) {
	t.Helper()
	o := &observer{}
	path = resolvedPath(t, f.observed(t, sb, o, grants...))
	return path, o.folders(f, sb, path)
}

// folders is the folders o's run would offer, its final PATH being path.
func (o *observer) folders(f fixture, sb *sandbox.Sandbox, path []string) []string {
	return SkippedFolders(o.hidden, SkipScope{
		Home:      f.home,
		Protected: slices.Concat(sb.Never(f.home), f.kubetail),
		Search:    slices.Concat(filepath.SplitList(DefaultPath), o.search, path),
		Eligible:  eligibleOnHost,
	})
}

// eligibleOnHost is the fixture's grant check: a path this process can read
// outside the sandbox, off the mounts every run has its own of.
func eligibleOnHost(p string) bool {
	_, err := os.Stat(p)
	return err == nil && unix.Access(p, unix.R_OK) == nil && !sandbox.FixedMount(p)
}
