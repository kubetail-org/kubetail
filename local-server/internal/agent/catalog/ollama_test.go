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

package catalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/services/poke"
	"github.com/kubetail-org/kubetail/local-server/internal/services/providercredentials"
)

// OLLAMA_HOST is read as Ollama's own client reads it, so Kubetail dials the
// daemon `ollama run` would.
func TestOllamaBaseURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		host, want string
	}{
		{"", "http://127.0.0.1:11434"},
		{"  ", "http://127.0.0.1:11434"},
		{"example.com", "http://example.com:11434"},
		{"example.com:8080", "http://example.com:8080"},
		{"http://example.com", "http://example.com:80"},
		{"https://example.com/ollama", "https://example.com:443/ollama"},
		{"http://example.com:9000/", "http://example.com:9000"},
		{"10.0.0.5", "http://10.0.0.5:11434"},
		{"[::1]", "http://[::1]:11434"},
		{":11435", "http://127.0.0.1:11435"},
		// A wildcard binds every interface, and dialed means nothing.
		{"0.0.0.0", "http://127.0.0.1:11434"},
		{"0.0.0.0:9999", "http://127.0.0.1:9999"},
		{"[::]:11434", "http://[::1]:11434"},
		{"::", "http://[::1]:11434"},
	} {
		got, ok := OllamaBaseURL(tc.host)
		assert.True(t, ok, tc.host)
		assert.Equal(t, tc.want, got, tc.host)
	}
}

// Only a scheme of http or https, a host, a port and a path are used; any
// other value is refused whole, and the default dialed in its place. So a
// credential, in the authority, a query or a fragment, is never dialed or
// shown.
func TestOllamaBaseURLRefusesAnUnusableHost(t *testing.T) {
	t.Parallel()
	for _, host := range []string{
		"ftp://example.com",
		"http://user:secret@example.com:1",
		"https://gateway.example/ollama?token=abc",
		"http://example.com/ollama?",
		"http://example.com/ollama#token",
		"example.com:99999",
		"example.com:abc",
		"example.com:-1",
		"https://example.com:abc",
		"http://[::1",
	} {
		got, ok := OllamaBaseURL(host)
		assert.False(t, ok, host)
		assert.Equal(t, "http://127.0.0.1:11434", got, host)
	}
}

// ollamaRequest is one request a stub daemon answered.
type ollamaRequest struct {
	Method, Path, Body string
	Auth               bool
}

// ollamaStub is a daemon answering /api/tags with tags, or a 500 for "",
// /api/show with show by model name, and /v1/chat/completions with one
// streamed reply, under any prefix. It records each request and signals it on
// asked.
type ollamaStub struct {
	*httptest.Server
	asked    chan struct{}
	mu       sync.Mutex
	requests []ollamaRequest
}

// ollamaReply is a Chat Completions stream that answers "hi".
const ollamaReply = `data: {"id":"1","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"}}]}

data: {"id":"1","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`

func newOllamaStub(t *testing.T, tags string, show map[string]string) *ollamaStub {
	s := &ollamaStub{asked: make(chan struct{}, 64)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, ollamaRequest{Method: r.Method, Path: r.URL.Path, Body: string(body), Auth: r.Header.Get("Authorization") != ""})
		s.mu.Unlock()
		s.asked <- struct{}{}
		switch {
		case strings.HasSuffix(r.URL.Path, "/v1/chat/completions"):
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ollamaReply)
		case strings.HasSuffix(r.URL.Path, "/api/tags") && tags == "":
			http.Error(w, "down", http.StatusInternalServerError)
		case strings.HasSuffix(r.URL.Path, "/api/tags"):
			fmt.Fprint(w, tags)
		case strings.HasSuffix(r.URL.Path, "/api/show"):
			for name, answer := range show {
				if string(body) == `{"model":"`+name+`"}` {
					fmt.Fprint(w, answer)
					return
				}
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *ollamaStub) seen() []ollamaRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// ollamaRow is the ollama row at the stub's base URL.
func ollamaRow(baseURL string) llm.Provider {
	p := newOllamaProvider()
	p.BaseURL = baseURL
	return p
}

// A model is listed on the capabilities the daemon gives it: one that cannot
// complete is not a chat model, and a cloud-backed one runs on Ollama's
// servers. Tags that carry capabilities need no show, and nothing is signed.
func TestOllamaDiscoveryReadsTheCurrentTags(t *testing.T) {
	t.Parallel()
	stub := newOllamaStub(t, `{"models":[
		{"name":"qwen3:8b","capabilities":["completion","tools","thinking"]},
		{"name":"llama3:8b","capabilities":["completion"]},
		{"name":"nomic-embed-text:latest","capabilities":["embedding"]},
		{"name":"gpt-oss:120b-cloud","remote_host":"https://ollama.com:443","capabilities":["completion","tools"]}
	]}`, nil)

	models, err := ReadOllamaModels(t.Context(), ollamaRow(stub.URL))

	require.NoError(t, err)
	assert.Equal(t, []llm.Model{
		{ID: "qwen3:8b", Label: "qwen3:8b", Tools: true, Cache: llm.CacheAuto, BaseURL: stub.URL + "/v1"},
		{ID: "llama3:8b", Label: "llama3:8b", Cache: llm.CacheAuto, BaseURL: stub.URL + "/v1"},
	}, models)
	assert.Equal(t, []ollamaRequest{{Method: http.MethodGet, Path: "/api/tags"}}, stub.seen())
}

// A daemon whose tags carry no capabilities is asked for each model's. A
// cloud-backed model is never asked. No window is stated: the daemon serves a
// context of its own setting, not the model's trained length.
func TestOllamaDiscoveryAsksShowWhenTagsLacksCapabilities(t *testing.T) {
	t.Parallel()
	stub := newOllamaStub(t, `{"models":[
		{"name":"qwen3:8b"},
		{"name":"gpt-oss:120b-cloud","remote_host":"https://ollama.com:443"}
	]}`, map[string]string{
		"qwen3:8b": `{"capabilities":["completion","tools"],"model_info":{"general.architecture":"qwen3","qwen3.context_length":40960}}`,
	})

	models, err := ReadOllamaModels(t.Context(), ollamaRow(stub.URL))

	require.NoError(t, err)
	assert.Equal(t, []llm.Model{{ID: "qwen3:8b", Label: "qwen3:8b", Tools: true, Cache: llm.CacheAuto, BaseURL: stub.URL + "/v1"}}, models)
	assert.Equal(t, []ollamaRequest{
		{Method: http.MethodGet, Path: "/api/tags"},
		{Method: http.MethodPost, Path: "/api/show", Body: `{"model":"qwen3:8b"}`},
	}, stub.seen())
}

// A host with a path of its own keeps it, for the API and for each model's
// Chat Completions endpoint.
func TestOllamaDiscoveryKeepsTheHostsPath(t *testing.T) {
	t.Parallel()
	stub := newOllamaStub(t, `{"models":[{"name":"m","capabilities":["completion"]}]}`, nil)

	models, err := ReadOllamaModels(t.Context(), ollamaRow(stub.URL+"/ollama"))

	require.NoError(t, err)
	assert.Equal(t, "/ollama/api/tags", stub.seen()[0].Path)
	require.Len(t, models, 1)
	assert.Equal(t, stub.URL+"/ollama/v1", models[0].BaseURL)
}

// A model the daemon will not describe, or describes in another shape, is
// left out, and the others are listed.
func TestOllamaDiscoverySkipsAModelItCannotShow(t *testing.T) {
	t.Parallel()
	stub := newOllamaStub(t, `{"models":[{"name":"broken"},{"name":"garbled"},{"name":"good"}]}`, map[string]string{
		"garbled": `not json`,
		"good":    `{"capabilities":["completion"]}`,
	})

	models, err := ReadOllamaModels(t.Context(), ollamaRow(stub.URL))

	require.NoError(t, err)
	assert.Equal(t, []llm.Model{{ID: "good", Label: "good", Cache: llm.CacheAuto, BaseURL: stub.URL + "/v1"}}, models)
}

// A refused, garbled or cut-off list, a describe that fails in transit, a
// base URL that makes no request, and a daemon that is not there are each an
// error, so the read is tried again.
func TestOllamaDiscoveryFails(t *testing.T) {
	t.Parallel()
	for name, stub := range map[string]*ollamaStub{
		"tags refused": newOllamaStub(t, "", nil),
		"not json":     newOllamaStub(t, `not json`, nil),
	} {
		_, err := ReadOllamaModels(t.Context(), ollamaRow(stub.URL))
		assert.Error(t, err, name)
	}

	_, err := ReadOllamaModels(t.Context(), ollamaRow(noDaemon(t)))
	assert.Error(t, err, "no daemon")

	_, err = ReadOllamaModels(t.Context(), ollamaRow("http://[private-host"))
	require.Error(t, err, "a base URL that does not parse")
	assert.NotContains(t, err.Error(), "private-host", "catalogsync logs the error on every retry")

	for name, path := range map[string]string{"list cut off": "/api/tags", "describe dropped": "/api/show"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path {
				fmt.Fprint(w, `{"models":[{"name":"m"}]}`)
				return
			}
			// Promise a longer body than is sent, then hang up.
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, `{"models"`)
			conn, _, err := http.NewResponseController(w).Hijack()
			if assert.NoError(t, err) {
				conn.Close()
			}
		}))
		_, err := ReadOllamaModels(t.Context(), ollamaRow(srv.URL))
		assert.Error(t, err, name)
		srv.Close()
	}
}

// noDaemon is the base URL of a listener that hangs up on every connection,
// held until the test ends so no other test's server can take its port.
func noDaemon(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	return "http://" + ln.Addr().String()
}

// ollamaApp is the catalog with Ollama's debug base at baseURL, its catalog
// synced, read through reader.
func ollamaApp(t *testing.T, baseURL string, keys map[string]string, reader func(context.Context, llm.Provider) ([]llm.Model, error)) (*providercredentials.Service, *llm.Service) {
	t.Helper()
	baseURLs := map[string]string{OllamaID: baseURL}
	creds := newCredentials(t, credentials{keys: keys, baseURLs: baseURLs})
	svc := llm.New(New(Config{Credentials: creds, BaseURLs: baseURLs}).Providers()...)
	if reader == nil {
		reader = Models(baseURLs, "")
	}
	stop := creds.SyncCatalogs(poke.New(), svc, reader)
	t.Cleanup(stop)
	return creds, svc
}

// Off, Kubetail sends the daemon nothing. Turned on, it lists the daemon's
// models, a turn on one completes, unsigned, and turned off it lists none.
func TestOllamaIsDialedOnlyOnceTurnedOn(t *testing.T) {
	t.Parallel()
	stub := newOllamaStub(t, `{"models":[{"name":"m","capabilities":["completion","tools"]}]}`, nil)
	creds, svc := ollamaApp(t, stub.URL, nil, nil)
	frames, cancel := svc.WatchProvidersState()
	defer cancel()
	listed := func() []llm.Model {
		p, _ := svc.Provider(OllamaID)
		return p.Catalog
	}
	await := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			testutil.Recv(t, frames, what)
		}
	}

	// A negative assertion: a read would start at once, so a short window
	// shows none did.
	select {
	case <-stub.asked:
		t.Fatal("the daemon was asked while Ollama is off")
	case <-time.After(50 * time.Millisecond):
	}

	require.NoError(t, creds.SetEnabled(t.Context(), OllamaID, true))
	await("the daemon's models", func() bool { return len(listed()) > 0 })
	target, err := svc.Resolve(OllamaID, "m", "")
	require.NoError(t, err)
	_, err = target.Stream(t.Context(), "", []llm.Message{{Role: "user", Blocks: []llm.Block{llm.TextBlock("hi")}}}, "", nil, nil, func(llm.Chunk) {})
	require.NoError(t, err)
	seen := stub.seen()
	last := seen[len(seen)-1]
	assert.Equal(t, "/v1/chat/completions", last.Path)
	assert.False(t, last.Auth, "nothing signs Ollama")

	require.NoError(t, creds.SetEnabled(t.Context(), OllamaID, false))
	await("the models leave", func() bool { return len(listed()) == 0 })
}

// On with no daemon running, Ollama lists nothing and every other provider is
// as it was.
func TestOllamaWithNoDaemonListsNothing(t *testing.T) {
	t.Parallel()
	baseURL := noDaemon(t)
	reads := make(chan error, 8)
	models := Models(map[string]string{OllamaID: baseURL}, "")
	creds, svc := ollamaApp(t, baseURL, map[string]string{"openai": "sk-test-0123456789abcdef"}, func(ctx context.Context, p llm.Provider) ([]llm.Model, error) {
		m, err := models(ctx, p)
		if p.ID == OllamaID {
			reads <- err
		}
		return m, err
	})

	require.NoError(t, creds.SetEnabled(t.Context(), OllamaID, true))
	assert.Error(t, testutil.Recv(t, reads, "the failed read"))
	ollama, _ := svc.Provider(OllamaID)
	assert.Empty(t, ollama.Catalog)
	openai, _ := svc.Provider("openai")
	assert.NotEmpty(t, openai.Catalog)
}

// A daemon that cannot be reached is an error naming the failure, never the
// endpoint: catalogsync logs it on every retry.
func TestOllamaDiscoveryErrorNamesNoEndpoint(t *testing.T) {
	t.Parallel()
	baseURL := noDaemon(t)
	host := strings.TrimPrefix(baseURL, "http://")

	_, err := ReadOllamaModels(t.Context(), ollamaRow(baseURL+"/private-path"))

	require.Error(t, err)
	assert.NotContains(t, err.Error(), host)
	assert.NotContains(t, err.Error(), "private-path")
}

// The models are described a few at a time, so a slow daemon with many models
// is read within the read's deadline. They are listed in the daemon's order.
func TestOllamaDiscoveryShowsSeveralModelsAtOnce(t *testing.T) {
	t.Parallel()
	const models = ollamaShowLimit + 2
	arrived := make(chan struct{}, models)
	release := make(chan struct{})
	var mu sync.Mutex
	inFlight, most := 0, 0
	var tags []string
	for i := range models {
		tags = append(tags, fmt.Sprintf(`{"name":"m%d"}`, i))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			fmt.Fprintf(w, `{"models":[%s]}`, strings.Join(tags, ","))
			return
		}
		mu.Lock()
		inFlight++
		most = max(most, inFlight)
		mu.Unlock()
		arrived <- struct{}{}
		<-release
		mu.Lock()
		inFlight--
		mu.Unlock()
		fmt.Fprint(w, `{"capabilities":["completion"]}`)
	}))
	t.Cleanup(srv.Close)

	done := make(chan []llm.Model, 1)
	go func() {
		listed, err := ReadOllamaModels(t.Context(), ollamaRow(srv.URL))
		assert.NoError(t, err)
		done <- listed
	}()
	for range ollamaShowLimit {
		testutil.Recv(t, arrived, "a show in flight beside the others")
	}
	close(release)
	listed := testutil.Recv(t, done, "the read")

	require.Len(t, listed, models)
	for i, m := range listed {
		assert.Equal(t, fmt.Sprintf("m%d", i), m.ID)
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, ollamaShowLimit, most, "no more than the limit at once")
}

// ollamaTimeout is a transport timeout naming an endpoint.
type ollamaTimeout struct{}

func (ollamaTimeout) Error() string   { return "dial tcp private-host:1: i/o timeout" }
func (ollamaTimeout) Timeout() bool   { return true }
func (ollamaTimeout) Temporary() bool { return true }

// Each kind of failure keeps its kind and drops the endpoint; a read whose
// context ended is that context's error.
func TestOllamaReachErrorKeepsTheKindAlone(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]string{
		&net.DNSError{Err: "no such host", Name: "private-host"}: "catalog: ollama's host was not found",
		ollamaTimeout{}: "catalog: ollama did not answer in time",
		errors.New("dial tcp private-host:1: refused"): "catalog: ollama could not be reached",
	} {
		assert.EqualError(t, ollamaReachError(t.Context(), err), want)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorIs(t, ollamaReachError(ctx, errors.New("dial tcp private-host:1")), context.Canceled)
}

// The warning for a model left out names the model, so the user can tell
// which. Serial: it swaps the default logger.
func TestASkippedModelIsNamedInTheWarning(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	var logged bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	stub := newOllamaStub(t, `{"models":[{"name":"broken:7b"}]}`, nil)

	_, err := ReadOllamaModels(t.Context(), ollamaRow(stub.URL))

	require.NoError(t, err)
	assert.Contains(t, logged.String(), "broken:7b")
}
