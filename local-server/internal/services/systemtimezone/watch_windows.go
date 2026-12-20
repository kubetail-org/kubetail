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
	"fmt"
	"log/slog"
	"runtime"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// watchMachineZone watches the registry key that holds the machine's zone.
func watchMachineZone() (<-chan struct{}, func(), error) {
	return watchKey(registry.LOCAL_MACHINE, timeZoneKey)
}

// watchKey signals on each change of a value of root\path, through
// RegNotifyChangeKeyValue.
func watchKey(root registry.Key, path string) (<-chan struct{}, func(), error) {
	k, err := registry.OpenKey(root, path, registry.NOTIFY)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", path, err)
	}
	// coverage:ignore-start Windows refuses an event only when out of handles
	changed, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		_ = k.Close()
		return nil, nil, fmt.Errorf("create event: %w", err)
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(changed)
		_ = k.Close()
		return nil, nil, fmt.Errorf("create event: %w", err)
	}
	// coverage:ignore-stop
	closeAll := func() {
		_ = windows.CloseHandle(changed)
		_ = windows.CloseHandle(stop)
		_ = k.Close()
	}
	notify := func() error {
		return windows.RegNotifyChangeKeyValue(windows.Handle(k), false, windows.REG_NOTIFY_CHANGE_LAST_SET, changed, true)
	}
	changes := make(chan struct{}, 1)
	armed := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A notification ends when the thread that asked for it exits, so
		// every one is asked for on this thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := notify()
		armed <- err
		if err != nil { // coverage:ignore a key opened with NOTIFY takes a notification
			return
		}
		for {
			i, err := windows.WaitForMultipleObjects([]windows.Handle{changed, stop}, false, windows.INFINITE)
			if err != nil || i != windows.WAIT_OBJECT_0 {
				return
			}
			// Armed again before the signal, so a change after the read
			// the signal starts is not lost.
			if err := notify(); err != nil { // coverage:ignore a key opened with NOTIFY takes a notification
				slog.Debug("system time zone watch error", "err", err)
				return
			}
			signal(changes)
		}
	}()
	// Armed before the watch returns, so a change after it is not lost.
	if err := <-armed; err != nil { // coverage:ignore a key opened with NOTIFY takes a notification
		<-done
		closeAll()
		return nil, nil, fmt.Errorf("notify on %s: %w", path, err)
	}
	return changes, func() {
		_ = windows.SetEvent(stop)
		<-done
		closeAll()
	}, nil
}
