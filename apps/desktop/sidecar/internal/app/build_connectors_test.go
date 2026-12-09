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

package app

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/catalog"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oskeyring"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oskeyring/oskeyringtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/aws"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/github"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/openrouter"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/providercredentials"
)

// A debug build's OpenRouter base that does not parse fails the build.
func TestABadOpenRouterBaseFailsTheBuild(t *testing.T) {
	t.Parallel()

	_, err := build(t.Context(), withDirs(t, Config{LLMBaseURLs: map[string]string{openrouter.ID: "http://[::1"}}))

	assert.ErrorContains(t, err, "http://[::1")
}

// A debug build's AWS sign-in URL that does not parse fails the build.
func TestABadAWSSigninURLFailsTheBuild(t *testing.T) {
	t.Parallel()

	_, err := build(t.Context(), withDirs(t, Config{ConnectorAuthURLs: map[string]string{aws.ID: "http://[::1"}}))

	assert.ErrorContains(t, err, "http://[::1")
}

// A debug build's GitHub origin that does not parse fails the build.
func TestABadGitHubAuthURLFailsTheBuild(t *testing.T) {
	t.Parallel()

	_, err := build(t.Context(), withDirs(t, Config{ConnectorAuthURLs: map[string]string{github.ID: "http://[::1"}}))

	assert.ErrorContains(t, err, "http://[::1")
}

// The wire reaches the app's OpenRouter connector, whatever key the
// environment holds, and the provider keys service, once the keyring is read.
func TestTheWireReachesTheOpenRouterConnector(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{LLMKeys: map[string]string{openrouter.ID: "sk-or-env-0123456789abcdef"}}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })
	awaitRestored(t, a.rt)
	ts := serveApp(t, a)

	assert.JSONEq(t, `{"data":{"openRouterConnectionStateWatch":{"phase":"SignedOut"}}}`, firstFrame(t, ts.URL, `subscription { openRouterConnectionStateWatch { phase } }`))
	assert.Contains(t, firstFrame(t, ts.URL, `subscription { modelProviderCredentialsStateWatch { id source } }`), `{"id":"openrouter","source":"EnvironmentKey"}`)
}

// The wire reaches the app's AWS connector, once the keyring is read.
func TestTheWireReachesTheAWSConnector(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })
	awaitRestored(t, a.rt)
	ts := serveApp(t, a)

	assert.JSONEq(t, `{"data":{"awsConnectionStateWatch":{"phase":"SignedOut"}}}`, firstFrame(t, ts.URL, `subscription { awsConnectionStateWatch { phase } }`))
}

// The wire reaches the app's GitHub connector, once the keyring is read.
func TestTheWireReachesTheGitHubConnector(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })
	awaitRestored(t, a.rt)
	ts := serveApp(t, a)

	assert.JSONEq(t, `{"data":{"gitHubConnectionStateWatch":{"phase":"SignedOut"}}}`, firstFrame(t, ts.URL, `subscription { gitHubConnectionStateWatch { phase } }`))
}

// The wire reaches the app's Google connector, once the keyring is read.
func TestTheWireReachesTheGoogleConnector(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{Getenv: googleEnv("my-project")}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })
	startApp(t, a)
	awaitRestored(t, a.rt)
	ts := serveApp(t, a)

	assert.JSONEq(t, `{"data":{"googleConnectionStateWatch":{"phase":"SignedOut","project":"my-project"}}}`, firstFrame(t, ts.URL, `subscription { googleConnectionStateWatch { phase project } }`))
}

// Every service reads its restored entry from the one keyring build makes.
func TestEveryServiceReadsTheOneKeyring(t *testing.T) {
	t.Parallel()

	k := oskeyringtest.New()
	a, err := New(t.Context(), withDirs(t, Config{Keyring: k}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })
	awaitRestored(t, a.rt)

	read := map[string]bool{}
	for _, c := range k.Calls() {
		if c.Kind == oskeyringtest.Get {
			read[c.Account] = true
		}
	}
	for _, account := range []string{
		"kubetail-cloud-refresh-token", "chatgpt-refresh-token", "google-refresh-token",
		"openrouter-api-key", "github-token", "aws-session", "openrouter-saved-api-key",
	} {
		assert.True(t, read[account], "%s is read from the one keyring", account)
	}
}

// awaitRestored waits for every service that reads the keyring to publish
// what it read.
func awaitRestored(t *testing.T, rt *Runtime) {
	t.Helper()
	for name, restored := range map[string]<-chan struct{}{
		"kubetail cloud": rt.KubetailCloud.Restored(), "chatgpt": rt.ChatGPT.Restored(), "google": rt.Google.Restored(),
		"openrouter": rt.OpenRouter.Restored(), "github": rt.GitHub.Restored(), "aws": rt.AWS.Restored(),
		"provider credentials": rt.ProviderCredentials.Restored(),
	} {
		testutil.Wait(t, restored, name+"'s restore")
	}
}

// connectorPhases is every connector's phase, by name.
func connectorPhases(rt *Runtime) map[string]connectors.Phase {
	return map[string]connectors.Phase{
		"kubetail cloud": rt.KubetailCloud.State().Phase, "chatgpt": rt.ChatGPT.State().Phase, "google": rt.Google.State().Phase,
		"openrouter": rt.OpenRouter.State().Phase, "github": rt.GitHub.State().Phase, "aws": rt.AWS.State().Phase,
	}
}

// everyConnectorIs is connectorPhases with every connector in phase.
func everyConnectorIs(phase connectors.Phase) map[string]connectors.Phase {
	return map[string]connectors.Phase{
		"kubetail cloud": phase, "chatgpt": phase, "google": phase, "openrouter": phase, "github": phase, "aws": phase,
	}
}

// savedEntry is a saved provider key's entry.
const savedEntry = `{"v":1,"key":"sk-saved-0123456789abcdef"}`

// New returns while the keyring holds every call, with every connector and
// every provider the keyring restores Restoring, and closes with the reads
// still held. Ollama's switch is in app.db, so the keyring never holds it.
func TestTheLaunchDoesNotWaitForTheKeyring(t *testing.T) {
	t.Parallel()

	k := oskeyringtest.New()
	release := k.Hold()
	t.Cleanup(release)

	a, err := New(t.Context(), withDirs(t, Config{Keyring: k}))

	require.NoError(t, err)
	assert.Equal(t, everyConnectorIs(connectors.Restoring), connectorPhases(a.rt))
	credentials := testutil.Current(t, a.rt.ProviderCredentials.WatchCredentialsState, "the credentials")
	require.NotEmpty(t, credentials)
	for _, st := range credentials {
		if st.ID != catalog.OllamaID {
			assert.Equal(t, providercredentials.SourceRestoring, st.Source, st.ID)
		}
	}
	testutil.WaitReturn(t, func() { assert.NoError(t, a.Close()) }, "Close")
	release()
}

// One entry the keyring fails to read signs out its own service alone.
func TestABadEntrySignsOutItsOwnServiceAlone(t *testing.T) {
	t.Parallel()

	k := oskeyringtest.New()
	require.NoError(t, k.Set("openrouter-api-key", `{"v":1,"key":"sk-or-0123456789abcdef"}`))
	require.NoError(t, k.Set("github-token", `{"v":1,"token":"ghs_0123456789abcdef","login":"octocat"}`))
	k.FailGet("github-token", errors.New("read failed"))
	a, err := New(t.Context(), withDirs(t, Config{Keyring: oskeyring.Gate(k, oskeyring.Pace{})}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	awaitRestored(t, a.rt)

	assert.Equal(t, connectors.SignedOut, a.rt.GitHub.State().Phase)
	assert.Equal(t, connectors.Connected, a.rt.OpenRouter.State().Phase)
}

// A dismissed prompt is asked once for the whole launch: every read fails with
// no second probe, every connector is signed out, nothing is deleted, and a
// save afterwards still reaches the keyring.
func TestADismissedPromptIsAskedOnce(t *testing.T) {
	t.Parallel()

	k := oskeyringtest.New()
	require.NoError(t, k.Set("anthropic-api-key", savedEntry))
	seeded := len(k.Calls())
	k.FailGets(1, errors.New("dismissed"))
	a, err := New(t.Context(), withDirs(t, Config{Keyring: oskeyring.Gate(k, oskeyring.Pace{})}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	awaitRestored(t, a.rt)

	assert.Equal(t, everyConnectorIs(connectors.SignedOut), connectorPhases(a.rt))
	credentials := testutil.Current(t, a.rt.ProviderCredentials.WatchCredentialsState, "the credentials")
	require.NotEmpty(t, credentials)
	for _, st := range credentials {
		assert.False(t, st.HasSavedKey, st.ID)
	}
	assert.Equal(t, []oskeyringtest.Call{{Kind: oskeyringtest.Get, Account: "keyring-probe"}}, k.Calls()[seeded:])

	require.NoError(t, a.rt.ProviderCredentials.Save("groq", "sk-groq-0123456789abcdef"))
	assert.Contains(t, k.Calls(), oskeyringtest.Call{Kind: oskeyringtest.Set, Account: "groq-api-key"})
}
