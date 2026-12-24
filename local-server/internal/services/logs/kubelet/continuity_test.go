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

// These tests prove how two reads of one instance's log agree on a line's
// position, over the numbering lines gives each read. A position is a line's time
// and its ordinal among the lines at that time, counted from the moment's first
// line; a read from a second's top sees every moment from its top, so two such
// reads number a line alike. On that rest the two parts of the mechanism, kept
// here as helpers until the engine builds them: the edge a tail splits catching up
// from live at (probeEdge), and the join of a read to the one before it (joinAt).

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
)

// anchor is a line an earlier read delivered: its position, and its message when
// the log file still holds it. An edge with no line is an anchor at a moment.
type anchor struct {
	at      logline.Cursor
	message string
	held    bool
}

// anchorOf is rec as an anchor whose message the file holds.
func anchorOf(rec logline.Record) anchor {
	return anchor{at: logline.CursorOf(rec), message: rec.Message, held: true}
}

// probeEdge is l's edge, the position of its newest finished line now, false for a
// log with none. newestFinished finds that line's time T, but cannot number it: a
// tailLines read can begin inside a moment, and inside a split message, whose rest
// it stamps with that part's own time. A second GET, from the second before T's,
// reads up to T, and the last line it returns is the edge. It numbers T's moment
// from its top, and returns whole a split message that began in either second.
// When it returns no line, the edge is the moment T: a rotation between the GETs
// took T's lines, or T is the last part of a message stamped over a second apart.
//
// A failure of either GET fails the probe: a read that failed before its first
// line would pass for an edge with no line, and one that failed part way for an
// older edge. So does a cancelled one, which the reader ends clean.
func probeEdge(ctx context.Context, get Getter, l Log) (anchor, bool, error) {
	newest, ok, err := newestFinished(ctx, get, l)
	if !ok || err != nil {
		return anchor{}, false, err
	}
	since := logline.Bound{At: logline.MomentAt(newest.Truncate(time.Second).Add(-time.Second)), Inclusive: true}
	until := logline.Bound{At: logline.MomentAt(newest), Inclusive: true}
	r := readForward(ctx, get, l, Options{Since: since, Until: until})
	recs := drain(r)
	switch {
	case r.Err != nil:
		return anchor{}, false, r.Err
	case ctx.Err() != nil:
		return anchor{}, false, ctx.Err()
	case len(recs) == 0:
		return anchor{at: logline.MomentAt(newest)}, true, nil
	}
	return anchorOf(recs[len(recs)-1]), true, nil
}

// maxProbeLines is the most lines newestFinished asks for in one GET.
const maxProbeLines = 1 << 16

// newestFinished is the time of l's newest finished line, false when l holds none,
// from GETs with tailLines. A message still being written reaches a GET as its
// parts so far, with no newline; the reader drops it, and it belongs to the live
// part, so the edge lies before it. tailLines counts parts, so each GET asks for
// twice the lines the last did, until one returns a finished line, or the log
// holds none. A body with no line at all is an empty log, or a late failure, which
// may also follow the lines.
func newestFinished(ctx context.Context, get Getter, l Log) (time.Time, bool, error) {
	r := &reader{ctx: ctx, get: get, Key: l.Key, previous: l.Previous}
	for n := 1; n <= maxProbeLines; n *= 2 {
		q := r.query(time.Time{})
		q.Set("tailLines", strconv.Itoa(n))
		data, err := getAll(ctx, get, l, q)
		if err != nil {
			return time.Time{}, false, err
		}
		var newest time.Time
		for {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				break
			}
			if rec, ok := ParseLine(data[:i]); ok {
				newest = rec.Timestamp
			}
			data = data[i+1:]
		}
		if err := r.lateFailure(data); err != nil {
			return time.Time{}, false, err
		}
		if !newest.IsZero() {
			return newest, true, nil
		}
		if _, ok := ParseLine(data); !ok {
			return time.Time{}, false, nil
		}
		finished, err := holdsFinishedLine(ctx, get, l)
		if !finished || err != nil {
			return time.Time{}, false, err
		}
	}
	return time.Time{}, false, fmt.Errorf("no finished line in the last %d lines", maxProbeLines)
}

// holdsFinishedLine is whether l's log holds a finished line, read from its start
// up to its first newline. A log whose body ends first is an unfinished message
// alone, however long, or a late failure. Neither a time nor a prefix can tell: a
// finished line before the message can share its timestamp, and open with its text.
func holdsFinishedLine(ctx context.Context, get Getter, l Log) (bool, error) {
	r := &reader{Key: l.Key, previous: l.Previous}
	body, err := get(ctx, logPath(l.Key), r.query(time.Time{}))
	if err != nil {
		return false, err
	}
	defer body.Close()
	br := bufio.NewReader(body)
	// head is the body's opening bytes, where a late failure's message is.
	var head []byte
	for {
		chunk, err := br.ReadSlice('\n')
		head = append(head, chunk[:min(len(chunk), maxStatusBody-len(head))]...)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, bufio.ErrBufferFull):
		case errors.Is(err, io.EOF):
			return false, r.lateFailure(head)
		default:
			return false, err
		}
	}
}

// getAll is the whole body of one GET of l's log.
func getAll(ctx context.Context, get Getter, l Log, q url.Values) ([]byte, error) {
	body, err := get(ctx, logPath(l.Key), q)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(body)
	if closeErr := body.Close(); err == nil {
		err = closeErr
	}
	return data, err
}

// edgeOf is l's edge from a probe that must not fail.
func edgeOf(t *testing.T, get Getter, l Log) (anchor, bool) {
	t.Helper()
	e, ok, err := probeEdge(t.Context(), get, l)
	require.NoError(t, err)
	return e, ok
}

// joinAt is what a read that goes on from a delivers, given recs, every line it
// returned from a's time on, and whether it joined the read before it at a. It
// joins when it returned a line at a's position, with a's message when the file
// holds it; an anchor at a moment joins nothing. Joined, it delivers the lines past
// a. Not joined, it cannot tell its lines at a's time from the ones delivered, so
// it delivers those again with the rest, and the first it delivers carries a hole.
func joinAt(a anchor, recs []logline.Record) ([]logline.Record, bool) {
	joined := false
	for _, rec := range recs {
		if samePosition(logline.CursorOf(rec), a.at) && (!a.held || rec.Message == a.message) {
			joined = true
		}
	}
	var out []logline.Record
	for _, rec := range recs {
		c := logline.CompareCursors(logline.CursorOf(rec), a.at)
		if c > 0 || !joined && rec.Timestamp.Equal(a.at.Timestamp) {
			out = append(out, rec)
		}
	}
	return out, joined
}

// samePosition is whether a and b name one place in one instance's log.
func samePosition(a, b logline.Cursor) bool {
	return a.ContainerID == b.ContainerID && a.Timestamp.Equal(b.Timestamp) && a.Ordinal == b.Ordinal
}

// catchUp is every line of l from since up to e, as one read: the edge included
// when it is a line, and before it when it is a moment, whose lines are live.
func catchUp(t *testing.T, get Getter, l Log, since logline.Bound, e anchor) []logline.Record {
	t.Helper()
	return drain(readForward(t.Context(), get, l, Options{Since: since, Until: logline.Bound{At: e.at, Inclusive: !e.at.IsMoment()}}))
}

// follow opens l's follow from e's moment, as a tail's follow starts, and returns
// its first n lines. The kubelet takes sinceTime in whole seconds, so the follow
// reads e's second from its top and numbers e's moment as the probe did.
func follow(t *testing.T, s *logstest.Server, l Log, e anchor, n int) []logline.Record {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	since := logline.Bound{At: logline.MomentAt(e.at.Timestamp), Inclusive: true}
	r := readForward(ctx, claimOn(t, s).Get, l, Options{Since: since, Follow: true})
	return receive(t, r, n)
}

// receive is the first n lines r sends.
func receive(t *testing.T, r *Read, n int) []logline.Record {
	t.Helper()
	var out []logline.Record
	for len(out) < n {
		if item := testutil.Recv(t, r.Lines.Chan(), "a followed line"); !item.WindowEnd && !item.WindowCut {
			out = append(out, item.Record)
		}
	}
	return out
}

// pageFrom is every line of l a page that goes on from a reads: one GET from a's
// second, with a's moment and every later one.
func pageFrom(t *testing.T, get Getter, l Log, a anchor) []logline.Record {
	t.Helper()
	return drain(readForward(t.Context(), get, l, Options{Since: logline.Bound{At: logline.MomentAt(a.at.Timestamp), Inclusive: true}}))
}

// An edge whose time several lines share is the last of them, so catching up
// sends them all and the follow, which reads them again, sends none (G37).
func TestTheEdgeIsTheLastLineAtTheNewestTime(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(1500*time.Millisecond, "b"), logstest.Stamped(1500*time.Millisecond, "c"), logstest.Stamped(1500*time.Millisecond, "d"))

	e, ok := edgeOf(t, s.Get, web)
	require.True(t, ok)
	assert.Equal(t, lineAt(web.Key, 1500*time.Millisecond, 2), e.at)

	caught := catchUp(t, s.Get, web, logline.Bound{}, e)
	s.Add("prod/web/app", logstest.Stamped(2*time.Second, "e"))
	live, joined := joinAt(e, follow(t, s, web, e, 4))

	assert.True(t, joined)
	assert.Equal(t, []string{"a", "b", "c", "d"}, messages(caught))
	assert.Equal(t, []string{"e"}, messages(live))
}

// The newest line is a split message's last part, and tailLines=1 stamps it with
// that part's time, which no read from a second's top gives a line. The probe's
// second GET returns the message whole, at its first part's time, so it is the
// edge: catching up sends it and the follow does not (G37).
func TestTheEdgeOfASplitMessageIsTheMessage(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(900*time.Millisecond, "long"))
	// The kubelet's answer when the message's last part was stamped in the next second.
	part := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		if q.Get("tailLines") == "1" {
			return io.NopCloser(strings.NewReader(logstest.Stamped(1100*time.Millisecond, "ong") + "\n")), nil
		}
		return s.Get(ctx, path, q)
	}

	e, ok := edgeOf(t, part, web)
	require.True(t, ok)
	assert.Equal(t, lineAt(web.Key, 900*time.Millisecond, 0), e.at)

	caught := catchUp(t, s.Get, web, logline.Bound{}, e)
	s.Add("prod/web/app", logstest.Stamped(2*time.Second, "b"))
	live, joined := joinAt(e, follow(t, s, web, e, 2))

	assert.True(t, joined)
	assert.Equal(t, []string{"a", "long"}, messages(caught))
	assert.Equal(t, []string{"b"}, messages(live))
}

// The probe's second GET returns no line: a rotation between the two GETs took the
// newest line, or the newest message's parts were stamped over a second apart, so
// it began before the second the GET starts from and reaches it with no timestamp.
// The edge is then the newest time with no line. Catching up takes every line
// before it, and the live part the lines from it on; the follow cannot join it, so
// its first live line carries a hole (G21, G37).
func TestAnEdgeWithNoLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		served []string
		newest string
		caught []string
	}{
		{"a rotation between the probes", []string{logstest.Stamped(3*time.Second, "c")}, logstest.Stamped(2*time.Second, "b"), []string{}},
		{"a message split over a second", []string{logstest.Stamped(0, "a"), logstest.Stamped(1500*time.Millisecond, "long")}, logstest.Stamped(3100*time.Millisecond, "ong"), []string{"a", "long"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", tc.served...)
			// The kubelet's tailLines=1 answer before the rotation, or for the last part.
			newest := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
				if q.Get("tailLines") == "1" {
					return io.NopCloser(strings.NewReader(tc.newest + "\n")), nil
				}
				return s.Get(ctx, path, q)
			}

			e, ok := edgeOf(t, newest, web)
			require.True(t, ok)
			require.True(t, e.at.IsMoment())

			caught := catchUp(t, s.Get, web, logline.Bound{}, e)
			s.Add("prod/web/app", logstest.Stamped(4*time.Second, "d"))
			live, joined := joinAt(e, follow(t, s, web, e, len(tc.served)-len(tc.caught)+1))

			assert.False(t, joined)
			assert.Equal(t, tc.caught, messages(caught))
			assert.Equal(t, append(messagesOf(tc.served[len(tc.caught):]), "d"), messages(live))
		})
	}
}

// A previous instance's edge is read from its own log, by both GETs, whatever the
// current instance holds (G37).
func TestAPreviousInstancesEdgeIsReadFromItsOwnLog(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(time.Second, "b"))
	s.Restart("prod/web/app")
	previous := web
	previous.Previous = true

	e, ok := edgeOf(t, s.Get, previous)
	require.True(t, ok)

	assert.Equal(t, anchor{at: lineAt(web.Key, time.Second, 0), message: "b", held: true}, e)
	for _, q := range s.Requests() {
		assert.Equal(t, "true", q.Get("previous"))
	}
}

// A probe whose GET fails is a failed read, not an edge: the engine tries it again
// or excludes the instance (G26, G40). A second GET that fails before its first
// line would otherwise pass for an edge with no line, and one that fails part way
// for an older edge.
func TestAFailedProbeIsNoEdge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		fail func(n int, body io.ReadCloser, cancel func()) (io.ReadCloser, error)
	}{
		{"the newest line's time", func(n int, body io.ReadCloser, _ func()) (io.ReadCloser, error) {
			if n == 0 {
				return nil, &StatusError{Code: http.StatusServiceUnavailable}
			}
			return body, nil
		}},
		{"before the first line", func(n int, body io.ReadCloser, _ func()) (io.ReadCloser, error) {
			if n == 1 {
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
			s.Add("prod/web/app", logstest.Stamped(500*time.Millisecond, "a"), logstest.Stamped(time.Second, "b"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var n atomic.Int32
			get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
				body, err := s.Get(ctx, path, q)
				require.NoError(t, err)
				return tc.fail(int(n.Add(1)-1), body, cancel)
			}

			_, ok, err := probeEdge(ctx, get, web)

			require.Error(t, err)
			assert.False(t, ok)
		})
	}
}

// A previous log the kubelet cannot read answers a 200 whose body is the failure, as
// a reader's late failure: the probe fails, and does not take it for an empty log
// (G22, G41).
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

			_, ok, err := probeEdge(t.Context(), get, previous)

			var status *StatusError
			require.ErrorAs(t, err, &status)
			assert.Equal(t, http.StatusBadRequest, status.Code)
			assert.False(t, ok)
		})
	}
}

// A line stamped with an edge's time, when the edge is a moment, written between the
// probe and catching up: it is the live part's alone, so it is sent once (G37, G38).
func TestALineAtAnEdgeWithNoLineIsLiveOnce(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(1500*time.Millisecond, "long"))
	// The kubelet's tailLines=1 answer: the last part of a message whose parts were
	// stamped over a second apart.
	newest := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		if q.Get("tailLines") == "1" {
			return io.NopCloser(strings.NewReader(logstest.Stamped(3100*time.Millisecond, "ong") + "\n")), nil
		}
		return s.Get(ctx, path, q)
	}

	e, ok := edgeOf(t, newest, web)
	require.True(t, ok)
	require.True(t, e.at.IsMoment())

	s.Add("prod/web/app", logstest.Stamped(3100*time.Millisecond, "at the edge"))
	caught := catchUp(t, s.Get, web, logline.Bound{}, e)
	live, joined := joinAt(e, follow(t, s, web, e, 1))

	assert.False(t, joined)
	assert.Equal(t, []string{"a", "long"}, messages(caught))
	assert.Equal(t, []string{"at the edge"}, messages(live))
}

// The newest message of a previous log is still being written, and the read of the
// log's start, which tells whether a finished line comes before it, ends in a late
// failure: the probe fails, and does not take the failure for a log with no finished
// line (G22, G41).
func TestALateFailureOfTheLogsStartFailsTheProbe(t *testing.T) {
	t.Parallel()
	get := func(_ context.Context, _ string, q url.Values) (io.ReadCloser, error) {
		if q.Has("tailLines") {
			return io.NopCloser(strings.NewReader(logstest.Stamped(1500*time.Millisecond, "xxx"))), nil
		}
		return io.NopCloser(strings.NewReader("unable to retrieve container logs for containerd://abc")), nil
	}
	previous := web
	previous.Previous = true

	_, ok, err := probeEdge(t.Context(), get, previous)

	var status *StatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusBadRequest, status.Code)
	assert.False(t, ok)
}

// The newest message is still being written: the kubelet sends its parts so far
// with no newline, and the reader drops it. It belongs to the live part, so the
// edge is the newest finished line before it, found by asking for more lines, or
// none when it is the log's first. Once it is finished, the follow sends it, and
// catching up does not (G37, G38).
func TestAnUnfinishedNewestMessageIsLive(t *testing.T) {
	t.Parallel()
	unfinished := logstest.Stamped(1500*time.Millisecond, "xxx")
	for _, tc := range []struct {
		name     string
		finished []string
		tails    []string
		edge     bool
	}{
		{"after a finished line", []string{logstest.Stamped(0, "a")}, []string{unfinished, logstest.Stamped(0, "a") + "\n" + unfinished}, true},
		{"after a finished line at its own time", []string{logstest.Stamped(1500*time.Millisecond, "a")}, []string{unfinished, logstest.Stamped(1500*time.Millisecond, "a") + "\n" + unfinished}, true},
		{"after a finished line that opens with its text", []string{logstest.Stamped(1500*time.Millisecond, "xxxzzz")}, []string{unfinished, logstest.Stamped(1500*time.Millisecond, "xxxzzz") + "\n" + unfinished}, true},
		{"the log's first", nil, []string{unfinished, unfinished}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", tc.finished...)
			// The kubelet's answers while the message is unfinished. A read of the log's
			// start holds the finished lines first; every other read drops the message,
			// as the reader does.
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
			require.Equal(t, tc.edge, ok)

			s.Add("prod/web/app", logstest.Stamped(1500*time.Millisecond, "xxxyyy"))
			if !ok {
				r := readForward(t.Context(), claimOn(t, s).Get, web, Options{Follow: true})
				assert.Equal(t, []string{"xxxyyy"}, messages(receive(t, r, 1)))
				return
			}
			caught := catchUp(t, s.Get, web, logline.Bound{}, e)
			live, joined := joinAt(e, follow(t, s, web, e, 2))

			assert.True(t, joined)
			assert.Equal(t, messagesOf(tc.finished), messages(caught))
			assert.Equal(t, []string{"xxxyyy"}, messages(live))
		})
	}
}

// A message over 16 KiB that a sinceTime read starts inside reaches the read as
// its rest, with no timestamp of the kubelet's. When that rest begins with text
// shaped like a timestamp and a space, it reads as a line the cluster never wrote,
// and shifts the ordinals of the lines at that time (G49).
func TestARestThatOpensWithATimestampReadsAsALine(t *testing.T) {
	t.Parallel()
	get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(
			"2026-10-08T10:00:01.5Z from the application\n" +
				logstest.Stamped(1500*time.Millisecond, "real") + "\n")), nil
	}

	recs := drain(readForward(t.Context(), get, web, Options{Since: from(time.Second)}))

	assert.Equal(t, []string{"from the application", "real"}, messages(recs))
	assert.Equal(t, 1, recs[1].Ordinal)
}

// When the rest opens with a timestamp past a read's Until, the read takes it for
// the first line past the window and stops: every real line in the window after it
// is lost, with nothing to say so (G49).
func TestARestThatOpensWithALaterTimestampEndsTheRead(t *testing.T) {
	t.Parallel()
	get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(
			"2026-10-08T10:00:09Z from the application\n" +
				logstest.Stamped(1100*time.Millisecond, "real") + "\n" +
				logstest.Stamped(1200*time.Millisecond, "also real") + "\n")), nil
	}

	r := readForward(t.Context(), get, web, Options{Since: from(time.Second), Until: to(2 * time.Second)})
	recs := drain(r)

	require.NoError(t, r.Err)
	assert.Empty(t, recs)
}

// A line stamped with the edge's own time after the edge was read is past the edge
// by its ordinal, so it is live, once (G37, G38).
func TestALineAtTheEdgesTimeWrittenAfterTheProbeIsLive(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(1500*time.Millisecond, "b"))

	e, ok := edgeOf(t, s.Get, web)
	require.True(t, ok)
	s.Add("prod/web/app", logstest.Stamped(1500*time.Millisecond, "late"))
	caught := catchUp(t, s.Get, web, logline.Bound{}, e)
	live, joined := joinAt(e, follow(t, s, web, e, 2))

	assert.True(t, joined)
	assert.Equal(t, []string{"a", "b"}, messages(caught))
	assert.Equal(t, []string{"late"}, messages(live))
	assert.Equal(t, 1, live[0].Ordinal)
}

// Lines written while catching up reads lie past the edge, so catching up sends
// none of them and the follow sends each (G37).
func TestLinesWrittenWhileCatchingUpAreLive(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(4)...)
	e, ok := edgeOf(t, s.Get, web)
	require.True(t, ok)

	gate := make(chan struct{})
	p := &logstest.Pauser{N: 2, Gate: gate}
	r := readForward(t.Context(), p.On(s.Get), web, Options{Until: logline.Bound{At: e.at, Inclusive: true}})
	caught := receive(t, r, 2)
	s.Add("prod/web/app", logstest.Stamped(4*time.Second, "4"), logstest.Stamped(5*time.Second, "5"))
	close(gate)
	caught = append(caught, drain(r)...)
	live, joined := joinAt(e, follow(t, s, web, e, 3))

	assert.True(t, joined)
	assert.Equal(t, []string{"0", "1", "2", "3"}, messages(caught))
	assert.Equal(t, []string{"4", "5"}, messages(live))
}

// The follow starts at the top of the edge's second, so it reads again the lines
// of that second up to the edge; they are catching up's, and it sends none of
// them (G37).
func TestTheFollowReadsTheEdgesSecondAgainAndSendsNoneOfIt(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(1200*time.Millisecond, "a"), logstest.Stamped(1500*time.Millisecond, "b"), logstest.Stamped(1700*time.Millisecond, "c"))

	e, ok := edgeOf(t, s.Get, web)
	require.True(t, ok)
	caught := catchUp(t, s.Get, web, logline.Bound{}, e)
	s.Add("prod/web/app", logstest.Stamped(1900*time.Millisecond, "d"))
	live, joined := joinAt(e, follow(t, s, web, e, 2))

	assert.True(t, joined)
	assert.Equal(t, []string{"a", "b", "c"}, messages(caught))
	assert.Equal(t, []string{"d"}, messages(live))
	assert.Equal(t, "2026-10-08T10:00:01Z", s.Requests()[len(s.Requests())-1].Get("sinceTime"))
}

// An empty log has no edge: the follow starts at the log's beginning and every
// line is live (G37).
func TestAnEmptyLogHasNoEdge(t *testing.T) {
	t.Parallel()
	s := newLogServer()

	_, ok := edgeOf(t, s.Get, web)
	require.False(t, ok)

	r := readForward(t.Context(), claimOn(t, s).Get, web, Options{Follow: true})
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(0, "b"))

	assert.Equal(t, []string{"a", "b"}, messages(receive(t, r, 2)))
	assert.Empty(t, s.Requests()[len(s.Requests())-1].Get("sinceTime"))
}

// A log whose lines all share one time is caught up whole, and only what is
// written after it is live (G37).
func TestALogWhoseLinesShareOneTimeIsCaughtUpWhole(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "a"), logstest.Stamped(time.Second, "b"), logstest.Stamped(time.Second, "c"))

	e, ok := edgeOf(t, s.Get, web)
	require.True(t, ok)
	caught := catchUp(t, s.Get, web, logline.Bound{}, e)
	s.Add("prod/web/app", logstest.Stamped(2*time.Second, "d"))
	live, joined := joinAt(e, follow(t, s, web, e, 4))

	assert.True(t, joined)
	assert.Equal(t, []string{"a", "b", "c"}, messages(caught))
	assert.Equal(t, []string{"d"}, messages(live))
}

// A rotation after the edge is fixed and before the follow opens: a follow that
// still reads the edge joins it; one that does not cannot know what the rotation
// took, so its first line carries a hole, and nothing is sent twice (G21, G37).
func TestARotationBeforeTheFollowOpens(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		rotateAt time.Duration
		follows  int
		joined   bool
	}{
		{"keeps the edge", 1500 * time.Millisecond, 3, true},
		{"drops the edge", 2500 * time.Millisecond, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", logstest.LineEvery(3)...)
			e, ok := edgeOf(t, s.Get, web)
			require.True(t, ok)
			caught := catchUp(t, s.Get, web, logline.Bound{}, e)

			s.Add("prod/web/app", logstest.Stamped(3*time.Second, "3"), logstest.Stamped(4*time.Second, "4"))
			s.Rotate("prod/web/app", tc.rotateAt)
			live, joined := joinAt(e, follow(t, s, web, e, tc.follows))

			assert.Equal(t, tc.joined, joined)
			assert.Equal(t, []string{"0", "1", "2"}, messages(caught))
			assert.Equal(t, []string{"3", "4"}, messages(live))
		})
	}
}

// A second tail opening while a follow of the instance runs finds its edge inside
// what the follow has read. Both read the edge's moment from its top, so they give
// each of its lines one position, and a line the follow reads after the probe is
// past the edge (G37, G38).
func TestASecondTailsEdgeAgreesWithARunningFollow(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"))
	running := readForward(t.Context(), claimOn(t, s).Get, web, Options{Since: from(0), Follow: true})
	read := receive(t, running, 1)
	s.Add("prod/web/app", logstest.Stamped(2*time.Second, "x"), logstest.Stamped(2*time.Second, "x"))
	read = append(read, receive(t, running, 2)...)

	e, ok := edgeOf(t, s.Get, web)
	require.True(t, ok)
	s.Add("prod/web/app", logstest.Stamped(2*time.Second, "x"))
	read = append(read, receive(t, running, 1)...)

	assert.Equal(t, logline.CursorOf(read[2]), e.at)
	assert.Equal(t, 1, logline.CompareCursors(logline.CursorOf(read[3]), e.at))
	assert.Equal(t, 2, read[3].Ordinal)
}

// Two identical lines at one time, a page of one, and a third identical line
// written between the pages: the second page joins the first at the line it
// delivered and gives the other two, each once (G18, G19).
func TestIdenticalLinesAtOneTimeJoinAcrossPages(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "first"), logstest.Stamped(time.Second, "x"), logstest.Stamped(time.Second, "x"))
	page := drain(readForward(t.Context(), s.Get, web, Options{Since: from(time.Second)}))
	delivered := anchorOf(page[0])

	s.Add("prod/web/app", logstest.Stamped(time.Second, "x"))
	next, joined := joinAt(delivered, pageFrom(t, s.Get, web, delivered))

	assert.True(t, joined)
	assert.Equal(t, []string{"x", "x"}, messages(next))
	assert.Equal(t, []int{1, 2}, []int{next[0].Ordinal, next[1].Ordinal})
}

// Two identical lines that begin the log, a page of one, and a file that no longer
// holds them: the cluster still serves both, numbered as the first read numbered
// them, so the next page joins by position alone, and stable history is paged
// without a repeat (G18).
func TestStableHistoryJoinsByPositionWithoutTheFile(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "x"), logstest.Stamped(time.Second, "x"))
	page := drain(readForward(t.Context(), s.Get, web, Options{}))
	evicted := anchor{at: logline.CursorOf(page[0])}

	next, joined := joinAt(evicted, pageFrom(t, s.Get, web, evicted))

	assert.True(t, joined)
	require.Len(t, next, 1)
	assert.Equal(t, lineAt(web.Key, time.Second, 1), logline.CursorOf(next[0]))
}

// The node rotates the log between two lines with one timestamp, and the file no
// longer holds the one delivered. The cluster serves the other at the delivered
// one's position, and the position alone joins, so it is never delivered: G48's
// loss, which a message the file still holds would have caught (G47).
func TestARotationInsideATimestampLosesALineTheFileNoLongerHolds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "x"), logstest.Stamped(time.Second, "y"), logstest.Stamped(2*time.Second, "z"))
	page := drain(readForward(t.Context(), s.Get, web, Options{Until: to(time.Second)}))
	x := page[0]

	s.Clear("prod/web/app")
	s.Add("prod/web/app", logstest.Stamped(time.Second, "y"), logstest.Stamped(2*time.Second, "z"))
	served := pageFrom(t, s.Get, web, anchorOf(x))
	evicted, joined := joinAt(anchor{at: logline.CursorOf(x)}, served)
	held, heldJoined := joinAt(anchorOf(x), served)

	assert.True(t, joined)
	assert.Equal(t, []string{"z"}, messages(evicted))
	assert.False(t, heldJoined)
	assert.Equal(t, []string{"y", "z"}, messages(held))
}

// The node rotates the log between two pages, past the last line delivered: the
// next page cannot join, so its first line carries a hole, and it repeats nothing
// (G19, G21).
func TestARotationBetweenPagesIsAHole(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(4)...)
	page := drain(readForward(t.Context(), s.Get, web, Options{Until: to(time.Second)}))
	delivered := anchorOf(page[len(page)-1])

	s.Rotate("prod/web/app", 2500*time.Millisecond)
	next, joined := joinAt(delivered, pageFrom(t, s.Get, web, delivered))

	assert.False(t, joined)
	assert.Equal(t, []string{"3"}, messages(next))
}

// A page goes on from a line the file holds and the kubelet no longer does, while
// the kubelet still serves later lines of its second: the read cannot join, and
// delivers every line it returned from the saved line's time on, with a hole
// (G21, G47).
func TestASavedLineTheKubeletNoLongerHoldsIsAHole(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(1200*time.Millisecond, "a"), logstest.Stamped(1600*time.Millisecond, "b"), logstest.Stamped(1800*time.Millisecond, "c"))
	page := drain(readForward(t.Context(), s.Get, web, Options{Until: to(1200 * time.Millisecond)}))
	delivered := anchorOf(page[0])

	s.Rotate("prod/web/app", 1500*time.Millisecond)
	next, joined := joinAt(delivered, pageFrom(t, s.Get, web, delivered))

	assert.False(t, joined)
	assert.Equal(t, []string{"b", "c"}, messages(next))
}

// A pod deleted and created again under its name between the resolve and the
// read: the kubelet names no pod UID, so the read returns the new pod's log under
// the old instance. It holds no line at the old position, or one with another
// message, so it cannot join: its lines are delivered with a hole (G21, G25).
func TestAPodRecreatedUnderItsNameCannotJoin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		lines []string
		want  []string
	}{
		{"later lines", []string{logstest.Stamped(5*time.Second, "new-1"), logstest.Stamped(6*time.Second, "new-2")}, []string{"new-1", "new-2"}},
		{"a line at the old position", []string{logstest.Stamped(time.Second, "new-1"), logstest.Stamped(6*time.Second, "new-2")}, []string{"new-1", "new-2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", logstest.Stamped(0, "old-0"), logstest.Stamped(time.Second, "old-1"))
			page := drain(readForward(t.Context(), s.Get, web, Options{}))
			delivered := anchorOf(page[len(page)-1])

			s.Clear("prod/web/app")
			s.Add("prod/web/app", tc.lines...)
			next, joined := joinAt(delivered, pageFrom(t, s.Get, web, delivered))

			assert.False(t, joined)
			assert.Equal(t, tc.want, messages(next))
			assert.Equal(t, web.Instance, next[0].ContainerID)
		})
	}
}

// messagesOf is the message of each line as the fake log holds it.
func messagesOf(lines []string) []string {
	out := []string{}
	for _, line := range lines {
		out = append(out, strings.SplitN(line, " ", 2)[1])
	}
	return out
}
