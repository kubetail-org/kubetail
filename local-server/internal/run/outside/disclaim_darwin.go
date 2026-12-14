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

//go:build darwin && cgo

package outside

/*
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <spawn.h>
#include <stdlib.h>
#include <sys/types.h>

// Private API with no header, exported by libSystem since macOS 10.14. Weak,
// so a macOS without it still loads the Local Server.
extern int responsibility_spawnattrs_setdisclaim(posix_spawnattr_t *attrs, int disclaim)
	__attribute__((weak_import));

static int can_disclaim(void) {
	return responsibility_spawnattrs_setdisclaim != NULL;
}

// started_mask is the signal mask this process started with, read before the
// Go runtime changes it, which is the mask Go's fork and exec give a child.
static sigset_t started_mask;

__attribute__((constructor)) static void save_started_mask(void) {
	pthread_sigmask(SIG_BLOCK, NULL, &started_mask);
}

// spawn_disclaimed is posix_spawn of path with argv and envp, its own
// responsible process. Descriptor i is fds[i], every other one closed. A
// signal this process catches starts at its default and an ignored one stays
// ignored, as exec leaves them; the mask is started_mask. pgid >= 0 sets the
// process group, 0 for a group of its own. setexec replaces this process, and
// returns only on failure.
static int spawn_disclaimed(pid_t *pid, const char *path, char *const argv[], char *const envp[],
		const int *fds, int nfds, pid_t pgid, int setexec) {
	posix_spawnattr_t attr;
	posix_spawn_file_actions_t actions;
	int err = posix_spawnattr_init(&attr);
	if (err != 0) {
		return err;
	}
	err = posix_spawn_file_actions_init(&actions);
	if (err != 0) {
		posix_spawnattr_destroy(&attr);
		return err;
	}
	short flags = POSIX_SPAWN_CLOEXEC_DEFAULT | POSIX_SPAWN_SETSIGMASK;
	if (pgid >= 0) {
		flags |= POSIX_SPAWN_SETPGROUP;
	}
	if (setexec) {
		flags |= POSIX_SPAWN_SETEXEC;
	}
	err = posix_spawnattr_setflags(&attr, flags);
	if (err == 0) {
		err = posix_spawnattr_setsigmask(&attr, &started_mask);
	}
	if (err == 0 && pgid >= 0) {
		err = posix_spawnattr_setpgroup(&attr, pgid);
	}
	if (err == 0) {
		err = responsibility_spawnattrs_setdisclaim(&attr, 1);
	}
	for (int i = 0; err == 0 && i < nfds; i++) {
		err = fds[i] == i
			? posix_spawn_file_actions_addinherit_np(&actions, i)
			: posix_spawn_file_actions_adddup2(&actions, fds[i], i);
	}
	if (err == 0) {
		err = posix_spawn(pid, path, &actions, &attr, argv, envp);
	}
	posix_spawn_file_actions_destroy(&actions);
	posix_spawnattr_destroy(&attr);
	return err;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// errCannotDisclaim is a macOS without the call that disclaims a process. A
// process outside the sandbox then does not start: started undisclaimed, it
// would hold Kubetail's privacy permissions.
var errCannotDisclaim = errors.New("this macOS cannot start a process apart from Kubetail's privacy permissions")

// forkExecOutside is syscall.ForkExec for a process outside the sandbox, which
// macOS charges to itself rather than to Kubetail for privacy permissions
// (TCC): it holds none of Kubetail's grants, and its prompts name it. attr's
// Env, Files and Sys.Setpgid with Sys.Pgid are read, and nothing else.
func forkExecOutside(path string, argv []string, attr *syscall.ProcAttr) (int, error) {
	pgid := -1
	if attr.Sys != nil && attr.Sys.Setpgid {
		pgid = attr.Sys.Pgid
	}
	return spawnDisclaimed(path, argv, attr.Env, attr.Files, pgid, false)
}

// startDisclaimed starts path with argv, disclaimed as forkExecOutside's are,
// with the Local Server's environment and its standard streams on /dev/null, and
// reaps it once it exits. It returns once the spawn has, with the spawn's
// error, never waiting for the program.
func startDisclaimed(path string, argv []string) (int, error) {
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil { // coverage:ignore every macOS has /dev/null
		return 0, err
	}
	defer null.Close()
	fd := null.Fd()
	pid, err := spawnDisclaimed(path, argv, os.Environ(), []uintptr{fd, fd, fd}, -1, false)
	if err != nil {
		return 0, fmt.Errorf("start %s: %w", path, err)
	}
	// FindProcess never fails on Unix.
	p, _ := os.FindProcess(pid)
	go func() { _, _ = p.Wait() }()
	return pid, nil
}

// execDisclaimed replaces this process with path, run with argv and env,
// disclaimed as forkExecOutside's are. It returns only on failure.
func execDisclaimed(path string, argv, env []string) error { // coverage:ignore runs only in a process the exec replaces, which writes no coverage
	_, err := spawnDisclaimed(path, argv, env, []uintptr{0, 1, 2}, -1, true)
	return err
}

// spawnDisclaimed is spawn_disclaimed. Each of files is its own index or
// above them all, so no dup2 overwrites one a later one reads.
func spawnDisclaimed(path string, argv, env []string, files []uintptr, pgid int, setexec bool) (int, error) {
	if C.can_disclaim() == 0 { // coverage:ignore every supported macOS has the call
		return 0, errCannotDisclaim
	}
	fds := make([]C.int, len(files))
	for i, f := range files {
		if f != uintptr(i) && f < uintptr(len(files)) { // coverage:ignore the forwarder's files are the standard streams or new descriptors above them
			return 0, syscall.EINVAL
		}
		fds[i] = C.int(f)
	}
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))
	cArgv := cStrings(argv)
	defer freeCStrings(cArgv)
	cEnv := cStrings(env)
	defer freeCStrings(cEnv)
	var fdsPtr *C.int
	if len(fds) > 0 {
		fdsPtr = &fds[0]
	}
	exec := C.int(0)
	if setexec {
		exec = 1 // coverage:ignore runs only in a process the exec replaces, which writes no coverage
	}
	var pid C.pid_t
	if errno := C.spawn_disclaimed(&pid, cPath, &cArgv[0], &cEnv[0], fdsPtr, C.int(len(fds)), C.pid_t(pgid), exec); errno != 0 {
		return 0, syscall.Errno(errno)
	}
	return int(pid), nil
}

// cStrings is ss as a NULL-terminated array of C strings, in C's memory, so
// the array may hold C pointers.
func cStrings(ss []string) []*C.char {
	out := make([]*C.char, len(ss)+1)
	for i, s := range ss {
		out[i] = C.CString(s)
	}
	return out
}

// freeCStrings frees what cStrings made.
func freeCStrings(cs []*C.char) {
	for _, c := range cs {
		C.free(unsafe.Pointer(c))
	}
}
