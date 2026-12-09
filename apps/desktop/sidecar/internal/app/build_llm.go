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
	"context"
	"log/slog"
	"maps"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/catalog"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/lifecycle"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/chatgpt"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/google"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/openrouter"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/providercredentials"
)

// readProviderEnv reads from the environment where the Google and Ollama
// rows dial. It runs after the login shell's import, which sets them on macOS.
func (b *builder) readProviderEnv(context.Context) error {
	b.cfg.googleProject, b.cfg.vertexBaseURL = findGoogleProject(b.cfg.Getenv)
	b.cfg.LLMBaseURLs = withOllamaHost(b.cfg.LLMBaseURLs, b.cfg.Getenv)
	return nil
}

// buildLLM builds the provider credentials over the connectors, the catalog
// they sign and the LLM service over its providers.
func (b *builder) buildLLM(context.Context) error {
	rt, cfg := b.rt, b.cfg

	var err error
	rt.ProviderCredentials, err = providercredentials.New(providercredentials.Config{
		Keyring:    b.keyring,
		Providers:  catalog.Providers(cfg.LLMBaseURLs, cfg.vertexBaseURL),
		EnvKeys:    cfg.LLMKeys,
		Connectors: map[string]providercredentials.Connector{openrouter.ID: rt.OpenRouter, chatgpt.ID: rt.ChatGPT, google.ID: rt.Google},
		Settings:   b.settingsStore,
	})
	if err != nil {
		return err
	}
	rt.add("provider credentials service", lifecycle.CloseFunc(func() error { rt.ProviderCredentials.Close(); return nil }))

	rt.Catalog = newCatalog(cfg, rt.ProviderCredentials)
	rt.LLM = llm.New(rt.Catalog.Providers()...)
	rt.add("provider catalogs", lifecycle.StartFunc(func(context.Context) (func(context.Context) error, error) {
		stop := rt.ProviderCredentials.SyncCatalogs(rt.Poke, rt.LLM, catalog.Models(cfg.LLMBaseURLs, cfg.vertexBaseURL))
		return func(context.Context) error { stop(); return nil }, nil
	}))
	return nil
}

// newCatalog is the providers cfg lists, each at the base URL a debug build
// moved it to and signed by creds, then the fake when asked for.
func newCatalog(cfg Config, creds *providercredentials.Service) catalog.Catalog {
	fake := cfg.fake
	if fake == nil && cfg.AddFake {
		fake = llm.NewFake(llm.FakeChunkDelay)
	}
	return catalog.New(catalog.Config{
		Credentials: creds, BaseURLs: cfg.LLMBaseURLs,
		VertexBaseURL: cfg.vertexBaseURL, Fake: fake,
	})
}

// withOllamaHost is baseURLs with the Ollama row at the daemon OLLAMA_HOST
// names, unless a debug build moved it. A value it cannot use warns, naming the
// variable and never its value, and keeps the default. With no getenv it is
// baseURLs.
func withOllamaHost(baseURLs map[string]string, getenv func(string) string) map[string]string {
	if getenv == nil {
		return baseURLs
	}
	if _, moved := baseURLs[catalog.OllamaID]; moved {
		return baseURLs
	}
	base, ok := catalog.OllamaBaseURL(getenv(catalog.OllamaHostVar))
	if !ok {
		slog.Warn("could not use the Ollama host; dialing its default", "variable", catalog.OllamaHostVar)
	}
	out := maps.Clone(baseURLs)
	if out == nil {
		out = map[string]string{}
	}
	out[catalog.OllamaID] = base
	return out
}

// findGoogleProject is the Google Cloud project getenv names and its Vertex AI
// endpoint. Both are empty when getenv is nil or names none, and when the
// project builds no endpoint, so the row never shows a project it cannot sign.
func findGoogleProject(getenv func(string) string) (project, vertexBaseURL string) {
	if getenv == nil {
		return "", ""
	}
	project, location := google.FindProject(getenv)
	if base := google.BaseURL(project, location); base != "" {
		return project, base
	}
	return "", ""
}
