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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
)

// A server move keeps the first identity mismatch noted to it, and no other error.
func TestAServerMoveKeepsTheFirstAnswerOfAnotherServer(t *testing.T) {
	t.Parallel()
	var m ServerMove
	done := m.Done()

	m.Note(nil)
	m.Note(errors.New("boom"))
	m.Note(ErrRevoked)
	assert.NoError(t, m.Err())
	select {
	case <-done:
		t.Fatal("done closed with no error kept")
	default:
	}

	first := fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch)
	m.Note(first)
	m.Note(fmt.Errorf("reading again: %w", cluster.ErrIdentityMismatch))

	assert.Equal(t, first, m.Err())
	<-done
	<-m.Done()
}

// A nil server move keeps nothing, so a reader with no claim notes to none.
func TestANilServerMoveKeepsNothing(t *testing.T) {
	t.Parallel()
	var m *ServerMove

	m.Note(cluster.ErrIdentityMismatch)

	assert.NoError(t, m.Err())
	assert.Nil(t, m.Done())
}
