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

package systemtimezone

import (
	"errors"
	"fmt"
	"log/slog"
	"os"

	"golang.org/x/sys/unix"
)

// watchMachineZone watches /private/etc, which /etc links to, for a change of
// zone.
func watchMachineZone() (<-chan struct{}, func(), error) {
	return watchDir("/private/etc")
}

// watchDir signals on each change of dir's entries, through a kqueue on the
// folder: a change of zone replaces the localtime link. kqueue names no entry,
// so every change signals, and Reread drops one that moved no zone.
// fsnotify's kqueue backend sees no replaced link.
func watchDir(dir string) (<-chan struct{}, func(), error) {
	fd, err := unix.Open(dir, unix.O_EVTONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", dir, err)
	}
	// coverage:ignore-start the kernel refuses a kqueue or a pipe only when out of descriptors
	kq, err := unix.Kqueue()
	if err != nil {
		_ = unix.Close(fd)
		return nil, nil, fmt.Errorf("kqueue: %w", err)
	}
	// Closing the pipe's write end wakes the loop to stop it. os.Pipe makes
	// both ends close-on-exec under the fork lock: a child that inherited the
	// write end would keep the loop from waking.
	wakeR, wakeW, err := os.Pipe()
	if err != nil {
		_ = unix.Close(kq)
		_ = unix.Close(fd)
		return nil, nil, fmt.Errorf("pipe: %w", err)
	}
	// coverage:ignore-stop
	wake := int(wakeR.Fd())
	// closeRest closes all but the pipe's write end, which the stop closes
	// first.
	closeRest := func() {
		_ = wakeR.Close()
		_ = unix.Close(kq)
		_ = unix.Close(fd)
	}
	register := make([]unix.Kevent_t, 2)
	unix.SetKevent(&register[0], fd, unix.EVFILT_VNODE, unix.EV_ADD|unix.EV_CLEAR)
	register[0].Fflags = unix.NOTE_WRITE
	unix.SetKevent(&register[1], wake, unix.EVFILT_READ, unix.EV_ADD)
	if _, err := unix.Kevent(kq, register, nil, nil); err != nil { // coverage:ignore the kernel takes a watch on a folder it opened
		_ = wakeW.Close()
		closeRest()
		return nil, nil, fmt.Errorf("kevent: %w", err)
	}

	changes := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		events := make([]unix.Kevent_t, 2)
		for {
			n, err := unix.Kevent(kq, nil, events, nil)
			if errors.Is(err, unix.EINTR) { // coverage:ignore only a signal landing in the wait interrupts it
				continue
			}
			if err != nil { // coverage:ignore a kqueue the loop owns fails no wait
				slog.Debug("system time zone watch error", "err", err)
				return
			}
			for _, ev := range events[:n] {
				if int(ev.Ident) == wake {
					return
				}
				signal(changes)
			}
		}
	}()
	return changes, func() {
		_ = wakeW.Close()
		<-done
		closeRest()
	}, nil
}
