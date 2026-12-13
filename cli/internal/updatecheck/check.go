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
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
)

const (
	// fetchInterval is how long a completed fetch stands before the next is
	// due, and retryInterval how long after a fetch is tried before the
	// next may start.
	fetchInterval = 12 * time.Hour
	retryInterval = time.Hour

	// offerMaxAge is how long after the last completed fetch its offer is
	// still announced.
	offerMaxAge = 7 * 24 * time.Hour

	// announceInterval is how long a version stays quiet once announced.
	announceInterval = 24 * time.Hour

	// cacheFileName is the cache file's name in the cache directory, and
	// stateFileName the state file's in the state directory. The two
	// directories are one on Windows.
	cacheFileName = "update-envelope.json"
	stateFileName = "update-check.json"

	releaseURLPrefix = "https://github.com/kubetail-org/kubetail/releases/tag/cli/v"
)

// errStopped is a fetch's write refused once Finish has stopped the fetch.
var errStopped = errors.New("the fetch was stopped")

// Check is the update check of one invocation. Start begins a fetch in the
// background when one is due; Finish waits for it briefly and prints a notice
// when one is due. It holds no lock: concurrent invocations may each fetch,
// and each print the notice once.
type Check struct {
	version     *semver.Version
	versionText string
	cachePath   string
	statePath   string
	stderr      io.Writer

	pairs          []Pair
	endpoint       string
	client         *http.Client
	now            func() time.Time
	write          func(path string, data []byte) error
	requestTimeout time.Duration
	wait           time.Duration

	cancel context.CancelFunc

	// mu serializes the fetch's writes with stop, and stopped refuses
	// them once Finish has stopped the fetch, so a fetch that outlives the
	// wait never writes over what announce writes.
	mu      sync.Mutex
	stopped bool

	// fetched receives the error of the fetch's result write, or nil once
	// there is nothing more to wait for.
	fetched chan error
}

// NewCheck returns the check of the binary of version, which keeps its cache
// file in cacheDir and its state file in stateDir, and prints its notice on
// stderr. It refuses a version that is not semver, such as dev.
func NewCheck(version, cacheDir, stateDir string, stderr io.Writer) (*Check, error) {
	parsed, err := semver.StrictNewVersion(version)
	if err != nil {
		return nil, fmt.Errorf("version %q: %w", version, err)
	}
	return &Check{
		version:        parsed,
		versionText:    version,
		cachePath:      filepath.Join(cacheDir, cacheFileName),
		statePath:      filepath.Join(stateDir, stateFileName),
		stderr:         stderr,
		pairs:          TrustedKeys().Pairs,
		endpoint:       Endpoint,
		client:         NewClient(),
		now:            time.Now,
		write:          writeFileAtomic,
		requestTimeout: 10 * time.Second,
		wait:           time.Second,
	}, nil
}

// Start starts a fetch in the background when one is due.
func (c *Check) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.fetched = make(chan error, 1)
	record := readRecord[cacheRecord](c.cachePath)
	trusted := c.trusts(record)
	if !c.fetchDue(record, readRecord[stateRecord](c.statePath), trusted) {
		c.fetched <- nil
		return
	}
	// Only an envelope this binary verifies may stand on a 304.
	var etag string
	if trusted {
		etag = record.ETag
	}
	go func() { c.fetched <- c.fetch(ctx, etag) }()
}

// Finish ends the check once the command has returned. After a command that
// failed it cancels the fetch and prints nothing. Otherwise it waits for the
// fetch at most c.wait, cancels a request still running, and prints the
// notice the cache then calls for. A result write that failed in the wait
// prints nothing; one under way when the wait ends lands before the notice,
// and none starts after.
func (c *Check) Finish(commandOK bool) {
	defer c.cancel()
	if !commandOK {
		return
	}
	timer := time.NewTimer(c.wait)
	defer timer.Stop()
	select {
	case err := <-c.fetched:
		if err != nil {
			return
		}
	case <-timer.C:
	}
	c.stop()
	c.announce()
}

// stop cancels the fetch and refuses its later writes. It waits for a write
// already under way.
func (c *Check) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	c.cancel()
}

// trusts reports whether record holds an envelope that verifies with the
// reader's pairs.
func (c *Check) trusts(record cacheRecord) bool {
	if record.Envelope == nil {
		return false
	}
	_, err := Verify(record.Envelope, c.pairs)
	return err == nil
}

// fetchDue reports whether a fetch is due: an hour after the last one tried,
// and 12 hours after the last one completed, or at once when the cached
// envelope is not trusted.
func (c *Check) fetchDue(record cacheRecord, state stateRecord, trusted bool) bool {
	now := c.now()
	if age(now, state.Tried) < retryInterval {
		return false
	}
	if record.Envelope != nil && !trusted {
		return true
	}
	return age(now, record.Completed) >= fetchInterval
}

// age returns how long before now t was. A time after now, which a clock
// set ahead and then corrected leaves in the cache, counts as too old to
// matter, so it can neither hold off a fetch nor keep an offer alive.
func age(now, t time.Time) time.Duration {
	if t.After(now) {
		return math.MaxInt64
	}
	return now.Sub(t)
}

// fetch records the try, fetches the envelope, and records the result when
// the fetch completes: a verified envelope, none published, or the cached
// envelope that etag names, unchanged. It returns the result write's error
// alone. When the try cannot be recorded it makes no request.
func (c *Check) fetch(ctx context.Context, etag string) error {
	if err := c.fetchWrite(func() error {
		return c.updateState(func(s *stateRecord) { s.Tried = c.now() })
	}); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()
	fetched, err := Fetch(ctx, c.client, c.endpoint, "kubetail-cli/"+c.versionText, etag, c.pairs)
	switch {
	case err == nil, errors.Is(err, ErrAbsent):
		return c.fetchWrite(func() error {
			return c.updateCache(func(r *cacheRecord) {
				r.Envelope = jsontext.Value(fetched.Data)
				r.ETag = fetched.ETag
				r.Completed = c.now()
			})
		})
	case errors.Is(err, ErrNotModified):
		return c.fetchWrite(func() error {
			return c.updateCache(func(r *cacheRecord) {
				// Another invocation may have replaced the envelope since.
				if r.ETag == etag {
					r.Completed = c.now()
				}
			})
		})
	}
	return nil
}

// offer returns the version the cache offers this binary, or nil: the
// verified manifest's version when it is newer than the binary and a fetch
// completed within offerMaxAge.
func (c *Check) offer(record cacheRecord) *semver.Version {
	if record.Envelope == nil || age(c.now(), record.Completed) > offerMaxAge {
		return nil
	}
	manifest, err := Verify(record.Envelope, c.pairs)
	if err != nil || !manifest.Version.GreaterThan(c.version) {
		return nil
	}
	return manifest.Version
}

// announce prints the offer on stderr when the version was not announced in
// the last 24 hours. It prints only once the announced time is written.
func (c *Check) announce() {
	offer := c.offer(readRecord[cacheRecord](c.cachePath))
	if offer == nil {
		return
	}
	now := c.now()
	if last, ok := readRecord[stateRecord](c.statePath).Announced[offer.String()]; ok && age(now, last) < announceInterval {
		return
	}
	err := c.updateState(func(r *stateRecord) {
		maps.DeleteFunc(r.Announced, func(_ string, t time.Time) bool { return age(now, t) >= announceInterval })
		if r.Announced == nil {
			r.Announced = map[string]time.Time{}
		}
		r.Announced[offer.String()] = now
	})
	if err != nil {
		return
	}
	fmt.Fprintf(c.stderr, "kubetail %s is available (this is %s): %s%s\n", offer, c.versionText, releaseURLPrefix, offer)
}

// fetchWrite makes write, one of the fetch's writes, unless Finish has
// stopped the fetch.
func (c *Check) fetchWrite(write func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return errStopped
	}
	return write()
}

// updateCache applies change to the cache file as it stands and writes it
// back. The last writer's copy stands.
func (c *Check) updateCache(change func(*cacheRecord)) error {
	record := readRecord[cacheRecord](c.cachePath)
	record.SchemaVersion = cacheSchemaVersion
	change(&record)
	return c.writeRecord(c.cachePath, record)
}

// updateState applies change to the state file as it stands and writes it
// back. The last writer's copy stands.
func (c *Check) updateState(change func(*stateRecord)) error {
	state := readRecord[stateRecord](c.statePath)
	state.SchemaVersion = cacheSchemaVersion
	change(&state)
	return c.writeRecord(c.statePath, state)
}

func (c *Check) writeRecord(path string, record any) error {
	data, err := marshalRecord(record)
	if err != nil { // coverage:ignore a record marshals once Verify has accepted its envelope
		return err
	}
	return c.write(path, data)
}
