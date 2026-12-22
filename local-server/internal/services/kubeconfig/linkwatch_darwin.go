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

package kubeconfig

import (
	"log/slog"
	"path/filepath"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/kqueue"
)

// linkWatch watches the folder of each precedence path that is a link, through a
// kqueue of its own: fsnotify's kqueue backend sees no re-pointed link, by
// rename or by `ln -sfn`. Every signal arms the settle timer, and the reload
// drops one that changed nothing.
type linkWatch struct {
	changes chan struct{}
	stops   map[string]func()
}

func newLinkWatch() *linkWatch {
	return &linkWatch{changes: make(chan struct{}, 1), stops: map[string]func(){}}
}

// add watches the folder of each precedence path that is a link now.
// It runs on every reload, as syncDirs does, and drops no folder: `ln -sfn`
// leaves a moment with no link, and a reload in it would stop the watch that
// has to see the new one.
func (l *linkWatch) add(precedence []string) {
	for _, pathname := range precedence {
		clean := filepath.Clean(pathname)
		if _, ok := linkTarget(clean); !ok {
			continue
		}
		dir := filepath.Dir(clean)
		if _, ok := l.stops[dir]; ok {
			continue
		}
		stop, err := kqueue.ListenForDirChanges(dir, l.changes)
		if err != nil {
			slog.Debug("kubeconfig link dir unwatchable, polling only for it", "dir", dir, "err", err)
			continue
		}
		l.stops[dir] = stop
	}
}

// close stops every watch.
func (l *linkWatch) close() {
	for _, stop := range l.stops {
		stop()
	}
	clear(l.stops)
}
