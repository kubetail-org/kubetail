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

package kubelet

import (
	"errors"
	"sync"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
)

// ServerMove records that a page or a tail found its cluster on another server than
// the one it reads: it keeps the first cluster.ErrIdentityMismatch noted to it. The
// page or the tail ends by it, whatever the read that met it went on to answer. A read
// cancelled a moment later answers the cancel, for one, and the move would be lost
// with its error. The zero value is ready, and a nil one keeps nothing.
type ServerMove struct {
	mu   sync.Mutex
	err  error
	done chan struct{}
}

// Note keeps err if it is a cluster.ErrIdentityMismatch and the first one noted.
func (m *ServerMove) Note(err error) {
	if m == nil || !errors.Is(err, cluster.ErrIdentityMismatch) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err == nil {
		m.err = err
		close(m.done_UNSAFE())
	}
}

// Err is the error kept, nil with none.
func (m *ServerMove) Err() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.err
}

// Done closes once an error is kept.
func (m *ServerMove) Done() <-chan struct{} {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.done_UNSAFE()
}

// done_UNSAFE is the channel Done hands out, made on first use.
func (m *ServerMove) done_UNSAFE() chan struct{} {
	if m.done == nil {
		m.done = make(chan struct{})
	}
	return m.done
}
