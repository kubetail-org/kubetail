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

package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/cli/internal/updatecheck"
)

// fixture reads a file of updatecheck's testdata/.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", name))
	require.NoError(t, err)
	return data
}

func fixturePair(t *testing.T, name string) updatecheck.Pair {
	t.Helper()
	return updatecheck.Pair{
		MLDSA87:   fixture(t, name+".ml_dsa_87.der"),
		ECDSAP384: fixture(t, name+".ecdsa_p384.der"),
	}
}

// serve answers every request with status and body.
func serve(t *testing.T, status int, body []byte) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// runCheck runs the check against endpoint, trusting the fixture pair first.
func runCheck(t *testing.T, endpoint string, args ...string) (int, string, string) {
	t.Helper()
	c := checker{client: newClient(), endpoint: endpoint, pairs: []updatecheck.Pair{fixturePair(t, "first")}}
	var stdout, stderr bytes.Buffer
	code := c.run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRun_PassesAVerifiedEnvelopeThatOffersTheVersion(t *testing.T) {
	code, stdout, stderr := runCheck(t, serve(t, http.StatusOK, fixture(t, "first-0.13.0.json")), "0.13.0")
	assert.Equal(t, 0, code, stderr)
	assert.Equal(t, "offers 0.13.0\n", stdout)
}

func TestRun_FailsAnEnvelopeThatOffersAnotherVersion(t *testing.T) {
	code, stdout, stderr := runCheck(t, serve(t, http.StatusOK, fixture(t, "first-0.13.0.json")), "0.14.0")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "offers 0.13.0, not 0.14.0")
}

func TestRun_FailsAnEnvelopeNoTrustedPairSigned(t *testing.T) {
	for _, allowAbsent := range [][]string{nil, {"-allow-absent"}} {
		args := append(allowAbsent, "0.13.0")
		code, stdout, stderr := runCheck(t, serve(t, http.StatusOK, fixture(t, "second-0.13.0.json")), args...)
		assert.Equal(t, 1, code, args)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, updatecheck.ErrSignature.Error())
	}
}

func TestRun_FailsAnEnvelopeOverTheLimit(t *testing.T) {
	body := []byte(strings.Repeat(" ", updatecheck.MaxEnvelope+1))
	code, _, stderr := runCheck(t, serve(t, http.StatusOK, body), "0.13.0")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, updatecheck.ErrTooLarge.Error())
}

func TestRun_PassesAnAbsentEnvelopeOnlyWhenAllowed(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden} {
		endpoint := serve(t, status, nil)

		code, stdout, _ := runCheck(t, endpoint, "-allow-absent", "0.13.0")
		assert.Equal(t, 0, code, status)
		assert.Contains(t, stdout, "public reads are untested", status)

		code, stdout, stderr := runCheck(t, endpoint, "0.13.0")
		assert.Equal(t, 1, code, status)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "no envelope", status)
	}
}

func TestRun_FailsAnotherStatusOrAFailedRequest(t *testing.T) {
	code, _, stderr := runCheck(t, serve(t, http.StatusInternalServerError, nil), "-allow-absent", "0.13.0")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "500")

	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	code, _, _ = runCheck(t, server.URL, "-allow-absent", "0.13.0")
	assert.Equal(t, 1, code)

	code, _, _ = runCheck(t, "://not a url", "0.13.0")
	assert.Equal(t, 1, code)
}

func TestRun_FailsARedirectEvenToAnAbsentEnvelope(t *testing.T) {
	absent := serve(t, http.StatusForbidden, nil)
	server := httptest.NewServer(http.RedirectHandler(absent, http.StatusFound))
	t.Cleanup(server.Close)
	code, stdout, stderr := runCheck(t, server.URL, "-allow-absent", "0.13.0")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "302")
}

func TestRun_FailsABodyCutShortAfterTheHeaders(t *testing.T) {
	// The server closes the connection once the handler has written fewer
	// bytes than its Content-Length.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	}))
	t.Cleanup(server.Close)
	code, stdout, stderr := runCheck(t, server.URL, "-allow-absent", "0.13.0")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "unexpected EOF")
}

func TestRun_RefusesBadArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"0.13.0", "0.14.0"}, {"-unknown", "0.13.0"}, {"v0.13.0"},
		{"0.13.0+build.2"}, {"0.13.0-rc.1"}} {
		code, _, stderr := runCheck(t, "http://127.0.0.1:0", args...)
		assert.Equal(t, 2, code, args)
		assert.NotEmpty(t, stderr, args)
	}
}
