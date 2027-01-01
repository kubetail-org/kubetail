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
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// web is the container app of pod web in prod, on node-a.
var web = Log{Key: logline.StreamKey{Namespace: "prod", PodName: "web", ContainerName: "app"}, Place: logline.Place{NodeName: "node-a"}, Instance: containerID("uid-web", "app", 0)}

// runOf is l's container and runtime id, at no moment.
func runOf(l Log) logline.Cursor {
	return logline.Cursor{Namespace: l.Key.Namespace, PodName: l.Key.PodName, ContainerName: l.Key.ContainerName, ContainerID: l.Instance}
}

// A forward read since a moment asks for its second and keeps that moment's line.
func TestAForwardReadSinceAMoment(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(500*time.Millisecond, "zero"), logstest.Stamped(1200*time.Millisecond, "one"), logstest.Stamped(2*time.Second, "two"))

	r := readForward(t.Context(), s.Get, web, Options{Since: from(1200 * time.Millisecond)})

	recs := drain(r)
	require.NoError(t, r.Err)
	assert.False(t, r.Short)
	assert.Equal(t, []string{"one", "two"}, messages(recs))
	assert.Equal(t, web.Key, recs[0].Stream)
	assert.Equal(t, web.Place, recs[0].Place)
	assert.Equal(t, web.Instance, recs[0].ContainerID)
	assert.Equal(t, at(1200*time.Millisecond), recs[0].Timestamp)
	q := s.Requests()[0]
	assert.Equal(t, "2026-10-08T10:00:01Z", q.Get("sinceTime"))
	assert.Equal(t, "true", q.Get("timestamps"))
	assert.Equal(t, "app", q.Get("container"))
}

// A forward read with no lower bound starts at the backend's oldest line, so it
// is at the beginning however far it read; one from a moment does not.
func TestAForwardReadWithNoLowerBoundIsAtTheBeginning(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(5)...)

	r := readForward(t.Context(), s.Get, web, Options{Until: to(2 * time.Second)})
	drain(r)
	assert.True(t, r.AtBeginning)

	r = readForward(t.Context(), s.Get, web, Options{Since: from(time.Second)})
	drain(r)
	assert.False(t, r.AtBeginning)
}

// A forward read that reaches a finished instance's last line says so; one of a
// running instance, or one stopped at until, does not.
func TestAForwardReadOfAFinishedInstanceSaysAtEnd(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(5)...)
	s.Add("prod/web/app/previous", logstest.LineEvery(5)...)
	done := web
	done.Finished = true
	read := func(st Log, o Options) *Read {
		r := readForward(t.Context(), s.Get, st, o)
		drain(r)
		return r
	}

	assert.True(t, read(done, Options{Since: from(time.Second)}).AtEnd, "finished")
	assert.False(t, read(web, Options{}).AtEnd, "running")
	assert.False(t, read(done, Options{Until: to(2 * time.Second)}).AtEnd, "until")
	previous := web
	previous.Previous, previous.Finished = true, true
	assert.True(t, read(previous, Options{}).AtEnd, "previous")
}

// After a moment inside a second, the read asks for that second and drops the
// lines at and before the moment.
func TestAfterAMomentDropsItsLines(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "a"), logstest.Stamped(1200*time.Millisecond, "cursor"), logstest.Stamped(1200*time.Millisecond, "cursor too"), logstest.Stamped(1500*time.Millisecond, "b"))

	r := readForward(t.Context(), s.Get, web, Options{Since: after(1200 * time.Millisecond)})

	assert.Equal(t, []string{"b"}, messages(drain(r)))
	assert.Equal(t, "2026-10-08T10:00:01Z", s.Requests()[0].Get("sinceTime"))
}

// Lines of one moment are numbered in order, and a bound at one of them keeps or
// drops that line alone.
func TestLinesOfOneMomentAreNumbered(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "a"), logstest.Stamped(time.Second, "b"), logstest.Stamped(time.Second, "c"), logstest.Stamped(2*time.Second, "d"))
	get := s.Get

	recs := drain(readForward(t.Context(), get, web, Options{}))
	ordinals := []int{}
	for _, rec := range recs {
		ordinals = append(ordinals, rec.Ordinal)
	}
	assert.Equal(t, []int{0, 1, 2, 0}, ordinals)

	after := readForward(t.Context(), get, web, Options{Since: logline.Bound{At: lineAt(web.Key, time.Second, 1), Inclusive: false}})
	assert.Equal(t, []string{"c", "d"}, messages(drain(after)))
	until := readForward(t.Context(), get, web, Options{Until: logline.Bound{At: lineAt(web.Key, time.Second, 1), Inclusive: true}})
	assert.Equal(t, []string{"a", "b"}, messages(drain(until)))
}

// A read stops at its until, which keeps its own line.
func TestAForwardReadStopsAtUntil(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(time.Second, "b"), logstest.Stamped(2*time.Second, "c"))

	r := readForward(t.Context(), s.Get, web, Options{Until: to(time.Second)})

	assert.Equal(t, []string{"a", "b"}, messages(drain(r)))
}

// The previous instance is asked for, and its lines say so.
func TestThePreviousInstanceIsSent(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app/previous", logstest.Stamped(0, "before the restart"))
	src := web
	src.Key.Previous, src.Previous, src.Finished = true, true, true

	r := readForward(t.Context(), s.Get, src, Options{})

	recs := drain(r)
	assert.Equal(t, []string{"before the restart"}, messages(recs))
	assert.True(t, recs[0].Stream.Previous)
	assert.Equal(t, "true", s.Requests()[0].Get("previous"))
}

// A follow since a moment reads the lines from it, then one written after it opened.
func TestATailDeliversALineWrittenLater(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "old"))

	r := readForward(t.Context(), claimOn(t, s).Get, web, Options{Since: from(0), Follow: true})

	assert.Equal(t, "old", testutil.Recv(t, r.Lines.Chan(), "the old line").Message)
	s.Add("prod/web/app", logstest.Stamped(time.Second, "new"))
	assert.Equal(t, "new", testutil.Recv(t, r.Lines.Chan(), "the new line").Message)
	assert.Equal(t, "true", s.Requests()[0].Get("follow"))
}

// A follow numbers a moment's lines from the top of its second, as a read opened
// again from a cursor in it does, so a line keeps its ordinal across the two.
func TestATailNumbersAMomentFromItsSecond(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(100*time.Millisecond, "a"), logstest.Stamped(100*time.Millisecond, "b"))

	r := readForward(t.Context(), claimOn(t, s).Get, web, Options{Follow: true, Since: from(100 * time.Millisecond)})
	first := testutil.Recv(t, r.Lines.Chan(), "the first line")
	assert.Equal(t, 0, first.Ordinal)

	again := readForward(t.Context(), claimOn(t, s).Get, web, Options{Follow: true, Since: logline.Bound{At: logline.CursorOf(first.Record), Inclusive: false}})
	assert.Equal(t, "b", testutil.Recv(t, again.Lines.Chan(), "the line after it").Message)
	assert.Empty(t, s.Requests()[0].Get("tailLines"))
}

// A read the connection's retirement cut stops short at the last line it read
// whole, and says why.
func TestARetiredReadStopsShort(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(time.Second, "b"))
	get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		body, err := claimOn(t, s).Get(ctx, path, q)
		if err != nil {
			return nil, err
		}
		return cutAfter{body, 1, ErrRetired}, nil
	}

	r := readForward(t.Context(), get, web, Options{})

	assert.Equal(t, []string{"a"}, messages(drain(r)))
	assert.True(t, r.Short)
	assert.Equal(t, lineAt(web.Key, 0, 0), r.Stop)
	assert.ErrorIs(t, r.Err, ErrRetired)
}

// A read that fails past its first line in range stops short at the last line it
// read whole, keeping its failure; one that fails before any line is not short.
func TestAReadThatFailsPartwayStopsShort(t *testing.T) {
	t.Parallel()
	reset := errors.New("connection reset")
	for n, short := range map[int]bool{1: true, 0: false} {
		s := newLogServer()
		s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(time.Second, "b"))
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			body, err := s.Get(ctx, path, q)
			if err != nil {
				return nil, err
			}
			return cutAfter{body, n, reset}, nil
		}

		r := readForward(t.Context(), get, web, Options{})

		assert.Len(t, drain(r), n)
		assert.Equal(t, short, r.Short, n)
		if short {
			assert.Equal(t, lineAt(web.Key, 0, 0), r.Stop)
		}
		assert.ErrorIs(t, r.Err, reset)
	}
}

// cutAfter is a body that ends with err after n lines.
type cutAfter struct {
	io.ReadCloser
	n   int
	Err error
}

func (b cutAfter) Read(p []byte) (int, error) {
	data, err := io.ReadAll(b.ReadCloser)
	if err != nil {
		return 0, err
	}
	lines := strings.SplitAfterN(string(data), "\n", b.n+1)
	return copy(p, strings.Join(lines[:b.n], "")), b.Err
}

// A message is cleaned before it is sent, its colours kept, and every line is sent:
// the grep runs where the lines are read, never in the backend.
func TestALineIsCleaned(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "\x1b[31merror\x1b[0m:\x1b[2K disk"), logstest.Stamped(time.Second, "ok"))

	r := readForward(t.Context(), s.Get, web, Options{})

	assert.Equal(t, []string{"\x1b[31merror\x1b[0m: disk", "ok"}, messages(drain(r)))
}

// A line with no timestamp, or one that is not a time, is skipped, as kubetail's
// reader skips it; under limits it counts toward no second.
func TestALineWithNoTimestampIsSkipped(t *testing.T) {
	t.Parallel()
	for name, o := range map[string]Options{"no limits": {}, "under limits": {Limits: limitsOf(smallCaps)}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", "garbage", "not a time "+strings.Repeat("x", 2<<10), logstest.Stamped(0, "a"))

			r := readForward(t.Context(), s.Get, web, o)

			assert.Equal(t, []string{"a"}, messages(drain(r)))
			assert.NoError(t, r.Err)
		})
	}
}

// A line past 64 KiB is read to there and the rest skipped, so the cleaned message
// is cut at 16 KiB, and the line after it is read whole.
func TestALongLineIsCut(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, strings.Repeat("x", maxLine+100)), logstest.Stamped(time.Second, "after"))

	r := readForward(t.Context(), s.Get, web, Options{})

	recs := drain(r)
	require.Len(t, recs, 2)
	assert.Equal(t, strings.Repeat("x", logline.MaxMessage)+"…", recs[0].Message)
	assert.Equal(t, "after", recs[1].Message)
}

// A container the API server refuses ends the read with its status.
func TestARefusedReadEndsWithItsStatus(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Refuse["prod/web/app"] = logstest.Denial{Code: 400, Message: "container is waiting to start"}

	r := readForward(t.Context(), s.Get, web, Options{})

	assert.Empty(t, drain(r))
	assert.EqualError(t, r.Err, "container is waiting to start")
}

// A read whose context ends while a line waits to be taken ends clean.
func TestACancelledReadEndsClean(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(3)...)
	get := s.Get
	for name, read := range map[string]func(context.Context) *Read{
		"forward":  func(ctx context.Context) *Read { return readForward(ctx, get, web, Options{}) },
		"backward": func(ctx context.Context) *Read { return readBackward(ctx, get, web, backwardOpts()) },
		"windows of time": func(ctx context.Context) *Read {
			o := backwardOpts()
			o.Until = to(2 * time.Second)
			return readBackward(ctx, get, web, o)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			r := read(ctx)
			testutil.Recv(t, r.Lines.Chan(), "the first line")

			cancel()

			testutil.WaitClosed(t, r.Lines.Chan(), "the read to end")
			assert.NoError(t, r.Err)
			assert.False(t, r.Short)
		})
	}
}

// A read whose context ends before its GET answers ends clean.
func TestAReadCancelledBeforeItsGetEndsClean(t *testing.T) {
	t.Parallel()
	get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
		return nil, ctx.Err()
	}
	for name, read := range map[string]func(context.Context) *Read{
		"forward":  func(ctx context.Context) *Read { return readForward(ctx, get, web, Options{}) },
		"backward": func(ctx context.Context) *Read { return readBackward(ctx, get, web, backwardOpts()) },
		"windows of time": func(ctx context.Context) *Read {
			o := backwardOpts()
			o.Until = to(2 * time.Second)
			return readBackward(ctx, get, web, o)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			r := read(ctx)

			assert.Empty(t, drain(r))
			assert.NoError(t, r.Err)
			assert.False(t, r.Short)
		})
	}
}

// A line each does not take is not counted as read.
func TestALineNotTakenIsNotRead(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(time.Second, "b"))
	rd := &reader{ctx: t.Context(), get: s.Get, Key: web.Key, instance: web.Instance}

	read, err := rd.lines(rd.query(time.Time{}), Options{}, 0, func(rec logline.Record, _ int) bool { return rec.Message == "a" })

	require.NoError(t, err)
	assert.Equal(t, lineAt(web.Key, 0, 0), read.last)
}

// A forward read is cut once it has spent its allowance and the pool, at the last
// line it read.
func TestAForwardReadIsCutAtItsLimit(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(1000)...)
	c := smallCaps
	c.Query = 8 << 10

	r := readForward(t.Context(), s.Get, web, Options{Limits: limitsOf(c)})

	recs := drain(r)
	assert.NoError(t, r.Err)
	assert.True(t, r.Short)
	assert.Equal(t, logline.CursorOf(recs[len(recs)-1]), r.Stop)
	// The body arrives a buffer at a time, so the cut is near the limit.
	assert.InDelta(t, c.Query/WireBytes(time.Time{}, "100"), len(recs), 50)
}

// A forward read is never cut before its first line in range: the lines of its
// second before the bound are read and charged, and the first line past them goes
// out before the cut.
func TestAForwardReadIsNeverCutBeforeItsFirstLine(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, strings.Repeat("x", 900)), logstest.Stamped(1500*time.Millisecond, "in range"), logstest.Stamped(2*time.Second, "past"))
	c := smallCaps
	c.Query = 512

	r := readForward(t.Context(), s.Get, web, Options{Since: logline.Bound{At: lineAt(web.Key, time.Second, 0), Inclusive: false}, Limits: limitsOf(c)})

	assert.Equal(t, []string{"in range"}, messages(drain(r)))
	assert.True(t, r.Short)
	assert.Equal(t, lineAt(web.Key, 1500*time.Millisecond, 0), r.Stop)
}

// A forward read from a line, its lower bound, spent before it begins, is not cut at
// that line, which its caller has: it sends the line after it, then is cut.
func TestAForwardReadFromALineIsNotCutBeforeTheLineAfterIt(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "from"), logstest.Stamped(2*time.Second, "next"), logstest.Stamped(3*time.Second, "past"))
	c := smallCaps
	c.Query = 0
	since := logline.Bound{At: lineAt(web.Key, time.Second, 0), Inclusive: true}

	r := readForward(t.Context(), s.Get, web, Options{Since: since, Limits: limitsOf(c)})

	assert.Equal(t, []string{"from", "next"}, messages(drain(r)))
	assert.True(t, r.Short)
	assert.Equal(t, lineAt(web.Key, 2*time.Second, 0), r.Stop)
}

// A follow's fill reads every second whole: no second stops it, and it is cut at
// the end of the second it spent its share in.
func TestATailsFillIsCutAtTheEndOfASecond(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 50 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*100*time.Millisecond, strings.Repeat("x", 200)))
	}
	c := smallCaps
	c.Query = 1 << 10

	r := readForward(t.Context(), s.Get, web, Options{Limits: FollowLimits(c, 1)})

	recs := drain(r)
	assert.NoError(t, r.Err)
	assert.Len(t, recs, 10)
	assert.Equal(t, lineAt(web.Key, 900*time.Millisecond, 0), r.Stop)
}

// A forward read whose lower bound lies past every line of a second's last
// nanosecond sends sinceTime of the next second, so it neither reads that second
// again nor counts it toward the limit.
func TestAForwardReadFromASecondsEndStartsAtTheNext(t *testing.T) {
	t.Parallel()
	for name, since := range map[string]logline.Bound{
		"a moment":              {At: logline.MomentAt(at(3*time.Second - 1)), Inclusive: false},
		"a stream's lineCursor": {At: runOf(web).At(logstore.Pos{TS: at(3*time.Second - 1).UnixNano(), Ord: math.MaxInt}), Inclusive: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			loudLog(s)

			r := readForward(t.Context(), s.Get, web, Options{Since: since, Limits: limitsOf(smallCaps)})

			assert.Equal(t, []string{"after"}, messages(drain(r)))
			assert.NoError(t, r.Err)
			assert.Equal(t, "2026-10-08T10:00:03Z", s.Requests()[0].Get("sinceTime"))
		})
	}
}

// A body that fails under the read is the read's error.
func TestABodyThatFailsEndsTheRead(t *testing.T) {
	t.Parallel()
	get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader(logstest.Stamped(0, "a")+"\n"), iotest.ErrReader(errors.New("reset")))), nil
	}

	r := readForward(t.Context(), get, web, Options{})

	assert.Equal(t, []string{"a"}, messages(drain(r)))
	assert.EqualError(t, r.Err, "reset")
}

// hanging is a body, or the rest of one, that sends nothing until ctx ends.
type hanging struct{ ctx context.Context }

func (h hanging) Read([]byte) (int, error) {
	<-h.ctx.Done()
	return 0, h.ctx.Err()
}

// A GET whose response does not start within the answer wait fails the read with
// ErrNoAnswer when the wait ends (G26).
func TestAGETThatDoesNotAnswerFailsAfterTheAnswerWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
			_, err := hanging{ctx}.Read(nil)
			return nil, err
		}
		start := time.Now()

		r := readForward(t.Context(), get, web, Options{AnswerWait: 3 * time.Second})

		assert.Empty(t, drain(r))
		assert.ErrorIs(t, r.Err, ErrNoAnswer)
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

// A refusal whose Status body stalls past the answer wait stays the refusal: a 401
// is not tried again as a GET that did not answer.
func TestARefusalWhoseBodyStallsKeepsItsStatus(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
			_, _ = hanging{ctx}.Read(nil)
			return nil, &StatusError{Code: http.StatusUnauthorized}
		}

		r := readForward(t.Context(), get, web, Options{AnswerWait: 3 * time.Second})

		assert.Empty(t, drain(r))
		se, ok := errors.AsType[*StatusError](r.Err)
		require.True(t, ok, r.Err)
		assert.Equal(t, http.StatusUnauthorized, se.Code)
	})
}

// A body that sends nothing for the stall wait fails the read with ErrStalled, past
// the lines it sent (G26).
func TestABodyThatStallsFailsAfterTheStallWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
			return io.NopCloser(io.MultiReader(strings.NewReader(logstest.Stamped(0, "a")+"\n"), hanging{ctx})), nil
		}
		start := time.Now()

		r := readForward(t.Context(), get, web, Options{AnswerWait: time.Second, StallWait: 3 * time.Second})

		assert.Equal(t, []string{"a"}, messages(drain(r)))
		assert.ErrorIs(t, r.Err, ErrStalled)
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

// paced is a body that sends each of its lines every interval, then ends.
type paced struct {
	ctx      context.Context
	lines    []string
	interval time.Duration
	rest     strings.Reader
}

func (p *paced) Read(b []byte) (int, error) {
	if p.rest.Len() == 0 {
		if len(p.lines) == 0 {
			return 0, io.EOF
		}
		// The fake's own pace: in the bubble it moves the fake clock, and waits for
		// nothing.
		select {
		case <-time.After(p.interval):
		case <-p.ctx.Done():
			return 0, p.ctx.Err()
		}
		p.rest.Reset(p.lines[0] + "\n")
		p.lines = p.lines[1:]
	}
	return p.rest.Read(b)
}

// A body that sends a line every two seconds for a minute is not stalled by a wait
// of three: a read that is sending lines is not failing (G26).
func TestABodyThatSendsSlowlyIsNotStalled(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var lines []string
		for n := range 30 {
			lines = append(lines, logstest.Stamped(time.Duration(n)*time.Second, strconv.Itoa(n)))
		}
		get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
			return io.NopCloser(&paced{ctx: ctx, lines: lines, interval: 2 * time.Second}), nil
		}

		r := readForward(t.Context(), get, web, Options{AnswerWait: 3 * time.Second, StallWait: 3 * time.Second})

		assert.Len(t, drain(r), 30)
		assert.NoError(t, r.Err)
	})
}

// A follow's body may send nothing for longer than the stall wait: a quiet log owes
// no line.
func TestAFollowIsNeverStalled(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		line := logstest.Stamped(0, "late")
		get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
			return io.NopCloser(&paced{ctx: ctx, lines: []string{line}, interval: time.Minute}), nil
		}

		r := readForward(t.Context(), get, web, Options{Follow: true, StallWait: time.Second})

		assert.Equal(t, []string{"late"}, messages(drain(r)))
		assert.NoError(t, r.Err)
	})
}

// A GET's answer is told as its response starts, before its first line and though
// the log sends none; a GET that is refused is not told.
func TestAGETsAnswerIsToldBeforeItsLines(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		answered := make(chan struct{})
		get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
			return io.NopCloser(&paced{ctx: ctx, lines: []string{logstest.Stamped(0, "late")}, interval: time.Minute}), nil
		}

		r := readForward(t.Context(), get, web, Options{Follow: true, OnAnswer: func() { close(answered) }})

		// The body waits a minute before its line: in the bubble, Wait returns then.
		synctest.Wait()
		select {
		case <-answered:
		default:
			t.Fatal("the answer is told before the first line")
		}
		assert.Equal(t, []string{"late"}, messages(drain(r)))
	})
	refused := func(context.Context, string, url.Values) (io.ReadCloser, error) {
		return nil, &StatusError{Code: http.StatusForbidden}
	}
	r := readForward(t.Context(), refused, web, Options{OnAnswer: func() { t.Error("a refused GET is told its answer") }})
	assert.Empty(t, drain(r))
}

// backwardOpts is a backward read in windows of 10 lines, with no limits.
func backwardOpts() Options {
	return Options{Batch: 10}
}

// A backward read off the log's end reads one tailLines window, then windows of
// time: the first ends at the moment the tailLines window began in, which that
// window left out, and reads it whole.
func TestABackwardReadNeedsTwoWindows(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(15)...)
	o := backwardOpts()
	o.Limits = limitsOf(DefaultQuota)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"9|", "3|", "1|", "2|"}, shape(r))
	require.NoError(t, r.Err)
	assert.False(t, r.Short)
	assert.True(t, r.AtBeginning)
	assert.Equal(t, []string{"10", "", "", ""}, logstest.Tails(s))
	assert.Equal(t, []string{"", "2026-10-08T10:00:03Z", "2026-10-08T10:00:02Z", "2026-10-08T10:00:00Z"}, sinces(s))
	assert.Equal(t, "100", s.Requests()[0].Get("limitBytes"))
}

// After the tailLines window the read goes on in windows of time, each sized to
// hold at most the window cap: under limits scaled down 64 times, a sparse read
// over a 250 KiB log reaches its first line in four windows.
func TestTheTailLinesWindowIsFollowedByTimeWindows(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 2500 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*10*time.Millisecond, strings.Repeat("x", 76)))
	}
	o := backwardOpts()
	o.Batch, o.Keep, o.Limits = 501, matching("never"), limitsOf(midCaps)

	r := readBackward(t.Context(), s.Get, web, o)

	// The tailLines window leaves the lines of the moment it began in to the next.
	assert.Equal(t, []string{"500|", "800|", "700|", "500|"}, shape(r))
	require.NoError(t, r.Err)
	assert.True(t, r.AtBeginning)
	assert.Equal(t, []string{"501", "", "", ""}, logstest.Tails(s))
}

// The tailLines window is read whole, whatever it holds: a runtime that does not
// split long lines serves whole lines for the parts asked for, so the window reads
// past the allowance, and no second stops it.
func TestTheTailLinesWindowIsReadWhole(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Part = 0
	for i := range 100 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*time.Millisecond, strings.Repeat("x", 256)))
	}
	c := smallCaps
	c.Stream = 1 << 10
	o := backwardOpts()
	o.Batch, o.Limits = 501, limitsOf(c)
	o.More = func(context.Context) bool { return false }

	r := readBackward(t.Context(), s.Get, web, o)

	// What the first line's read left of the allowance, in parts: 57 lines, the
	// first left to the next window.
	assert.Equal(t, []string{"56|"}, shape(r))
	require.NoError(t, r.Err)
	assert.Equal(t, []string{"57"}, logstest.Tails(s))
	assert.Greater(t, o.Limits.Spent, c.Stream)
}

// A backward read hands over each window oldest first and its end after its last
// line, so its reader can write the window as it arrives. The read of the first moment
// is a window of its own, older than the window that found it.
func TestABackwardReadEndsEachWindow(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(15)...)

	r := readBackward(t.Context(), s.Get, web, backwardOpts())

	assert.Equal(t, []string{"6", "7", "8", "9", "10", "11", "12", "13", "14", "|", "3", "4", "5", "|", "2", "|", "0", "1", "|"}, windowsOf(r))
	require.NoError(t, r.Err)
}

// A backward read asks More after each window's end, before the GET that follows it:
// a reader that answers once a window is written finds its last answer taken when the
// next window ends. So it is off the log's end, in since's moment, in the log's first
// moment, under until, and past a window stopped part way, which ends with no answer.
// A read asks once for each window another follows, and not after its last: a
// tailLines window that began below since holds every line in range, and ends the read
// with no question. Refused at its first question, it sends no GET past its first
// window's (G24).
func TestABackwardReadAsksMoreAfterEachWindowsEnd(t *testing.T) {
	t.Parallel()
	moment := func(n int) []string {
		var lines []string
		for i := range n {
			lines = append(lines, logstest.Stamped(0, strconv.Itoa(i)))
		}
		return lines
	}
	for name, tc := range map[string]struct {
		lines []string
		opts  func(*Options)
		ends  int
	}{
		"off the log's end": {lines: logstest.LineEvery(15), ends: 4},
		"below since": {
			lines: logstest.LineEvery(15),
			opts:  func(o *Options) { o.Since = after(7500 * time.Millisecond) },
			ends:  1,
		},
		"in since's moment": {
			lines: append(moment(100), logstest.Stamped(time.Second, "later")),
			opts: func(o *Options) {
				o.Since = logline.Bound{At: lineAt(web.Key, 0, 90), Inclusive: false}
			},
			ends: 2,
		},
		"in the log's first moment": {lines: append(moment(25), logstest.Stamped(time.Second, "last")), ends: 2},
		"under until": {
			lines: logstest.LineEvery(10),
			opts: func(o *Options) {
				o.Batch, o.Until, o.Near = 2, to(5*time.Second), &Rate{Kept: 1, Bytes: 30}
			},
			ends: 2,
		},
		"past a stopped window": {
			lines: moment(500),
			opts:  func(o *Options) { o.Until = to(time.Minute) },
			ends:  3,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", tc.lines...)
			o := backwardOpts()
			if tc.opts != nil {
				tc.opts(&o)
			}
			// Refused, the read sends the probe for the log's first line and the first
			// window's GET, and no other. A read that sent a GET before it asked would
			// wait below for an answer that comes only at a window's end.
			refused := newLogServer()
			refused.Add("prod/web/app", tc.lines...)
			ro := o
			ro.More = func(context.Context) bool { return false }
			drain(readBackward(t.Context(), refused.Get, web, ro))
			require.Len(t, refused.Requests(), 2, "GETs when refused")

			answers := make(chan bool, 1)
			asks := 0
			o.More = func(ctx context.Context) bool {
				asks++
				select {
				case ok := <-answers:
					return ok
				case <-ctx.Done():
					return false
				}
			}

			r := readBackward(t.Context(), s.Get, web, o)

			ends := 0
			for it := range r.Lines.Chan() {
				if !it.WindowEnd {
					continue
				}
				ends++
				select {
				case answers <- true:
				default:
					t.Errorf("window %d ended with the answer to the one before untaken", ends)
				}
			}
			require.NoError(t, r.Err)
			assert.Equal(t, tc.ends, ends)
			assert.Equal(t, ends-1, asks, "asks")
		})
	}
}

// A backward read asks its check before every GET it sends, the probes for the log's
// first line included.
func TestABackwardReadChecksBeforeEveryGET(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(15)...)
	o := backwardOpts()
	checks := 0
	o.Check = func(context.Context) error {
		checks++
		return nil
	}

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Len(t, drain(r), 15)
	require.NoError(t, r.Err)
	assert.Equal(t, len(s.Requests()), checks)
}

// A check that refuses a GET ends the read with its error, and the GET is not sent.
func TestACheckThatRefusesEndsTheRead(t *testing.T) {
	t.Parallel()
	refused := errors.New("moved")
	for name, refuseAt := range map[string]int{"the probe for the first line": 1, "a window": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", logstest.LineEvery(15)...)
			o := backwardOpts()
			checks := 0
			o.Check = func(context.Context) error {
				if checks++; checks == refuseAt {
					return refused
				}
				return nil
			}

			r := readBackward(t.Context(), s.Get, web, o)

			assert.Empty(t, drain(r))
			assert.ErrorIs(t, r.Err, refused)
			assert.Len(t, s.Requests(), refuseAt-1)
		})
	}
}

// A read is whole once it has taken every line of its range. One that More refuses a
// GET, or whose context ends, is not.
func TestAReadIsWholeOnlyWhenItEndsOnItsOwn(t *testing.T) {
	t.Parallel()
	read := func(ctx context.Context, more func(context.Context) bool) *Read {
		s := newLogServer()
		s.Add("prod/web/app", logstest.LineEvery(15)...)
		o := backwardOpts()
		o.More = more
		r := readBackward(ctx, s.Get, web, o)
		drain(r)
		require.NoError(t, r.Err)
		return r
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	assert.True(t, read(t.Context(), nil).Whole)
	assert.False(t, read(t.Context(), func(context.Context) bool { return false }).Whole)
	assert.False(t, read(cancelled, nil).Whole)
}

// A backward read under until ends each of its windows of time too.
func TestABackwardReadUnderUntilEndsEachWindow(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(10)...)
	o := backwardOpts()
	o.Batch, o.Until, o.Near = 2, to(5*time.Second), &Rate{Kept: 1, Bytes: 30}

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"2", "3", "4", "5", "|", "0", "1", "|"}, windowsOf(r))
	require.NoError(t, r.Err)
}

// A backward window's lines go out as its GET reads them, not once it has read them
// all: a window's first line arrives while the rest of its body is still to come.
func TestABackwardWindowStreamsItsLines(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		Lines int
		Until logline.Bound
		first string
		rest  []string
	}{
		"windows of time": {Lines: 10, Until: to(10 * time.Second), first: "0", rest: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "|"}},
		"tailLines":       {Lines: 15, first: "6", rest: []string{"7", "8", "9", "10", "11", "12", "13", "14", "|", "3", "4", "5", "|", "2", "|", "0", "1", "|"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", logstest.LineEvery(tc.Lines)...)
			gate := make(chan struct{})
			o := backwardOpts()
			o.Until = tc.Until

			r := readBackward(t.Context(), (&logstest.Pauser{N: 2, Gate: gate}).On(s.Get), web, o)

			assert.Equal(t, tc.first, testutil.Recv(t, r.Lines.Chan(), "the window's first line").Message)
			close(gate)
			assert.Equal(t, tc.rest, windowsOf(r))
			assert.NoError(t, r.Err)
		})
	}
}

// The fake kubelet serves a log as the README's kubelet points say the real one does,
// since every read here is tested against it.
func TestTheFakeKubeletServesAsTheKubelet(t *testing.T) {
	t.Parallel()
	read := func(s *logstest.Server, q url.Values) []string {
		body, err := s.Get(t.Context(), logPath(web.Key), q)
		require.NoError(t, err)
		defer body.Close()
		data, err := io.ReadAll(body)
		require.NoError(t, err)
		var out []string
		for line := range strings.Lines(string(data)) {
			out = append(out, strings.SplitN(strings.TrimSpace(line), " ", 2)[1])
		}
		return out
	}
	query := func(kv ...string) url.Values {
		q := url.Values{"container": {"app"}, "timestamps": {"true"}}
		for i := 0; i < len(kv); i += 2 {
			q.Set(kv[i], kv[i+1])
		}
		return q
	}

	t.Run("only the current file", func(t *testing.T) {
		s := newLogServer()
		s.Add("prod/web/app", logstest.LineEvery(5)...)
		s.Rotate("prod/web/app", 2*time.Second)
		assert.Equal(t, []string{"2", "3", "4"}, read(s, query()))
	})
	t.Run("sinceTime filters from the first line", func(t *testing.T) {
		s := newLogServer()
		s.Add("prod/web/app", logstest.LineEvery(5)...)
		assert.Equal(t, []string{"3", "4"}, read(s, query("sinceTime", "2026-10-08T10:00:03Z")))
	})
	t.Run("sinceTime is whole seconds", func(t *testing.T) {
		s := newLogServer()
		s.Add("prod/web/app", logstest.Stamped(time.Second+250*time.Millisecond, "a"), logstest.Stamped(time.Second+750*time.Millisecond, "b"))
		assert.Equal(t, []string{"a", "b"}, read(s, query("sinceTime", "2026-10-08T10:00:01.5Z")))
	})
	t.Run("tailLines counts a long line's parts", func(t *testing.T) {
		s := newLogServer()
		s.Part = 4
		s.Add("prod/web/app", logstest.Stamped(0, "a"), logstest.Stamped(time.Second, "longer"), logstest.Stamped(2*time.Second, "c"))
		assert.Equal(t, []string{"longer", "c"}, read(s, query("tailLines", "3")))
		assert.Equal(t, []string{"er", "c"}, read(s, query("tailLines", "2")), "a window begun inside a message serves its rest")
	})
}

// A backward read of a log whose long lines tailLines counts in parts reads every
// line: a window holds fewer lines than it asked for, and the next reaches further.
func TestABackwardReadOfSplitLinesReadsThemAll(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Part = 4
	var want []string
	for i := range 40 {
		msg := strconv.Itoa(i) + strings.Repeat("x", i%3*4)
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*time.Second, msg))
		want = append([]string{msg}, want...)
	}

	r := readBackward(t.Context(), s.Get, web, backwardOpts())

	assert.Equal(t, want, messages(newestFirst(drain(r))))
	require.NoError(t, r.Err)
	assert.False(t, r.Short)
}

// A log that grows under a read of windows of time returns the lines it would have
// with no growth: each window ends where the last began, never at the log's end.
func TestABackwardReadUnderUntilIgnoresGrowth(t *testing.T) {
	t.Parallel()
	read := func(grow bool) []string {
		s := newLogServer()
		s.Add("prod/web/app", logstest.LineEvery(100)...)
		if grow {
			s.OnRequest = func(n int) {
				s.Add("prod/web/app", logstest.Stamped(time.Duration(100+n)*time.Second, "new"))
			}
		}
		o := backwardOpts()
		o.Until = to(50 * time.Second)
		r := readBackward(t.Context(), s.Get, web, o)
		recs := drain(r)
		require.NoError(t, r.Err)
		return messages(recs)
	}

	assert.Equal(t, read(false), read(true))
	assert.Len(t, read(true), 51)
}

// windowsOf is each line's message r hands over until it closes, and "|" for the end
// of each window.
func windowsOf(r *Read) []string {
	var out []string
	for it := range r.Lines.Chan() {
		if it.WindowEnd {
			out = append(out, "|")
		} else {
			out = append(out, it.Message)
		}
	}
	return out
}

// window's reach is rounded up, so the doublings land on the first line.
func TestABackwardReadUnderUntilReachesTheFirstLine(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "first"), logstest.Stamped(5*time.Hour, "last"))
	o := backwardOpts()
	o.Until = to(5 * time.Hour)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"last", "first"}, messages(newestFirst(drain(r))))
	require.NoError(t, r.Err)
	assert.False(t, r.Short)
}

// A backward read finds the first line from since's second, keeps since's line,
// and under until reads no window from before since.
func TestABackwardReadKeepsItsBounds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(30)...)
	o := backwardOpts()
	o.Since, o.Until = from(5*time.Second), to(22*time.Second)

	r := readBackward(t.Context(), s.Get, web, o)

	recs := newestFirst(drain(r))
	assert.Equal(t, "22", recs[0].Message)
	assert.Equal(t, "5", recs[len(recs)-1].Message)
	assert.Len(t, recs, 18)
	assert.Equal(t, "2026-10-08T10:00:05Z", s.Requests()[0].Get("sinceTime"))
	for _, q := range s.Requests() {
		since, err := time.Parse(time.RFC3339, q.Get("sinceTime"))
		require.NoError(t, err)
		assert.False(t, since.Before(o.Since.At.Timestamp))
	}
}

// A backward read that reaches the log's first line says the backend holds nothing
// older, under until too; one that stops at since or runs short does not.
func TestABackwardReadThatReachesTheFirstLineIsAtTheBeginning(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(30)...)
	read := func(o Options) *Read {
		r := readBackward(t.Context(), s.Get, web, o)
		drain(r)
		return r
	}

	assert.True(t, read(backwardOpts()).AtBeginning, "to the first line")
	o := backwardOpts()
	o.Until = to(20 * time.Second)
	assert.True(t, read(o).AtBeginning, "under until")
	o = backwardOpts()
	o.Since = from(5 * time.Second)
	assert.False(t, read(o).AtBeginning, "stopped at since")
	o = backwardOpts()
	c := smallCaps
	c.Gets = 2
	o.Limits = limitsOf(c)
	r := read(o)
	assert.True(t, r.Short)
	assert.False(t, r.AtBeginning, "short")
}

// A backward read with since never says the log begins: its GETs start at since's
// second and never see the lines before it, whether it finds its first line past
// since, past until or none at all.
func TestABackwardReadWithSinceIsNotAtTheBeginning(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "a"), logstest.Stamped(8*time.Second, "b"))
	read := func(o Options) *Read {
		r := readBackward(t.Context(), s.Get, web, o)
		drain(r)
		require.NoError(t, r.Err)
		return r
	}

	o := backwardOpts()
	o.Since = from(5 * time.Second)
	assert.False(t, read(o).AtBeginning, "past since")
	o.Until = to(9 * time.Second)
	r := read(o)
	assert.True(t, r.Whole)
	assert.False(t, r.AtBeginning, "past since, under until")
	o.Until = to(7 * time.Second)
	assert.False(t, read(o).AtBeginning, "past since and until")
	o = backwardOpts()
	o.Since = from(9 * time.Second)
	assert.False(t, read(o).AtBeginning, "nothing from since")
}

// An empty log reads nothing, and so does one emptied under the read. Each is at the
// beginning: no line is older.
func TestABackwardReadOfAnEmptyLog(t *testing.T) {
	t.Parallel()
	t.Run("empty", func(t *testing.T) {
		r := readBackward(t.Context(), claimOn(t, newLogServer()).Get, web, backwardOpts())
		assert.Empty(t, drain(r))
		assert.NoError(t, r.Err)
		assert.True(t, r.AtBeginning)
	})
	t.Run("emptied", func(t *testing.T) {
		s := newLogServer()
		s.Add("prod/web/app", logstest.LineEvery(3)...)
		s.OnRequest = func(n int) {
			if n == 1 {
				s.Clear("prod/web/app")
			}
		}
		r := readBackward(t.Context(), s.Get, web, backwardOpts())
		assert.Empty(t, drain(r))
		assert.NoError(t, r.Err)
		assert.False(t, r.Short)
		assert.True(t, r.AtBeginning)
	})
}

// A log whose last lines are one message still being written gives its tailLines
// window no whole line, try after try. The read fails: the log is not empty, and the
// window cannot say what lies at its end.
func TestABackwardReadOfALogThatEndsInAnUnfinishedMessageFails(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "whole"))
	for range 10 {
		s.AddPart("prod/web/app", logstest.Stamped(2*time.Second, "part"))
	}

	r := readBackward(t.Context(), s.Get, web, backwardOpts())

	assert.Empty(t, drain(r))
	assert.ErrorIs(t, r.Err, errNoWholeLine)
	assert.False(t, r.AtBeginning)
	assert.False(t, r.Whole)
	assert.Len(t, s.Requests(), 2*tailTries)

	// The probe that tells the two apart can fail too.
	refused := errors.New("moved")
	o := backwardOpts()
	checks := 0
	o.Check = func(context.Context) error {
		// The probe, the window, then the probe again.
		if checks++; checks == 3 {
			return refused
		}
		return nil
	}
	r = readBackward(t.Context(), s.Get, web, o)
	assert.Empty(t, drain(r))
	assert.ErrorIs(t, r.Err, refused)
}

// A read whose window holds no whole line tries again only while the stream's limits
// last: once they are used up, it is cut short, never past them.
func TestABackwardReadTriesAgainOnlyWithinItsLimits(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "whole"))
	for range 10 {
		s.AddPart("prod/web/app", logstest.Stamped(2*time.Second, strings.Repeat("x", 1<<10)))
	}
	c := smallCaps
	c.Gets, c.Stream = 2, 10<<10
	o := backwardOpts()
	o.Limits = limitsOf(c)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Empty(t, drain(r))
	assert.NoError(t, r.Err)
	assert.True(t, r.Short)
	assert.Len(t, s.Requests(), 2)
}

// An error the read's check passes on is the read's, even errNoWholeLine: only a
// window with no whole line makes the read try again, so no line goes out twice.
func TestABackwardReadDoesNotTryAgainOnItsChecksError(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(3)...)
	o := backwardOpts()
	checks := 0
	o.Check = func(context.Context) error {
		// The probe, the window, then the window that reads the first moment whole.
		if checks++; checks == 3 {
			return errNoWholeLine
		}
		return nil
	}

	r := readBackward(t.Context(), s.Get, web, o)

	got := windowsOf(r)
	assert.ErrorIs(t, r.Err, errNoWholeLine)
	assert.Equal(t, 3, checks)
	assert.Equal(t, []string{"1", "2", "|"}, got)
}

// A tailLines window refused its next GET ends the read clean, though the moment it
// began in, since's, is not read whole.
func TestATailLinesWindowInSincesMomentStopsWhenRefusedMore(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(15)...)
	o := backwardOpts()
	o.Since = logline.Bound{At: lineAt(web.Key, 5*time.Second, 0), Inclusive: true}
	o.More = func(context.Context) bool { return false }

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"6", "7", "8", "9", "10", "11", "12", "13", "14", "|"}, windowsOf(r))
	assert.NoError(t, r.Err)
	assert.False(t, r.Whole)
}

// A tailLines window whose lines all lie before since holds no line in range, and no
// older line is in range either: the read ends whole with none.
func TestATailLinesWindowBeforeSinceEndsTheRead(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(6)...)
	o := backwardOpts()
	o.Since = after(5500 * time.Millisecond)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Empty(t, drain(r))
	assert.NoError(t, r.Err)
	assert.True(t, r.Whole)
	assert.Len(t, s.Requests(), 2)
}

// A log that rotates under the read, and grows again before the read tries once more,
// is read from its new lines.
func TestABackwardReadOfALogRotatedUnderItTriesAgain(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "old"))
	s.OnRequest = func(n int) {
		switch n {
		case 1:
			// Before the tailLines window.
			s.Clear("prod/web/app")
		case 2:
			// Before the next probe.
			s.Add("prod/web/app", logstest.Stamped(3*time.Second, "new"))
		}
	}

	r := readBackward(t.Context(), s.Get, web, backwardOpts())

	assert.Equal(t, []string{"new"}, messages(drain(r)))
	assert.NoError(t, r.Err)
	assert.True(t, r.AtBeginning)
}

// A backward read cancelled while it tries again ends clean.
func TestABackwardReadCancelledWhileItTriesAgainEndsClean(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "old"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.OnRequest = func(n int) {
		switch n {
		case 1:
			// Before the tailLines window.
			s.Clear("prod/web/app")
		case 2:
			// The next probe is answered with a line, after the cancel.
			s.Add("prod/web/app", logstest.Stamped(3*time.Second, "new"))
			cancel()
		}
	}

	r := readBackward(ctx, s.Get, web, backwardOpts())

	assert.Empty(t, drain(r))
	assert.NoError(t, r.Err)
	assert.False(t, r.AtBeginning)
	assert.False(t, r.Whole)
}

// A backward read whose context ends before its first GET reads nothing, and proves
// nothing of the log's beginning.
func TestABackwardReadCancelledBeforeItsFirstGETIsNotAtTheBeginning(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(3)...)
	ctx, cancel := context.WithCancel(t.Context())
	o := backwardOpts()
	o.Check = func(ctx context.Context) error {
		cancel()
		return ctx.Err()
	}

	r := readBackward(ctx, s.Get, web, o)

	assert.Empty(t, drain(r))
	assert.NoError(t, r.Err)
	assert.False(t, r.AtBeginning)
	assert.False(t, r.Whole)
	assert.Empty(t, s.Requests())
}

// A log emptied under the read after its first window holds nothing older: the
// windows of time find no line, and the read ends at the backend's oldest.
func TestABackwardReadOfALogEmptiedAfterAWindowEndsAtItsBeginning(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(15)...)
	s.OnRequest = func(n int) {
		if n == 2 {
			s.Clear("prod/web/app")
		}
	}

	r := readBackward(t.Context(), s.Get, web, backwardOpts())

	assert.Equal(t, []string{"14", "13", "12", "11", "10", "9", "8", "7", "6"}, messages(newestFirst(drain(r))))
	assert.NoError(t, r.Err)
	assert.False(t, r.Short)
	assert.True(t, r.AtBeginning)
}

// A window that begins below a sub-second since holds every line in range, so
// the read ends there rather than growing toward the second's first line.
func TestABackwardReadEndsAtTheWindowThatPassesSince(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 30 {
		s.Add("prod/web/app", logstest.Stamped(5*time.Second+time.Duration(i)*10*time.Millisecond, strconv.Itoa(i)))
	}
	o := backwardOpts()
	o.Since = from(5*time.Second + 150*time.Millisecond)

	r := readBackward(t.Context(), s.Get, web, o)

	recs := newestFirst(drain(r))
	require.NoError(t, r.Err)
	assert.Len(t, recs, 15)
	assert.Equal(t, "29", recs[0].Message)
	assert.Equal(t, "15", recs[14].Message)
	assert.False(t, r.Short)
	assert.Equal(t, []string{"10", ""}, logstest.Tails(s))
}

// The read that finds the first line takes no more than it asked for, though a
// server that ignores limitBytes sends the whole log.
func TestFindingTheFirstLineReadsItsLimit(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(100)...)
	var read int
	get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		first := q.Has("limitBytes")
		q.Del("limitBytes")
		body, err := s.Get(ctx, path, q)
		if err != nil || !first {
			return body, err
		}
		data, err := io.ReadAll(body)
		body.Close()
		if err != nil {
			return nil, err
		}
		return io.NopCloser(iotest.OneByteReader(&countingReader{strings.NewReader(string(data)), &read})), nil
	}

	r := readBackward(t.Context(), get, web, backwardOpts())

	drain(r)
	require.NoError(t, r.Err)
	assert.LessOrEqual(t, read, firstBytes)
}

// A backward read from inside a message the runtime split finds its first line past
// the message's rest, which has no timestamp, however long the rest is.
func TestABackwardReadFromInsideASplitMessageReadsPastItsRest(t *testing.T) {
	t.Parallel()
	for name, rest := range map[string]string{"short": "the end of a long message", "long": strings.Repeat("x", 20<<10)} {
		t.Run(name, func(t *testing.T) {
			s := newLogServer()
			s.Add("prod/web/app", logstest.Stamped(900*time.Millisecond, "the start of a long message"), logstest.Stamped(2*time.Second, "x"), logstest.Stamped(3*time.Second, "y"))
			o := backwardOpts()
			o.Since = from(time.Second)

			r := readBackward(t.Context(), openingInRest(s, rest), web, o)

			assert.Equal(t, []string{"y", "x"}, messages(newestFirst(drain(r))))
			assert.NoError(t, r.Err)
			assert.False(t, r.Short)
		})
	}
}

// A backward read from inside a split message whose rest runs past maxRest fails, and
// one whose rest runs to the end of the log reads nothing.
func TestABackwardReadFromInsideASplitMessageStopsAtItsRest(t *testing.T) {
	t.Parallel()
	o := backwardOpts()
	o.Since = from(time.Second)

	t.Run("past maxRest", func(t *testing.T) {
		s := newLogServer()
		s.Add("prod/web/app", logstest.Stamped(2*time.Second, "x"))
		r := readBackward(t.Context(), openingInRest(s, strings.Repeat("x", maxRest+1)), web, o)
		assert.Empty(t, drain(r))
		assert.ErrorIs(t, r.Err, errLongRest)
	})
	t.Run("to the end of the log", func(t *testing.T) {
		r := readBackward(t.Context(), restOnly, web, o)
		assert.Empty(t, drain(r))
		assert.NoError(t, r.Err)
		assert.False(t, r.AtBeginning, "since hides the lines before it")
	})
}

// A body that fails at its opening, inside a split message's rest or just past it,
// ends the read with the failure.
func TestABackwardReadThatFailsAtASplitMessagesRestEndsWithTheFailure(t *testing.T) {
	t.Parallel()
	for name, opening := range map[string]string{
		"opening": "the end",
		"inside":  strings.Repeat("x", 2*maxStatusBody),
		"past":    strings.Repeat("x", maxStatusBody) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			broken := func(context.Context, string, url.Values) (io.ReadCloser, error) {
				return io.NopCloser(io.MultiReader(strings.NewReader(opening), iotest.ErrReader(logstest.ErrBroken))), nil
			}

			r := readBackward(t.Context(), restThen(broken), web, backwardOpts())

			assert.Empty(t, drain(r))
			assert.ErrorIs(t, r.Err, logstest.ErrBroken)
		})
	}
}

// A read past a split message's rest checks how its own body opens, which the log
// rotating or failing between the two GETs can change: a line it opens with is the
// first, and a failure ends the read.
func TestAReadPastASplitMessagesRestChecksItsOwnOpening(t *testing.T) {
	t.Parallel()
	const gone = "unable to retrieve container logs for containerd://a"
	previous := web
	previous.Previous = true
	for name, c := range map[string]struct {
		l       Log
		lines   []string
		refusal *logstest.Denial
		want    []string
		err     string
	}{
		"rotated": {l: web, lines: []string{logstest.Stamped(2*time.Second, "x")}, want: []string{"x"}},
		"failed":  {l: previous, refusal: &logstest.Denial{Late: true, Message: gone}, want: []string{}, err: gone},
	} {
		t.Run(name, func(t *testing.T) {
			s := newLogServer()
			s.Add("prod/web/app/previous", c.lines...)
			s.Add("prod/web/app", c.lines...)
			s.SetRefusal("prod/web/app/previous", c.refusal)

			r := readBackward(t.Context(), restThen(s.Get), c.l, backwardOpts())

			assert.Equal(t, c.want, messages(drain(r)))
			if c.err == "" {
				assert.NoError(t, r.Err)
			} else {
				assert.EqualError(t, r.Err, c.err)
			}
		})
	}
}

// restOnly is a log that is the rest of a message the runtime split, and nothing
// after it.
func restOnly(context.Context, string, url.Values) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("the end of a long message")), nil
}

// restThen is a log whose first GET is restOnly's and whose later ones are get's.
func restThen(get Getter) Getter {
	var calls atomic.Int32
	return func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		if calls.Add(1) == 1 {
			return restOnly(ctx, path, q)
		}
		return get(ctx, path, q)
	}
}

// openingInRest is s's log, where a read from the second at 10:00:01 opens with rest
// and a newline: the end of a message the runtime split, which has no timestamp.
func openingInRest(s *logstest.Server, rest string) Getter {
	return func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		q = maps.Clone(q)
		limit := q.Get("limitBytes")
		q.Del("limitBytes")
		body, err := s.Get(ctx, path, q)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(body)
		body.Close()
		if err != nil {
			return nil, err
		}
		text := string(data)
		if q.Get("sinceTime") == at(time.Second).Format(time.RFC3339) {
			text = rest + "\n" + text
		}
		if limit != "" {
			n, _ := strconv.Atoi(limit)
			text = text[:min(n, len(text))]
		}
		return io.NopCloser(strings.NewReader(text)), nil
	}
}

// countingReader adds every byte it reads to n.
type countingReader struct {
	io.Reader
	n *int
}

func (c *countingReader) Read(p []byte) (int, error) {
	k, err := c.Reader.Read(p)
	*c.n += k
	return k, err
}

// A log that grows by a whole batch under the read is read in a larger window,
// and the lines that arrived are left for the next page.
func TestABackwardReadOutgrowsAGrowingLog(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(25)...)
	s.OnRequest = func(n int) {
		if n == 2 {
			s.Add("prod/web/app", logstest.LineEvery(35)[25:]...)
		}
	}

	r := readBackward(t.Context(), s.Get, web, backwardOpts())

	recs := newestFirst(drain(r))
	require.NoError(t, r.Err)
	assert.Len(t, recs, 25)
	assert.Equal(t, "24", recs[0].Message)
	assert.Equal(t, "0", recs[24].Message)
	// Only the first window asks for tailLines; the windows of time end where it began.
	assert.Equal(t, "10", strings.Join(logstest.Tails(s), ""))
}

// A backward read is cut at the end of a window once it has spent its bytes or
// sent its GETs, or its next window would be sized under the least, at the oldest
// line of that window. Each log is 200 lines a second apart, read back from the
// last.
func TestABackwardReadIsCutAtItsLimits(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		Lines   []string
		Limits  *Limits
		Batch   int64
		Grep    string
		Near    Rate
		windows int
		Stop    logline.Cursor
	}{
		// Lines of 2 KiB under limits scaled down 64 times: four windows of about
		// 64 KiB reach 256 KiB.
		"bytes": {
			Lines: logstest.WideLines(200, 2<<10), Limits: limitsOf(midCaps), Batch: 10, Grep: "never", Near: Rate{Bytes: 2071},
			windows: 4, Stop: lineAt(web.Key, 77*time.Second, 0),
		},
		// Windows of two seconds, each holding the one line the read needs.
		"GETs": {
			Lines: halfPast(200), Limits: limitsOf(DefaultQuota), Batch: 1, Near: Rate{Kept: 1, Bytes: 205},
			windows: 15, Stop: lineAt(web.Key, 169*time.Second+500*time.Millisecond, 0),
		},
		// One of a hundred streams, whose first window leaves the pool under four
		// times the least window.
		"the least window": {
			Lines: logstest.WideLines(200, 180), Limits: QueryLimits(smallCaps, 100)[0], Batch: 10, Grep: "never", Near: Rate{Bytes: 202},
			windows: 1, Stop: lineAt(web.Key, 198*time.Second, 0),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", tc.Lines...)
			o := backwardOpts()
			o.Batch, o.Limits, o.Until, o.Near = tc.Batch, tc.Limits, to(199*time.Second), &tc.Near
			if tc.Grep != "" {
				o.Keep = matching(tc.Grep)
			}

			r := readBackward(t.Context(), s.Get, web, o)

			got := shape(r)
			assert.NoError(t, r.Err)
			assert.Len(t, got, tc.windows, "windows: %v", got)
			assert.True(t, r.Short)
			assert.Equal(t, tc.Stop, r.Stop)
		})
	}
}

// A tailLines window whose lines are all of one moment leaves them out and sends none.
// A read at its limits there takes that moment with the one-second window before it is
// cut, so the cut has an edge: the moment's first line, or the top of a loud second.
// The read is one of a hundred streams, whose first window leaves the pool under four
// times the least window (G24).
func TestABackwardReadAtItsLimitsTakesTheMomentItsTailLinesWindowLeftOut(t *testing.T) {
	t.Parallel()
	moment := func(d time.Duration, msg string) []string {
		return slices.Repeat([]string{logstest.Stamped(d, msg)}, 12)
	}
	// Twelve lines of msg hold less than the 1 KiB a second may, and ten of them more
	// than the stream's allowance.
	msg := strings.Repeat("x", 40)
	half := 5*time.Second + 500*time.Millisecond
	for name, tc := range map[string]struct {
		lines   []string
		windows []string
		stop    logline.Cursor
		err     error
	}{
		"read whole": {
			lines: moment(half, msg), windows: []string{"0|", "12|"}, stop: lineAt(web.Key, half, 0),
		},
		"in a loud second": {
			lines: moment(half, logstest.LoudLine), windows: []string{"0|"},
			stop: logline.MomentAt(at(5 * time.Second)), err: LoudAt(at(5 * time.Second)),
		},
		"at a second's top above a loud second": {
			lines:   append(moment(half, logstest.LoudLine), moment(6*time.Second, msg)...),
			windows: []string{"0|", "8/", "12|"},
			stop:    logline.MomentAt(at(5 * time.Second)), err: LoudAt(at(5 * time.Second)),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", logstest.Stamped(time.Second, "older"))
			s.Add("prod/web/app", tc.lines...)
			o := backwardOpts()
			o.Limits = QueryLimits(smallCaps, 100)[0]

			r := readBackward(t.Context(), s.Get, web, o)

			assert.Equal(t, tc.windows, shape(r))
			assert.Equal(t, tc.err, r.Err)
			assert.True(t, r.Short)
			assert.Equal(t, tc.stop, r.Stop)
			assert.Equal(t, "10", logstest.Tails(s)[0])
		})
	}
}

// halfPast is n lines a second apart from half past 10:00:00, saying their index.
func halfPast(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = logstest.Stamped(time.Duration(i)*time.Second+500*time.Millisecond, strconv.Itoa(i))
	}
	return out
}

// A read cut after an empty window is cut at that window's start: it read every
// line from there to the point and found none.
func TestAnEmptyWindowsEdgeIsItsStart(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(10)...)
	c := smallCaps
	c.Gets = 3
	o := backwardOpts()
	o.Until, o.Limits = to(1000*time.Second), limitsOf(c)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"0|", "0|"}, shape(r))
	assert.NoError(t, r.Err)
	assert.True(t, r.Short)
	assert.Equal(t, logline.MomentAt(at(910*time.Second)), r.Stop)
}

// A backward read under until reads windows of time ending there, each from its
// start, so it reaches until however much log follows it.
func TestABackwardReadUnderUntilReachesIt(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(1000)...)
	o := backwardOpts()
	o.Until = to(100 * time.Second)

	r := readBackward(t.Context(), s.Get, web, o)

	recs := newestFirst(drain(r))
	require.NoError(t, r.Err)
	assert.Len(t, recs, 101)
	assert.Equal(t, "100", recs[0].Message)
	assert.Equal(t, "0", recs[100].Message)
	assert.False(t, r.Short)
	assert.Equal(t, "2026-10-08T10:01:30Z", sinces(s)[0])
}

// A backward read under until keeps since to the nanosecond, though the log
// endpoint finds its first line from since's second.
func TestABackwardReadUnderUntilKeepsSince(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "before"), logstest.Stamped(time.Second+300*time.Millisecond, "after"))
	o := backwardOpts()
	o.Since, o.Until = from(time.Second+200*time.Millisecond), to(time.Minute)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"after"}, messages(newestFirst(drain(r))))
	assert.NoError(t, r.Err)
}

// Lines sharing a window's starting moment are held back for the next window,
// which reads the whole moment, so none is lost at the seam.
func TestABackwardWindowKeepsAMomentWhole(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	lines := logstest.LineEvery(20)
	lines[9] = logstest.Stamped(10*time.Second, "9'")
	s.Add("prod/web/app", lines...)

	r := readBackward(t.Context(), s.Get, web, backwardOpts())

	recs := newestFirst(drain(r))
	require.NoError(t, r.Err)
	assert.Len(t, recs, 20)
	assert.Equal(t, []string{"11", "10", "9'", "8"}, messages(recs[8:12]))
}

// A first moment longer than a window is read whole: a window starting in it
// cannot tell whether it began at its top.
func TestABackwardReadKeepsTheFirstMomentWhole(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 25 {
		s.Add("prod/web/app", logstest.Stamped(0, strconv.Itoa(i)))
	}
	s.Add("prod/web/app", logstest.Stamped(time.Second, "last"))

	r := readBackward(t.Context(), s.Get, web, backwardOpts())

	recs := newestFirst(drain(r))
	require.NoError(t, r.Err)
	assert.Len(t, recs, 26)
	assert.Equal(t, "last", recs[0].Message)
	assert.False(t, r.Short)
}

// A backward read after a line of a moment longer than its window reads that
// moment whole, since the window numbers its lines from its own top: with 100
// lines at one moment, after the 91st, it sends the nine after it.
func TestABackwardReadAfterALineReadsItsMomentWhole(t *testing.T) {
	t.Parallel()
	for name, tail := range map[string][]string{
		"alone":             nil,
		"before later ones": {logstest.Stamped(time.Second, "later")},
	} {
		t.Run(name, func(t *testing.T) {
			s := newLogServer()
			for i := range 100 {
				s.Add("prod/web/app", logstest.Stamped(0, strconv.Itoa(i)))
			}
			s.Add("prod/web/app", tail...)
			o := backwardOpts()
			o.Since = logline.Bound{At: lineAt(web.Key, 0, 90), Inclusive: false}

			r := readBackward(t.Context(), s.Get, web, o)

			recs := newestFirst(drain(r))
			require.NoError(t, r.Err)
			want := []string{"99", "98", "97", "96", "95", "94", "93", "92", "91"}
			if tail != nil {
				want = append([]string{"later"}, want...)
			}
			assert.Equal(t, want, messages(recs))
			assert.Equal(t, 91, recs[len(recs)-1].Ordinal)
			assert.False(t, r.Short)
		})
	}
}

// A backward read with a sub-second since reads the first moment from since,
// though the log endpoint finds that moment from since's second.
func TestABackwardReadKeepsSinceInTheFirstMoment(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(100*time.Millisecond, "before"), logstest.Stamped(500*time.Millisecond, "after"))
	o := backwardOpts()
	o.Since = from(400 * time.Millisecond)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"after"}, messages(newestFirst(drain(r))))
	assert.NoError(t, r.Err)
}

// A backward read the API server refuses ends with its status, on its first read
// or on a later window.
func TestARefusedBackwardReadEndsWithItsStatus(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]int{"finding the first line": 0, "a window": 1} {
		t.Run(name, func(t *testing.T) {
			s := newLogServer()
			s.Add("prod/web/app", logstest.LineEvery(3)...)
			s.OnRequest = func(n int) {
				if n == on {
					s.Refuse["prod/web/app"] = logstest.Denial{Code: 404, Message: "not found"}
				}
			}

			r := readBackward(t.Context(), s.Get, web, backwardOpts())

			assert.Empty(t, drain(r))
			assert.EqualError(t, r.Err, "not found")
		})
	}
}

// sinces is the sinceTime of each request after the first, which finds the first line.
func sinces(s *logstest.Server) []string {
	var out []string
	for _, q := range s.Requests()[1:] {
		out = append(out, q.Get("sinceTime"))
	}
	return out
}

// A backward read under until sizes its first window from the rate next to its point,
// ten seconds with none, and starts it at the top of a second.
func TestABackwardReadUnderUntilSizesItsFirstWindow(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		Near  *Rate
		Since string
	}{
		"from the rate near it": {&Rate{Kept: 1, Bytes: 30}, "2026-10-08T10:00:35Z"},
		"ten seconds":           {nil, "2026-10-08T10:00:40Z"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newLogServer()
			s.Add("prod/web/app", logstest.LineEvery(100)...)
			o := backwardOpts()
			o.Until, o.Near = logline.Bound{At: logline.MomentAt(at(50*time.Second + 300*time.Millisecond)), Inclusive: false}, tc.Near
			o.More = func(context.Context) bool { return false }

			r := readBackward(t.Context(), s.Get, web, o)

			drain(r)
			require.NoError(t, r.Err)
			assert.Equal(t, []string{tc.Since}, sinces(s))
		})
	}
}

// A window that leaves the read short is followed by an older one sized from its own
// rate, and an empty one by one eight times longer, so a day of silence costs a few
// GETs.
func TestABackwardReadWidensPastAQuietStretch(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	day := 24 * time.Hour
	for i := range 21 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*time.Second, "old"))
	}
	for i := range 21 {
		s.Add("prod/web/app", logstest.Stamped(day+time.Duration(i)*time.Second, "new"))
	}
	o := backwardOpts()
	o.Batch, o.Until, o.Near = 30, to(day+20*time.Second), &Rate{Kept: 1, Bytes: 30}

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Len(t, drain(r), 42)
	require.NoError(t, r.Err)
	assert.False(t, r.Short)
	assert.True(t, r.AtBeginning)
	assert.Equal(t, []string{
		"2026-10-09T09:59:35Z", "2026-10-09T09:59:06Z", "2026-10-09T09:55:14Z",
		"2026-10-09T09:24:18Z", "2026-10-09T05:16:50Z", "2026-10-08T10:00:00Z",
	}, sinces(s))
}

// shape is how many lines each window r hands over held, with "|" after a window it
// ended and "/" after one it stopped part way.
func shape(r *Read) []string {
	var out []string
	n := 0
	for it := range r.Lines.Chan() {
		switch {
		case it.WindowEnd:
			out, n = append(out, strconv.Itoa(n)+"|"), 0
		case it.WindowCut:
			out, n = append(out, strconv.Itoa(n)+"/"), 0
		default:
			n++
		}
	}
	return out
}

// filling makes o's read stop once the windows read whole hold need lines, as a
// fill does, answering more at each window's end, and is the shape of what the read
// sent. A read that ends without asking leaves one answer unread.
func filling(o *Options, need int) func(r *Read) []string {
	answers := make(chan bool, 1)
	o.More = func(ctx context.Context) bool {
		select {
		case ok := <-answers:
			return ok
		case <-ctx.Done():
			return false
		}
	}
	return func(r *Read) []string {
		var out []string
		n, held := 0, 0
		for it := range r.Lines.Chan() {
			switch {
			case it.WindowEnd:
				out, held, n = append(out, strconv.Itoa(n)+"|"), held+n, 0
				answers <- held < need
			case it.WindowCut:
				out, n = append(out, strconv.Itoa(n)+"/"), 0
			default:
				n++
			}
		}
		return out
	}
}

// burst is a log of a line every 100ms for 65s, then 5,000 lines a second for 10s,
// and the point just after it.
func burst(s *logstest.Server) logline.Bound {
	for i := range 650 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*100*time.Millisecond, "quiet"))
	}
	for i := range 50000 {
		s.Add("prod/web/app", logstest.Stamped(65*time.Second+time.Duration(i)*200*time.Microsecond, "loud"))
	}
	return logline.Bound{At: logline.MomentAt(at(75 * time.Second)), Inclusive: false}
}

// A window guessed far too long for a burst just before the point is stopped once it
// expects four times what the read needs, and replaced from the second after its
// stop. That window is stopped too, in its first second, and each one after it is
// halved down to the one-second window at the point, which is read whole.
func TestABusyWindowIsReplacedFromItsStop(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	o := backwardOpts()
	o.Batch, o.Until, o.Near = 501, burst(s), &Rate{Kept: 10, Bytes: 400}
	o.More = func(context.Context) bool { return false }

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"766/", "501/", "501/", "501/", "501/", "5000|"}, shape(r))
	require.NoError(t, r.Err)
	assert.Equal(t, []string{
		"2026-10-08T10:00:00Z", "2026-10-08T10:01:06Z", "2026-10-08T10:01:10Z",
		"2026-10-08T10:01:12Z", "2026-10-08T10:01:13Z", "2026-10-08T10:01:14Z",
	}, sinces(s))
}

// A stopped window is replaced the same way under limits: the replacement is sized
// from what the pool holds before its own reservation, so a pool the stopped
// window's reservation drained does not make every replacement the one-second
// window.
func TestABusyWindowIsReplacedFromItsStopUnderLimits(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	o := backwardOpts()
	o.Batch, o.Until, o.Near, o.Limits = 501, burst(s), &Rate{Kept: 10, Bytes: 400}, QueryLimits(DefaultQuota, 4)[0]
	o.More = func(context.Context) bool { return false }

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"766/", "501/", "501/", "501/", "501/", "5000|"}, shape(r))
	require.NoError(t, r.Err)
	assert.Equal(t, []string{
		"2026-10-08T10:00:00Z", "2026-10-08T10:01:06Z", "2026-10-08T10:01:10Z",
		"2026-10-08T10:01:12Z", "2026-10-08T10:01:13Z", "2026-10-08T10:01:14Z",
	}, sinces(s))
}

// A stopped window is not the read's edge: a read that fails after the window that
// replaced it stops at that window's oldest line, not the island's.
func TestAStoppedWindowIsNotTheEdge(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	o := backwardOpts()
	o.Batch, o.Until, o.Near = 501, burst(s), &Rate{Kept: 10, Bytes: 400}
	s.OnRequest = func(n int) {
		if n == 7 {
			s.SetRefusal("prod/web/app", &logstest.Denial{Code: 503, Message: "unavailable"})
		}
	}

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"766/", "501/", "501/", "501/", "501/", "5000|"}, shape(r))
	assert.True(t, r.Short)
	assert.Equal(t, lineAt(web.Key, 74*time.Second, 0), r.Stop)
}

// A window sized to a reach of one second is the one-second window: the second its
// end lies in, or the one before when its end is a second's top.
func TestAOneSecondWindowIsOneSecondOfTheClock(t *testing.T) {
	t.Parallel()
	assert.Equal(t, at(50*time.Second), startOf(at(50*time.Second+300*time.Millisecond), time.Second, at(0)))
	assert.Equal(t, at(49*time.Second), startOf(at(50*time.Second), time.Second, at(0)))
	assert.Equal(t, at(50*time.Second+100*time.Millisecond), startOf(at(50*time.Second+300*time.Millisecond), time.Second, at(50*time.Second+100*time.Millisecond)))
}

// A dense second far from the point stops the window that reaches it there; the
// window from the second after it completes, and the one-second window reads it
// whole. No other window reads a second a window was stopped in.
func TestADenseSecondFarFromThePoint(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 60 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*time.Second, "quiet"))
	}
	for i := range 5000 {
		s.Add("prod/web/app", logstest.Stamped(60*time.Second+time.Duration(i)*200*time.Microsecond, "dense"))
	}
	for i := range 30 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(61+i)*time.Second, "quiet"))
	}
	o := backwardOpts()
	o.Batch, o.Until, o.Near = 501, after(91*time.Second), &Rate{Kept: 1, Bytes: 30}
	o.Limits = limitsOf(DefaultQuota)
	shape := filling(&o, 501)

	r := readBackward(t.Context(), s.Get, web, o)

	got := shape(r)
	require.NoError(t, r.Err)
	assert.False(t, r.Short)
	assert.Equal(t, []string{"501/", "30|", "5000|"}, got)
	assert.Equal(t, []string{"2026-10-08T10:00:00Z", "2026-10-08T10:01:01Z", "2026-10-08T10:01:00Z"}, sinces(s))
}

// A dense second alone far from the point costs three GETs once a window reaches it:
// the window stopped in it, the window from the second after, which is empty, and
// the one-second window, which reads it whole. Here 500 lines at one moment and the
// point half an hour on, past three empty windows.
func TestADenseSecondAloneFarFromThePoint(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for range 500 {
		s.Add("prod/web/app", logstest.Stamped(10*time.Second, "dense"))
	}
	o := backwardOpts()
	o.Batch, o.Until, o.Limits = 101, to(30*time.Minute), limitsOf(DefaultQuota)
	shape := filling(&o, 101)

	r := readBackward(t.Context(), s.Get, web, o)

	got := shape(r)
	require.NoError(t, r.Err)
	assert.False(t, r.Short)
	assert.True(t, r.AtBeginning)
	assert.Equal(t, []string{"0|", "0|", "0|", "101/", "0|", "500|"}, got)
	assert.Equal(t, []string{
		"2026-10-08T10:29:50Z", "2026-10-08T10:28:30Z", "2026-10-08T10:17:50Z",
		"2026-10-08T10:00:10Z", "2026-10-08T10:00:11Z", "2026-10-08T10:00:10Z",
	}, sinces(s))
}

// Dense seconds with a quiet one between each are found by halving too: the window
// from the second after the first is stopped at the next, and each window stopped
// while the read searches is halved toward the point. Here 500 lines at each even
// second from 10:00:00 to 10:01:02, and the point at 10:01:14.
func TestDenseSecondsApartAreFoundByHalving(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for sec := 0; sec <= 62; sec += 2 {
		for range 500 {
			s.Add("prod/web/app", logstest.Stamped(time.Duration(sec)*time.Second, "dense"))
		}
	}
	o := backwardOpts()
	o.Batch, o.Until, o.Limits = 101, to(74*time.Second), limitsOf(DefaultQuota)
	shape := filling(&o, 101)

	r := readBackward(t.Context(), s.Get, web, o)

	got := shape(r)
	require.NoError(t, r.Err)
	assert.False(t, r.Short)
	assert.Equal(t, []string{"0|", "101/", "101/", "101/", "101/", "101/", "135/", "0|", "500|"}, got)
	assert.Equal(t, []string{
		"2026-10-08T10:01:04Z", "2026-10-08T10:00:00Z", "2026-10-08T10:00:01Z",
		"2026-10-08T10:00:33Z", "2026-10-08T10:00:49Z", "2026-10-08T10:00:57Z",
		"2026-10-08T10:01:01Z", "2026-10-08T10:01:03Z", "2026-10-08T10:01:02Z",
	}, sinces(s))
}

// A dense stretch far from the point is found by halving: the window from the second
// after a dense one is stopped in its first second and halved toward the point, and
// the newest such second bounds the windows widened after a quiet one, so the read
// reaches the stretch's newest second as the one-second window. Here five seconds of 2,000 lines, a line every ten
// seconds from a minute later, and the point ten minutes on.
func TestADenseStretchFarFromThePoint(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for sec := range 5 {
		for i := range 2000 {
			s.Add("prod/web/app", logstest.Stamped(time.Duration(sec)*time.Second+time.Duration(i)*500*time.Microsecond, "dense"))
		}
	}
	for i := 6; i < 60; i++ {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*10*time.Second, "quiet"))
	}
	o := backwardOpts()
	o.Batch, o.Until, o.Near = 501, after(10*time.Minute), &Rate{Kept: 0.1, Bytes: 3}
	shape := filling(&o, 501)

	r := readBackward(t.Context(), s.Get, web, o)

	got := shape(r)
	require.NoError(t, r.Err)
	assert.Equal(t, "2000|", got[len(got)-1], "the stretch's newest second whole: %v", got)
	assert.Equal(t, "2026-10-08T10:00:04Z", sinces(s)[len(got)-1])
	assert.LessOrEqual(t, len(got), 2*10, "about two GETs a halving of the ten minutes: %v", got)
}

// A chain of stops ends: once the stream has sent its GETs, a stopped window is
// replaced by the one-second window, which completes, and the read is cut at its
// oldest line. A rate near nothing sizes every window to the whole log, and each is
// stopped at its first line.
func TestAChainOfStopsEnds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.LineEvery(60)...)
	c := DefaultQuota
	c.Gets = 6
	o := backwardOpts()
	o.Batch, o.Until, o.Near, o.Limits = 1, to(59*time.Second), &Rate{Kept: 1e-6, Bytes: 1e-6}, limitsOf(c)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"1/", "1/", "1/", "1/", "1/", "2|"}, shape(r))
	require.NoError(t, r.Err)
	assert.True(t, r.Short)
	assert.Equal(t, lineAt(web.Key, 58*time.Second, 0), r.Stop)
	assert.Len(t, s.Requests(), 7)
}

// A window counts each line as the body carried it, before the message is cleaned
// and cut: a log of 200 KiB lines, which the file keeps as 16 KiB, stops a window
// sized for 4 MiB.
func TestAWindowCountsTheBytesItsBodyCarried(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	long := strings.Repeat("x", 200<<10)
	for i := range 100 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*time.Second, long))
	}
	o := backwardOpts()
	o.Batch, o.Until, o.Keep = 100, to(99*time.Second), matching("never")
	o.Limits, o.Near = limitsOf(DefaultQuota), &Rate{Bytes: 1000}
	o.More = func(context.Context) bool { return false }

	r := readBackward(t.Context(), s.Get, web, o)

	got := shape(r)
	require.NoError(t, r.Err)
	assert.True(t, strings.HasSuffix(got[0], "/"), "stopped: %v", got)
	assert.True(t, strings.HasSuffix(got[len(got)-1], "|"), "completed: %v", got)
}

// A window with no line widens eight times, up to as far as a duration goes.
func TestAnEmptyWindowWidensEightTimes(t *testing.T) {
	t.Parallel()
	r := &reader{}
	assert.Equal(t, 80*time.Second, r.widen(Sample{}, 10*time.Second, 0, byteTarget))
	assert.Equal(t, maxReach, r.widen(Sample{}, maxReach/4, 0, byteTarget))
}

// A read cancelled as it stops a window ends clean, with no end sent for the window.
func TestAReadCancelledAtAStoppedWindowEndsClean(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	o := backwardOpts()
	o.Batch, o.Until, o.Near = 501, burst(s), &Rate{Kept: 10, Bytes: 400}
	ctx, cancel := context.WithCancel(t.Context())
	r := readBackward(ctx, s.Get, web, o)

	for range 766 {
		assert.False(t, testutil.Recv(t, r.Lines.Chan(), "a line of the stopped window").WindowCut)
	}
	cancel()

	testutil.WaitClosed(t, r.Lines.Chan(), "the read to end")
	assert.NoError(t, r.Err)
	assert.False(t, r.Short)
}

// loudLog is a line at 10:00:01, a loud second at 10:00:02, and a line at 10:00:03.
func loudLog(s *logstest.Server) {
	s.Add("prod/web/app", logstest.Stamped(time.Second, "before"))
	for i := range 12 {
		s.Add("prod/web/app", logstest.Stamped(2*time.Second+time.Duration(i)*time.Millisecond, logstest.LoudLine))
	}
	s.Add("prod/web/app", logstest.Stamped(3*time.Second, "after"))
}

// A forward read stops at a second holding more of the log than the limit: it takes
// the lines of that second the limit leaves, and its stop is the second's last
// nanosecond.
func TestAForwardReadStopsAtALoudSecond(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	loudLog(s)

	r := readForward(t.Context(), s.Get, web, Options{Limits: limitsOf(smallCaps)})

	recs := drain(r)
	var loud LoudSecond
	require.ErrorAs(t, r.Err, &loud)
	assert.Equal(t, at(2*time.Second), loud.At)
	assert.Equal(t, FailLimit, FailureKind(r.Err))
	assert.True(t, r.Short)
	assert.Equal(t, logline.MomentAt(at(3*time.Second-1)), r.Stop)
	assert.Equal(t, "before", recs[0].Message)
	assert.Len(t, recs, 1+8, "a KiB holds eight of the loud lines")
}

// A long line is counted as it is read, so a line past the limit stops the read
// before it ends.
func TestALongLineIsALoudSecond(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(time.Second, "before"), logstest.Stamped(2*time.Second, strings.Repeat("x", 64<<10)), logstest.Stamped(3*time.Second, "after"))
	l := limitsOf(smallCaps)

	r := readForward(t.Context(), s.Get, web, Options{Limits: l})

	assert.Equal(t, []string{"before"}, messages(drain(r)))
	assert.Equal(t, FailLimit, FailureKind(r.Err))
	assert.Less(t, l.Spent, int64(64<<10))
}

// A second is counted on the clock, so two seconds each just under the limit are
// not loud.
func TestTwoHalfLoudSecondsAreNotLoud(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 16 {
		s.Add("prod/web/app", logstest.Stamped(time.Second+time.Duration(i/8)*time.Second+time.Duration(i%8)*time.Millisecond, logstest.LoudLine))
	}

	r := readForward(t.Context(), s.Get, web, Options{Limits: limitsOf(smallCaps)})

	assert.Len(t, drain(r), 16)
	assert.NoError(t, r.Err)
}

// The stop's words name the second and say what is left out.
func TestALoudSecondSaysWhatIsLeftOut(t *testing.T) {
	t.Parallel()
	err := LoudAt(at(2*time.Second + 300*time.Millisecond))

	assert.Equal(t, at(2*time.Second), err.At)
	assert.EqualError(t, err, "more than 1 MiB of log in the second at 2026-10-08T10:00:02Z, more than Kubetail reads through the Kubernetes API; lines of that second are left out")
}

// A loud second far from the point stops the window that holds it, which is replaced
// as any stopped window is, until the one-second window reaches it and the stream
// stops there: the read stops at the second's top, within three window GETs.
func TestALoudSecondFarFromThePoint(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 50 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(i)*time.Second, "quiet"))
	}
	for i := range 12 {
		s.Add("prod/web/app", logstest.Stamped(50*time.Second+time.Duration(i)*time.Millisecond, logstest.LoudLine))
	}
	for i := range 30 {
		s.Add("prod/web/app", logstest.Stamped(time.Duration(51+i)*time.Second, "quiet"))
	}
	o := backwardOpts()
	o.Batch, o.Until, o.Near = 501, after(81*time.Second), &Rate{Kept: 1, Bytes: 30}
	o.Limits = limitsOf(smallCaps)
	shape := filling(&o, 501)

	r := readBackward(t.Context(), s.Get, web, o)

	// The window from the start is stopped at the loud second, and the one from the
	// second after completes. The one-second window that stops the stream sends no
	// end: its lines are an island.
	got := shape(r)
	assert.Len(t, got, 2, "windows: %v", got)
	assert.Equal(t, []string{"2026-10-08T10:00:00Z", "2026-10-08T10:00:51Z", "2026-10-08T10:00:50Z"}, sinces(s))
	var loud LoudSecond
	require.ErrorAs(t, r.Err, &loud)
	assert.Equal(t, at(50*time.Second), loud.At)
	assert.True(t, r.Short)
	assert.Equal(t, logline.MomentAt(at(50*time.Second)), r.Stop)
}

// A backward window of time whose one line is its upper bound's, which its caller
// has, ends at the window's start: a read cut after it stops there, not at that line.
func TestAWindowThatHoldsOnlyItsBoundsLineEndsAtItsStart(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(0, "first"), logstest.Stamped(30*time.Second, "until"))
	o := backwardOpts()
	o.Until = logline.Bound{At: lineAt(web.Key, 30*time.Second, 0), Inclusive: true}
	c := smallCaps
	c.Gets = 2
	o.Limits = limitsOf(c)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"until"}, messages(drain(r)))
	assert.NoError(t, r.Err)
	assert.True(t, r.Short)
	assert.Equal(t, logline.MomentAt(at(20*time.Second)), r.Stop)
}

// A backward read that joins the second of two lines at 10:00:31, a second's top, over
// a loud 10:00:30: the one-second window starts at 10:00:30 and is stopped there, so
// the read takes the lines at the top as a window of their own, the first line with
// them, before it stops at the loud second.
func TestABackwardReadTakesTheLinesAtASecondsTopAboveALoudSecond(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 12 {
		s.Add("prod/web/app", logstest.Stamped(30*time.Second+time.Duration(i)*time.Millisecond, logstest.LoudLine))
	}
	s.Add("prod/web/app", logstest.Stamped(31*time.Second, "first"), logstest.Stamped(31*time.Second, "joined"))
	o := backwardOpts()
	o.Until = logline.Bound{At: lineAt(web.Key, 31*time.Second, 1), Inclusive: true}
	o.Limits = limitsOf(smallCaps)

	r := readBackward(t.Context(), s.Get, web, o)

	got := messages(drain(r))
	require.GreaterOrEqual(t, len(got), 2)
	assert.Equal(t, []string{"first", "joined"}, got[len(got)-2:])
	var loud LoudSecond
	require.ErrorAs(t, r.Err, &loud)
	assert.Equal(t, at(30*time.Second), loud.At)
	assert.Equal(t, logline.MomentAt(at(30*time.Second)), r.Stop)
}

// A read of the lines at a second's top above a loud second that fails ends the read
// with its failure, and sends none of them.
func TestABackwardReadThatFailsAtTheLinesAboveALoudSecondEndsWithTheFailure(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for i := range 12 {
		s.Add("prod/web/app", logstest.Stamped(30*time.Second+time.Duration(i)*time.Millisecond, logstest.LoudLine))
	}
	s.Add("prod/web/app", logstest.Stamped(31*time.Second, "first"), logstest.Stamped(31*time.Second, "joined"))
	top := at(31 * time.Second).Format(time.RFC3339)
	get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		if q.Get("sinceTime") == top {
			return nil, logstest.ErrBroken
		}
		return s.Get(ctx, path, q)
	}
	o := backwardOpts()
	o.Until = logline.Bound{At: lineAt(web.Key, 31*time.Second, 1), Inclusive: true}
	o.Limits = limitsOf(smallCaps)

	r := readBackward(t.Context(), get, web, o)

	assert.NotContains(t, messages(drain(r)), "first")
	assert.ErrorIs(t, r.Err, logstest.ErrBroken)
}

// Only an end at a second's top, the moment included or a line past its first, has
// lines at the top to read.
func TestHoldsTop(t *testing.T) {
	t.Parallel()
	top := at(31 * time.Second)
	for name, tc := range map[string]struct {
		end   logline.Bound
		endAt time.Time
		want  bool
	}{
		"moment included":     {logline.Bound{At: logline.MomentAt(top), Inclusive: true}, top, true},
		"moment excluded":     {logline.Bound{At: logline.MomentAt(top)}, top, false},
		"first line":          {logline.Bound{At: lineAt(web.Key, 31*time.Second, 0), Inclusive: true}, top, false},
		"line past its first": {logline.Bound{At: lineAt(web.Key, 31*time.Second, 1), Inclusive: true}, top, true},
		"inside a second":     {logline.Bound{At: logline.MomentAt(top.Add(time.Millisecond)), Inclusive: true}, top.Add(time.Millisecond), false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, holdsTop(tc.end, tc.endAt))
		})
	}
}

// A first moment too loud to read whole stops the stream at its second's top.
func TestALoudFirstMomentStopsTheStream(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	for range 12 {
		s.Add("prod/web/app", logstest.Stamped(time.Second, logstest.LoudLine))
	}
	o := backwardOpts()
	o.Limits = limitsOf(smallCaps)

	r := readBackward(t.Context(), s.Get, web, o)

	drain(r)
	assert.Equal(t, FailLimit, FailureKind(r.Err))
	assert.True(t, r.Short)
	assert.Equal(t, logline.MomentAt(at(time.Second)), r.Stop)
}

// A loud second just past a backward window's end is not the window's: the GET ends
// at its first line, uncounted.
func TestALoudSecondPastTheEndIsNotRead(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web/app", logstest.Stamped(9*time.Second, "below"), logstest.Stamped(10*time.Second, strings.Repeat("x", 2<<10)))
	o := backwardOpts()
	o.Until, o.Limits = logline.Bound{At: lineAt(web.Key, 10*time.Second, 0), Inclusive: false}, limitsOf(smallCaps)

	r := readBackward(t.Context(), s.Get, web, o)

	assert.Equal(t, []string{"below"}, messages(drain(r)))
	assert.NoError(t, r.Err)
}

// A previous log's body that ends in the kubelet's own failure ends the read with it, after
// the lines before it, whichever way the log is read. A current log's is no line.
func TestAPreviousLogThatFailsLateEndsWithItsMessage(t *testing.T) {
	t.Parallel()
	const (
		gone   = "unable to retrieve container logs for containerd://a"
		broken = `failed to read log file "/var/log/pods/app/0.log": input/output error`
	)
	previous := web
	previous.Previous = true
	long := "/var/log/pods/" + strings.Repeat("x", 2*firstBytes)
	for name, c := range map[string]struct {
		message string
		lines   []string
	}{
		"gone, at length": {message: "failed to try resolving symlinks in path \"" + long + "\": lstat " + long + ": no such file or directory"},
		"gone":            {message: gone},
		"broken part way": {message: broken, lines: logstest.LineEvery(2)},
	} {
		s := newLogServer()
		for _, key := range []string{"prod/web/app", "prod/web/app/previous"} {
			s.Add(key, c.lines...)
			s.SetRefusal(key, &logstest.Denial{Late: true, Message: c.message})
		}
		for way, read := range map[string]func(Log) *Read{
			"forward":  func(l Log) *Read { return readForward(t.Context(), s.Get, l, Options{}) },
			"backward": func(l Log) *Read { return readBackward(t.Context(), s.Get, l, backwardOpts()) },
		} {
			want := len(c.lines)
			if way == "backward" && want > 0 {
				want-- // a window leaves the moment it began in to the next
			}
			r := read(previous)
			assert.Len(t, drain(r), want, "%s, %s", name, way)
			require.EqualError(t, r.Err, c.message, "%s, %s", name, way)

			r = read(web)
			assert.Len(t, drain(r), len(c.lines), "%s, %s", name, way)
			assert.NoError(t, r.Err, "%s, %s", name, way)
		}
	}
}

// A previous log cut to since inside a line the runtime split opens with the line's rest,
// which has no timestamp. The rest is no line, and the ones after it are read.
func TestAPreviousLogThatOpensInsideASplitLineIsRead(t *testing.T) {
	t.Parallel()
	previous := web
	previous.Previous = true
	for name, end := range map[string]string{"a whole last line": "", "a last line cut short": "the rest of another"} {
		text := "the rest of a long line\n" + logstest.Stamped(time.Second, "a") + "\n" + end
		get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(text)), nil
		}

		r := readForward(t.Context(), get, previous, Options{})

		assert.Equal(t, []string{"a"}, messages(drain(r)), name)
		assert.NoError(t, r.Err, name)
	}
}

// Finding the first line of a previous log whose failure is cut short fails as the
// connection did.
func TestAFirstLineReadCutInsideAFailureEndsWithTheCut(t *testing.T) {
	t.Parallel()
	previous := web
	previous.Previous = true
	get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader(strings.Repeat("x", firstBytes)), iotest.ErrReader(logstest.ErrBroken))), nil
	}

	r := readBackward(t.Context(), get, previous, backwardOpts())

	assert.Empty(t, drain(r))
	assert.ErrorIs(t, r.Err, logstest.ErrBroken)
}

// A message over 16 KiB that a sinceTime read starts inside reaches the read as its
// rest, with no timestamp of the kubelet's. When that rest begins with text shaped like
// a timestamp and a space, it reads as a line the cluster never wrote, and shifts the
// ordinals of the lines at that time (G49).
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

// When the rest opens with a timestamp past a read's Until, the read takes it for the
// first line past the window and stops: every real line in the window after it is
// lost, with nothing to say so (G49).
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
