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

package kubetailcloud

import (
	"sync"

	"github.com/kubetail-org/kubetail/local-server/internal/services/connectors"
)

// WatchState streams the state: current on subscribe, then each change of
// account or of why it is signed out, the end of the restore included. The
// engine also publishes a sign-in under way or cancelled, which the wire draws
// as signed out.
func (s *Service) WatchState() (<-chan connectors.State, func()) {
	in, unsubscribe := s.engine.WatchState()
	out := make(chan connectors.State)
	done := make(chan struct{})
	go func() {
		defer close(out)
		var last *account
		for st := range in {
			a := accountOf(st)
			if last != nil && a == *last {
				continue
			}
			last = &a
			select {
			case out <- st:
			case <-done:
				return
			}
		}
	}()
	return out, sync.OnceFunc(func() {
		close(done)
		unsubscribe()
	})
}

// account is what a subscriber is told of.
type account struct {
	restoring, connected bool
	subject, email, name string
	// failure is why the last sign-in failed, "" but while Failed.
	failure connectors.Failure
}

func accountOf(st connectors.State) account {
	a := account{restoring: st.Phase == connectors.Restoring, connected: st.Phase == connectors.Connected, subject: st.Subject, email: st.Email, name: st.Name}
	if st.Phase == connectors.Failed {
		a.failure = st.Failure
	}
	return a
}
