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

package kubelet

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
)

// probed is an edge as a test compares it: its line's cursor and message, or its
// moment alone.
type probed struct {
	at      logline.Cursor
	message string
	moment  time.Time
}

// edgeOf is l's edge from a probe that must not fail.
func edgeOf(t *testing.T, get Getter, l Log) (probed, bool) {
	t.Helper()
	e, ok, err := ProbeEdge(t.Context(), get, l, Options{})
	require.NoError(t, err)
	if e.Line == nil {
		return probed{moment: e.Moment}, ok
	}
	return probed{at: logline.CursorOf(*e.Line), message: e.Line.Message}, ok
}

// lineEdge is the edge that is the line at c, with message.
func lineEdge(c logline.Cursor, message string) probed {
	return probed{at: c, message: message}
}

// tailing is get, with the kubelet's answer to tailLines=1 replaced by newest.
func tailing(get Getter, newest string) Getter {
	return func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		if q.Get("tailLines") == "1" {
			return io.NopCloser(strings.NewReader(newest + "\n")), nil
		}
		return get(ctx, path, q)
	}
}

// An edge whose time several lines share is the last of them (G37).
func TestTheEdgeIsTheLastLineAtTheNewestTime(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(1500*time.Millisecond, "b"), logstest.Stamped(1500*time.Millisecond, "c"), logstest.Stamped(1500*time.Millisecond, "d"))

	e, ok := edgeOf(t, s.Get, web)

	require.True(t, ok)
	assert.Equal(t, lineEdge(lineAt(web.Key, 1500*time.Millisecond, 2), "d"), e)
}

// The newest line is a split message's last part, and tailLines=1 stamps it with that
// part's time, which no read from a second's top gives a line. The probe's second GET
// returns the message whole, at its first part's time, so it is the edge (G37).
func TestTheEdgeOfASplitMessageIsTheMessage(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(900*time.Millisecond, "long"))

	e, ok := edgeOf(t, tailing(s.Get, logstest.Stamped(1100*time.Millisecond, "ong")), web)

	require.True(t, ok)
	assert.Equal(t, lineEdge(lineAt(web.Key, 900*time.Millisecond, 0), "long"), e)
}

// The probe's second GET returns no line: a rotation between the two GETs took the
// newest line, or the newest message's parts were stamped over a second apart, so it
// began before the second the GET starts from and reaches it with no timestamp. The
// edge is then the newest time alone (G21, G37).
func TestAnEdgeWithNoLineIsAMoment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		served []string
		newest string
		moment time.Duration
	}{
		{"a rotation between the probes", []string{logstest.Stamped(3*time.Second, "c")}, logstest.Stamped(2*time.Second, "b"), 2 * time.Second},
		{"a message split over a second", []string{logstest.Stamped(0, "a"), logstest.Stamped(1500*time.Millisecond, "long")}, logstest.Stamped(3100*time.Millisecond, "ong"), 3100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", tc.served...)

			e, ok := edgeOf(t, tailing(s.Get, tc.newest), web)

			require.True(t, ok)
			assert.Equal(t, probed{moment: at(tc.moment)}, e)
		})
	}
}

// A previous instance's edge is read from its own log, by every GET, whatever the
// current instance holds (G37).
func TestAPreviousInstancesEdgeIsReadFromItsOwnLog(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(time.Second, "b"))
	s.Restart("prod/web/app")
	s.Add("prod/web/app", logstest.Stamped(2*time.Second, "c"))
	previous := web
	previous.Previous = true

	e, ok := edgeOf(t, s.Get, previous)

	require.True(t, ok)
	assert.Equal(t, lineEdge(lineAt(web.Key, time.Second, 0), "b"), e)
	for _, q := range s.Requests() {
		assert.Equal(t, "true", q.Get("previous"))
	}
}

// An empty log has no edge (G37).
func TestAnEmptyLogHasNoEdge(t *testing.T) {
	t.Parallel()
	s := newLogServer()

	_, ok := edgeOf(t, s.Get, web)

	assert.False(t, ok)
}

// A probe whose GET fails is a failed read, not an edge: the engine tries it again or
// excludes the instance (G26, G40). A second GET that fails before its first line would
// otherwise pass for an edge with no line, and one that fails part way for an older
// edge. A cancelled one, which a read ends clean, fails it too.
func TestAFailedProbeIsNoEdge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		fail func(n int, body io.ReadCloser, cancel func()) (io.ReadCloser, error)
	}{
		{"the newest line's time", func(n int, body io.ReadCloser, _ func()) (io.ReadCloser, error) {
			if n == 0 {
				body.Close()
				return nil, &StatusError{Code: http.StatusServiceUnavailable}
			}
			return body, nil
		}},
		{"before the first line", func(n int, body io.ReadCloser, _ func()) (io.ReadCloser, error) {
			if n == 1 {
				body.Close()
				return nil, &StatusError{Code: http.StatusServiceUnavailable}
			}
			return body, nil
		}},
		{"part way", func(n int, body io.ReadCloser, _ func()) (io.ReadCloser, error) {
			if n == 1 {
				return cutAfter{body, 1, logstest.ErrBroken}, nil
			}
			return body, nil
		}},
		{"with a late failure", func(n int, body io.ReadCloser, _ func()) (io.ReadCloser, error) {
			if n == 1 {
				return io.NopCloser(io.MultiReader(body, strings.NewReader("unable to retrieve container logs for containerd://abc"))), nil
			}
			return body, nil
		}},
		{"cancelled", func(n int, body io.ReadCloser, cancel func()) (io.ReadCloser, error) {
			if n == 1 {
				body.Close()
				cancel()
				return nil, context.Canceled
			}
			return body, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app/previous", logstest.Stamped(500*time.Millisecond, "a"), logstest.Stamped(time.Second, "b"))
			previous := web
			previous.Previous = true
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var n atomic.Int32
			get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
				body, err := s.Get(ctx, path, q)
				require.NoError(t, err)
				return tc.fail(int(n.Add(1)-1), body, cancel)
			}

			_, ok, err := ProbeEdge(ctx, get, previous, Options{})

			require.Error(t, err)
			assert.False(t, ok)
		})
	}
}

// A GET of the probe that does not answer fails it as a read's does, so a stalled
// kubelet cannot hold a tail's open (G26).
func TestAProbeThatGetsNoAnswerFails(t *testing.T) {
	t.Parallel()
	get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	_, ok, err := ProbeEdge(t.Context(), get, web, Options{AnswerWait: time.Millisecond})

	require.ErrorIs(t, err, ErrNoAnswer)
	assert.False(t, ok)
}

// A previous log the kubelet cannot read answers a 200 whose body is the failure, as a
// reader's late failure: the probe fails, and does not take it for an empty log (G22,
// G41).
func TestALateFailureOfAPreviousLogFailsTheProbe(t *testing.T) {
	t.Parallel()
	failure := "failed to open log file \"/var/log/pods/web/app/0.log\": no such file or directory"
	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{"with no line", nil},
		{"after a finished line", []string{logstest.Stamped(time.Second, "b")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app/previous", tc.lines...)
			previous := web
			previous.Previous = true
			// The failure ends the first GET alone, so no later read can catch it.
			var n atomic.Int32
			get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
				body, err := s.Get(ctx, path, q)
				require.NoError(t, err)
				if n.Add(1) > 1 {
					return body, nil
				}
				return io.NopCloser(io.MultiReader(body, strings.NewReader(failure))), nil
			}

			_, ok, err := ProbeEdge(t.Context(), get, previous, Options{})

			var status *StatusError
			require.ErrorAs(t, err, &status)
			assert.Equal(t, http.StatusBadRequest, status.Code)
			assert.False(t, ok)
		})
	}
}

// The newest message of a previous log is still being written, and the read of the
// log's start, which tells whether a finished line comes before it, ends in a late
// failure, or fails: the probe fails, and does not take the failure for a log with no
// finished line (G22, G41).
func TestAFailedReadOfTheLogsStartFailsTheProbe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		start func() (io.ReadCloser, error)
	}{
		{"a late failure", func() (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("unable to retrieve container logs for containerd://abc")), nil
		}},
		{"a refusal", func() (io.ReadCloser, error) {
			return nil, &StatusError{Code: http.StatusBadRequest}
		}},
		{"a broken body", func() (io.ReadCloser, error) {
			return cutAfter{io.NopCloser(strings.NewReader(logstest.Stamped(1500*time.Millisecond, "xxx"))), 0, &StatusError{Code: http.StatusBadRequest}}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			get := func(_ context.Context, _ string, q url.Values) (io.ReadCloser, error) {
				if q.Has("tailLines") {
					return io.NopCloser(strings.NewReader(logstest.Stamped(1500*time.Millisecond, "xxx"))), nil
				}
				return tc.start()
			}
			previous := web
			previous.Previous = true

			_, ok, err := ProbeEdge(t.Context(), get, previous, Options{})

			var status *StatusError
			require.ErrorAs(t, err, &status)
			assert.Equal(t, http.StatusBadRequest, status.Code)
			assert.False(t, ok)
		})
	}
}

// The newest message is still being written: the kubelet sends its parts so far with
// no newline, and a read drops it. It belongs to the live part, so the edge is the
// newest finished line before it, found by asking for more lines, however long that
// line, or none when it is the log's first (G37, G38).
func TestAnUnfinishedNewestMessageIsNotTheEdge(t *testing.T) {
	t.Parallel()
	unfinished := logstest.Stamped(1500*time.Millisecond, "xxx")
	// Longer than the buffer the read of the log's start looks for a newline in.
	long := strings.Repeat("y", 5000)
	for _, tc := range []struct {
		name     string
		finished []string
		tails    []string
		edge     probed
		ok       bool
	}{
		{"after a finished line", []string{logstest.Stamped(0, "a")}, []string{unfinished, logstest.Stamped(0, "a") + "\n" + unfinished}, lineEdge(lineAt(web.Key, 0, 0), "a"), true},
		{"after a finished line at its own time", []string{logstest.Stamped(1500*time.Millisecond, "a")}, []string{unfinished, logstest.Stamped(1500*time.Millisecond, "a") + "\n" + unfinished}, lineEdge(lineAt(web.Key, 1500*time.Millisecond, 0), "a"), true},
		{"after a finished line that opens with its text", []string{logstest.Stamped(1500*time.Millisecond, "xxxzzz")}, []string{unfinished, logstest.Stamped(1500*time.Millisecond, "xxxzzz") + "\n" + unfinished}, lineEdge(lineAt(web.Key, 1500*time.Millisecond, 0), "xxxzzz"), true},
		{"after a finished line longer than the read's buffer", []string{logstest.Stamped(0, long)}, []string{unfinished, logstest.Stamped(0, long) + "\n" + unfinished}, lineEdge(lineAt(web.Key, 0, 0), long), true},
		{"the log's first", nil, []string{unfinished, unfinished}, probed{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", tc.finished...)
			// The kubelet's answers while the message is unfinished. A read of the log's
			// start holds the finished lines first; every other read drops the message,
			// as a read does.
			get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
				switch {
				case q.Get("tailLines") == "1":
					return io.NopCloser(strings.NewReader(tc.tails[0])), nil
				case q.Has("tailLines"):
					return io.NopCloser(strings.NewReader(tc.tails[1])), nil
				case !q.Has("sinceTime") && tc.finished == nil:
					return io.NopCloser(strings.NewReader(unfinished)), nil
				}
				return s.Get(ctx, path, q)
			}

			e, ok := edgeOf(t, get, web)

			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.edge, e)
		})
	}
}

// A message over 16 KiB that the probe's second GET starts inside reaches it as its
// rest, with no timestamp, and is no line: the edge is the line before the newest
// time's lines end, numbered from the second's top (G37, G49).
func TestAProbeFromInsideASplitMessageNumbersTheEdgesMoment(t *testing.T) {
	t.Parallel()
	get := func(_ context.Context, _ string, q url.Values) (io.ReadCloser, error) {
		if q.Has("tailLines") {
			return io.NopCloser(strings.NewReader(logstest.Stamped(1500*time.Millisecond, "b") + "\n")), nil
		}
		return io.NopCloser(strings.NewReader("the rest of a long message\n" +
			logstest.Stamped(1500*time.Millisecond, "a") + "\n" +
			logstest.Stamped(1500*time.Millisecond, "b") + "\n")), nil
	}

	e, ok := edgeOf(t, get, web)

	require.True(t, ok)
	assert.Equal(t, lineEdge(lineAt(web.Key, 1500*time.Millisecond, 1), "b"), e)
}
