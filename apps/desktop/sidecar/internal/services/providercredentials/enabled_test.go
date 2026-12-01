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

package providercredentials

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oskeyring/oskeyringtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/internal/signer"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/providercredentials/providercredentialstest"
)

var errSettings = errors.New("settings: the disk is gone")

// offIn is the providers settings turns off.
func offIn(t *testing.T, settings *providercredentialstest.Settings) []string {
	t.Helper()
	off, err := settings.OffProviders(t.Context())
	require.NoError(t, err)
	return off
}

// A provider the settings turn off launches disabled: its credential stays,
// and its catalog is read under none.
func TestAProviderTurnedOffLaunchesDisabled(t *testing.T) {
	t.Parallel()
	s := newService(t, Config{EnvKeys: map[string]string{routerID: envKey, twinID: envKey}, Settings: providercredentialstest.NewSettings(routerID)})

	st := state(t, s, routerID)
	assert.False(t, st.Enabled)
	assert.Equal(t, SourceEnvironmentKey, st.Source)
	assert.True(t, state(t, s, twinID).Enabled)
	values, cancel := s.WatchCredentialGenerationState(routerID)
	defer cancel()
	awaitValue(t, values, 0)
}

func TestNewFailsWhenTheSwitchesCannotBeRead(t *testing.T) {
	t.Parallel()
	settings := providercredentialstest.NewSettings()
	settings.Fail(errSettings)
	_, err := New(Config{Keyring: oskeyringtest.New(), Providers: []Provider{routerProvider}, Settings: settings})
	assert.ErrorIs(t, err, errSettings)
}

// Disabling a provider empties its catalog and keeps its keys; enabling it
// lists its catalog again.
func TestSetEnabledTurnsAProviderOffAndBackOn(t *testing.T) {
	t.Parallel()
	settings := providercredentialstest.NewSettings()
	s := newService(t, Config{EnvKeys: map[string]string{twinID: envKey}, Settings: settings})
	require.NoError(t, s.Save(twinID, savedKey))
	values, cancel := s.WatchCredentialGenerationState(twinID)
	defer cancel()
	awaitValue(t, values, 1)

	require.NoError(t, s.SetEnabled(t.Context(), twinID, false))
	awaitValue(t, values, 0)
	st := await(t, s, twinID, "the provider is disabled", func(st State) bool { return !st.Enabled })
	assert.Equal(t, SourceSavedKey, st.Source)
	assert.True(t, st.HasSavedKey)
	assert.True(t, st.HasEnvironmentKey)
	assert.Equal(t, []string{twinID}, offIn(t, settings))

	require.NoError(t, s.SetEnabled(t.Context(), twinID, true))
	awaitValue(t, values, 1)
	assert.True(t, state(t, s, twinID).Enabled)
	assert.Empty(t, offIn(t, settings))
}

// A provider with no key reads its catalog under its session again once
// enabled.
func TestAProviderWithNoKeyReadsItsSessionAgainOnceEnabled(t *testing.T) {
	t.Parallel()
	c := newFakeConnector()
	c.connect(3)
	s := newService(t, Config{Providers: []Provider{planProvider}, Connectors: map[string]Connector{planID: c}, Settings: providercredentialstest.NewSettings(planID)})
	values, cancel := s.WatchCredentialGenerationState(planID)
	defer cancel()
	awaitValue(t, values, 0)

	require.NoError(t, s.SetEnabled(t.Context(), planID, true))
	awaitValue(t, values, 3)
}

func TestSetEnabledRefusesAnUnknownProvider(t *testing.T) {
	t.Parallel()
	settings := providercredentialstest.NewSettings()
	s := newService(t, Config{Settings: settings})
	assert.ErrorIs(t, s.SetEnabled(t.Context(), "nope", false), ErrUnknownProvider)
	assert.Empty(t, offIn(t, settings))
}

// A write the settings refuse changes nothing.
func TestASwitchThatIsNotWrittenChangesNothing(t *testing.T) {
	t.Parallel()
	settings := providercredentialstest.NewSettings()
	s := newService(t, Config{EnvKeys: map[string]string{routerID: envKey}, Settings: settings})
	settings.Fail(errSettings)

	assert.ErrorIs(t, s.SetEnabled(t.Context(), routerID, false), errSettings)
	assert.True(t, state(t, s, routerID).Enabled)
	require.NoError(t, s.Signer(routerID).Bind().Sign(request(t, routerAPI)))
}

// A disabled provider signs nothing, bound or not, whatever credential it
// holds.
func TestADisabledProviderSignsNothing(t *testing.T) {
	t.Parallel()
	c := newFakeConnector()
	c.connect(1)
	s := newService(t, Config{EnvKeys: map[string]string{routerID: envKey}, Connectors: map[string]Connector{routerID: c}, Settings: providercredentialstest.NewSettings(routerID)})
	ps := s.Signer(routerID)

	r := request(t, routerAPI)
	assert.ErrorIs(t, ps.Sign(r), llm.ErrSignedOut)
	assert.Equal(t, llm.Signer(signer.Ended{}), ps.Bind())
	assert.Empty(t, r.Header.Get("Authorization"))
}

// A binding made while enabled ends when its provider is disabled, and stays
// ended once it is enabled again: work under it must stop.
func TestABindingEndsWhenItsProviderIsDisabled(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		connect uint64
	}{{"a key's", 0}, {"a connector's", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newFakeConnector()
			c.connect(tc.connect)
			s := newService(t, Config{EnvKeys: map[string]string{routerID: envKey}, Connectors: map[string]Connector{routerID: c}, Settings: providercredentialstest.NewSettings()})
			b := s.Signer(routerID).Bind()
			require.NoError(t, b.Sign(request(t, routerAPI)))

			require.NoError(t, s.SetEnabled(t.Context(), routerID, false))
			r := request(t, routerAPI)
			assert.ErrorIs(t, b.Sign(r), llm.ErrSignedOut)
			assert.Empty(t, r.Header.Get("Authorization"))

			require.NoError(t, s.SetEnabled(t.Context(), routerID, true))
			assert.ErrorIs(t, b.Sign(request(t, routerAPI)), llm.ErrSignedOut)
			require.NoError(t, s.Signer(routerID).Bind().Sign(request(t, routerAPI)), "a new binding signs")
		})
	}
}

// A binding passes a 401 on to what it bound.
func TestABindingPassesARefusalOn(t *testing.T) {
	t.Parallel()
	s := newService(t, Config{EnvKeys: map[string]string{routerID: envKey}, Settings: providercredentialstest.NewSettings()})
	b := s.Signer(routerID).Bind()
	r := request(t, routerAPI)
	require.NoError(t, b.Sign(r))
	b.Refused(r)
	assert.Equal(t, KeyRejected, state(t, s, routerID).Failure)
}

// A disable while the connector signs, as a refresh can take a while, refuses
// that signature too: bound or not, nothing signed is sent.
func TestADisableWhileSigningRefusesTheSignature(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		sign func(ps llm.SessionSigner) llm.Signer
	}{
		{"bound", func(ps llm.SessionSigner) llm.Signer { return ps.Bind() }},
		{"unbound", func(ps llm.SessionSigner) llm.Signer { return ps }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newFakeConnector()
			c.connect(1)
			s := newService(t, Config{Connectors: map[string]Connector{routerID: c}})
			signer := tc.sign(s.Signer(routerID))
			c.onSign = func() { assert.NoError(t, s.SetEnabled(context.Background(), routerID, false)) }

			assert.ErrorIs(t, signer.Sign(request(t, routerAPI)), llm.ErrSignedOut)
		})
	}
}

// A request that waits out the restore keeps the switch as it was when the
// request started: a disable during the wait refuses it, though the provider
// is enabled again by the time the restore ends.
func TestADisableWhileWaitingForTheRestoreRefusesTheRequest(t *testing.T) {
	t.Parallel()
	c := newRestoringConnector()
	s := startService(t, Config{EnvKeys: map[string]string{routerID: envKey}, Connectors: map[string]Connector{routerID: c}})
	ctx := newWaitingContext(t.Context())
	r := request(t, routerAPI).WithContext(ctx)
	signed := make(chan error, 1)
	go func() { signed <- s.Signer(routerID).Sign(r) }()

	testutil.Wait(t, ctx.waiting, "the wait for the restore")
	require.NoError(t, s.SetEnabled(t.Context(), routerID, false))
	require.NoError(t, s.SetEnabled(t.Context(), routerID, true))
	c.restore(0)

	assert.ErrorIs(t, testutil.Recv(t, signed, "the signature"), llm.ErrSignedOut)
	assert.Empty(t, r.Header.Get("Authorization"))
}

// A request made while its provider is disabled is refused at once, not
// signed once the restore ends.
func TestARequestWhileDisabledIsRefusedBeforeTheRestore(t *testing.T) {
	t.Parallel()
	c := newRestoringConnector()
	s := startService(t, Config{EnvKeys: map[string]string{routerID: envKey}, Connectors: map[string]Connector{routerID: c}, Settings: providercredentialstest.NewSettings(routerID)})
	t.Cleanup(func() { c.restore(0) })
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()

	assert.ErrorIs(t, s.Signer(routerID).Sign(request(t, routerAPI).WithContext(ctx)), llm.ErrSignedOut)
}

// waitingContext closes waiting on the first call of Done: a signer that has
// reached it is waiting.
type waitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func newWaitingContext(parent context.Context) *waitingContext {
	return &waitingContext{Context: parent, waiting: make(chan struct{})}
}

func (c *waitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}
