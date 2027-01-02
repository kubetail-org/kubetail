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
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlitepool"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// noGrace is the production timing with no grace: the last holder's release ends a
// follow.
var noGrace = func() Timing {
	t := DefaultTiming
	t.Grace = 0
	return t
}()

// web1Text is web-1's line at second n as the kubelet serves it.
func web1Text(n int) string {
	return fmt.Sprintf("%s line %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n)
}

// backendUpTo is web-1's log, a line a second from 10:00:00 to second n, n negative
// for none.
func backendUpTo(n int) *logstest.Backend {
	b := logstest.NewBackend()
	for k := 0; k <= n; k++ {
		b.Add(web1Text(k))
	}
	b.Refused = asStatus
	return b
}

// claims counts the claims a registry's follows hold.
type claims struct{ out, taken atomic.Int32 }

// followRegistry is a registry over file whose follows read b, finding instances by
// locate, under timing. It is closed when the test ends.
func followRegistry(t *testing.T, file *logstore.Store, b *logstest.Backend, locate Locate, timing Timing) (*Registry, *claims) {
	t.Helper()
	c := &claims{}
	open := func(context.Context) (FollowClaim, error) {
		c.out.Add(1)
		c.taken.Add(1)
		return FollowClaim{Backend: kubelet.New(b.Get), Release: func() { c.out.Add(-1) }}, nil
	}
	reg := NewRegistry(file, locate, open, timing)
	t.Cleanup(func() { _ = reg.Close() })
	return reg, c
}

// saveUpTo saves web-1's lines from 10:00:00 to second n in one chunk.
func saveUpTo(t *testing.T, reg *Registry, row int64, n int) {
	t.Helper()
	_, err := reg.file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(0, n), AtBeginning: true}})
	require.NoError(t, err)
}

// followOn is a hold on web1's follow from from, released when the test ends.
func followOn(t *testing.T, h *Handle, from *Edge) *Following {
	t.Helper()
	hf, err := h.Follow(t.Context(), from)
	require.NoError(t, err)
	t.Cleanup(hf.Release)
	return hf
}

// followResult is one Follow call's answer.
type followResult struct {
	hf  *Following
	err error
}

// followAsync calls h.Follow from the log's beginning on a goroutine of its own. The
// test releases the follow it answers.
func followAsync(ctx context.Context, h *Handle) <-chan followResult {
	res := make(chan followResult, 1)
	go func() {
		hf, err := h.Follow(ctx, nil)
		res <- followResult{hf, err}
	}()
	return res
}

// awaitFollow is the answer of a Follow call that followAsync made.
func awaitFollow(t *testing.T, res <-chan followResult) followResult {
	t.Helper()
	return testutil.Recv(t, res, "the follow")
}

// tick lets the follow take what the backend sent, then the writer's tick pass, in
// the bubble.
func tick() {
	synctest.Wait()
	time.Sleep(noJanitor.WriteTick)
	synctest.Wait()
}

// committed is the last line the follow saved, nil with none.
func committed(hf *Following) *logstore.Pos { return hf.f.read().tail.Committed() }

// followOf is the follow h's syncer holds, nil with none.
func followOf(h *Handle) *follow { return h.s.follow.Load() }

// ended is whether the follow's run has returned.
func ended(hf *Following) bool {
	select {
	case <-hf.f.done:
		return true
	default:
		return false
	}
}

// A follow from the stream's newest saved line, 10:00:30, reads from its second by
// sinceTime, and saves each new line in that line's chunk: Committed and Received move
// with each commit. Its state changes with none of them.
func TestAFollowSavesEachNewLineInTheNewestLinesChunk(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		saveUpTo(t, reg, row, 30)

		hf := followOn(t, handleOn(t, reg, row, b), nil)
		tick()

		assert.Nil(t, committed(hf), "the line it joined is the file's already")
		assert.Nil(t, hf.f.read().received.Load())
		require.Len(t, b.Requests(), 1)
		q := b.Requests()[0]
		assert.Equal(t, "true", q.Get("follow"))
		assert.Equal(t, "2026-10-18T10:00:30Z", q.Get("sinceTime"))
		assert.False(t, q.Has("tailLines"))
		changed := hf.Changed()
		for n := 31; n <= 32; n++ {
			b.Add(web1Text(n))
			tick()
			assert.Equal(t, new(posAt(n)), committed(hf))
			assert.Equal(t, new(posAt(n)), hf.f.read().received.Load())
		}
		chunks, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 32), lines)
		require.Len(t, chunks, 1, "the follow extends the newest line's chunk")
		assert.Equal(t, posAt(32), chunks[0].To)
		assert.True(t, chunks[0].Open)
		select {
		case <-changed:
			t.Error("a line saved changes no state")
		default:
		}
	})
}

// A follow from an edge past every saved line starts there and reads nothing below
// it: from a line, from the line after it; from a moment, from the moment's first
// line. Its first chunk links to nothing, since the file does not hold the edge.
func TestAFollowFromAnEdgePastTheSavedLinesReadsNothingBelowIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		edge  Edge
		first int
	}{
		"line":   {Edge{At: posAt(25), Message: "line 25"}, 26},
		"moment": {Edge{At: posAt(25).Prev(), Moment: true}, 25},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := backendUpTo(30)
				file, row := testFile(t, noJanitor)
				reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
				saveUpTo(t, reg, row, 10)

				hf := followOn(t, handleOn(t, reg, row, b), &tc.edge)
				tick()

				assert.Equal(t, "2026-10-18T10:00:25Z", b.Requests()[0].Get("sinceTime"))
				assert.Equal(t, new(posAt(30)), committed(hf))
				chunks, lines := saved(t, reg, row)
				assert.Equal(t, append(web1Lines(0, 10), web1Lines(tc.first, 30)...), lines)
				require.Len(t, chunks, 2)
				assert.Equal(t, posAt(tc.first), chunks[1].From)
				assert.Nil(t, chunks[1].Prev)
				assert.False(t, chunks[1].AtBeginning)
			})
		})
	}
}

// A follow of an instance with no saved line and no edge reads from the log's first
// line, with no sinceTime, into an at-beginning chunk. A writer that takes one line a
// batch takes each line as it comes.
func TestAFollowFromTheLogsBeginningMarksItsFirstChunk(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(4)
		ret := noJanitor
		ret.WriteBatch = 1
		file, row := testFile(t, ret)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)

		hf := followOn(t, handleOn(t, reg, row, b), nil)
		tick()

		assert.False(t, b.Requests()[0].Has("sinceTime"))
		assert.Equal(t, new(posAt(4)), committed(hf))
		chunks, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 4), lines)
		require.Len(t, chunks, 1)
		assert.True(t, chunks[0].AtBeginning)
	})
}

// A second holder of a running follow joins it: no second GET and no second claim.
// Each holder's handle holds the follow until its release.
func TestASecondHolderOfAFollowStartsNoSecondGET(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, noGrace)
		h1, h2 := handleOn(t, reg, row, b), handleOn(t, reg, row, b)

		first := followOn(t, h1, nil)
		second := followOn(t, h2, &Edge{At: posAt(35), Message: "line 35"})
		synctest.Wait()

		assert.Same(t, first.f, second.f)
		assert.Len(t, b.Requests(), 1)
		assert.Equal(t, int32(1), c.taken.Load())
		assert.True(t, h1.holds(first.f))
		assert.True(t, h2.holds(first.f))

		second.Release()
		assert.True(t, h1.holds(first.f))
		assert.False(t, h2.holds(first.f))
		assert.False(t, ended(first))
	})
}

// A follow whose connection breaks reports the failure and when it began, tries again
// after the backoff from the last line it saved, and goes on in the same chunk with no
// line lost. The try that saves a line clears the failure.
func TestAFollowWhoseConnectionBreaksGoesOnFromTheLastLineSaved(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		// The GET sends 10:00:30, which it joins, and 10:00:31, then breaks.
		b.Script(logstest.Answer{Cut: true, After: 2})
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		saveUpTo(t, reg, row, 30)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()
		require.True(t, hf.State().Connected)
		changed := hf.Changed()

		b.Add(web1Text(31))
		synctest.Wait()
		broke := time.Now()

		testutil.Wait(t, changed, "the state's change")
		st := hf.State()
		assert.False(t, st.Connected)
		assert.Equal(t, broke, st.FailingSince)
		assert.ErrorIs(t, st.Failure, logstest.ErrBroken)
		assert.NoError(t, st.EndedBy)

		time.Sleep(noGrace.Retry)
		synctest.Wait()
		require.Len(t, b.Requests(), 2)
		assert.Equal(t, "2026-10-18T10:00:31Z", b.Requests()[1].Get("sinceTime"))
		b.Add(web1Text(32))
		tick()

		assert.Equal(t, FollowState{Connected: true}, hf.State())
		chunks, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 32), lines)
		assert.Len(t, chunks, 1)
	})
}

// retiredBody is a body the connection's retirement cuts once it has sent lines lines,
// as kubelet.Claim cuts one.
type retiredBody struct {
	io.ReadCloser
	lines int
}

func (b *retiredBody) Read(p []byte) (int, error) {
	if b.lines == 0 {
		return 0, kubelet.ErrRetired
	}
	// A byte a read, so the cut falls at a line's end.
	n, err := b.ReadCloser.Read(p[:1])
	if n == 1 && p[0] == '\n' {
		b.lines--
	}
	return n, err
}

// retiredRegistry is a registry over file whose follows read b, the first GET's body
// cut by the connection's retirement once it has sent lines lines, or with lines
// negative, the first GET refused by it before any answer. It is closed when the test
// ends.
func retiredRegistry(t *testing.T, file *logstore.Store, b *logstest.Backend, lines int) *Registry {
	t.Helper()
	var retired atomic.Bool
	get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		first := retired.CompareAndSwap(false, true)
		if first && lines < 0 {
			return nil, kubelet.ErrRetired
		}
		body, err := b.Get(ctx, path, q)
		if err != nil || !first {
			return body, err
		}
		return &retiredBody{ReadCloser: body, lines: lines}, nil
	}
	open := func(context.Context) (FollowClaim, error) {
		return FollowClaim{Backend: kubelet.New(get), Release: func() {}}, nil
	}
	reg := NewRegistry(file, servesWeb1, open, noGrace)
	t.Cleanup(func() { _ = reg.Close() })
	return reg
}

// A follow whose connection is retired under its open GET reads on at once from the
// last line it handed over: the retirement is no failure, and waits for no backoff.
func TestAFollowWhoseConnectionIsRetiredReadsOnAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(31)
		file, row := testFile(t, noJanitor)
		// The GET sends 10:00:30, which it joins, and 10:00:31, then is retired.
		reg := retiredRegistry(t, file, b, 2)
		saveUpTo(t, reg, row, 30)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		// No time has passed in the bubble.
		require.Len(t, b.Requests(), 2)
		assert.Equal(t, "2026-10-18T10:00:31Z", b.Requests()[1].Get("sinceTime"))
		assert.Equal(t, FollowState{Connected: true}, hf.State())
		b.Add(web1Text(32))
		tick()
		chunks, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 32), lines)
		assert.Len(t, chunks, 1)
	})
}

// A follow whose connection is retired before its GET answers has failed a try, and
// waits its backoff: a pool that keeps replacing its connection is not asked in a loop.
func TestAFollowRetiredBeforeItsGETAnswersBacksOff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg := retiredRegistry(t, file, b, -1)
		saveUpTo(t, reg, row, 30)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		assert.ErrorIs(t, hf.State().Failure, kubelet.ErrRetired)
		assert.Empty(t, b.Requests())

		time.Sleep(noGrace.Retry)
		synctest.Wait()
		assert.Len(t, b.Requests(), 1)
		assert.True(t, hf.State().Connected)
	})
}

// A follow answered that its container waits to start, then that the node is
// unreachable, reports the second failure as begun when it came: the wait is no part
// of the run of failures a holder's outage counts.
func TestAFollowsFailureBeginsAnewWhenItsKindChanges(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		waiting := logstest.Answer{Deny: &logstest.Denial{Code: http.StatusBadRequest, Message: "waiting to start"}}
		b := backendUpTo(30)
		b.Script(waiting, waiting, unavailable(), unavailable())
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, func(context.Context, Instance) (kubelet.Log, bool, error) {
			log := web1Log
			log.Waiting = true
			return log, true, nil
		}, noGrace)
		saveUpTo(t, reg, row, 30)
		start := time.Now()

		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()
		assert.Equal(t, start, hf.State().FailingSince)
		// The waits after the first two tries: 1, then 2 seconds.
		time.Sleep(3 * time.Second)
		synctest.Wait()
		require.Len(t, b.Requests(), 3)
		assert.Equal(t, start.Add(3*time.Second), hf.State().FailingSince)

		time.Sleep(4 * time.Second)
		synctest.Wait()
		require.Len(t, b.Requests(), 4)
		assert.Equal(t, start.Add(3*time.Second), hf.State().FailingSince, "a second failure of the kind")
	})
}

// A follow that keeps failing waits Retry, doubled after each failure: 1, 2, then 4
// seconds. Its failure began at the first; the try that keeps its connection open for
// Timing.Steady clears it.
func TestAFollowThatKeepsFailingBacksOffAndRecovers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		b.Script(unavailable(), unavailable(), unavailable())
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		saveUpTo(t, reg, row, 30)
		start := time.Now()

		hf := followOn(t, handleOn(t, reg, row, b), nil)
		for n, wait := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
			synctest.Wait()
			require.Len(t, b.Requests(), n+1)
			time.Sleep(wait - time.Nanosecond)
			synctest.Wait()
			require.Len(t, b.Requests(), n+1, "the wait is not over")
			time.Sleep(time.Nanosecond)
		}
		synctest.Wait()

		require.Len(t, b.Requests(), 4)
		st := hf.State()
		assert.True(t, st.Connected)
		assert.Equal(t, start, st.FailingSince)
		assert.ErrorContains(t, st.Failure, "unable to handle the request")
		time.Sleep(noGrace.Steady)
		synctest.Wait()
		assert.Equal(t, FollowState{Connected: true}, hf.State())
	})
}

// Each failure in a row doubles the wait, up to RetryCap.
func TestAFollowsBackoffDoublesUpToItsCap(t *testing.T) {
	t.Parallel()
	timing := Timing{Retry: time.Second, RetryCap: 30 * time.Second}
	for failures, want := range map[int]time.Duration{0: time.Second, 1: 2 * time.Second, 4: 16 * time.Second, 5: 30 * time.Second, 100: 30 * time.Second} {
		assert.Equal(t, want, backoff(timing, failures), "after %d failures", failures)
	}
}

// A refused claim is a failure no try mends: the follow reports it and ends, and gives
// its claim back.
func TestAFollowTheClusterRefusesEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusUnauthorized, Message: "Unauthorized"}})
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, noGrace)

		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		require.True(t, ended(hf))
		r, ok := refusal.As(hf.State().Failure)
		require.True(t, ok)
		assert.Equal(t, refusal.CodeUnauthorized, r.Code)
		assert.Equal(t, kubelet.FailFatal, kubelet.FailureKind(hf.State().EndedBy))
		assert.Equal(t, int32(0), c.out.Load())
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Len(t, b.Requests(), 1)
	})
}

// A status under 500 is a failure no try mends: the follow ends by it, as the request
// that failed tells it, a 403 as denied, a previous log's other status as a log the
// cluster no longer serves, and asks no more. The failure stays for whoever looks
// later.
func TestAFollowEndsByAStatusNoTryMends(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status   int
		previous bool
		kind     kubelet.Failure
		code     refusal.Code
	}{
		"denied":                {http.StatusForbidden, false, kubelet.FailDenied, ""},
		"unexplained":           {http.StatusConflict, false, kubelet.FailEnded, ""},
		"a previous log denied": {http.StatusForbidden, true, kubelet.FailDenied, ""},
		"a previous log gone":   {http.StatusBadRequest, true, kubelet.FailEnded, refusal.CodeStreamSkipped},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
					log := web1Log
					log.Previous = tc.previous
					return log, true, nil
				}
				b := backendUpTo(30)
				b.Script(logstest.Answer{Deny: &logstest.Denial{Code: tc.status, Message: "no"}})
				file, row := testFile(t, noJanitor)
				reg, c := followRegistry(t, file, b, locate, noGrace)

				hf := followOn(t, handleOn(t, reg, row, b), nil)
				synctest.Wait()

				require.True(t, ended(hf))
				st := hf.State()
				assert.True(t, st.Ended)
				assert.Equal(t, tc.kind, kubelet.FailureKind(st.EndedBy))
				r, _ := refusal.As(st.EndedBy)
				assert.Equal(t, tc.code, r.Code)
				assert.Equal(t, int32(0), c.out.Load())
				time.Sleep(time.Minute)
				synctest.Wait()
				assert.Len(t, b.Requests(), 1)
				assert.Equal(t, st, hf.State())
			})
		})
	}
}

// A status under 500 that does not answer for the instance ends no follow: its
// container waits to start again, or the mirror cannot say how it is served. The
// follow tries again.
func TestAFollowTriesAgainAStatusThatIsNotItsInstances(t *testing.T) {
	t.Parallel()
	for name, locate := range map[string]func(n int32) (kubelet.Log, error){
		"waiting": func(int32) (kubelet.Log, error) {
			log := web1Log
			log.Waiting = true
			return log, nil
		},
		"no mirror": func(n int32) (kubelet.Log, error) {
			if n == 2 {
				return kubelet.Log{}, errors.New("syncing")
			}
			return web1Log, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var located atomic.Int32
				b := backendUpTo(30)
				b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusBadRequest, Message: "no"}})
				file, row := testFile(t, noJanitor)
				reg, _ := followRegistry(t, file, b, func(context.Context, Instance) (kubelet.Log, bool, error) {
					log, err := locate(located.Add(1))
					return log, err == nil, err
				}, noGrace)

				hf := followOn(t, handleOn(t, reg, row, b), nil)
				synctest.Wait()

				require.False(t, ended(hf))
				assert.NoError(t, hf.State().EndedBy)
				time.Sleep(noGrace.Retry)
				synctest.Wait()
				assert.Len(t, b.Requests(), 2)
			})
		})
	}
}

// A GET answers a 400, and the mirror, asked whether the 400 speaks for the instance,
// answers once as another server. The follow ends by that: its next try would find the
// mirror well again and read on.
func TestAFollowWhoseFailedGETFindsAnotherServerEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var located atomic.Int32
		b := backendUpTo(30)
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusBadRequest, Message: "no"}})
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, func(context.Context, Instance) (kubelet.Log, bool, error) {
			if located.Add(1) == 2 {
				return kubelet.Log{}, false, cluster.ErrIdentityMismatch
			}
			return web1Log, true, nil
		}, noGrace)

		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		require.True(t, ended(hf))
		assert.ErrorIs(t, hf.State().EndedBy, cluster.ErrIdentityMismatch)
		assert.Len(t, b.Requests(), 1)
	})
}

// A follow whose claim met another server ends by it, though its GET answered a
// failure a try mends: the GET's wait for an answer can run out first.
func TestAFollowWhoseClaimMetAnotherServerEndsThoughItsGETFailedAnotherWay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var move kubelet.ServerMove
		var gets atomic.Int32
		get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
			gets.Add(1)
			move.Note(cluster.ErrIdentityMismatch)
			return nil, kubelet.ErrNoAnswer
		}
		open := func(context.Context) (FollowClaim, error) {
			return FollowClaim{Backend: kubelet.New(get), Move: &move, Release: func() {}}, nil
		}
		file, row := testFile(t, noJanitor)
		reg := NewRegistry(file, servesWeb1, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })

		hf := followOn(t, handleOn(t, reg, row, backendUpTo(-1)), nil)
		synctest.Wait()

		require.True(t, ended(hf))
		assert.ErrorIs(t, hf.State().EndedBy, cluster.ErrIdentityMismatch)
		assert.EqualValues(t, 1, gets.Load())
		assert.Same(t, &move, hf.f.move, "a demand at the follow reads the claim's move")
	})
}

// A 403 ends the follow as denied though the mirror cannot say how the instance is
// served: a try that then worked would otherwise clear the denial.
func TestAFollowDeniedEndsThoughTheMirrorCannotSay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var located atomic.Int32
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
			if located.Add(1) > 1 {
				return kubelet.Log{}, false, errors.New("syncing")
			}
			return web1Log, true, nil
		}
		b := backendUpTo(30)
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusForbidden, Message: "no"}})
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, locate, noGrace)

		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		require.True(t, ended(hf))
		assert.Equal(t, kubelet.FailDenied, kubelet.FailureKind(hf.State().EndedBy))
		assert.Len(t, b.Requests(), 1)
	})
}

// A restart moves the instance to its previous log under a GET the node refuses: the
// refusal, a 403 included, is the next instance's, and the next try asks as the
// mirror shows. An exclusion names one instance (G28).
func TestAFollowRefusedAsItsInstanceMovesTriesAgain(t *testing.T) {
	t.Parallel()
	for name, code := range map[string]int{"bad request": http.StatusBadRequest, "denied": http.StatusForbidden} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var located atomic.Int32
				locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
					log := web1Log
					log.Previous = located.Add(1) > 1
					return log, true, nil
				}
				b := backendUpTo(30)
				b.Script(logstest.Answer{Deny: &logstest.Denial{Code: code, Message: "no"}})
				file, row := testFile(t, noJanitor)
				reg, _ := followRegistry(t, file, b, locate, noGrace)

				hf := followOn(t, handleOn(t, reg, row, b), nil)
				synctest.Wait()

				require.False(t, ended(hf))
				assert.NoError(t, hf.State().EndedBy)
				assert.Error(t, hf.State().Failure)
				time.Sleep(noGrace.Retry)
				synctest.Wait()
				require.Len(t, b.Requests(), 2)
				assert.Equal(t, "true", b.Requests()[1].Get("previous"))
			})
		})
	}
}

// A follow ends where its instance finishes or restarts, its chunk closed at its last
// line and not marked at-end. A line that arrives once the mirror has moved the
// instance is not saved, and the follow holds it no longer.
func TestAFollowEndsWhereItsInstanceEnds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		end      func(b *logstest.Backend, finished, moved *atomic.Bool)
		lastLine int
	}{
		"finished": {func(b *logstest.Backend, finished, _ *atomic.Bool) {
			finished.Store(true)
			b.End()
		}, 31},
		"restarted": {func(b *logstest.Backend, _, moved *atomic.Bool) {
			moved.Store(true)
			b.Restart()
		}, 31},
		"moved before a line": {func(b *logstest.Backend, _, moved *atomic.Bool) {
			moved.Store(true)
			b.Add(web1Text(32))
		}, 31},
		// The GET follows another instance's log, which stays quiet.
		"moved with no line": {func(_ *logstest.Backend, _, moved *atomic.Bool) {
			moved.Store(true)
			time.Sleep(noGrace.Steady)
		}, 31},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var finished, moved atomic.Bool
				locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
					log := web1Log
					log.Finished, log.Previous = finished.Load(), moved.Load()
					return log, true, nil
				}
				b := backendUpTo(30)
				file, row := testFile(t, noJanitor)
				reg, c := followRegistry(t, file, b, locate, noGrace)
				saveUpTo(t, reg, row, 30)
				hf := followOn(t, handleOn(t, reg, row, b), nil)
				b.Add(web1Text(31))
				tick()

				tc.end(b, &finished, &moved)
				tick()

				require.True(t, ended(hf))
				assert.False(t, hf.State().Connected)
				assert.NoError(t, hf.State().Failure)
				assert.Equal(t, int32(0), c.out.Load())
				assert.Equal(t, new(posAt(tc.lastLine)), hf.f.read().received.Load())
				chunks, lines := saved(t, reg, row)
				assert.Equal(t, web1Lines(0, tc.lastLine), lines)
				require.Len(t, chunks, 1)
				assert.False(t, chunks[0].Open)
				assert.False(t, chunks[0].AtEnd)
			})
		})
	}
}

// A follow that ends with nothing to commit pings its row, as a commit does, once its
// syncer no longer holds it: a reader waiting at the live end walks again, and its
// next demand reads past the follow.
func TestAFollowThatEndsWithNothingToCommitPingsItsRow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var moved atomic.Bool
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
			log := web1Log
			log.Previous = moved.Load()
			return log, true, nil
		}
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, locate, noGrace)
		saveUpTo(t, reg, row, 30)
		h := handleOn(t, reg, row, b)
		hf := followOn(t, h, nil)
		tick()
		rx, err := file.ListenForStreamChanges(row)
		require.NoError(t, err)
		defer rx.Close()

		moved.Store(true)
		b.Restart()
		tick()

		require.True(t, ended(hf))
		assert.Nil(t, committed(hf), "nothing committed")
		ping, err := rx.TryRecv()
		require.NoError(t, err, "no ping")
		assert.Equal(t, row, ping.Key)
		assert.Nil(t, followOf(h))
	})
}

// A follow's GET that ends clean while its container runs is a failure, tried again.
func TestAFollowWhoseGETEndsWhileItsContainerRunsTriesAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		b.End()
		synctest.Wait()

		assert.ErrorIs(t, hf.State().Failure, errFollowEnded)
		time.Sleep(noGrace.Retry)
		synctest.Wait()
		assert.Len(t, b.Requests(), 2)
		assert.False(t, ended(hf))
	})
}

// The node restarted the container before the mirror showed it: the follow's next GET
// of the current log is the next instance's, and the previous log holds the line it
// went on from. It hands nothing, and tries again until the mirror shows the restart.
func TestAFollowOfARestartTheMirrorDoesNotShowHandsNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		tick()
		require.Equal(t, new(posAt(30)), committed(hf))

		b.Restart(web1Text(40))
		synctest.Wait()
		time.Sleep(noGrace.Retry)
		tick()

		assert.ErrorIs(t, hf.State().Failure, errRestartUnseen)
		assert.Equal(t, new(posAt(30)), committed(hf))
		assert.False(t, ended(hf))
	})
}

// A follow whose look for a restart failed and told nothing hands nothing, and tries
// again.
func TestAFollowWhoseLookForARestartCannotTellHandsNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		tick()

		b.Script(logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 503, Message: "unavailable"}})
		b.Restart(web1Text(40))
		synctest.Wait()
		time.Sleep(noGrace.Retry)
		tick()

		assert.ErrorContains(t, hf.State().Failure, "unavailable")
		assert.Equal(t, new(posAt(30)), committed(hf))
		assert.False(t, ended(hf))
	})
}

// A follow's look for a restart met another server while the follow's GET, whose close
// is held, stays open. Its holder learns what the follow ends by at once, before the
// follow has ended.
func TestAFollowWhoseLookMetAnotherServerTellsItsHolderBeforeItsGETCloses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		started := web1Log
		started.StartedAt = posAt(0).TS
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) { return started, true, nil }
		b := backendUpTo(9)
		var move kubelet.ServerMove
		closing := make(chan struct{})
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			if q.Get("previous") == "true" {
				err := fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch)
				move.Note(err)
				return nil, err
			}
			body, err := b.Get(ctx, path, q)
			if err != nil {
				return nil, err
			}
			return heldClose{body, closing}, nil
		}
		open := func(context.Context) (FollowClaim, error) {
			return FollowClaim{Backend: kubelet.New(get), Move: &move, Release: func() {}}, nil
		}
		file, row := testFile(t, noJanitor)
		reg := NewRegistry(file, locate, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })
		letClose := sync.OnceFunc(func() { close(closing) })
		t.Cleanup(letClose)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		require.False(t, ended(hf), "the follow's GET is closing")
		assert.ErrorIs(t, hf.State().EndedBy, cluster.ErrIdentityMismatch)

		letClose()
		synctest.Wait()
		assert.True(t, ended(hf))
		assert.ErrorIs(t, hf.State().EndedBy, cluster.ErrIdentityMismatch)
	})
}

// A follow whose look for a restart the cluster refused ends refused, as one whose own
// GET was.
func TestAFollowWhoseLookForARestartIsDeniedEndsRefused(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		tick()

		b.Script(logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 403, Message: "forbidden"}})
		b.Restart(web1Text(40))
		synctest.Wait()
		time.Sleep(noGrace.Retry)
		tick()

		assert.True(t, ended(hf))
		assert.Equal(t, new(posAt(30)), committed(hf))
	})
}

// A follow's look for a restart fails once the previous log, which answered, has sent
// nothing for the timing's StallWait: it does not hold the follow for good.
func TestAFollowsLookForARestartFailsOnceItsLogStalls(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(9)
		b.Restart(web1Text(12))
		log := web1Log
		log.StartedAt = posAt(0).TS
		start := time.Now()

		_, err := restartedFrom(t.Context(), kubelet.New(stallAfter(b.Get, 0)), log, place{}, Timing{StallWait: 3 * time.Second})

		require.ErrorIs(t, err, kubelet.ErrStalled)
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

// A follow let go while it looks for a restart ends, and hands nothing.
func TestAFollowLetGoWhileItLooksForARestartEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		h := handleOn(t, reg, row, b)
		hf := followOn(t, h, nil)
		tick()

		b.Script(logstest.Answer{}, logstest.Answer{Hold: make(chan struct{})})
		b.Restart(web1Text(40))
		synctest.Wait()
		time.Sleep(noGrace.Retry)
		synctest.Wait()
		require.Len(t, b.Requests(), 3, "the look is held")
		hf.Release()
		tick()

		assert.Nil(t, followOf(h))
		_, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 30), lines)
	})
}

// A fatal failure of the read of the previous log, which the follow makes to look for
// a restart the mirror does not show, ends the follow by it.
func TestAFollowWhoseLookForARestartFailsFatallyEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		tick()

		b.Script(logstest.Answer{}, logstest.Answer{Deny: &logstest.Denial{Code: 401, Message: "Unauthorized"}})
		b.Restart(web1Text(40))
		synctest.Wait()
		time.Sleep(noGrace.Retry)
		tick()

		require.True(t, ended(hf))
		assert.ErrorContains(t, hf.State().EndedBy, "Unauthorized")
		assert.Equal(t, new(posAt(30)), committed(hf))
	})
}

// A locate that fails, before the GET or before a write, fails the try: the follow
// tries again from the last line it saved, holding no line meanwhile.
func TestAFollowWhoseLocateFailsTriesAgain(t *testing.T) {
	t.Parallel()
	for name, failing := range map[string]int32{"before its GET": 1, "before a write": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
					if calls.Add(1) == failing {
						return kubelet.Log{}, false, errors.New("the mirror is closed")
					}
					return web1Log, true, nil
				}
				b := backendUpTo(30)
				file, row := testFile(t, noJanitor)
				reg, _ := followRegistry(t, file, b, locate, noGrace)
				saveUpTo(t, reg, row, 30)
				hf := followOn(t, handleOn(t, reg, row, b), nil)
				b.Add(web1Text(31))
				synctest.Wait()

				assert.ErrorContains(t, hf.State().Failure, "the mirror is closed")
				assert.Nil(t, hf.f.read().received.Load())
				time.Sleep(noGrace.Retry)
				tick()

				assert.Equal(t, new(posAt(31)), committed(hf))
				_, lines := saved(t, reg, row)
				assert.Equal(t, web1Lines(0, 31), lines)
			})
		})
	}
}

// A follow that cannot join the line it went on from, gone from the log or another
// line in its place, leaves that line's moment to a demand: its lines go from the next
// second on, in a chunk linked to nothing, and its start is the moment's end.
func TestAFollowThatCannotJoinLeavesTheMomentToADemand(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(b *logstest.Backend){
		"rotated away": func(b *logstest.Backend) {
			b.Clear()
			b.Add(web1Text(31))
		},
		"another line": func(b *logstest.Backend) {
			b.Clear()
			b.Add(at(30*time.Second).Format(logline.KubeletTimeFormat)+" other", web1Text(31))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := backendUpTo(30)
				change(b)
				file, row := testFile(t, noJanitor)
				reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
				saveUpTo(t, reg, row, 30)

				hf := followOn(t, handleOn(t, reg, row, b), nil)
				tick()

				assert.Equal(t, &logstore.Pos{TS: posAt(30).TS, Ord: math.MaxInt}, hf.f.read().start)
				chunks, lines := saved(t, reg, row)
				assert.Equal(t, web1Lines(0, 31), lines)
				require.Len(t, chunks, 2)
				assert.Equal(t, posAt(30), chunks[0].To)
				assert.Equal(t, posAt(31), chunks[1].From)
				assert.Nil(t, chunks[1].Prev)
			})
		})
	}
}

// lockFile takes the write lock of the log file under dir, so its writer waits, and
// returns what gives the lock back.
func lockFile(t *testing.T, dir string) (unlock func()) {
	t.Helper()
	lock, err := sqlitepool.OpenWriter(filepath.Join(dir, "1.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Close() })
	tx, err := lock.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	return func() { require.NoError(t, tx.Rollback()) }
}

// A follow whose batch the file's writer cannot take within WriteWait drops it, its
// GET over. It keeps its stretch until the writer has saved the batches it took, then
// closes its chunk at the last of them and reads again from now, in a chunk of its
// own. It runs on the real clock: the writer waits on SQLite's lock, which no bubble
// sees.
func TestAFollowTheWriterCannotKeepUpWithReadsFromNow(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.WriteQueue, ret.WriteWait = 1, 10*time.Millisecond
	dir := t.TempDir()
	files := logstore.NewManager(dir, ret)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, row := web1File(t, files)
	b := backendUpTo(30)
	reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
	saveUpTo(t, reg, row, 30)
	hf := followOn(t, handleOn(t, reg, row, b), nil)
	awaitState(t, hf, func(st FollowState) bool { return st.Connected })
	unlock := lockFile(t, dir)

	// The writer waits on the lock with the first batch and holds the second in its
	// queue; a later one is not taken. Each line is a batch: the next is added once the
	// follow has received it, or has fallen behind.
	behind := func() bool { return !hf.State().Connected }
	for n := 31; !behind(); n++ {
		require.Less(t, n, 40, "the follow falls behind within a few batches")
		b.Add(web1Text(n))
		require.Eventually(t, func() bool {
			r := hf.f.read().received.Load()
			return behind() || r != nil && *r == posAt(n)
		}, testutil.Timeout, time.Millisecond)
	}
	// The stretch past 10:00:30 is the follow's while the writer holds its batches.
	assert.Equal(t, new(posAt(30)), hf.f.read().start)
	assert.Len(t, b.Requests(), 1)
	unlock()
	late := time.Now().Add(time.Second).Truncate(time.Second)
	b.Add(late.UTC().Format(logline.KubeletTimeFormat) + " late")

	require.Eventually(t, func() bool { return *hf.f.read().start != posAt(30) && committed(hf) != nil }, testutil.Timeout, time.Millisecond)
	require.Len(t, b.Requests(), 2)
	// The new read starts past the moment it fell behind at.
	start := hf.f.read().start
	assert.Equal(t, time.Unix(0, start.TS+1).UTC().Truncate(time.Second).Format(time.RFC3339), b.Requests()[1].Get("sinceTime"))
	chunks, lines := saved(t, reg, row)
	require.Len(t, chunks, 2)
	assert.False(t, chunks[0].Open, "the old chunk is closed")
	assert.Equal(t, chunks[0].To, lines[len(lines)-2].Pos, "at the last line saved")
	assert.Equal(t, logstore.Pos{TS: late.UnixNano()}, chunks[1].From)
	assert.Nil(t, chunks[1].Prev)
}

// The registry's close ends a follow that waits for its writer to save the batches it
// took: the wait gives up WriteGrace after the close, and the follow ends with its
// read as it was. It runs on the real clock, as the lock is SQLite's.
func TestTheRegistrysCloseEndsAFollowWaitingOnItsWriter(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.WriteQueue, ret.WriteWait = 1, 10*time.Millisecond
	dir := t.TempDir()
	files := logstore.NewManager(dir, ret)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, row := web1File(t, files)
	b := backendUpTo(30)
	timing := noGrace
	timing.WriteGrace = time.Millisecond
	reg, c := followRegistry(t, file, b, servesWeb1, timing)
	saveUpTo(t, reg, row, 30)
	hf := followOn(t, handleOn(t, reg, row, b), nil)
	awaitState(t, hf, func(st FollowState) bool { return st.Connected })
	unlock := lockFile(t, dir)
	for n := 31; hf.State().Connected; n++ {
		require.Less(t, n, 40, "the follow falls behind within a few batches")
		b.Add(web1Text(n))
		require.Eventually(t, func() bool {
			r := hf.f.read().received.Load()
			return !hf.State().Connected || r != nil && *r == posAt(n)
		}, testutil.Timeout, time.Millisecond)
	}

	closed := make(chan struct{})
	go func() {
		_ = reg.Close()
		close(closed)
	}()

	testutil.Wait(t, hf.f.done, "the follow's end")
	assert.Equal(t, new(posAt(30)), hf.f.read().start)
	assert.Equal(t, int32(0), c.out.Load())
	unlock()
	testutil.Wait(t, closed, "the registry's close")
}

// awaitState waits until the follow's state passes ok.
func awaitState(t *testing.T, hf *Following, ok func(FollowState) bool) {
	t.Helper()
	for {
		// Taken before the state is read, so no change between the two is missed.
		changed := hf.Changed()
		st := hf.State()
		if ok(st) {
			return
		}
		// An ended follow's Changed stays closed, and its state changes no more.
		require.False(t, st.Ended, "the follow ended in %+v", st)
		testutil.Wait(t, changed, "the follow's next change")
	}
}

// The last holder's release waits for the writer to save what the follow handed it,
// however long past WriteGrace: until then a demand would read the stretch from the
// kubelet beside the writer. It runs on the real clock, as the lock is SQLite's.
func TestTheLastReleaseWaitsForTheWriter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := logstore.NewManager(dir, noJanitor)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, row := web1File(t, files)
	b := backendUpTo(30)
	timing := noGrace
	timing.WriteGrace = time.Millisecond
	reg, _ := followRegistry(t, file, b, servesWeb1, timing)
	saveUpTo(t, reg, row, 30)
	h := handleOn(t, reg, row, b)
	hf, err := h.Follow(t.Context(), nil)
	require.NoError(t, err)
	awaitState(t, hf, func(st FollowState) bool { return st.Connected })
	unlock := lockFile(t, dir)
	b.Add(web1Text(31))
	require.Eventually(t, func() bool { return hf.f.read().received.Load() != nil }, testutil.Timeout, time.Millisecond)

	released := make(chan struct{})
	go func() {
		hf.Release()
		close(released)
	}()
	select {
	case <-released:
		t.Error("the release returned with a batch unsaved")
	// A negative assertion's bounded wait: the release stays silent past WriteGrace
	// while the writer holds the batch.
	case <-time.After(50 * time.Millisecond):
	}
	assert.Same(t, hf.f, followOf(h), "the stretch is the follow's still")
	unlock()

	testutil.Wait(t, released, "the release")
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(0, 31), lines)
}

// The last holder's release ends the follow: its chunk is closed, its claim given
// back, and its syncer ends with its last handle. A second release does nothing, and
// a handle that held the follow twice holds it until its second release.
func TestTheLastReleaseEndsTheFollow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, noGrace)
		saveUpTo(t, reg, row, 30)
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get)})
		require.NoError(t, err)
		first, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		second, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		b.Add(web1Text(31))
		tick()
		h.Release()

		first.Release()
		first.Release()
		require.False(t, ended(second), "a holder remains")
		assert.True(t, h.holds(second.f), "the handle holds the follow still")
		second.Release()

		require.True(t, ended(second))
		assert.Equal(t, int32(0), c.out.Load())
		chunks, _ := saved(t, reg, row)
		require.Len(t, chunks, 1)
		assert.False(t, chunks[0].Open)
		synctest.Wait()
		testutil.Wait(t, h.s.done, "the syncer's end")
	})
}

// A follow started once the last holder has let go goes on from the last line that
// follow received, in its chunk: the release waits for the chunk's close.
func TestAFollowStartedAfterTheLastReleaseGoesOnInItsChunk(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		saveUpTo(t, reg, row, 30)
		h := handleOn(t, reg, row, b)
		first, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		b.Add(web1Text(31))
		// The follow hands the line to the writer, whose tick has not come.
		synctest.Wait()
		require.Nil(t, committed(first))

		first.Release()
		followOn(t, h, nil)
		b.Add(web1Text(32))
		tick()

		require.Len(t, b.Requests(), 2)
		assert.Equal(t, "2026-10-18T10:00:31Z", b.Requests()[1].Get("sinceTime"))
		chunks, lines := saved(t, reg, row)
		assert.Equal(t, web1Lines(0, 32), lines)
		assert.Len(t, chunks, 1)
	})
}

// A follow that ended is the syncer's no longer: the next caller starts another, which
// the ended one's release leaves running.
func TestACallerOfAnEndedFollowStartsAnother(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		b.Script(logstest.Answer{Deny: &logstest.Denial{Code: http.StatusUnauthorized, Message: "Unauthorized"}})
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, noGrace)
		h := handleOn(t, reg, row, b)
		old := followOn(t, h, nil)
		synctest.Wait()
		require.True(t, ended(old))
		require.Nil(t, followOf(h))

		next := followOn(t, h, nil)
		synctest.Wait()

		assert.NotSame(t, old.f, next.f)
		assert.Len(t, b.Requests(), 2)
		old.Release()
		assert.False(t, ended(next), "the old follow's release leaves the new one")
		assert.Equal(t, int32(2), c.taken.Load())
	})
}

// The registry's close ends a follow, its chunk closed.
func TestTheRegistrysCloseEndsAFollow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, noGrace)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		require.NoError(t, reg.Close())

		assert.True(t, ended(hf))
		assert.Equal(t, int32(0), c.out.Load())
	})
}

// The registry's close, or its file's, ends a follow in its grace at once, its timer
// with it: the registry's close does not wait for the grace to run out.
func TestTheRegistrysCloseEndsAFollowInItsGrace(t *testing.T) {
	t.Parallel()
	for name, closeUnder := range map[string]func(*testing.T, *logstore.Manager, *Registry){
		"registry": func(t *testing.T, _ *logstore.Manager, reg *Registry) { require.NoError(t, reg.Close()) },
		"file":     func(t *testing.T, files *logstore.Manager, _ *Registry) { require.NoError(t, files.Clear(1)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				files := testFiles(t, noJanitor)
				file, row := web1File(t, files)
				b := backendUpTo(30)
				reg, c := followRegistry(t, file, b, servesWeb1, DefaultTiming)
				hf, err := handleOn(t, reg, row, b).Follow(t.Context(), nil)
				require.NoError(t, err)
				synctest.Wait()
				hf.Release()
				synctest.Wait()
				require.False(t, ended(hf), "in its grace")
				start := time.Now()

				closeUnder(t, files, reg)
				synctest.Wait()

				assert.True(t, ended(hf))
				assert.Equal(t, int32(0), c.out.Load())
				require.NoError(t, reg.Close())
				assert.Less(t, time.Since(start), DefaultTiming.Grace)
			})
		})
	}
}

// A grace that runs out as the registry closes is the close's to wait for: its end
// waits for the follow's turn, and returns once the close has ended the follow.
func TestTheRegistrysCloseOverlapsAGraceThatRanOut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, DefaultTiming)
		h := handleOn(t, reg, row, b)
		hf, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		synctest.Wait()
		// The grace's end finds the follow's turn taken.
		h.s.followTurn <- struct{}{}
		hf.Release()
		time.Sleep(DefaultTiming.Grace)
		synctest.Wait()
		require.False(t, ended(hf), "its end waits for the turn")

		require.NoError(t, reg.Close())

		assert.True(t, ended(hf))
		assert.Equal(t, int32(0), c.out.Load())
		<-h.s.followTurn
	})
}

// The registry's close waits for a grace's end that is still running, though the
// follow it stopped is done.
func TestTheRegistrysCloseWaitsForAGracesEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, DefaultTiming)
		hf, err := handleOn(t, reg, row, b).Follow(t.Context(), nil)
		require.NoError(t, err)
		synctest.Wait()
		// The grace's end stalls once it has stopped the follow.
		stalled := make(chan struct{})
		letEnd := sync.OnceFunc(func() { close(stalled) })
		t.Cleanup(letEnd)
		stop := hf.f.stop
		hf.f.stop = func() {
			stop()
			<-stalled
		}
		hf.Release()
		time.Sleep(DefaultTiming.Grace)
		synctest.Wait()
		require.True(t, ended(hf))

		closed := make(chan error, 1)
		go func() { closed <- reg.Close() }()
		synctest.Wait()

		require.Empty(t, closed, "the close waits for the grace's end")
		letEnd()
		require.NoError(t, <-closed)
	})
}

// A grace below zero ends the follow in its last release, as zero does.
func TestAGraceBelowZeroEndsTheFollowInItsLastRelease(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		timing := DefaultTiming
		timing.Grace = -time.Second
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, timing)
		hf, err := handleOn(t, reg, row, b).Follow(t.Context(), nil)
		require.NoError(t, err)
		synctest.Wait()

		hf.Release()

		assert.True(t, ended(hf))
		assert.Equal(t, int32(0), c.out.Load())
	})
}

// A follow whose GET a status under 500 failed, a 403 among them, and whose mirror
// then answers as another server, ends by the server: the status is not tried again.
func TestAFollowEndsByAServerMoveMetWhileItJudgesAStatus(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusBadRequest, http.StatusForbidden} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var located atomic.Int32
				b := backendUpTo(30)
				b.Script(logstest.Answer{Deny: &logstest.Denial{Code: code, Message: "no"}})
				file, row := testFile(t, noJanitor)
				// The second locate is the one that judges the status.
				reg, c := followRegistry(t, file, b, func(context.Context, Instance) (kubelet.Log, bool, error) {
					if located.Add(1) == 2 {
						return kubelet.Log{}, false, cluster.ErrIdentityMismatch
					}
					return web1Log, true, nil
				}, noGrace)
				saveUpTo(t, reg, row, 30)
				hf := followOn(t, handleOn(t, reg, row, b), nil)
				synctest.Wait()

				require.True(t, ended(hf))
				assert.ErrorIs(t, hf.State().EndedBy, cluster.ErrIdentityMismatch)
				assert.Equal(t, int32(0), c.out.Load())
				time.Sleep(time.Minute)
				synctest.Wait()
				assert.Len(t, b.Requests(), 1)
			})
		})
	}
}

// A follow does not start on a closed registry, nor once its close has begun while
// the start took its claim, which it gives back.
func TestAClosedRegistryStartsNoFollow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, noGrace)
		h := handleOn(t, reg, row, b)
		require.NoError(t, reg.Close())

		_, err := h.Follow(t.Context(), nil)

		assert.ErrorIs(t, err, logstore.ErrClosed)
		assert.Equal(t, int32(0), c.taken.Load())
	})
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		var reg *Registry
		var out atomic.Int32
		open := func(context.Context) (FollowClaim, error) {
			out.Add(1)
			// Close's first step, which refuses every start from then on.
			reg.mu.Lock()
			reg.cancel(errClosing)
			reg.mu.Unlock()
			return FollowClaim{Backend: kubelet.New(b.Get), Release: func() { out.Add(-1) }}, nil
		}
		reg = NewRegistry(file, servesWeb1, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get)})
		require.NoError(t, err)
		defer h.Release()

		_, err = h.Follow(t.Context(), nil)

		assert.ErrorIs(t, err, logstore.ErrClosed)
		assert.Equal(t, int32(0), out.Load())
		assert.Empty(t, b.Requests())
	})
}

// A start that cannot take the cluster's claim, or read the file, fails, sends no
// request and keeps no claim.
func TestAFollowThatCannotStartFails(t *testing.T) {
	t.Parallel()
	t.Run("claim", func(t *testing.T) {
		t.Parallel()
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		open := func(context.Context) (FollowClaim, error) {
			return FollowClaim{}, kubelet.ErrRevoked
		}
		reg := NewRegistry(file, servesWeb1, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })

		_, err := handleOn(t, reg, row, b).Follow(t.Context(), nil)

		assert.ErrorIs(t, err, kubelet.ErrRevoked)
		assert.Empty(t, b.Requests())
	})
	t.Run("file", func(t *testing.T) {
		t.Parallel()
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, noGrace)
		h := handleOn(t, reg, row, b)
		require.NoError(t, file.Close())

		_, err := h.Follow(t.Context(), nil)

		assert.ErrorIs(t, err, logstore.ErrClosed)
		assert.Equal(t, int32(0), c.out.Load())
	})
}

// A follow starts at the newest saved line though a holder's edge lies below it, so
// it reads nothing the file holds.
func TestAFollowStartsAtTheNewestSavedLinePastItsEdge(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		_, err := reg.file.Write(t.Context(), []logstore.Fill{
			{Stream: row, Lines: web1Lines(20, 30)},
			{Stream: row, Lines: web1Lines(0, 10), AtBeginning: true},
		})
		require.NoError(t, err)

		hf := followOn(t, handleOn(t, reg, row, b), &Edge{At: posAt(15), Message: "line 15"})
		synctest.Wait()

		assert.Equal(t, "2026-10-18T10:00:30Z", b.Requests()[0].Get("sinceTime"))
		assert.Equal(t, new(posAt(30)), hf.f.read().start)
	})
}

// A follow of an instance no request serves ends at once, with no request.
func TestAFollowOfAnUnservedInstanceEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		unserved := func(context.Context, Instance) (kubelet.Log, bool, error) { return kubelet.Log{}, false, nil }
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, unserved, noGrace)

		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		assert.True(t, ended(hf))
		assert.Empty(t, b.Requests())
	})
}

// A locate that fails once the GET has ended clean fails the try.
func TestAFollowWhoseLocateFailsAfterItsGETEndsTriesAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
			if calls.Add(1) == 2 {
				return kubelet.Log{}, false, errors.New("the mirror is closed")
			}
			return web1Log, true, nil
		}
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, locate, noGrace)
		saveUpTo(t, reg, row, 30)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()

		b.End()
		synctest.Wait()

		assert.ErrorContains(t, hf.State().Failure, "the mirror is closed")
		time.Sleep(noGrace.Retry)
		synctest.Wait()
		assert.Len(t, b.Requests(), 2)
	})
}

// refuseLines makes the log file under dir refuse every line written to it, and
// returns what lets it take them again.
func refuseLines(t *testing.T, dir string) (allow func()) {
	t.Helper()
	db, err := sqlitepool.OpenWriter(filepath.Join(dir, "1.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.ExecContext(t.Context(), `CREATE TRIGGER refuse_lines BEFORE INSERT ON lines BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	return func() {
		_, err := db.ExecContext(t.Context(), `DROP TRIGGER refuse_lines`)
		require.NoError(t, err)
	}
}

// A follow whose writer took a batch and failed to save it holds lines no commit will
// bring. With no further line from its container, it closes its chunk at the last line
// saved and reads again from now, in a chunk of its own. It is not connected until
// that GET answers. It runs on the real clock, as the writer's failure is SQLite's.
func TestAFollowWhoseWriteFailsReadsFromNow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := logstore.NewManager(dir, noJanitor)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, row := web1File(t, files)
	b := backendUpTo(30)
	answer := make(chan struct{})
	b.Script(logstest.Answer{}, logstest.Answer{Hold: answer})
	reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
	saveUpTo(t, reg, row, 30)
	allow := refuseLines(t, dir)
	hf := followOn(t, handleOn(t, reg, row, b), nil)
	first := hf.f.read()

	b.Add(web1Text(31))
	require.Eventually(t, func() bool { return len(b.Requests()) == 2 }, testutil.Timeout, time.Millisecond)

	assert.NotSame(t, first, hf.f.read())
	assert.Nil(t, hf.f.read().received.Load(), "it holds the lost line no longer")
	assert.False(t, hf.State().Connected, "the new GET has not answered")
	allow()
	close(answer)
	late := time.Now().Add(time.Second).Truncate(time.Second)
	b.Add(late.UTC().Format(logline.KubeletTimeFormat) + " late")
	require.Eventually(t, func() bool { return committed(hf) != nil && hf.State().Connected }, testutil.Timeout, time.Millisecond)
	chunks, _ := saved(t, reg, row)
	require.Len(t, chunks, 2)
	assert.False(t, chunks[0].Open)
	assert.Equal(t, posAt(30), chunks[0].To)
	assert.Equal(t, logstore.Pos{TS: late.UnixNano()}, chunks[1].From)
	assert.Nil(t, chunks[1].Prev)
}

// A locate that answers another server is a failure no try mends, wherever the follow
// locates: before its GET, before a write, once its GET has ended, and at the check a
// quiet GET makes, which would otherwise stay open. The follow reports it, ends and
// gives its claim back.
func TestAFollowWhoseLocateFailsFatallyEnds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		failing int32
		then    func(b *logstest.Backend)
	}{
		"before its GET":         {1, func(*logstest.Backend) {}},
		"before a write":         {2, func(b *logstest.Backend) { b.Add(web1Text(31)) }},
		"once its GET ended":     {2, func(b *logstest.Backend) { b.End() }},
		"while its GET is quiet": {2, func(*logstest.Backend) { time.Sleep(noGrace.Steady) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
					if calls.Add(1) >= tc.failing {
						return kubelet.Log{}, false, cluster.ErrIdentityMismatch
					}
					return web1Log, true, nil
				}
				b := backendUpTo(30)
				file, row := testFile(t, noJanitor)
				reg, c := followRegistry(t, file, b, locate, noGrace)
				saveUpTo(t, reg, row, 30)
				hf := followOn(t, handleOn(t, reg, row, b), nil)
				synctest.Wait()

				tc.then(b)
				synctest.Wait()

				require.True(t, ended(hf))
				assert.ErrorIs(t, hf.State().Failure, cluster.ErrIdentityMismatch)
				assert.Equal(t, kubelet.FailFatal, kubelet.FailureKind(hf.State().EndedBy))
				assert.Equal(t, int32(0), c.out.Load())
				asked := len(b.Requests())
				time.Sleep(time.Minute)
				synctest.Wait()
				assert.Len(t, b.Requests(), asked)
			})
		})
	}
}

// A follow whose first locate fails fatally is ending by the time its state says so:
// a caller that reads the failure joins no follow that is about to leave.
func TestAFollowWhoseFirstLocateFailsFatallyIsNotJoinedAsItEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
			return kubelet.Log{}, false, cluster.ErrIdentityMismatch
		}
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, locate, noGrace)
		held := make(chan struct{})
		letEnd := sync.OnceFunc(func() { close(held) })
		// Before the cleanups: the follow's release waits for the follow's end.
		defer letEnd()
		reg.afterFatal = func() { <-held }
		h := handleOn(t, reg, row, b)
		hf := followOn(t, h, nil)
		synctest.Wait()
		require.ErrorIs(t, hf.State().EndedBy, cluster.ErrIdentityMismatch)
		require.False(t, ended(hf), "the follow has yet to leave")

		f, stopping, err := h.s.joinFollow(t.Context())

		require.NoError(t, err)
		assert.Nil(t, f)
		assert.Equal(t, (<-chan struct{})(hf.f.done), stopping)
		letEnd()
		synctest.Wait()
		assert.True(t, ended(hf))
	})
}

// Once the registry's close has begun, a caller joins no follow: the one that runs is
// ending.
func TestAClosingRegistryJoinsNoFollow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		h := handleOn(t, reg, row, b)
		hf := followOn(t, h, nil)
		synctest.Wait()
		// Close's first step, which refuses every start and every join from then on.
		reg.mu.Lock()
		reg.cancel(errClosing)
		reg.mu.Unlock()

		_, err := h.Follow(t.Context(), nil)

		assert.ErrorIs(t, err, logstore.ErrClosed)
		assert.Equal(t, 1, hf.f.holders)
	})
}

// A follow gives its claim back before it is done, so the last release returns with
// no claim out.
func TestAFollowGivesItsClaimBackBeforeItIsDone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		var hf *Following
		var doneFirst, givenBack atomic.Bool
		open := func(context.Context) (FollowClaim, error) {
			return FollowClaim{Backend: kubelet.New(b.Get), Release: func() {
				doneFirst.Store(ended(hf))
				givenBack.Store(true)
			}}, nil
		}
		reg := NewRegistry(file, servesWeb1, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get)})
		require.NoError(t, err)
		defer h.Release()
		hf, err = h.Follow(t.Context(), nil)
		require.NoError(t, err)
		synctest.Wait()

		hf.Release()

		assert.True(t, givenBack.Load())
		assert.False(t, doneFirst.Load())
	})
}

// bubbleFile is a log file under a directory of its own with web1 filed in it, saved
// up to 10:00:30, and a registry over it whose follows read b.
func bubbleFile(t *testing.T, b *logstest.Backend, locate Locate) (reg *Registry, row int64, dir string) {
	t.Helper()
	dir = t.TempDir()
	files := logstore.NewManager(dir, noJanitor)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, row := web1File(t, files)
	reg, _ = followRegistry(t, file, b, locate, noGrace)
	saveUpTo(t, reg, row, 30)
	return reg, row, dir
}

// A batch the writer fails while the follow waits out a failed try's backoff is cut
// from its stretch at once, with no line and no GET to say so: the follow holds it no
// longer, and a demand reads the stretch.
func TestAFollowWhoseWriteFailsDuringItsBackoffHoldsNoLine(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		// The GET sends 10:00:30, which it joins, and 10:00:31, then breaks.
		b.Script(logstest.Answer{Cut: true, After: 2})
		reg, row, dir := bubbleFile(t, b, servesWeb1)
		refuseLines(t, dir)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()
		first := hf.f.read()

		b.Add(web1Text(31))
		synctest.Wait()
		require.Equal(t, new(posAt(31)), first.received.Load(), "the writer has the line")
		require.Error(t, hf.State().Failure)
		tick()

		assert.NotSame(t, first, hf.f.read())
		assert.Nil(t, hf.f.read().received.Load())
		assert.Len(t, b.Requests(), 1, "the backoff is not over")
	})
}

// A follow whose writer fails each read from now backs off between them: the first
// reads again at once, and each one after that saved nothing waits Retry, doubled.
// Its node's clock is ahead, so each read gets the same line again.
func TestAFollowWhoseWriterKeepsFailingBacksOff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		reg, row, dir := bubbleFile(t, b, servesWeb1)
		refuseLines(t, dir)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		b.Add(web1Text(31))
		tick()
		tick()

		require.Len(t, b.Requests(), 2, "the first read from now is at once")
		for n, wait := range []time.Duration{time.Second, 2 * time.Second} {
			tick()
			require.Len(t, b.Requests(), n+2, "the wait is not over")
			assert.ErrorIs(t, hf.State().Failure, errBehind)
			time.Sleep(wait)
			synctest.Wait()
			require.Len(t, b.Requests(), n+3)
		}
	})
}

// A follow whose writer fails a batch reads on from no lower than the last line it
// saved, though its node's clock is ahead of now: a demand past that line is never
// answered at a start below it.
func TestAFollowReadsFromNowNoLowerThanItSaved(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		reg, row, dir := bubbleFile(t, b, servesWeb1)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		b.Add(web1Text(31))
		tick()
		require.Equal(t, new(posAt(31)), committed(hf))

		refuseLines(t, dir)
		b.Add(web1Text(32))
		tick()
		tick()

		require.Less(t, time.Now().UnixNano(), posAt(31).TS, "the bubble's clock is behind the log's")
		assert.Equal(t, new(posAt(31)), hf.f.read().start)
		assert.Nil(t, committed(hf))
	})
}

// A follow whose GET has ended clean is not connected while it asks the mirror
// whether its instance runs on.
func TestAFollowIsNotConnectedOnceItsGETHasEnded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		answer := make(chan struct{})
		locate := func(ctx context.Context, _ Instance) (kubelet.Log, bool, error) {
			if calls.Add(1) == 2 {
				select {
				case <-answer:
				case <-ctx.Done():
				}
			}
			return web1Log, true, nil
		}
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, locate, noGrace)
		saveUpTo(t, reg, row, 30)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		synctest.Wait()
		require.True(t, hf.State().Connected)

		b.End()
		synctest.Wait()

		assert.Equal(t, FollowState{}, hf.State())
		close(answer)
		synctest.Wait()
		assert.ErrorIs(t, hf.State().Failure, errFollowEnded)
	})
}

// A follow asked for while the queue serves a fill starts once the fill has ended, at
// the last line the fill saved: the fill sampled the follow's stretch with no follow,
// and a follow published beside it would save lines the fill then reads again. A start
// whose context ends meanwhile gives its claim back.
func TestAFollowStartsOnceTheFillBeforeItHasEnded(t *testing.T) {
	t.Parallel()
	b := backendUpTo(30)
	answer := make(chan struct{})
	b.Script(logstest.Answer{Hold: answer})
	file, row := testFile(t, noJanitor)
	// claimed runs as a start takes its claim, which is before it waits for its turn.
	var out atomic.Int32
	claimed := func() {}
	open := func(context.Context) (FollowClaim, error) {
		out.Add(1)
		claimed()
		return FollowClaim{Backend: kubelet.New(b.Get), Release: func() { out.Add(-1) }}, nil
	}
	reg := NewRegistry(file, servesWeb1, open, noGrace)
	t.Cleanup(func() { _ = reg.Close() })
	h := handleOn(t, reg, row, b)
	fill := covering(t.Context(), h, Demand{At: logstore.Oldest, Want: 100, Keep: keepAll})
	require.Eventually(t, func() bool { return len(b.Requests()) == 1 }, testutil.Timeout, time.Millisecond)

	ctx, cancel := context.WithCancel(t.Context())
	claimed = cancel
	_, err := h.Follow(ctx, nil)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, int32(0), out.Load())
	claimed = func() {}

	starts := followAsync(t.Context(), h)
	select {
	case s := <-starts:
		t.Fatalf("the follow started beside the fill: %+v", s)
	// A bounded wait for a negative: the start must wait for the fill.
	case <-time.After(50 * time.Millisecond):
	}
	close(answer)

	require.NoError(t, testutil.Recv(t, fill, "the fill's end").err)
	s := testutil.Recv(t, starts, "the follow's start")
	require.NoError(t, s.err)
	t.Cleanup(s.hf.Release)
	assert.Equal(t, new(posAt(30)), s.hf.f.read().start)
}

// lateCancel is a context that has ended and whose Done has not closed yet: a caller
// whose cancel lands as it takes its turn.
type lateCancel struct{ context.Context }

func (lateCancel) Done() <-chan struct{} { return nil }
func (lateCancel) Err() error            { return context.Canceled }

// A caller whose context ends while it waits its turn to start or join a follow, or
// as it takes the turn, gets its context's error and no hold: the follow ends with
// its one holder's release.
func TestACallerThatGaveUpTakesNoHoldOnAFollow(t *testing.T) {
	t.Parallel()
	b := backendUpTo(30)
	file, row := testFile(t, noJanitor)
	reg, c := followRegistry(t, file, b, servesWeb1, noGrace)
	h := handleOn(t, reg, row, b)
	hf := followOn(t, h, nil)

	h.s.followTurn <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := h.Follow(ctx, nil)
	<-h.s.followTurn
	assert.ErrorIs(t, err, context.Canceled)
	_, err = h.Follow(lateCancel{t.Context()}, nil)
	assert.ErrorIs(t, err, context.Canceled)

	hf.Release()
	assert.True(t, ended(hf))
	assert.Equal(t, int32(0), c.out.Load())
}

// A follow that ends says so in its state, and its Changed stays closed: a holder
// that takes Changed after the end waits on nothing.
func TestAnEndedFollowSaysSoAndWakesAtOnce(t *testing.T) {
	t.Parallel()
	b := backendUpTo(30)
	file, row := testFile(t, noJanitor)
	reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
	hf := followOn(t, handleOn(t, reg, row, b), nil)
	require.False(t, hf.State().Ended)

	hf.Release()

	assert.True(t, hf.State().Ended)
	testutil.Wait(t, hf.Changed(), "the ended follow's wake")
}

// A follow whose GETs each hand the writer a line and then break, and whose writer
// fails every one, backs off as its writer's failures grow: a GET that handed a line
// clears the GET's own backoff, and would otherwise read again every Retry.
func TestAFollowWhoseGETsBreakAndWriterFailsBacksOff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		// Each GET sends what the log holds and breaks at the next line. The first also
		// sends 10:00:30, which it joins.
		b.Script(logstest.Answer{Cut: true, After: 3}, logstest.Answer{Cut: true, After: 3},
			logstest.Answer{Cut: true, After: 4}, logstest.Answer{Cut: true, After: 5}, logstest.Answer{Cut: true, After: 6})
		reg, row, dir := bubbleFile(t, b, servesWeb1)
		refuseLines(t, dir)
		followOn(t, handleOn(t, reg, row, b), nil)
		b.Add(web1Text(31))

		var waits []time.Duration
		for k := range 5 {
			synctest.Wait()
			b.Add(web1Text(32 + k))
			broke := time.Now()
			for n := len(b.Requests()); len(b.Requests()) == n; {
				time.Sleep(50 * time.Millisecond)
				synctest.Wait()
			}
			waits = append(waits, time.Since(broke).Truncate(time.Second))
		}

		assert.Equal(t, []time.Duration{time.Second, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}, waits)
	})
}

// A read from now that saved a line before its writer failed starts the writer's
// backoff again: the read from now after it is at once.
func TestAFollowWhoseWriterSavedALineReadsFromNowAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		reg, row, dir := bubbleFile(t, b, servesWeb1)
		allow := refuseLines(t, dir)
		hf := followOn(t, handleOn(t, reg, row, b), nil)
		b.Add(web1Text(31))
		tick()
		tick()
		tick()
		require.Len(t, b.Requests(), 2, "the second read from now waits")
		allow()
		time.Sleep(time.Second)
		tick()
		require.Len(t, b.Requests(), 3)
		require.NotNil(t, committed(hf), "the read saved its line")
		refuseLines(t, dir)
		b.Add(web1Text(32))
		tick()
		tick()

		assert.Len(t, b.Requests(), 4)
	})
}

// A handle that holds a follow twice holds it until both are released: the first
// release ends nothing, and the handle's demands still get the holder's answers.
func TestAHandleHoldsAFollowUntilEachOfItsHoldsIsReleased(t *testing.T) {
	t.Parallel()
	b := backendUpTo(30)
	file, row := testFile(t, noJanitor)
	reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
	h := handleOn(t, reg, row, b)
	first, second := followOn(t, h, nil), followOn(t, h, nil)
	require.Same(t, first.f, second.f)

	first.Release()
	assert.True(t, h.holds(second.f))
	assert.False(t, ended(second))

	second.Release()
	assert.False(t, h.holds(second.f))
	assert.True(t, ended(second))
}

// A start whose caller gives up as it takes its claim publishes no follow and keeps
// no claim.
func TestAStartWhoseCallerGaveUpPublishesNoFollow(t *testing.T) {
	t.Parallel()
	b := backendUpTo(30)
	file, row := testFile(t, noJanitor)
	ctx, cancel := context.WithCancel(t.Context())
	var out atomic.Int32
	open := func(context.Context) (FollowClaim, error) {
		out.Add(1)
		cancel()
		return FollowClaim{Backend: kubelet.New(b.Get), Release: func() { out.Add(-1) }}, nil
	}
	reg := NewRegistry(file, servesWeb1, open, noGrace)
	t.Cleanup(func() { _ = reg.Close() })
	h := handleOn(t, reg, row, b)

	_, err := h.Follow(ctx, nil)

	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, followOf(h))
	assert.Equal(t, int32(0), out.Load())
	assert.Empty(t, b.Requests())
}

// A follow whose last holder lets go reads on for the grace. A holder that comes back
// inside it joins that follow, and the kubelet sees no new GET. The grace runs afresh
// from that holder's release, and once it is over the follow ends, its chunk closed
// and its claim given back. A holder that comes back after it starts a new follow
// (cases 2 and 3).
func TestAFollowOutlivesItsLastHolderByTheGrace(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		grace := DefaultTiming.Grace
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, servesWeb1, DefaultTiming)
		saveUpTo(t, reg, row, 30)
		h := handleOn(t, reg, row, b)
		first, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		tick()

		first.Release()
		time.Sleep(grace - time.Second)
		b.Add(web1Text(31))
		tick()
		require.False(t, ended(first), "inside the grace")
		assert.Equal(t, new(posAt(31)), committed(first), "it reads on with no holder")
		back := followOn(t, h, nil)
		assert.Same(t, first.f, back.f)
		assert.Len(t, b.Requests(), 1)
		assert.Equal(t, int32(1), c.taken.Load())
		time.Sleep(time.Second)
		synctest.Wait()
		require.False(t, ended(back), "the first grace's end finds a holder")

		back.Release()
		time.Sleep(grace - time.Second)
		synctest.Wait()
		require.False(t, ended(back), "the grace runs from the last release")
		time.Sleep(time.Second)
		synctest.Wait()
		require.True(t, ended(back))
		assert.Nil(t, followOf(h))
		assert.Equal(t, int32(0), c.out.Load())
		chunks, _ := saved(t, reg, row)
		require.Len(t, chunks, 1)
		assert.False(t, chunks[0].Open)

		again := followOn(t, h, nil)
		synctest.Wait()
		assert.NotSame(t, first.f, again.f)
		assert.Len(t, b.Requests(), 2)
		assert.Equal(t, int32(2), c.taken.Load())
	})
}

// A holder that comes back and lets go while the grace's end waits for the follow's
// turn gets a grace of its own, as does one after it: the follow ends a whole grace
// after the last release.
func TestAGraceThatEndsBehindANewerReleaseKeepsTheFollow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		grace := DefaultTiming.Grace
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, DefaultTiming)
		saveUpTo(t, reg, row, 30)
		h := handleOn(t, reg, row, b)
		first, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		tick()
		first.Release()

		// The turn is taken, as by a start, so the grace's end waits for it.
		h.s.followTurn <- struct{}{}
		time.Sleep(grace)
		synctest.Wait()
		var back *Following
		for range 2 {
			f, stopping, err := h.s.joinFollow(t.Context())
			require.NoError(t, err)
			require.Nil(t, stopping)
			require.Same(t, first.f, f)
			h.holdFollow(f, 1)
			back = &Following{f: f, h: h}
			back.Release()
		}
		<-h.s.followTurn
		synctest.Wait()
		require.False(t, ended(back), "the first grace's end finds a newer release")

		time.Sleep(grace - time.Second)
		synctest.Wait()
		require.False(t, ended(back), "the grace runs from the last release")
		time.Sleep(time.Second)
		synctest.Wait()
		require.True(t, ended(back))
		assert.Len(t, b.Requests(), 1)
	})
}

// A follow in its grace whose instance finishes ends and is dropped, and the next
// holder starts one afresh.
func TestAFollowThatEndsInItsGraceIsDropped(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var finished atomic.Bool
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
			log := web1Log
			log.Finished = finished.Load()
			return log, true, nil
		}
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, c := followRegistry(t, file, b, locate, DefaultTiming)
		saveUpTo(t, reg, row, 30)
		h := handleOn(t, reg, row, b)
		old, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		tick()
		old.Release()

		finished.Store(true)
		b.End()
		tick()

		require.True(t, ended(old))
		assert.Nil(t, followOf(h))
		assert.Equal(t, int32(0), c.out.Load())
		next := followOn(t, h, nil)
		synctest.Wait()
		assert.NotSame(t, old.f, next.f)
		assert.Len(t, b.Requests(), 2)
	})
}

// A follow in its grace holds its syncer, and so its row, with every handle released:
// a sweep leaves the row of a gone pod until the grace is over and the syncer has
// ended (case 4).
func TestAFollowInItsGraceHoldsItsRow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		files := testFiles(t, noJanitor)
		files.SetPodsGone(func(context.Context, int64, []string) ([]string, error) {
			return []string{web1.PodUID}, nil
		})
		file, row := web1File(t, files)
		b := backendUpTo(-1)
		reg, _ := followRegistry(t, file, b, servesWeb1, DefaultTiming)
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get)})
		require.NoError(t, err)
		hf, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		synctest.Wait()
		h.Release()
		hf.Release()
		// gone is whether a sweep leaves no row: the file skips a fill for it.
		gone := func() bool {
			synctest.Wait()
			require.NoError(t, file.Sweep(t.Context()))
			w, err := file.Write(t.Context(), []logstore.Fill{{Stream: row}})
			require.NoError(t, err)
			return len(w.Skipped) > 0
		}

		time.Sleep(DefaultTiming.Grace - time.Second)
		assert.False(t, gone(), "inside the grace")
		time.Sleep(time.Second)
		synctest.Wait()
		testutil.Wait(t, h.s.done, "the syncer's end")
		assert.True(t, gone(), "once the syncer has ended")
	})
}

// A follow in its grace that the file's writer falls behind ends, where a held one
// reads again from now. The lock that stalls the writer is SQLite's, so the test runs
// on the real clock.
func TestAFollowInItsGraceThatFallsBehindEnds(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.WriteQueue, ret.WriteWait = 1, 10*time.Millisecond
	dir := t.TempDir()
	files := logstore.NewManager(dir, ret)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, row := web1File(t, files)
	b := backendUpTo(30)
	reg, c := followRegistry(t, file, b, servesWeb1, DefaultTiming)
	saveUpTo(t, reg, row, 30)
	h := handleOn(t, reg, row, b)
	hf, err := h.Follow(t.Context(), nil)
	require.NoError(t, err)
	awaitState(t, hf, func(st FollowState) bool { return st.Connected })
	hf.Release()
	unlock := lockFile(t, dir)
	for n := 31; hf.State().Connected; n++ {
		require.Less(t, n, 40, "the follow falls behind within a few batches")
		b.Add(web1Text(n))
		require.Eventually(t, func() bool {
			r := hf.f.read().received.Load()
			return !hf.State().Connected || r != nil && *r == posAt(n)
		}, testutil.Timeout, time.Millisecond)
	}
	unlock()

	testutil.Wait(t, hf.f.done, "the follow's end")
	assert.Len(t, b.Requests(), 1, "no read from now")
	assert.Nil(t, followOf(h))
	assert.Equal(t, int32(0), c.out.Load())
}

// A follow in its grace whose writer fails a batch while it waits out a failed try's
// backoff ends, where a held one reads again from now.
func TestAFollowInItsGraceWhoseWriteFailsDuringItsBackoffEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		// The GET sends 10:00:30, which it joins, and 10:00:31, then breaks.
		b.Script(logstest.Answer{Cut: true, After: 2})
		dir := t.TempDir()
		files := logstore.NewManager(dir, noJanitor)
		t.Cleanup(func() { assert.NoError(t, files.Close()) })
		file, row := web1File(t, files)
		reg, c := followRegistry(t, file, b, servesWeb1, DefaultTiming)
		saveUpTo(t, reg, row, 30)
		refuseLines(t, dir)
		h := handleOn(t, reg, row, b)
		hf, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		synctest.Wait()
		hf.Release()

		b.Add(web1Text(31))
		synctest.Wait()
		require.Error(t, hf.State().Failure)
		tick()

		require.True(t, ended(hf))
		assert.Nil(t, followOf(h))
		assert.Len(t, b.Requests(), 1)
		assert.Equal(t, int32(0), c.out.Load())
	})
}

// A caller that comes while a follow starts waits for the start and joins it: one
// claim, one GET.
func TestACallerThatComesWhileAFollowStartsJoinsIt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		claimed := make(chan struct{})
		var taken, out atomic.Int32
		open := func(context.Context) (FollowClaim, error) {
			taken.Add(1)
			out.Add(1)
			<-claimed
			return FollowClaim{Backend: kubelet.New(b.Get), Release: func() { out.Add(-1) }}, nil
		}
		reg := NewRegistry(file, servesWeb1, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })
		h1, h2 := handleOn(t, reg, row, b), handleOn(t, reg, row, b)

		starting := followAsync(t.Context(), h1)
		synctest.Wait()
		joining := followAsync(t.Context(), h2)
		synctest.Wait()
		require.Nil(t, followOf(h1), "the start has published nothing yet")
		close(claimed)
		first, second := awaitFollow(t, starting), awaitFollow(t, joining)
		require.NoError(t, first.err)
		require.NoError(t, second.err)
		synctest.Wait()

		assert.Same(t, first.hf.f, second.hf.f)
		assert.Equal(t, int32(1), taken.Load())
		assert.Len(t, b.Requests(), 1)
		first.hf.Release()
		assert.False(t, ended(second.hf), "the joined holder holds it still")
		second.hf.Release()
		assert.True(t, ended(second.hf))
		assert.Equal(t, int32(0), out.Load())
	})
}

// A caller that comes while the last release stops a follow, with no grace, waits for
// the stop, then starts another: it takes no claim and sends no GET until the stopped
// follow has given its claim back.
func TestACallerThatComesWhileAFollowStopsStartsAnotherAfterTheStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		givingBack := make(chan struct{})
		var taken, out atomic.Int32
		open := func(context.Context) (FollowClaim, error) {
			n := taken.Add(1)
			out.Add(1)
			return FollowClaim{Backend: kubelet.New(b.Get), Release: func() {
				if n == 1 {
					<-givingBack
				}
				out.Add(-1)
			}}, nil
		}
		reg := NewRegistry(file, servesWeb1, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })
		h := handleOn(t, reg, row, b)
		old, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		synctest.Wait()

		released := make(chan struct{})
		go func() {
			old.Release()
			close(released)
		}()
		synctest.Wait()
		next := followAsync(t.Context(), h)
		synctest.Wait()
		assert.Equal(t, int32(1), taken.Load(), "no claim taken while the follow stops")
		assert.Len(t, b.Requests(), 1)
		close(givingBack)
		testutil.Wait(t, released, "the release")
		r := awaitFollow(t, next)
		require.NoError(t, r.err)
		t.Cleanup(r.hf.Release)
		synctest.Wait()

		assert.NotSame(t, old.f, r.hf.f)
		assert.True(t, ended(old))
		assert.Len(t, b.Requests(), 2)
		assert.Equal(t, int32(1), out.Load())
	})
}

// A caller that comes while a follow ends on its own, its instance finished, joins
// none: it waits until the follow's chunk has closed, then starts another, which
// reads on past the old one's last line. One whose context ends meanwhile gives up.
// It runs on the real clock: the writer waits on SQLite's lock, which no bubble sees.
func TestACallerThatComesWhileAFollowEndsWaitsForItsChunk(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := logstore.NewManager(dir, noJanitor)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, row := web1File(t, files)
	var finished atomic.Bool
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
		log := web1Log
		log.Finished = finished.Load()
		return log, true, nil
	}
	b := backendUpTo(30)
	reg, _ := followRegistry(t, file, b, locate, noGrace)
	saveUpTo(t, reg, row, 30)
	h := handleOn(t, reg, row, b)
	old := followOn(t, h, nil)
	awaitState(t, old, func(st FollowState) bool { return st.Connected })
	unlock := lockFile(t, dir)
	b.Add(web1Text(31))
	finished.Store(true)
	b.End()
	require.Eventually(t, func() bool {
		reg.mu.Lock()
		defer reg.mu.Unlock()
		return old.f.ending
	}, testutil.Timeout, time.Millisecond)
	require.Same(t, old.f, followOf(h), "the follow's chunk is closing")

	ctx, cancel := context.WithCancel(t.Context())
	gaveUp := followAsync(ctx, h)
	// The caller holds the turn as it waits for the stop.
	require.Eventually(t, func() bool { return len(h.s.followTurn) == 1 }, testutil.Timeout, time.Millisecond)
	cancel()
	assert.ErrorIs(t, awaitFollow(t, gaveUp).err, context.Canceled)

	next := followAsync(t.Context(), h)
	select {
	case r := <-next:
		t.Errorf("the caller got a follow before the old one's chunk closed: %v", r.err)
		if r.err == nil {
			r.hf.Release()
		}
	// A negative assertion's bounded wait: the caller stays silent while the writer
	// holds the old follow's close.
	case <-time.After(50 * time.Millisecond):
	}
	assert.Len(t, b.Requests(), 1)
	unlock()
	r := awaitFollow(t, next)
	require.NoError(t, r.err)
	t.Cleanup(r.hf.Release)

	assert.NotSame(t, old.f, r.hf.f)
	assert.True(t, ended(old))
	require.Eventually(t, func() bool { return len(b.Requests()) == 2 }, testutil.Timeout, time.Millisecond)
	assert.Equal(t, "2026-10-18T10:00:31Z", b.Requests()[1].Get("sinceTime"))
}

// heldClose is a body whose Close waits until gate closes. A read cancelled under it
// stays open, and so does the try that cancelled it.
type heldClose struct {
	io.ReadCloser
	gate <-chan struct{}
}

func (b heldClose) Close() error {
	<-b.gate
	return b.ReadCloser.Close()
}

// A caller that comes as a follow in its grace ends, its writer failed, joins none: the
// end is decided in the lock section that finds the follow unheld, so no caller takes
// a hold between the two. The caller waits for the follow's end, then starts another.
// The old GET's close is held, so the ending follow stays its syncer's meanwhile.
func TestAFollowInItsGraceThatFallsBehindIsNotJoinedAsItEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		dir := t.TempDir()
		files := logstore.NewManager(dir, noJanitor)
		t.Cleanup(func() { assert.NoError(t, files.Close()) })
		file, row := web1File(t, files)
		closing := make(chan struct{})
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			body, err := b.Get(ctx, path, q)
			if err != nil {
				return nil, err
			}
			return heldClose{body, closing}, nil
		}
		open := func(context.Context) (FollowClaim, error) {
			return FollowClaim{Backend: kubelet.New(get), Release: func() {}}, nil
		}
		reg := NewRegistry(file, servesWeb1, open, DefaultTiming)
		t.Cleanup(func() { _ = reg.Close() })
		letClose := sync.OnceFunc(func() { close(closing) })
		t.Cleanup(letClose)
		saveUpTo(t, reg, row, 30)
		refuseLines(t, dir)
		h := handleOn(t, reg, row, b)
		old, err := h.Follow(t.Context(), nil)
		require.NoError(t, err)
		synctest.Wait()
		old.Release()

		b.Add(web1Text(31))
		tick()
		require.Same(t, old.f, followOf(h), "the follow's GET is closing")
		require.False(t, ended(old))
		next := followAsync(t.Context(), h)
		synctest.Wait()
		assert.Empty(t, next, "the caller waits for the follow's end")
		letClose()
		r := awaitFollow(t, next)
		require.NoError(t, r.err)
		t.Cleanup(r.hf.Release)
		synctest.Wait()

		assert.True(t, ended(old))
		assert.NotSame(t, old.f, r.hf.f)
		assert.False(t, r.hf.State().Ended)
		assert.Len(t, b.Requests(), 2)
	})
}

// A caller that comes as a follow ends, its instance moved under a hand-over, joins
// none: the follow is marked ending where its try decides the end, before its GET has
// closed. The old GET's close is held, so the ending follow stays its syncer's
// meanwhile.
func TestAFollowWhoseInstanceMovesIsNotJoinedAsItsGETCloses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var moved atomic.Bool
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
			log := web1Log
			log.Previous = moved.Load()
			return log, true, nil
		}
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		closing := make(chan struct{})
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			body, err := b.Get(ctx, path, q)
			if err != nil {
				return nil, err
			}
			return heldClose{body, closing}, nil
		}
		open := func(context.Context) (FollowClaim, error) {
			return FollowClaim{Backend: kubelet.New(get), Release: func() {}}, nil
		}
		reg := NewRegistry(file, locate, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })
		letClose := sync.OnceFunc(func() { close(closing) })
		t.Cleanup(letClose)
		saveUpTo(t, reg, row, 30)
		h := handleOn(t, reg, row, b)
		old := followOn(t, h, nil)
		synctest.Wait()

		moved.Store(true)
		b.Add(web1Text(31))
		tick()
		require.Same(t, old.f, followOf(h), "the follow's GET is closing")
		require.False(t, ended(old))
		next := followAsync(t.Context(), h)
		synctest.Wait()
		assert.Empty(t, next, "the caller waits for the follow's end")
		letClose()
		r := awaitFollow(t, next)
		require.NoError(t, r.err)
		t.Cleanup(r.hf.Release)
		synctest.Wait()

		assert.True(t, ended(old))
		assert.NotSame(t, old.f, r.hf.f)
	})
}

// A caller that comes as a follow ends, a hand-over's locate failed fatally, joins
// none: the try marks the follow ending before its GET has closed, so the caller does
// not inherit the failure. The old GET's close is held, so the ending follow stays its
// syncer's meanwhile.
func TestAFollowWhoseHandOverFailsFatallyIsNotJoinedAsItsGETCloses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var fatal atomic.Bool
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
			if fatal.Load() {
				return kubelet.Log{}, false, cluster.ErrIdentityMismatch
			}
			return web1Log, true, nil
		}
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		closing := make(chan struct{})
		get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
			body, err := b.Get(ctx, path, q)
			if err != nil {
				return nil, err
			}
			return heldClose{body, closing}, nil
		}
		open := func(context.Context) (FollowClaim, error) {
			return FollowClaim{Backend: kubelet.New(get), Release: func() {}}, nil
		}
		reg := NewRegistry(file, locate, open, noGrace)
		t.Cleanup(func() { _ = reg.Close() })
		letClose := sync.OnceFunc(func() { close(closing) })
		t.Cleanup(letClose)
		saveUpTo(t, reg, row, 30)
		h := handleOn(t, reg, row, b)
		old := followOn(t, h, nil)
		synctest.Wait()

		fatal.Store(true)
		b.Add(web1Text(31))
		tick()
		require.Same(t, old.f, followOf(h), "the follow's GET is closing")
		require.False(t, ended(old))
		next := followAsync(t.Context(), h)
		synctest.Wait()
		assert.Empty(t, next, "the caller waits for the follow's end")
		letClose()
		r := awaitFollow(t, next)
		require.NoError(t, r.err)
		t.Cleanup(r.hf.Release)
		assert.NotSame(t, old.f, r.hf.f)
		require.True(t, ended(old))
		assert.ErrorIs(t, old.State().Failure, cluster.ErrIdentityMismatch)
	})
}

// A caller whose context ends with the registry while it waits its turn to follow, as
// a tail's does, gets the registry's cause and not its cancel.
func TestACallerWaitingToFollowGetsTheCauseOfTheRegistrysEnd(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	b := backendUpTo(30)
	file, row := testFile(t, noJanitor)
	reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
	h := handleOn(t, reg, row, b)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer context.AfterFunc(reg.Context(), cancel)()
	h.s.followTurn <- struct{}{}
	res := followAsync(ctx, h)

	require.NoError(t, reg.CloseWith(boom))

	assert.Equal(t, boom, awaitFollow(t, res).err)
	<-h.s.followTurn
}

// A follow whose start reads a file the registry's end has closed gets the registry's
// cause, not the closed file's error.
func TestAFollowWhoseStartReadsAClosedFileGetsTheRegistrysCause(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	b := backendUpTo(30)
	file, row := testFile(t, noJanitor)
	reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
	h := handleOn(t, reg, row, b)
	require.NoError(t, reg.CloseWith(boom))

	_, err := h.s.startFollow(t.Context(), nil, FollowClaim{Backend: kubelet.New(b.Get), Release: func() {}})

	assert.Equal(t, boom, err)
}
