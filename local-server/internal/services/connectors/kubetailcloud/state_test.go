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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/connectors"
)

// WatchState sends the first state, then only a change of account: a sign-in
// under way or cancelled is still signed out.
func TestWatchStateSendsOnlyAccountChanges(t *testing.T) {
	t.Parallel()
	e := newFakeEngine()
	s := newTestService(t, e)
	states, cancel := s.WatchState()
	defer cancel()

	signedOut := connectors.State{Phase: connectors.SignedOut}
	e.publish(t, signedOut)
	assert.Equal(t, signedOut, testutil.Recv(t, states, "the first state"))

	// Each publish returns once the filter has taken the state, so a frame sent
	// for any of these would arrive before the sign-in's.
	e.publish(t, connectors.State{Phase: connectors.SigningIn, Session: 1})
	e.publish(t, connectors.State{Phase: connectors.SignedOut, Session: 2})
	e.publish(t, connectors.State{Phase: connectors.SigningIn, Session: 3})

	ada := connectors.State{Phase: connectors.Connected, Session: 4, Subject: "u1", Email: "ada@example.com", Name: "Ada"}
	e.publish(t, ada)
	assert.Equal(t, ada, testutil.Recv(t, states, "the sign-in"))

	e.publish(t, connectors.State{Phase: connectors.Connected, Session: 4, Subject: "u1", Email: "ada@example.com", Name: "Ada", RevocationUnconfirmed: true})
	e.publish(t, signedOut)
	assert.Equal(t, signedOut, testutil.Recv(t, states, "the sign-out"))
}

// A sign-in that fails is sent with its reason, once, and the next attempt
// takes the reason away.
func TestWatchStateSendsAFailedSignIn(t *testing.T) {
	t.Parallel()
	e := newFakeEngine()
	s := newTestService(t, e)
	states, cancel := s.WatchState()
	defer cancel()

	signedOut := connectors.State{Phase: connectors.SignedOut}
	e.publish(t, signedOut)
	assert.Equal(t, signedOut, testutil.Recv(t, states, "the first state"))

	e.publish(t, connectors.State{Phase: connectors.SigningIn, Session: 1})
	notSaved := connectors.State{Phase: connectors.Failed, Failure: connectors.NotSaved, Session: 1}
	e.publish(t, notSaved)
	assert.Equal(t, notSaved, testutil.Recv(t, states, "the failure"))

	// The same failure again is no change; the attempt after it is.
	e.publish(t, connectors.State{Phase: connectors.Failed, Failure: connectors.NotSaved, Session: 1, RevocationUnconfirmed: true})
	retry := connectors.State{Phase: connectors.SigningIn, Session: 2}
	e.publish(t, retry)
	assert.Equal(t, retry, testutil.Recv(t, states, "the next attempt"))

	declined := connectors.State{Phase: connectors.Failed, Failure: connectors.Declined, Session: 2}
	e.publish(t, declined)
	assert.Equal(t, declined, testutil.Recv(t, states, "the second failure"))
}

// Cancel ends the engine's subscription, and the stream with it, even while a
// frame waits on a subscriber that stopped reading.
func TestWatchStateCancelEndsTheStream(t *testing.T) {
	t.Parallel()
	e := newFakeEngine()
	s := newTestService(t, e)
	states, cancel := s.WatchState()

	e.publish(t, connectors.State{Phase: connectors.SignedOut})
	cancel()

	testutil.WaitClosed(t, states, "the stream to end")
	require.Equal(t, []string{"Subscribe", "Unsubscribe"}, e.recorded())
}

// The frame that leaves Restoring for signed out is a change of account, and
// is sent.
func TestWatchStateSendsTheEndOfTheRestore(t *testing.T) {
	t.Parallel()
	e := newFakeEngine()
	s := newTestService(t, e)
	states, cancel := s.WatchState()
	defer cancel()

	restoring := connectors.State{Phase: connectors.Restoring}
	e.publish(t, restoring)
	assert.Equal(t, restoring, testutil.Recv(t, states, "the first state"))

	signedOut := connectors.State{Phase: connectors.SignedOut}
	e.publish(t, signedOut)
	assert.Equal(t, signedOut, testutil.Recv(t, states, "the end of the restore"))
}
