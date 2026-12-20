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
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/fsnotify/fsnotify"
)

// zoneFiles are the entries of /etc the zone is read from.
var zoneFiles = []string{"localtime", "timezone"}

// watchMachineZone watches /etc for a change of zone.
func watchMachineZone() (<-chan struct{}, func(), error) {
	return watchDir("/etc")
}

// watchDir signals when an entry of dir that names the zone changes. It
// watches the folder, not the files: a zone change replaces the localtime
// link, and a watch on the link follows it or dies with the old inode.
func watchDir(dir string) (<-chan struct{}, func(), error) {
	fsw, err := fsnotify.NewWatcher()
	if err != nil { // coverage:ignore only a kernel out of inotify instances refuses one
		return nil, nil, err
	}
	if err := fsw.Add(dir); err != nil {
		_ = fsw.Close()
		return nil, nil, err
	}
	changes := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case ev, ok := <-fsw.Events:
				if !ok {
					return
				}
				if slices.Contains(zoneFiles, filepath.Base(ev.Name)) {
					signal(changes)
				}
			case err, ok := <-fsw.Errors:
				if !ok { // coverage:ignore Close closes Events and Errors together, and either may be seen first
					return
				}
				slog.Debug("system time zone watch error", "err", err) // coverage:ignore only an inotify queue overflow sends one
			}
		}
	}()
	return changes, func() {
		_ = fsw.Close()
		<-done
	}, nil
}
