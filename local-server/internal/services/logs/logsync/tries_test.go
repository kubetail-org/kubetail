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

package logsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// triedOn is a handle on web1's syncer of reg, whose reads go to b under tries. The
// test releases it when it ends.
func triedOn(t *testing.T, reg *Registry, row int64, b *logstest.Backend, tries Tries) *Handle {
	t.Helper()
	h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get), Tries: tries})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	return h
}

// unavailable is a 503.
func unavailable() logstest.Answer {
	return logstest.Answer{Deny: &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "the server is currently unable to handle the request"}}
}

// codeOf is the refusal code err carries, empty with none.
func codeOf(err error) refusal.Code {
	r, _ := refusal.As(err)
	return r.Code
}

// A 503, then a 200: the demand ends Covered after the first wait, 250 ms, with the
// lines of the second try (G27).
func TestADemandTriesAgainAfterATransientFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(unavailable())
		start := time.Now()

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Outcome{Ending: Covered}, o)
		assert.GreaterOrEqual(t, time.Since(start), 250*time.Millisecond)
		assert.Len(t, b.Requests(), 2)
		_, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(10, 19), lines)
	})
}

// Three 503s: the demand ends Failed, read-failed, after both waits, 750 ms, with no
// edge, having read nothing (G26).
func TestADemandFailsOnceItsTriesAreSpent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(unavailable(), unavailable(), unavailable())
		start := time.Now()

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.Nil(t, o.Edge)
		assert.Equal(t, refusal.CodeReadFailed, codeOf(o.Cause))
		assert.ErrorContains(t, o.Cause, "the server is currently unable to handle the request")
		assert.GreaterOrEqual(t, time.Since(start), 750*time.Millisecond)
		assert.Len(t, b.Requests(), 3)
		_, lines := saved(t, reg, row)
		assert.Empty(t, lines)
	})
}

// A 429 whose Retry-After asks for 30 seconds, longer than the waits left, ends the
// demand Failed after one request (G27).
func TestARetryAfterLongerThanTheWaitsLeftFailsAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusTooManyRequests, Message: "slow down", RetryAfter: 30 * time.Second}})
		start := time.Now()

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.Equal(t, refusal.CodeReadFailed, codeOf(o.Cause))
		assert.Len(t, b.Requests(), 1)
		assert.Less(t, time.Since(start), 250*time.Millisecond)
	})
}

// A Retry-After within the waits left replaces the wait: two seconds, not one.
func TestARetryAfterWithinTheWaitsLeftIsObeyed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusTooManyRequests, Message: "slow down", RetryAfter: 2 * time.Second}})
		tries := Tries{Waits: []time.Duration{time.Second, time.Second}}
		start := time.Now()

		o, err := triedOn(t, reg, row, b, tries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Covered, o.Ending)
		assert.GreaterOrEqual(t, time.Since(start), 2*time.Second)
		assert.Len(t, b.Requests(), 2)
	})
}

// A Retry-After past the demand's deadline ends it Failed at once, though the waits
// left would hold it.
func TestARetryAfterPastTheDeadlineFailsAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusTooManyRequests, Message: "slow down", RetryAfter: 2 * time.Second}})
		tries := Tries{Waits: []time.Duration{5 * time.Second, 5 * time.Second}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		o, err := triedOn(t, reg, row, b, tries).Cover(ctx, Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.Len(t, b.Requests(), 1)
	})
}

// A body that breaks after its first line, three times: the line is saved once, and
// the demand ends Failed with its edge at that line, proving the range before it as
// a covered demand does. Each try after the first starts from that line (G26).
func TestADemandThatFailsAfterALineEndsAtThatLine(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		// The first try's body opens with 10:00:09, which the demand does not read;
		// each later try's opens with 10:00:10, the line it goes on from.
		b.Script(logstest.Answer{Cut: true, After: 2}, logstest.Answer{Cut: true, After: 1}, logstest.Answer{Cut: true, After: 1})

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: fromHalfPast(9), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		require.NotNil(t, o.Edge)
		assert.Equal(t, posAt(10), *o.Edge)
		assert.Equal(t, []Proved{{From: fromHalfPast(9).Next(), To: posAt(10).Prev()}}, o.Proved)
		assert.Equal(t, refusal.CodeReadFailed, codeOf(o.Cause))
		_, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(10, 10), lines)
		require.Len(t, b.Requests(), 3)
		for _, q := range b.Requests()[1:] {
			assert.Equal(t, "2026-10-18T10:00:10Z", q.Get("sinceTime"))
		}
	})
}

// A body that breaks after 10:00:11, then works: the next try goes on from the last
// line written, not from the demand's start, and the file holds each line once in one
// chunk. The demand proves what each try proved.
func TestATryGoesOnFromTheLastLineWritten(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		// The body opens with 10:00:09, which the demand does not read.
		b.Script(logstest.Answer{Cut: true, After: 3})

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: fromHalfPast(9), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		want := []Proved{{From: fromHalfPast(9).Next(), To: posAt(10).Prev()}, between(11, 12)}
		assert.Equal(t, Outcome{Ending: Covered, Proved: want}, o)
		chunks, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(10, 19), lines, "the two tries want ten lines between them")
		assert.Len(t, chunks, 1)
		require.Len(t, b.Requests(), 2)
		assert.Equal(t, "2026-10-18T10:00:11Z", b.Requests()[1].Get("sinceTime"))
	})
}

// A backward window that breaks, then works: the windows that completed are kept, the
// broken one is read again whole, and the file holds each line once. The window read
// again links up to the windows that completed.
func TestABackwardWindowThatBreaksIsReadAgainWhole(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		// The probe and the tailLines window answer; the window of time after breaks
		// after its first line.
		b.Script(logstest.Answer{}, logstest.Answer{}, logstest.Answer{Cut: true, After: 1})

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), older(logstore.Newest, 10))
		require.NoError(t, err)

		assert.Equal(t, Covered, o.Ending)
		_, lines := saved(t, reg, row)
		require.NotEmpty(t, lines)
		first := int((lines[0].TS - posAt(0).TS) / int64(time.Second))
		assert.LessOrEqual(t, first, 49, "the try reads below the window that completed")
		assert.Equal(t, web1Lines(first, 59), lines)
		spans := spansOf(t, reg, row)
		require.NotEmpty(t, spans)
		newest := spans[len(spans)-1]
		assert.Equal(t, posAt(59), newest.To)
		assert.LessOrEqual(t, newest.From.Compare(posAt(49)), 0, "the window read again links up")
		assert.Greater(t, len(b.Requests()), 3, "a second try")
	})
}

// A backward read whose window of time from 10:00:30 completes empty, then breaks:
// the next try reads on below 10:00:30, and links its lines up over the empty
// window to the line above it. The demand proves the empty window once.
func TestABackwardTryGoesOnBelowTheEmptyWindowsThatCompleted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := logstest.NewBackend()
		for _, n := range []int{0, 1, 2, 3, 4, 59} {
			b.Add(fmt.Sprintf("%s line %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n))
		}
		b.Refused = asStatus
		// The probe, the window from 10:00:50, the empty window from 10:00:30, then the
		// window below breaks.
		b.Script(logstest.Answer{}, logstest.Answer{}, logstest.Answer{}, unavailable())

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), older(from(60), 3))
		require.NoError(t, err)

		requests := b.Requests()
		require.Greater(t, len(requests), 5)
		assert.Equal(t, "2026-10-18T10:00:30Z", requests[2].Get("sinceTime"))
		// The next try's probe, then its windows.
		for _, q := range requests[5:] {
			assert.Less(t, q.Get("sinceTime"), "2026-10-18T10:00:30Z", "the next try reads below the empty window")
		}
		assert.Equal(t, Covered, o.Ending)
		spans := spansOf(t, reg, row)
		require.Len(t, spans, 1)
		assert.Equal(t, posAt(59), spans[0].To)
		assert.Contains(t, o.Proved, Proved{From: posAt(30), To: posAt(59).Prev()})
	})
}

// A log that rotates under a backward read gives its first window no line, which fails
// the read. The next try, its probe included, reads the log's new lines.
func TestABackwardReadOfALogRotatedUnderItIsReadAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := web1Backend()
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			switch len(b.Requests()) {
			case 1:
				// Before the tailLines window.
				b.Clear()
			case 2:
				// Before the next try's probe.
				b.Add(stamped(70*time.Second, web1Line(70).Message))
			}
			return b.Get(ctx, path, q)
		}
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(get), Tries: PageTries})
		require.NoError(t, err)
		defer h.Release()

		o, err := h.Cover(t.Context(), older(logstore.Newest, 10))
		require.NoError(t, err)

		assert.Equal(t, Covered, o.Ending)
		chunks, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(70, 70), lines)
		require.Len(t, chunks, 1)
		assert.True(t, chunks[0].AtBeginning)
	})
}

// A log whose last lines are one message still being written gives a backward read's
// first window no whole line, try after try: the demand ends Failed, read-failed, with
// no edge, once its tries are spent, a probe and a window each (G26).
func TestABackwardReadOverAnUnfinishedMessageFailsOnceItsTriesAreSpent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		for range 11 {
			b.AddPart(stamped(time.Minute, "part"))
		}

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), older(logstore.Newest, 10))
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.Nil(t, o.Edge)
		assert.Equal(t, refusal.CodeReadFailed, codeOf(o.Cause))
		assert.Len(t, b.Requests(), 6)
		_, lines := saved(t, reg, row)
		assert.Empty(t, lines)
	})
}

// A backward read the connection's retirement cuts before any window completes proves
// nothing: the next try reads the whole log.
func TestABackwardReadRetiredBeforeAWindowProvesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		var retired atomic.Bool
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			if retired.CompareAndSwap(false, true) {
				return nil, kubelet.ErrRetired
			}
			return b.Get(ctx, path, q)
		}
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(get), Tries: PageTries})
		require.NoError(t, err)
		defer h.Release()

		o, err := h.Cover(t.Context(), older(logstore.Newest, 10))
		require.NoError(t, err)

		assert.Equal(t, Covered, o.Ending)
		_, lines := saved(t, reg, row)
		require.NotEmpty(t, lines)
		assert.Equal(t, posAt(59), lines[len(lines)-1].Pos)
	})
}

// retiredAfter is get, its first body cut after its first n lines by the connection's
// retirement, as kubelet.Claim cuts one, and every later body whole.
func retiredAfter(get kubelet.Getter, n int) kubelet.Getter {
	var cut atomic.Bool
	return func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		body, err := get(ctx, path, q)
		if err != nil || !cut.CompareAndSwap(false, true) {
			return body, err
		}
		defer body.Close()
		text, err := io.ReadAll(body)
		if err != nil {
			return nil, err
		}
		lines := strings.SplitAfterN(string(text), "\n", n+1)
		head := strings.NewReader(strings.Join(lines[:min(n, len(lines))], ""))
		return io.NopCloser(io.MultiReader(head, iotest.ErrReader(kubelet.ErrRetired))), nil
	}
}

// A forward read the connection's retirement cuts before its first line is read again,
// as a transient failure is: the demand ends Covered with every line it asked for.
func TestAForwardReadRetiredBeforeItsFirstLineIsReadAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(retiredAfter(b.Get, 0)), Tries: PageTries})
		require.NoError(t, err)
		defer h.Release()

		o, err := h.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Covered, o.Ending)
		assert.Len(t, b.Requests(), 2, "the cut read and its second try")
		_, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(10, 19), lines[:10])
	})
}

// A read the connection's retirement cuts past a line it wrote ends Cut there, its cause
// kubelet.ErrRetired, with no second try: the page ends where the read stopped. Forward
// that is the last line written; backward, the oldest line of the last window that
// completed.
func TestAReadRetiredPastALineEndsCutThere(t *testing.T) {
	t.Parallel()
	t.Run("forward", func(t *testing.T) {
		t.Parallel()
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(retiredAfter(b.Get, 3)), Tries: PageTries})
		require.NoError(t, err)
		defer h.Release()

		o, err := h.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Cut, o.Ending)
		assert.ErrorIs(t, o.Cause, kubelet.ErrRetired)
		assert.Equal(t, new(posAt(12)), o.Edge)
		assert.Len(t, b.Requests(), 1)
		_, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(10, 12), lines)
	})
	t.Run("backward", func(t *testing.T) {
		t.Parallel()
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		// The probe and the tailLines window answer; the window of time after is cut
		// as the connection retires.
		var gets atomic.Int32
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			if gets.Add(1) == 3 {
				return nil, kubelet.ErrRetired
			}
			return b.Get(ctx, path, q)
		}
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(get), Tries: PageTries})
		require.NoError(t, err)
		defer h.Release()

		o, err := h.Cover(t.Context(), older(logstore.Newest, 10))
		require.NoError(t, err)

		assert.Equal(t, Cut, o.Ending)
		assert.ErrorIs(t, o.Cause, kubelet.ErrRetired)
		assert.EqualValues(t, 3, gets.Load())
		_, lines := saved(t, reg, row)
		require.NotEmpty(t, lines)
		assert.Equal(t, new(lines[0].Pos), o.Edge)
		assert.Equal(t, posAt(59), lines[len(lines)-1].Pos)
	})
}

// A failure that is not transient is not tried again: a 403 ends the demand Ended as
// denied, a gone pod Ended with no refusal, and any other status Failed at once, each
// after one request (G27).
func TestAnAnswerThatIsNotTransientIsNotTriedAgain(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		denial logstest.Denial
		ending Ending
		code   refusal.Code
	}{
		"denied":  {logstest.Denial{Code: http.StatusForbidden, Message: `pods "web-1" is forbidden`}, Ended, refusal.CodeDenied},
		"gone":    {logstest.Denial{Code: http.StatusNotFound, Message: `pods "web-1" not found`, PodGone: true}, Ended, ""},
		"unknown": {logstest.Denial{Code: http.StatusTeapot, Message: "no"}, Failed, refusal.CodeReadFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				reg, row := testRegistry(t, noJanitor, servesWeb1)
				b := web1Backend()
				b.Script(logstest.Answer{Deny: &c.denial})

				o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
				require.NoError(t, err)

				assert.Equal(t, c.ending, o.Ending)
				assert.Equal(t, c.code, codeOf(o.Cause))
				assert.ErrorContains(t, o.Cause, c.denial.Message)
				assert.False(t, o.Stale)
				assert.Len(t, b.Requests(), 1)
			})
		})
	}
}

// A status under 500 fails the demand, and is Stale where it does not answer for the
// instance: its container waits to start again, a restart moved it to its previous
// log under the GET, or the mirror cannot say.
func TestAFailedDemandIsStaleWhereItsStatusIsNotTheInstances(t *testing.T) {
	t.Parallel()
	for name, locate := range map[string]func(n int32) (kubelet.Log, error){
		"waiting": func(int32) (kubelet.Log, error) {
			log := web1Log
			log.Waiting = true
			return log, nil
		},
		"restarted": func(n int32) (kubelet.Log, error) {
			log := web1Log
			log.Previous = n > 1
			return log, nil
		},
		"no mirror": func(n int32) (kubelet.Log, error) {
			if n > 1 {
				return kubelet.Log{}, errors.New("syncing")
			}
			return web1Log, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var located atomic.Int32
				reg, row := testRegistry(t, noJanitor, func(context.Context, Instance) (kubelet.Log, bool, error) {
					log, err := locate(located.Add(1))
					return log, err == nil, err
				})
				b := web1Backend()
				b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusBadRequest, Message: "no"}})

				o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
				require.NoError(t, err)

				assert.Equal(t, Failed, o.Ending)
				assert.True(t, o.Stale)
			})
		})
	}
}

// A 403 on a GET a restart moved the instance under is the next instance's: the
// demand fails Stale, not denied, and its caller resolves the instance again. One the
// mirror cannot say of stays denied. An exclusion names one instance (G28).
func TestADemandDeniedAsItsInstanceMovesIsStale(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		locate func(n int32) (kubelet.Log, error)
		ending Ending
		code   refusal.Code
		stale  bool
	}{
		"restarted": {func(n int32) (kubelet.Log, error) {
			log := web1Log
			log.Previous = n > 1
			return log, nil
		}, Failed, refusal.CodeReadFailed, true},
		"no mirror": {func(n int32) (kubelet.Log, error) {
			if n > 1 {
				return kubelet.Log{}, errors.New("syncing")
			}
			return web1Log, nil
		}, Ended, refusal.CodeDenied, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var located atomic.Int32
				reg, row := testRegistry(t, noJanitor, func(context.Context, Instance) (kubelet.Log, bool, error) {
					log, err := c.locate(located.Add(1))
					return log, err == nil, err
				})
				b := web1Backend()
				b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"}})

				o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
				require.NoError(t, err)

				assert.Equal(t, c.ending, o.Ending)
				assert.Equal(t, c.code, codeOf(o.Cause))
				assert.Equal(t, c.stale, o.Stale)
				assert.Len(t, b.Requests(), 1)
			})
		})
	}
}

// A body that breaks after 10:00:10, then an answer that is not transient: the demand
// ends Ended, with the edge and the range the first try proved, so its caller reads
// the line the try saved (G26).
func TestADemandThatEndsAfterALineKeepsItsEdge(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		denial logstest.Denial
		code   refusal.Code
	}{
		"denied": {logstest.Denial{Code: http.StatusForbidden, Message: `pods "web-1" is forbidden`}, refusal.CodeDenied},
		"gone":   {logstest.Denial{Code: http.StatusNotFound, Message: `pods "web-1" not found`, PodGone: true}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				reg, row := testRegistry(t, noJanitor, servesWeb1)
				b := web1Backend()
				// The first try's body opens with 10:00:09, which the demand does not read.
				b.Script(logstest.Answer{Cut: true, After: 2}, logstest.Answer{Deny: &c.denial})

				o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: fromHalfPast(9), Want: 10, Keep: keepAll})
				require.NoError(t, err)

				assert.Equal(t, Ended, o.Ending)
				assert.Equal(t, c.code, codeOf(o.Cause))
				assert.ErrorContains(t, o.Cause, c.denial.Message)
				require.NotNil(t, o.Edge)
				assert.Equal(t, posAt(10), *o.Edge)
				assert.Equal(t, []Proved{{From: fromHalfPast(9).Next(), To: posAt(10).Prev()}}, o.Proved)
				_, lines := saved(t, reg, row)
				assert.Equal(t, web1Lines(10, 10), lines)
				assert.Len(t, b.Requests(), 2)
			})
		})
	}
}

// servesWeb1AsPrevious is a Locate that finds web1 as the container's previous
// instance.
func servesWeb1AsPrevious(context.Context, Instance) (kubelet.Log, bool, error) {
	log := web1Log
	log.Previous = true
	return log, true, nil
}

// A previous log the cluster no longer serves ends the demand Ended in one try as
// stream-skipped, a 400 or the failure that ends a 200's body after its lines alike:
// a retry would not bring it back. One that breaks off after lines keeps its edge, so
// its caller reads the lines it saved (G22).
func TestAPreviousLogTheClusterNoLongerServesEndsEnded(t *testing.T) {
	t.Parallel()
	failure := "failed to open log file \"/var/log/pods/web-1/app/0.log\": no such file or directory"
	for _, tc := range []struct {
		name    string
		restart bool
		answer  logstest.Answer
		edge    *logstore.Pos
		lines   []logstore.Line
	}{
		{"a 400", false, logstest.Answer{}, nil, nil},
		{"a failure after its lines", true, logstest.Answer{Deny: &logstest.Denial{Code: http.StatusOK, Message: failure, Late: true}}, new(posAt(59)), web1Lines(10, 59)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				reg, row := testRegistry(t, noJanitor, servesWeb1AsPrevious)
				b := web1Backend()
				if tc.restart {
					b.Restart()
				}
				b.Script(tc.answer)

				o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 100, Keep: keepAll})
				require.NoError(t, err)

				assert.Equal(t, Ended, o.Ending)
				assert.Equal(t, refusal.CodeStreamSkipped, codeOf(o.Cause))
				assert.Equal(t, tc.edge, o.Edge)
				_, lines := saved(t, reg, row)
				assert.Equal(t, tc.lines, lines)
				assert.Len(t, b.Requests(), 1)
			})
		})
	}
}

// A backward read the cluster denies after its first window ends Ended in one try,
// with its edge at the oldest line that window wrote (G26).
func TestABackwardDemandDeniedAfterAWindowKeepsItsEdge(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		// The probe and the tailLines window answer; the window of time after is denied.
		b.Script(logstest.Answer{}, logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: http.StatusForbidden, Message: "no"}})

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), older(logstore.Newest, 10))
		require.NoError(t, err)

		assert.Equal(t, Ended, o.Ending)
		assert.Equal(t, refusal.CodeDenied, codeOf(o.Cause))
		_, lines := saved(t, reg, row)
		require.NotEmpty(t, lines)
		require.NotNil(t, o.Edge)
		assert.Equal(t, lines[0].Pos, *o.Edge)
		assert.Equal(t, posAt(59), lines[len(lines)-1].Pos)
		assert.Len(t, b.Requests(), 3)
	})
}

// A 401 is the demand's error, unauthorized, after one request (G35).
func TestA401IsNotTriedAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusUnauthorized, Message: "Unauthorized"}})

		_, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})

		assert.Equal(t, refusal.CodeUnauthorized, codeOf(err))
		assert.Len(t, b.Requests(), 1)
	})
}

// A request the server never answers is a failed try once the answer wait ends (G26).
func TestARequestNeverAnsweredFailsAfterTheAnswerWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(logstest.Answer{Hold: make(chan struct{})})
		start := time.Now()

		o, err := triedOn(t, reg, row, b, Tries{AnswerWait: 3 * time.Second}).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.ErrorIs(t, o.Cause, kubelet.ErrNoAnswer)
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

// With a server that never answers, a page's tries end the demand within 10 seconds
// (G26).
func TestAPagesTriesEndWithinTenSeconds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		never := logstest.Answer{Hold: make(chan struct{})}
		b.Script(never, never, never)
		start := time.Now()

		o, err := triedOn(t, reg, row, b, PageTries).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.LessOrEqual(t, time.Since(start), 10*time.Second)
		assert.Len(t, b.Requests(), 3)
	})
}

// A demand whose context ends while it waits for its next try ends with the context,
// and sends no further request.
func TestADemandEndsWithItsContextBetweenTries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(unavailable())
		h := triedOn(t, reg, row, b, Tries{Waits: []time.Duration{time.Hour}})
		ctx, cancel := context.WithCancel(t.Context())

		done := make(chan error, 1)
		go func() {
			_, err := h.Cover(ctx, Demand{At: from(10), Want: 10, Keep: keepAll})
			done <- err
		}()
		synctest.Wait()
		require.Len(t, b.Requests(), 1)
		cancel()

		assert.ErrorIs(t, <-done, context.Canceled)
		assert.Len(t, b.Requests(), 1)
	})
}

// A demand going older whose context ends while its second try's probe is in flight, the
// first try having found the log rotated under it, sends no GET after the probe, writes
// nothing and ends with its context's error.
func TestADemandOlderCancelledDuringItsSecondTrysProbeEndsWithItsContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		b := web1Backend()
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			switch len(b.Requests()) {
			case 1:
				// Before the first try's window.
				b.Clear()
			case 2:
				// The second try's probe is answered with a line, after the cancel.
				b.Add(stamped(70*time.Second, web1Line(70).Message))
				cancel()
			}
			return b.Get(ctx, path, q)
		}
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(get), Tries: PageTries})
		require.NoError(t, err)
		defer h.Release()

		_, err = h.Cover(ctx, older(logstore.Newest, 10))

		require.ErrorIs(t, err, context.Canceled)
		assert.Len(t, b.Requests(), 3)
		chunks, _ := saved(t, reg, row)
		assert.Empty(t, chunks)
	})
}

// The zero Tries is one try: a 503 ends the demand Failed after one request.
func TestTheZeroTriesIsOneTry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(unavailable())

		o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		require.NoError(t, err)

		assert.Equal(t, Failed, o.Ending)
		assert.Len(t, b.Requests(), 1)
	})
}
