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
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// signingPair is a pair a test signs with.
type signingPair struct {
	pair  Pair
	mlDSA *mldsa.PrivateKey
	ecdsa *ecdsa.PrivateKey
}

func newSigningPair(t *testing.T) signingPair {
	t.Helper()
	mlDSA, err := mldsa.GenerateKey(mldsa.MLDSA87())
	require.NoError(t, err)
	ecKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	return signingPair{
		pair:  Pair{MLDSA87: marshalPublicKey(t, mlDSA.PublicKey()), ECDSAP384: marshalPublicKey(t, &ecKey.PublicKey)},
		mlDSA: mlDSA,
		ecdsa: ecKey,
	}
}

// signedEnvelope is an envelope offering version on the stable channel,
// signed by both keys of each of signers.
func signedEnvelope(t *testing.T, version string, signers ...signingPair) []byte {
	t.Helper()
	payload := fmt.Appendf(nil, `{"version":%q,"channel":"stable"}`, version)
	signed := pae(PayloadType, payload)
	var sigs []map[string]string
	for _, s := range signers {
		mlSig, err := s.mlDSA.Sign(rand.Reader, signed, crypto.Hash(0))
		require.NoError(t, err)
		digest := sha512.Sum384(signed)
		ecSig, err := ecdsa.SignASN1(rand.Reader, s.ecdsa, digest[:])
		require.NoError(t, err)
		sigs = append(sigs,
			map[string]string{"keyid": keyID(s.pair.MLDSA87), "sig": base64.StdEncoding.EncodeToString(mlSig)},
			map[string]string{"keyid": keyID(s.pair.ECDSAP384), "sig": base64.StdEncoding.EncodeToString(ecSig)})
	}
	data, err := json.Marshal(map[string]any{
		"payloadType": PayloadType,
		"payload":     base64.StdEncoding.EncodeToString(payload),
		"signatures":  sigs,
	})
	require.NoError(t, err)
	return data
}

// testClock is a clock a test moves.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// testEndpoint serves an envelope, or a status, and reports each request.
type testEndpoint struct {
	url string

	mu       sync.Mutex
	status   int
	body     []byte
	stall    bool
	requests int

	// ifNoneMatch is the If-None-Match of the last request, and
	// notModified how many requests were answered 304.
	ifNoneMatch string
	notModified int

	// arrived and cancelled receive a value as a request arrives and as a
	// stalled one is cancelled.
	arrived   chan struct{}
	cancelled chan struct{}
}

func newTestEndpoint(t *testing.T) *testEndpoint {
	t.Helper()
	e := &testEndpoint{status: http.StatusNotFound, arrived: make(chan struct{}, 100), cancelled: make(chan struct{}, 100)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.requests++
		e.ifNoneMatch = r.Header.Get("If-None-Match")
		status, body, stall := e.status, e.body, e.stall
		etag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
		if status == http.StatusOK && !stall && e.ifNoneMatch == etag {
			status = http.StatusNotModified
			e.notModified++
		}
		e.mu.Unlock()
		e.arrived <- struct{}{}
		if stall {
			<-r.Context().Done()
			e.cancelled <- struct{}{}
			return
		}
		if status == http.StatusNotModified {
			w.WriteHeader(status)
			return
		}
		if status == http.StatusOK {
			w.Header().Set("ETag", etag)
		}
		w.WriteHeader(status)
		w.Write(body)
	}))
	t.Cleanup(server.Close)
	e.url = server.URL
	return e
}

// serve makes the endpoint answer status with body.
func (e *testEndpoint) serve(status int, body []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.status, e.body, e.stall = status, body, false
}

// serveEnvelope makes the endpoint serve envelope.
func (e *testEndpoint) serveEnvelope(envelope []byte) { e.serve(http.StatusOK, envelope) }

// stallRequests makes the endpoint hold each request until it is cancelled.
func (e *testEndpoint) stallRequests() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stall = true
}

func (e *testEndpoint) requestCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.requests
}

// revalidations returns the If-None-Match of the last request and how many
// requests were answered 304.
func (e *testEndpoint) revalidations() (ifNoneMatch string, notModified int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ifNoneMatch, e.notModified
}

// testHome is a home that the binaries of a test share: one cache, one
// clock, one endpoint.
type testHome struct {
	t        *testing.T
	dir      string
	stateDir string
	clock    *testClock
	endpoint *testEndpoint
	pairs    []Pair
	stderr   bytes.Buffer

	// wait is how long Finish waits for the fetch, and write, when set,
	// stands in for the cache's writes.
	wait  time.Duration
	write func(path string, data []byte) error
}

func newTestHome(t *testing.T, pairs ...Pair) *testHome {
	t.Helper()
	return &testHome{
		t:        t,
		dir:      filepath.Join(t.TempDir(), "cache"),
		stateDir: filepath.Join(t.TempDir(), "state"),
		clock:    &testClock{t: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)},
		endpoint: newTestEndpoint(t),
		pairs:    pairs,
		wait:     time.Minute,
	}
}

// check returns the check of a binary of version in this home.
func (h *testHome) check(version string) *Check {
	h.t.Helper()
	c, err := NewCheck(version, h.dir, h.stateDir, &h.stderr)
	require.NoError(h.t, err)
	c.pairs = h.pairs
	c.endpoint = h.endpoint.url
	c.now = h.clock.now
	c.wait = h.wait
	c.requestTimeout = time.Minute
	if h.write != nil {
		c.write = h.write
	}
	return c
}

// run runs a command that succeeds with a binary of version, and returns
// what the check printed.
func (h *testHome) run(version string) string {
	h.t.Helper()
	return h.finish(version, true)
}

func (h *testHome) finish(version string, commandOK bool) string {
	h.t.Helper()
	c := h.check(version)
	c.Start()
	c.Finish(commandOK)
	printed := h.stderr.String()
	h.stderr.Reset()
	return printed
}

// fetch runs a binary of version until its fetch has finished, and prints
// no notice.
func (h *testHome) fetch(version string) {
	h.t.Helper()
	c := h.check(version)
	c.Start()
	require.NoError(h.t, <-c.fetched)
	c.cancel()
}

func (h *testHome) cache() cacheRecord {
	return readRecord[cacheRecord](filepath.Join(h.dir, cacheFileName))
}

func (h *testHome) state() stateRecord {
	return readRecord[stateRecord](filepath.Join(h.stateDir, stateFileName))
}

func notice(offer, current string) string {
	return fmt.Sprintf("kubetail %s is available (this is %s): https://github.com/kubetail-org/kubetail/releases/tag/cli/v%s\n", offer, current, offer)
}

func TestNewCheck_RefusesAVersionThatIsNotSemver(t *testing.T) {
	for _, version := range []string{"dev", "v0.12.1", ""} {
		_, err := NewCheck(version, t.TempDir(), t.TempDir(), &bytes.Buffer{})
		assert.Error(t, err, version)
	}
}

func TestCheck_RecordsEachOutcomeOfAFetch(t *testing.T) {
	signer := newSigningPair(t)
	envelope := signedEnvelope(t, "0.13.0", signer)

	t.Run("a verified manifest completes the fetch", func(t *testing.T) {
		h := newTestHome(t, signer.pair)
		h.endpoint.serveEnvelope(envelope)
		h.run("0.12.1")
		record := h.cache()
		assert.JSONEq(t, string(envelope), string(record.Envelope))
		assert.Equal(t, h.clock.now(), record.Completed)
		assert.Equal(t, h.clock.now(), h.state().Tried)
	})

	for _, status := range []int{http.StatusNotFound, http.StatusForbidden} {
		t.Run(fmt.Sprintf("a %d completes the fetch with no envelope", status), func(t *testing.T) {
			h := newTestHome(t, signer.pair)
			h.endpoint.serve(status, nil)
			h.run("0.12.1")
			record := h.cache()
			assert.Nil(t, record.Envelope)
			assert.Equal(t, h.clock.now(), record.Completed)
		})
	}

	for name, serve := range map[string]func(*testEndpoint){
		"another status":     func(e *testEndpoint) { e.serve(http.StatusInternalServerError, nil) },
		"a refused manifest": func(e *testEndpoint) { e.serveEnvelope(signedEnvelope(t, "0.13.0", newSigningPair(t))) },
	} {
		t.Run(name+" leaves the fetch tried and keeps the envelope", func(t *testing.T) {
			h := newTestHome(t, signer.pair)
			h.endpoint.serveEnvelope(envelope)
			h.run("0.12.1")
			completed := h.clock.now()
			h.clock.advance(fetchInterval)
			serve(h.endpoint)
			h.run("0.12.1")
			record := h.cache()
			assert.JSONEq(t, string(envelope), string(record.Envelope))
			assert.Equal(t, completed, record.Completed)
			assert.Equal(t, h.clock.now(), h.state().Tried)
		})
	}
}

func TestCheck_AcceptsAnEnvelopeAListedPairSignedWhateverElseSignedIt(t *testing.T) {
	listed, other := newSigningPair(t), newSigningPair(t)
	h := newTestHome(t, listed.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", other, listed))
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
}

func TestCheck_CachesAnEnvelopeAsJSONWithANameRepeatedWhereVerifyAllowsIt(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	envelope := signedEnvelope(t, "0.13.0", signer)
	repeated := append([]byte(`{"extra":1,"extra":2,`), envelope[1:]...)
	h.endpoint.serveEnvelope(repeated)
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))

	data, err := os.ReadFile(filepath.Join(h.dir, cacheFileName))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"envelope":{"extra":1,"extra":2,`)
}

func TestCheck_TriesAStalledFetchAtItsDeadline(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.stallRequests()
	c := h.check("0.12.1")
	c.requestTimeout = 50 * time.Millisecond
	c.Start()
	c.Finish(true)
	<-h.endpoint.cancelled
	record := h.cache()
	assert.Equal(t, h.clock.now(), h.state().Tried)
	assert.True(t, record.Completed.IsZero())
}

func TestCheck_TriesAgainAnHourAfterAFetchIsTried(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serve(http.StatusInternalServerError, nil)
	h.run("0.12.1")
	require.Equal(t, 1, h.endpoint.requestCount())

	h.clock.advance(retryInterval - time.Second)
	h.run("0.12.1")
	assert.Equal(t, 1, h.endpoint.requestCount())

	h.clock.advance(time.Second)
	h.run("0.12.1")
	assert.Equal(t, 2, h.endpoint.requestCount())
}

func TestCheck_RepeatsNoCompletedFetchWithin12Hours(t *testing.T) {
	signer := newSigningPair(t)
	for name, serve := range map[string]func(*testEndpoint){
		"an absent envelope":   func(e *testEndpoint) { e.serve(http.StatusNotFound, nil) },
		"a verifying envelope": func(e *testEndpoint) { e.serveEnvelope(signedEnvelope(t, "0.13.0", signer)) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHome(t, signer.pair)
			serve(h.endpoint)
			h.run("0.12.1")
			h.clock.advance(fetchInterval - time.Second)
			h.run("0.12.1")
			assert.Equal(t, 1, h.endpoint.requestCount())

			h.clock.advance(time.Second)
			h.run("0.12.1")
			assert.Equal(t, 2, h.endpoint.requestCount())
		})
	}
}

func TestCheck_ACachedEnvelopeTheReaderCannotVerifyOffersNothing(t *testing.T) {
	newer, older := newSigningPair(t), newSigningPair(t)
	h := newTestHome(t, newer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", newer))
	h.run("0.12.1")

	// A binary built with other keys reads the same cache.
	h.pairs = []Pair{older.pair}
	h.endpoint.serve(http.StatusInternalServerError, nil)
	h.clock.advance(retryInterval - time.Second)
	assert.Empty(t, h.run("0.12.0"))
	assert.Equal(t, 1, h.endpoint.requestCount(), "fetched within an hour of the last try")

	h.clock.advance(time.Second)
	assert.Empty(t, h.run("0.12.0"))
	assert.Equal(t, 2, h.endpoint.requestCount())
}

func TestCheck_BinariesOfDifferentVersionsSharingAHomeEachSeeTheirOwnOffer(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	assert.Empty(t, h.run("0.13.0"))
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
}

func TestCheck_NeverPrintsACachedVersionEditedByHand(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.12.1", signer))
	h.run("0.12.1")

	record := h.cache()
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(record.Envelope, &envelope))
	envelope["payload"] = base64.StdEncoding.EncodeToString([]byte(`{"version":"9.9.9","channel":"stable"}`))
	record.Envelope, _ = json.Marshal(envelope)
	data, err := json.Marshal(record)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(h.dir, cacheFileName), data, 0o600))

	assert.Empty(t, h.run("0.12.1"))
}

func TestCheck_ARecordWithTimesAndNoEnvelopeKeepsItsSchedule(t *testing.T) {
	h := newTestHome(t, newSigningPair(t).pair)
	h.run("0.12.1")
	record := h.cache()
	require.Nil(t, record.Envelope)
	require.False(t, record.Completed.IsZero())

	h.clock.advance(time.Hour)
	h.run("0.12.1")
	assert.Equal(t, 1, h.endpoint.requestCount())
}

func TestCheck_ReadsACorruptCacheAsNoneAndCreatesItsDirectory(t *testing.T) {
	h := newTestHome(t, newSigningPair(t).pair)
	require.NoDirExists(t, h.dir)
	h.run("0.12.1")
	assert.FileExists(t, filepath.Join(h.dir, cacheFileName))

	require.NoError(t, os.WriteFile(filepath.Join(h.dir, cacheFileName), []byte("{"), 0o600))
	h.clock.advance(retryInterval)
	h.run("0.12.1")
	assert.Equal(t, 2, h.endpoint.requestCount())
}

func TestCheck_ADeletedCacheCostsARefetchAndNoNotice(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	require.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))

	require.NoError(t, os.RemoveAll(h.dir))
	h.clock.advance(retryInterval)
	assert.Empty(t, h.run("0.12.1"), "announced again within 24 hours")
	assert.Equal(t, 2, h.endpoint.requestCount())
	assert.NotNil(t, h.cache().Envelope)
}

// The cache and state directories are one on Windows.
func TestCheck_KeepsItsCacheAndStateApartInOneDirectory(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.stateDir = h.dir
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))

	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
	assert.NotNil(t, h.cache().Envelope)
	assert.Equal(t, h.clock.now(), h.state().Tried)
	assert.Equal(t, h.clock.now(), h.state().Announced["0.13.0"])
}

func TestCheck_AFetchOfAnOlderVersionReplacesTheOfferItWithdraws(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.14.0", signer))
	assert.Equal(t, notice("0.14.0", "0.12.1"), h.run("0.12.1"))

	h.clock.advance(fetchInterval)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))

	h.clock.advance(announceInterval)
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
}

func TestCheck_AnAbsentEnvelopeClearsAnOffer(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	require.NotEmpty(t, h.run("0.12.1"))

	h.clock.advance(announceInterval)
	h.endpoint.serve(http.StatusNotFound, nil)
	assert.Empty(t, h.run("0.12.1"))
	assert.Nil(t, h.cache().Envelope)
}

func TestCheck_OffersAPreReleaseItsFinalAndAFinalNothingOlder(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	assert.Equal(t, notice("0.13.0", "0.13.0-rc.1"), h.run("0.13.0-rc.1"))
	assert.Empty(t, h.run("0.13.0"))
	assert.Empty(t, h.run("0.14.0"))
	assert.Empty(t, h.run("0.13.0+build.1"))
}

func TestCheck_ATriedTimeWriteThatFailsMakesNoRequest(t *testing.T) {
	h := newTestHome(t, newSigningPair(t).pair)
	h.write = func(string, []byte) error { return errors.New("disk full") }
	h.run("0.12.1")
	assert.Zero(t, h.endpoint.requestCount())
}

func TestCheck_AResultWriteThatFailsInTheWaitPrintsNothing(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	require.NotEmpty(t, h.run("0.12.1"))

	h.clock.advance(announceInterval)
	writes := 0
	h.write = func(path string, data []byte) error {
		writes++
		if writes == 2 {
			return errors.New("disk full")
		}
		return writeFileAtomic(path, data)
	}
	assert.Empty(t, h.run("0.12.1"), "printed after its result write failed")
	assert.Equal(t, h.clock.now(), h.state().Tried)

	h.write = nil
	h.clock.advance(retryInterval - time.Second)
	h.run("0.12.1")
	assert.Equal(t, 2, h.endpoint.requestCount())
	h.clock.advance(time.Second)
	h.run("0.12.1")
	assert.Equal(t, 3, h.endpoint.requestCount())
}

func TestCheck_AResultWriteInTheWaitLandsBeforeTheNotice(t *testing.T) {
	signer := newSigningPair(t)
	for _, releaseInTheWait := range []bool{true, false} {
		t.Run(fmt.Sprintf("released in the wait: %v", releaseInTheWait), func(t *testing.T) {
			h := newTestHome(t, signer.pair)
			h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
			held := make(chan struct{})
			writes := 0
			h.write = func(path string, data []byte) error {
				writes++
				if writes == 2 {
					if releaseInTheWait {
						<-held
					} else {
						// Injected latency: holds the result write past the wait.
						<-time.After(500 * time.Millisecond)
					}
				}
				return writeFileAtomic(path, data)
			}
			c := h.check("0.12.1")
			if releaseInTheWait {
				close(held)
			} else {
				c.wait = 50 * time.Millisecond
			}
			c.Start()
			c.Finish(true)
			assert.Equal(t, notice("0.13.0", "0.12.1"), h.stderr.String())
		})
	}
}

// heldTransport answers each request with body at once, then holds the
// body's read until release, whatever the request's context.
type heldTransport struct {
	body    []byte
	arrived chan struct{}
	release chan struct{}
}

func (tr heldTransport) RoundTrip(*http.Request) (*http.Response, error) {
	tr.arrived <- struct{}{}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Etag": {`"held"`}},
		Body:       io.NopCloser(io.MultiReader(heldReader(tr.release), bytes.NewReader(tr.body))),
	}, nil
}

type heldReader chan struct{}

func (r heldReader) Read([]byte) (int, error) {
	<-r
	return 0, io.EOF
}

func TestCheck_AFetchThatOutlivesTheWaitWritesNothingOverTheNotice(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	h.fetch("0.12.1")
	h.clock.advance(fetchInterval)

	c := h.check("0.12.1")
	c.wait = 50 * time.Millisecond
	tr := heldTransport{body: signedEnvelope(t, "0.14.0", signer), arrived: make(chan struct{}, 1), release: make(chan struct{})}
	c.client = &http.Client{Transport: tr}
	c.Start()
	<-tr.arrived
	c.Finish(true)
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.stderr.String())

	close(tr.release)
	assert.ErrorIs(t, <-c.fetched, errStopped)
	record := h.cache()
	assert.Equal(t, h.clock.now(), h.state().Announced["0.13.0"])
	manifest, err := Verify(record.Envelope, h.pairs)
	require.NoError(t, err)
	assert.Equal(t, "0.13.0", manifest.Version.String())
}

func TestCheck_AnAnnouncedTimeWriteThatFailsPrintsNothing(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	h.write = func(path string, data []byte) error {
		var state stateRecord
		require.NoError(t, json.Unmarshal(data, &state))
		if state.Announced != nil {
			return errors.New("disk full")
		}
		return writeFileAtomic(path, data)
	}
	assert.Empty(t, h.run("0.12.1"))
}

func TestCheck_ReturnsWithinTheWaitAndCancelsAStalledRequest(t *testing.T) {
	h := newTestHome(t, newSigningPair(t).pair)
	h.endpoint.stallRequests()
	h.wait = 50 * time.Millisecond
	assert.Empty(t, h.run("0.12.1"), "printed with a cold cache")
	select {
	case <-h.endpoint.cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not cancelled")
	}
}

func TestCheck_PrintsACachedOfferWhileTheFetchStalls(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	h.fetch("0.12.1")
	h.clock.advance(fetchInterval)
	h.endpoint.stallRequests()
	h.wait = 50 * time.Millisecond
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
}

func TestCheck_ACommandThatFailsCancelsItsRequestAndPrintsNothing(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	h.fetch("0.12.1")

	h.clock.advance(fetchInterval)
	h.endpoint.stallRequests()
	c := h.check("0.12.1")
	c.Start()
	<-h.endpoint.arrived
	<-h.endpoint.arrived
	c.Finish(false)
	select {
	case <-h.endpoint.cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not cancelled")
	}
	assert.Empty(t, h.stderr.String())
}

func TestCheck_AnnouncesAVersionOnceIn24Hours(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
	assert.Equal(t, h.clock.now(), h.state().Announced["0.13.0"], "the printed version is the one written")

	h.clock.advance(announceInterval - time.Second)
	assert.Empty(t, h.run("0.12.1"))
	h.clock.advance(time.Second)
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
}

func TestCheck_AnnouncesANewerVersionAtOnceAndNotAReturnTheSameDay(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "1.2.0", signer))
	h.fetch("1.1.0")
	h.clock.advance(fetchInterval - time.Hour)
	assert.Equal(t, notice("1.2.0", "1.1.0"), h.run("1.1.0"))

	h.clock.advance(time.Hour)
	h.endpoint.serveEnvelope(signedEnvelope(t, "1.3.0", signer))
	assert.Equal(t, notice("1.3.0", "1.1.0"), h.run("1.1.0"))

	// 1.2.0 was announced 13 hours before the channel returns to it.
	h.clock.advance(fetchInterval)
	h.endpoint.serveEnvelope(signedEnvelope(t, "1.2.0", signer))
	assert.Empty(t, h.run("1.1.0"))
	assert.Equal(t, 3, h.endpoint.requestCount())
}

func TestCheck_DropsAnnouncedTimesOver24HoursOld(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "1.2.0", signer))
	h.run("1.1.0")
	h.clock.advance(announceInterval)
	h.endpoint.serveEnvelope(signedEnvelope(t, "1.3.0", signer))
	h.run("1.1.0")
	assert.Equal(t, map[string]time.Time{"1.3.0": h.clock.now()}, h.state().Announced)
}

func TestCheck_AnnouncesNoOfferUnconfirmedFor7Days(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	h.fetch("0.12.1")

	h.endpoint.serve(http.StatusInternalServerError, nil)
	h.clock.advance(offerMaxAge + time.Second)
	assert.Empty(t, h.run("0.12.1"))

	h.clock.advance(retryInterval)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
}

func TestCheck_ACachedTimeAheadOfTheClockHoldsOffNothing(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	// A clock set a year ahead writes the times, then is set right.
	h.clock.advance(365 * 24 * time.Hour)
	require.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
	h.clock.advance(-365 * 24 * time.Hour)

	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
	assert.Equal(t, 2, h.endpoint.requestCount())
}

func TestCheck_AnOfferCompletedAheadOfTheClockIsNotAnnounced(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", signer))
	h.clock.advance(365 * 24 * time.Hour)
	h.fetch("0.12.1")
	h.clock.advance(-365 * 24 * time.Hour)

	h.endpoint.serve(http.StatusInternalServerError, nil)
	assert.Empty(t, h.run("0.12.1"))
}

func TestCheck_RevalidatesTheCachedEnvelopeWithItsETag(t *testing.T) {
	signer := newSigningPair(t)
	h := newTestHome(t, signer.pair)
	envelope := signedEnvelope(t, "0.13.0", signer)
	h.endpoint.serveEnvelope(envelope)
	h.fetch("0.12.1")
	etag := h.cache().ETag
	require.NotEmpty(t, etag)

	h.clock.advance(fetchInterval)
	assert.Equal(t, notice("0.13.0", "0.12.1"), h.run("0.12.1"))
	ifNoneMatch, notModified := h.endpoint.revalidations()
	assert.Equal(t, etag, ifNoneMatch)
	assert.Equal(t, 1, notModified)
	record := h.cache()
	assert.JSONEq(t, string(envelope), string(record.Envelope))
	assert.Equal(t, etag, record.ETag)
	assert.Equal(t, h.clock.now(), record.Completed, "a 304 completes the fetch")

	h.clock.advance(fetchInterval)
	h.endpoint.serve(http.StatusNotFound, nil)
	h.fetch("0.12.1")
	assert.Empty(t, h.cache().ETag, "an absent envelope leaves no entity tag")
}

func TestCheck_SendsNoETagForAnEnvelopeItCannotVerify(t *testing.T) {
	writer, reader := newSigningPair(t), newSigningPair(t)
	h := newTestHome(t, writer.pair)
	h.endpoint.serveEnvelope(signedEnvelope(t, "0.13.0", writer))
	h.fetch("0.12.1")

	h.pairs = []Pair{reader.pair}
	h.clock.advance(retryInterval)
	assert.Empty(t, h.run("0.12.1"))
	ifNoneMatch, notModified := h.endpoint.revalidations()
	assert.Empty(t, ifNoneMatch)
	assert.Zero(t, notModified)
	assert.Equal(t, 2, h.endpoint.requestCount())
}
