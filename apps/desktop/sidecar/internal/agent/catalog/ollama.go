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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
)

// OllamaID is the Ollama row's id.
const OllamaID = "ollama"

// OllamaHostVar names the user's Ollama daemon, as every Ollama client reads it.
const OllamaHostVar = "OLLAMA_HOST"

// The daemon's own port, and the daemon on loopback at it.
const (
	ollamaDefaultPort    = "11434"
	ollamaDefaultBaseURL = "http://127.0.0.1:" + ollamaDefaultPort
)

// OllamaBaseURL is the address of the daemon host names, read as Ollama's own
// client reads OLLAMA_HOST: a host or host:port, or an http(s) URL with its
// path kept. No scheme is http on the daemon's port; a scheme with no port is
// its own default port. A wildcard host dials loopback. Only a scheme, a host,
// a port and a path are used: ok is false for any other value, with the
// default in its place, so a credential in it is never dialed or shown.
func OllamaBaseURL(host string) (baseURL string, ok bool) {
	host = strings.TrimSpace(host)
	if host == "" {
		return ollamaDefaultBaseURL, true
	}
	hasScheme := strings.Contains(host, "://")
	if !hasScheme {
		// A bare IPv6 address is a host, not a host:port.
		if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
			host = "[" + host + "]"
		}
		host = "http://" + host
	}
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || strings.ContainsAny(host, "?#") {
		return ollamaDefaultBaseURL, false
	}
	port := u.Port()
	switch {
	case port != "":
		if !validPort(port) {
			return ollamaDefaultBaseURL, false
		}
	case !hasScheme:
		port = ollamaDefaultPort
	case u.Scheme == "http":
		port = "80"
	default:
		port = "443"
	}
	name := u.Hostname()
	switch name {
	case "", "0.0.0.0":
		name = "127.0.0.1"
	case "::":
		name = "::1"
	}
	base := url.URL{Scheme: u.Scheme, Host: net.JoinHostPort(name, port), Path: strings.TrimSuffix(u.Path, "/")}
	return base.String(), true
}

// validPort is a port number a URL can hold.
func validPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n >= 0 && n <= 65535
}

// newOllamaProvider is the user's Ollama daemon. Its base URL is the daemon's
// address, which its API is under; each model it lists is served on the
// OpenAI-compatible endpoint below it.
func newOllamaProvider() llm.Provider {
	return llm.Provider{
		ID: OllamaID, Label: "Ollama", Dialect: llm.DialectChatCompletions,
		BaseURL: ollamaDefaultBaseURL,
	}
}

// ollamaTag is one model of GET /api/tags. Capabilities is absent on a daemon
// that does not list them there.
type ollamaTag struct {
	Name         string   `json:"name"`
	RemoteHost   string   `json:"remote_host"`
	Capabilities []string `json:"capabilities"`
}

// ollamaShowLimit is how many models are described at once: enough that a
// slow daemon with many models is read within catalogsync's deadline.
const ollamaShowLimit = 4

// errOllamaAnswer is an answer the daemon gave that Kubetail cannot use: a
// refusal, or a body of another shape.
var errOllamaAnswer = errors.New("catalog: ollama's answer")

// ReadOllamaModels reads the daemon's pulled models off p: GET /api/tags, then
// POST /api/show for each model listed without capabilities. A model is
// listed when it completes; a cloud-backed one, which runs on Ollama's
// servers, never is, nor one the daemon will not describe. No context window
// is stated: the daemon serves the context of its own setting, not the
// model's trained length. Nothing is signed.
func ReadOllamaModels(ctx context.Context, p llm.Provider) ([]llm.Model, error) {
	var tags struct {
		Models []ollamaTag `json:"models"`
	}
	if err := ollamaCall(ctx, p, http.MethodGet, p.BaseURL+"/api/tags", nil, &tags); err != nil {
		return nil, err
	}
	// Each tag's capabilities, by its place, so the list keeps the daemon's
	// order; nil for a model left out.
	capabilities := make([][]string, len(tags.Models))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(ollamaShowLimit)
	for i, tag := range tags.Models {
		switch {
		case tag.RemoteHost != "":
			// Cloud-backed: never described, so never listed.
		case tag.Capabilities != nil:
			capabilities[i] = tag.Capabilities
		default:
			g.Go(func() error {
				var err error
				capabilities[i], err = ollamaShowCapabilities(gctx, p, tag.Name)
				return err
			})
		}
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	var models []llm.Model
	for i, tag := range tags.Models {
		if !slices.Contains(capabilities[i], "completion") {
			continue
		}
		models = append(models, llm.Model{
			ID: tag.Name, Label: tag.Name, Tools: slices.Contains(capabilities[i], "tools"),
			Cache: llm.CacheAuto, BaseURL: p.BaseURL + "/v1",
		})
	}
	return models, nil
}

// ollamaShowCapabilities is what POST /api/show says model can do: nil for a
// model the daemon will not describe, which costs that model alone.
func ollamaShowCapabilities(ctx context.Context, p llm.Provider, model string) ([]string, error) {
	var show struct {
		Capabilities []string `json:"capabilities"`
	}
	body, _ := json.Marshal(map[string]string{"model": model}) // a map of strings encodes
	err := ollamaCall(ctx, p, http.MethodPost, p.BaseURL+"/api/show", body, &show)
	if errors.Is(err, errOllamaAnswer) {
		slog.Warn("catalog: leaving out an Ollama model the daemon would not describe", "model", model, "err", err)
		return nil, nil
	}
	return show.Capabilities, err
}

// ollamaReachError is a request that never got an answer, as its kind alone:
// the error a transport returns names the endpoint, which is the user's own
// configuration and is logged on every retry.
func ollamaReachError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var dnsErr *net.DNSError
	var netErr net.Error
	switch {
	case errors.As(err, &dnsErr):
		return errors.New("catalog: ollama's host was not found")
	case errors.As(err, &netErr) && netErr.Timeout():
		return errors.New("catalog: ollama did not answer in time")
	}
	return errors.New("catalog: ollama could not be reached")
}

// ollamaCall sends one request to the daemon and decodes its answer into out.
func ollamaCall(ctx context.Context, p llm.Provider, method, endpoint string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		// Its error quotes the endpoint.
		return errors.New("catalog: ollama's address makes no request")
	}
	resp, err := llm.SignedDo(p, req)
	if err != nil {
		return ollamaReachError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %d", errOllamaAnswer, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBody))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: %w", errOllamaAnswer, err)
	}
	return nil
}
