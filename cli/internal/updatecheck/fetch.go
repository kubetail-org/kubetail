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
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ErrAbsent is a 404 or a 403 for the envelope, which the public origin
// answers alike for a missing object and a refused one: nothing is published.
var ErrAbsent = errors.New("no envelope")

// ErrNotModified is a 304: the endpoint still serves the envelope the
// request's entity tag names.
var ErrNotModified = errors.New("the envelope is not modified")

// FetchedEnvelope is an envelope Fetch read and verified.
type FetchedEnvelope struct {
	// Data is the envelope as served, and ETag the entity tag served with
	// it, empty when there was none.
	Data     []byte
	ETag     string
	Manifest Manifest
}

// NewClient returns a client that follows no redirect, so the status a fetch
// reads is the endpoint's own. It sets no timeout: the caller's context
// bounds each fetch.
func NewClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Fetch reads the envelope at endpoint and verifies it against pairs. With
// the etag of an envelope the caller holds, the request is conditional
// (RFC 9110, If-None-Match), and ErrNotModified says that envelope stands.
// It returns ErrAbsent when none is published. The request carries userAgent
// and no other header that names the caller.
func Fetch(ctx context.Context, client *http.Client, endpoint, userAgent, etag string, pairs []Pair) (FetchedEnvelope, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return FetchedEnvelope{}, err
	}
	req.Header.Set("User-Agent", userAgent)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return FetchedEnvelope{}, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotModified && etag != "":
		return FetchedEnvelope{}, ErrNotModified
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusForbidden:
		return FetchedEnvelope{}, fmt.Errorf("%w: %s", ErrAbsent, resp.Status)
	default:
		return FetchedEnvelope{}, errors.New(resp.Status)
	}
	// One byte over the limit, so Verify refuses an envelope that is too large.
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxEnvelope+1))
	if err != nil {
		return FetchedEnvelope{}, err
	}
	manifest, err := Verify(data, pairs)
	if err != nil {
		return FetchedEnvelope{}, err
	}
	return FetchedEnvelope{Data: data, ETag: resp.Header.Get("ETag"), Manifest: manifest}, nil
}
