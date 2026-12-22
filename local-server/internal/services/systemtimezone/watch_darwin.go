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

import "github.com/kubetail-org/kubetail/local-server/internal/lib/kqueue"

// watchMachineZone watches /private/etc, which /etc links to, for a change of
// zone.
func watchMachineZone() (<-chan struct{}, func(), error) {
	return watchDir("/private/etc")
}

// watchDir signals on each change of dir's entries: a change of zone replaces
// the localtime link. Reread drops a signal that moved no zone.
func watchDir(dir string) (<-chan struct{}, func(), error) {
	changes := make(chan struct{}, 1)
	stop, err := kqueue.ListenForDirChanges(dir, changes)
	if err != nil {
		return nil, nil, err
	}
	return changes, stop, nil
}
