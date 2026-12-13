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

package updatecheck

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roundTripFunc is a transport a test writes.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// countingReader is an endless body that counts what is read of it.
type countingReader struct{ read int }

func (r *countingReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	r.read += len(p)
	return len(p), nil
}

func (r *countingReader) Close() error { return nil }

// serveFetch answers every request with status and body.
func serveFetch(t *testing.T, status int, body []byte) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestFetch_ReturnsAVerifiedEnvelopeAsServed(t *testing.T) {
	body := fixture(t, "first-0.13.0.json")
	fetched, err := Fetch(t.Context(), NewClient(), serveFetch(t, http.StatusOK, body), "test", "", fixturePairs(t, "first"))
	require.NoError(t, err)
	assert.Equal(t, body, fetched.Data)
	assert.Empty(t, fetched.ETag)
	assert.Equal(t, "0.13.0", fetched.Manifest.Version.String())
}

func TestFetch_RefusesAnEnvelopeNoListedPairSigned(t *testing.T) {
	fetched, err := Fetch(t.Context(), NewClient(), serveFetch(t, http.StatusOK, fixture(t, "second-0.13.0.json")), "test", "", fixturePairs(t, "first"))
	assert.ErrorIs(t, err, ErrSignature)
	assert.Nil(t, fetched.Data)
}

func TestFetch_AsksOnlyForAnEnvelopeThatDiffersFromTheETags(t *testing.T) {
	body := fixture(t, "first-0.13.0.json")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(server.Close)

	fetched, err := Fetch(t.Context(), NewClient(), server.URL, "test", "", fixturePairs(t, "first"))
	require.NoError(t, err)
	assert.Equal(t, `"v1"`, fetched.ETag)

	_, err = Fetch(t.Context(), NewClient(), server.URL, "test", fetched.ETag, fixturePairs(t, "first"))
	assert.ErrorIs(t, err, ErrNotModified)

	fetched, err = Fetch(t.Context(), NewClient(), server.URL, "test", `"v0"`, fixturePairs(t, "first"))
	require.NoError(t, err)
	assert.Equal(t, body, fetched.Data)
}

func TestFetch_FailsA304ItDidNotAskFor(t *testing.T) {
	_, err := Fetch(t.Context(), NewClient(), serveFetch(t, http.StatusNotModified, nil), "test", "", nil)
	assert.ErrorContains(t, err, "304")
	assert.NotErrorIs(t, err, ErrNotModified)
}

func TestFetch_ReadsA404OrA403AsAbsent(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden} {
		_, err := Fetch(t.Context(), NewClient(), serveFetch(t, status, nil), "test", "", fixturePairs(t, "first"))
		assert.ErrorIs(t, err, ErrAbsent, status)
	}
}

func TestFetch_FailsAnotherStatusOrARedirect(t *testing.T) {
	_, err := Fetch(t.Context(), NewClient(), serveFetch(t, http.StatusInternalServerError, nil), "test", "", nil)
	assert.ErrorContains(t, err, "500")
	assert.NotErrorIs(t, err, ErrAbsent)

	absent := serveFetch(t, http.StatusNotFound, nil)
	redirect := httptest.NewServer(http.RedirectHandler(absent, http.StatusFound))
	t.Cleanup(redirect.Close)
	_, err = Fetch(t.Context(), NewClient(), redirect.URL, "test", "", nil)
	assert.ErrorContains(t, err, "302")
	assert.NotErrorIs(t, err, ErrAbsent)
}

func TestFetch_FailsARequestThatCannotBeMadeOrRead(t *testing.T) {
	_, err := Fetch(t.Context(), NewClient(), "://not a url", "test", "", nil)
	assert.Error(t, err)

	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	_, err = Fetch(t.Context(), NewClient(), server.URL, "test", "", nil)
	assert.Error(t, err)

	// The server closes the connection once the handler has written fewer
	// bytes than its Content-Length.
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	}))
	t.Cleanup(cut.Close)
	_, err = Fetch(t.Context(), NewClient(), cut.URL, "test", "", nil)
	assert.ErrorContains(t, err, "unexpected EOF")
}

func TestFetch_ReadsAtMostTheLimitAndOneByte(t *testing.T) {
	body := &countingReader{}
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: body, Request: req}, nil
	})}
	_, err := Fetch(t.Context(), client, "http://example.invalid", "test", "", fixturePairs(t, "first"))
	assert.ErrorIs(t, err, ErrTooLarge)
	assert.LessOrEqual(t, body.read, MaxEnvelope+1+512, "read past the limit")
	assert.GreaterOrEqual(t, body.read, MaxEnvelope+1)
}

func TestFetch_SendsTheUserAgentAndNothingThatNamesTheCaller(t *testing.T) {
	var header http.Header
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		header = req.Header.Clone()
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
	})}
	_, err := Fetch(t.Context(), client, "http://example.invalid", "kubetail-cli/0.12.1", "", nil)
	require.ErrorIs(t, err, ErrAbsent)
	assert.Equal(t, []string{"User-Agent"}, slices.Collect(maps.Keys(header)))
	assert.Equal(t, "kubetail-cli/0.12.1", header.Get("User-Agent"))
}

func TestFetch_FailsAStalledEndpointAtItsDeadline(t *testing.T) {
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(stalled.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := Fetch(ctx, NewClient(), stalled.URL, "test", "", nil)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}
