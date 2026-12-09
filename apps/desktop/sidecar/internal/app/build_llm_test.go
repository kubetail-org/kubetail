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
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/catalog"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/lifecycle"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oskeyring/oskeyringtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/chatgpt"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/google"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/openrouter"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/providercredentials"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/providercredentials/providercredentialstest"
)

// everyCatalog is the catalog with every provider it can list, each keyed.
func everyCatalog(t *testing.T) catalog.Catalog {
	keys := map[string]string{}
	for id := range catalog.KeyVars() {
		keys[id] = "key-0123456789abcdef"
	}
	return catalog.New(catalog.Config{Credentials: newProviderCredentials(t, keys, nil), Fake: llm.NewFake(0)})
}

// newProviderCredentials is every provider's credentials service over an
// empty keyring, holding keys as the environment's.
func newProviderCredentials(t *testing.T, keys, baseURLs map[string]string) *providercredentials.Service {
	t.Helper()
	s, err := providercredentials.New(providercredentials.Config{Keyring: oskeyringtest.New(), Providers: catalog.Providers(baseURLs, ""), EnvKeys: keys, Settings: providercredentialstest.NewSettings()})
	require.NoError(t, err)
	t.Cleanup(s.Close)
	return s
}

// The catalog is the config's: each provider at the base URL a debug build
// moved it to, then the fake when asked for.
func TestTheCatalogIsTheConfigs(t *testing.T) {
	t.Parallel()

	cfg := Config{
		LLMBaseURLs: map[string]string{"anthropic": "http://127.0.0.1:1"},
		AddFake:     true,
	}
	keys := newProviderCredentials(t, map[string]string{"anthropic": "sk-ant-test-0123456789abcdef"}, cfg.LLMBaseURLs)
	providers := newCatalog(cfg, keys).Providers()

	require.Len(t, providers, len(catalog.Providers(nil, ""))+1)
	assert.Equal(t, keys.Signer("anthropic"), providers[0].Signer)
	assert.Equal(t, "http://127.0.0.1:1", providers[0].BaseURL)
	assert.Equal(t, "fake", providers[len(providers)-1].ID)
}

// The fake is a debug build's alone, and last: a release-shaped config lists only
// the rows it was given.
func TestTheFakeIsListedOnlyWhenAsked(t *testing.T) {
	t.Parallel()

	// The models are the catalogs flattened, so the providers are read off them in
	// order, each named once however many models it lists.
	providers := func(addFake bool) []string {
		a, err := New(t.Context(), withDirs(t, Config{LLMKeys: map[string]string{"anthropic": "sk-ant-test"}, AddFake: addFake}))
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, a.Close()) })
		ts := serveApp(t, a)
		var body struct {
			Data struct {
				Models []struct{ Provider struct{ ID string } } `json:"modelsStateWatch"`
			}
		}
		require.NoError(t, json.Unmarshal([]byte(firstFrame(t, ts.URL, `subscription { modelsStateWatch { provider { id } } }`)), &body))
		var ids []string
		for _, m := range body.Data.Models {
			if len(ids) == 0 || ids[len(ids)-1] != m.Provider.ID {
				ids = append(ids, m.Provider.ID)
			}
		}
		return ids
	}

	assert.Equal(t, []string{"anthropic"}, providers(false))
	assert.Equal(t, []string{"anthropic", "fake"}, providers(true))
}

// Every keyed provider is in llm.Service from launch; one with no credential lists
// no model, a save lists its written catalog on modelsStateWatch and a delete
// empties it.
func TestAKeyedRowListsItsModelsWhileItHasACredential(t *testing.T) {
	t.Parallel()

	rt, err := build(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })
	stop, err := lifecycle.StartAll(t.Context(), rt.parts)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, stop(context.Background())) })
	for id := range catalog.KeyVars() {
		_, ok := rt.LLM.Provider(id)
		assert.True(t, ok, "%s is listed from launch", id)
	}

	frames, cancel := rt.LLM.WatchProvidersState()
	defer cancel()
	listed := func() bool {
		p, _ := rt.LLM.Provider("groq")
		return len(p.Catalog) > 0
	}
	assert.False(t, listed(), "no credential, no model")
	awaitRestored(t, rt)
	require.NoError(t, rt.ProviderCredentials.Save("groq", "gsk-saved-0123456789abcdef"))
	for !listed() {
		testutil.Recv(t, frames, "groq's models")
	}
	require.NoError(t, rt.ProviderCredentials.Delete("groq"))
	for listed() {
		testutil.Recv(t, frames, "groq's models leave")
	}
}

// With OPENROUTER_API_KEY set the connector still connects and disconnects,
// and the provider signs with the saved key, then the environment key.
func TestOpenRouterFallsBackAfterADisconnect(t *testing.T) {
	t.Parallel()

	const envKey, savedKey = "sk-or-env-0123456789abcdef", "sk-or-saved-0123456789abcdef"
	rt, err := build(t.Context(), withDirs(t, Config{LLMKeys: map[string]string{openrouter.ID: envKey}}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })
	awaitRestored(t, rt)
	require.NoError(t, rt.OpenRouter.Disconnect(), "the environment key no longer refuses it")

	p, ok := rt.LLM.Provider(openrouter.ID)
	require.True(t, ok)
	assert.Equal(t, rt.ProviderCredentials.Signer(openrouter.ID), p.Signer)
	assert.Empty(t, p.Key)
	assert.NotEmpty(t, p.Catalog)

	bearer := func() string {
		t.Helper()
		target, err := rt.LLM.Resolve(openrouter.ID, p.Catalog[0].ID, p.Catalog[0].DefaultEffort)
		require.NoError(t, err)
		r, err := http.NewRequest(http.MethodPost, openrouter.APIBaseURL+"/chat/completions", nil)
		require.NoError(t, err)
		require.NoError(t, target.Provider.Signer.Sign(r))
		return r.Header.Get("Authorization")
	}
	assert.Equal(t, "Bearer "+envKey, bearer())
	require.NoError(t, rt.ProviderCredentials.Save(openrouter.ID, savedKey))
	assert.Equal(t, "Bearer "+savedKey, bearer())
	require.NoError(t, rt.ProviderCredentials.Delete(openrouter.ID))
	assert.Equal(t, "Bearer "+envKey, bearer())
}

// The service signs the google row at the project's Vertex AI endpoint
// whenever the launch found a project, a Gemini key or not.
func TestTheGoogleRowFollowsTheProject(t *testing.T) {
	t.Parallel()

	vertexBase := google.BaseURL("my-project", "global")
	rows := func(cfg Config) (*Runtime, llm.Provider, bool) {
		t.Helper()
		rt, err := build(t.Context(), withDirs(t, cfg))
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, rt.Close()) })
		p, ok := rt.LLM.Provider(google.ID)
		return rt, p, ok
	}

	rt, p, ok := rows(Config{Getenv: googleEnv("my-project")})
	require.True(t, ok)
	assert.Equal(t, rt.ProviderCredentials.Signer(google.ID), p.Signer)
	assert.Equal(t, vertexBase, p.BaseURL)
	assert.Equal(t, "my-project", rt.Google.Project())

	_, _, ok = rows(Config{})
	assert.False(t, ok, "no project")

	_, _, ok = rows(Config{Getenv: googleEnv("my-project"), LLMKeys: map[string]string{"gemini": "gm-0123456789abcdef"}})
	assert.True(t, ok, "a Gemini key does not hide Vertex AI")
}

// The state watch lists exactly the providers the catalog holds, less the fake, with
// and without a project, and the service signs each one but Ollama, which
// nothing signs. One part syncs every provider's catalog.
func TestTheStateWatchListsEveryProviderTheCatalogHolds(t *testing.T) {
	t.Parallel()

	for _, getenv := range []func(string) string{nil, googleEnv("my-project")} {
		a, err := New(t.Context(), withDirs(t, Config{Getenv: getenv, AddFake: true}))
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, a.Close()) })
		rt := a.rt

		var held, listed []string
		for _, p := range testutil.Current(t, rt.LLM.WatchProvidersState, "the providers") {
			if p.ID == "fake" {
				continue
			}
			held = append(held, p.ID)
			if p.ID == catalog.OllamaID {
				assert.Nil(t, p.Signer)
			} else {
				assert.Equal(t, rt.ProviderCredentials.Signer(p.ID), p.Signer, p.ID)
			}
		}
		for _, st := range testutil.Current(t, rt.ProviderCredentials.WatchCredentialsState, "the credentials") {
			listed = append(listed, st.ID)
		}
		assert.Equal(t, held, listed)
		assert.Contains(t, listed, chatgpt.ID)
		assert.Equal(t, getenv != nil, slices.Contains(listed, google.ID))
		assert.GreaterOrEqual(t, partIndex(t, a, "provider catalogs"), 0)
		for _, gone := range []string{"chatgpt catalog", "google catalog"} {
			assert.False(t, slices.ContainsFunc(rt.parts, func(p lifecycle.Part) bool { return p.Name == gone }), gone)
		}
	}
}

// googleEnv is an environment naming project as GOOGLE_CLOUD_PROJECT.
func googleEnv(project string) func(string) string {
	return func(name string) string {
		if name == "GOOGLE_CLOUD_PROJECT" {
			return project
		}
		return ""
	}
}

// The project is read through Getenv as Google's own tools read it, and one
// that builds no endpoint is none, so the row says to set one.
func TestFindGoogleProject(t *testing.T) {
	t.Parallel()

	env := map[string]string{"GOOGLE_CLOUD_PROJECT": "my-project", "GOOGLE_CLOUD_LOCATION": "us-east5"}
	project, base := findGoogleProject(func(name string) string { return env[name] })
	assert.Equal(t, "my-project", project)
	assert.Equal(t, "https://us-east5-aiplatform.googleapis.com/v1/projects/my-project/locations/us-east5/endpoints/openapi", base)

	project, base = findGoogleProject(googleEnv("My-Project"))
	assert.Empty(t, project, "malformed")
	assert.Empty(t, base, "malformed")

	project, base = findGoogleProject(nil)
	assert.Empty(t, project, "no Getenv")
	assert.Empty(t, base, "no Getenv")
}

// OLLAMA_HOST moves the Ollama row, unless a debug build moved it already.
// The map it is handed is never written.
func TestWithOllamaHost(t *testing.T) {
	t.Parallel()
	env := func(host string) func(string) string {
		return func(name string) string {
			if name == "OLLAMA_HOST" {
				return host
			}
			return ""
		}
	}
	debug := map[string]string{"groq": "http://127.0.0.1:1"}

	assert.Equal(t, map[string]string{"groq": "http://127.0.0.1:1", catalog.OllamaID: "http://gpu.lan:8080"}, withOllamaHost(debug, env("gpu.lan:8080")))
	assert.Equal(t, map[string]string{catalog.OllamaID: "http://127.0.0.1:11434"}, withOllamaHost(nil, env("")), "the default")
	assert.Equal(t, map[string]string{"groq": "http://127.0.0.1:1"}, debug, "the given map is never written")

	moved := map[string]string{catalog.OllamaID: "http://127.0.0.1:2"}
	assert.Equal(t, moved, withOllamaHost(moved, env("gpu.lan:8080")), "a debug base wins")
	assert.Nil(t, withOllamaHost(nil, nil), "no Getenv")
}

// A value Kubetail cannot use warns, naming the variable and never its value,
// and dials the default. Serial: it swaps the default logger.
func TestAnUnusableOllamaHostWarnsWithoutTheValue(t *testing.T) {
	var logged bytes.Buffer
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))

	got := withOllamaHost(nil, func(string) string { return "ftp://private-host.lan" })

	assert.Equal(t, map[string]string{catalog.OllamaID: "http://127.0.0.1:11434"}, got)
	assert.Contains(t, logged.String(), "OLLAMA_HOST")
	assert.NotContains(t, logged.String(), "private-host")
}

// The user's Ollama switch is a setting, so it survives a restart.
func TestTheOllamaSwitchSurvivesARestart(t *testing.T) {
	t.Parallel()
	cfg := withDirs(t, Config{Keyring: oskeyringtest.New()})
	a, err := New(t.Context(), cfg)
	require.NoError(t, err)
	awaitRestored(t, a.rt)
	st, _ := a.rt.ProviderCredentials.State(catalog.OllamaID)
	assert.False(t, st.Enabled, "off until the user turns it on")
	require.NoError(t, a.rt.ProviderCredentials.SetEnabled(t.Context(), catalog.OllamaID, true))
	require.NoError(t, a.Close())

	b, err := New(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, b.Close()) })
	awaitRestored(t, b.rt)
	st, _ = b.rt.ProviderCredentials.State(catalog.OllamaID)
	assert.True(t, st.Enabled)
}

// A debug build's keyed base with no host fails the build, naming the provider.
func TestABadKeyedBaseFailsTheBuild(t *testing.T) {
	t.Parallel()

	_, err := build(t.Context(), withDirs(t, Config{LLMBaseURLs: map[string]string{"groq": "localhost:8080"}}))

	assert.ErrorContains(t, err, "groq")
}

// A provider with an environment key lists its models before the keyring
// answers; one with a saved key alone lists them once it does.
func TestAnEnvironmentKeyListsItsModelsAtOnce(t *testing.T) {
	t.Parallel()

	k := oskeyringtest.New()
	require.NoError(t, k.Set("anthropic-api-key", savedEntry))
	release := k.Hold(oskeyringtest.Get)
	t.Cleanup(release)
	a, err := New(t.Context(), withDirs(t, Config{Keyring: k, LLMKeys: map[string]string{"openai": "sk-env-0123456789abcdef"}}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })
	startApp(t, a)
	listed := func(id string) bool {
		p, _ := a.rt.LLM.Provider(id)
		return len(p.Catalog) > 0
	}

	require.Eventually(t, func() bool { return listed("openai") }, testutil.Timeout, time.Millisecond, "the environment key's provider")
	assert.False(t, listed("anthropic"), "the saved key is unread")

	release()
	require.Eventually(t, func() bool { return listed("anthropic") }, testutil.Timeout, time.Millisecond, "the saved key's provider")
}
