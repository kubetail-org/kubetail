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

package logs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// errBroken is a follow's failed try.
var errBroken = errors.New("the connection broke")

// testOutageLimit is the outage limit of every test here: the default.
const testOutageLimit = 2 * time.Minute

// failing is a follow whose run of failures began at since, connected or not.
func failing(since time.Time, connected bool) logsync.FollowState {
	return logsync.FollowState{Connected: connected, FailingSince: since, Failure: errBroken}
}

// The clock of an outage that recovers. It starts at the first failed try, and runs
// out two minutes later. A try that connects a minute in stops the timer, though it is
// not yet one that worked; once it has, the outage is over, with nothing excluded
// (case 4, G40).
func TestAnOutageThatRecoversExcludesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var o outage
		began := time.Now()

		assert.False(t, o.observe(failing(began, false), testOutageLimit, time.Now()))
		assert.Equal(t, began.Add(testOutageLimit), o.deadline())
		time.Sleep(time.Minute)
		assert.False(t, o.observe(failing(began, true), testOutageLimit, time.Now()))
		assert.True(t, o.deadline().IsZero(), "no timer runs against a connected try")
		assert.Equal(t, followHolds, o.holder, "a try connected is not yet one that worked")

		assert.False(t, o.observe(logsync.FollowState{Connected: true}, testOutageLimit, time.Now()))
		assert.Equal(t, outage{}, o)
	})
}

// Two minutes with no try that worked exclude the instance, whether a try waits for an
// answer or the follow waits between tries: neither is connected (cases 5, 8 and 9,
// G40).
func TestAnOutageRunsOutAfterItsLimit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var o outage
		began := time.Now()
		assert.False(t, o.observe(failing(began, false), testOutageLimit, time.Now()))

		time.Sleep(testOutageLimit - time.Second)
		assert.False(t, o.observe(failing(began, false), testOutageLimit, time.Now()))
		time.Sleep(time.Second)
		assert.True(t, o.observe(failing(began, false), testOutageLimit, time.Now()))
	})
}

// The outage's clock is the follow's: one that failed before the tail first looked
// has that much less left.
func TestAnOutageRunsFromTheFollowsFirstFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var o outage
		began := time.Now()
		time.Sleep(time.Minute)

		assert.False(t, o.observe(failing(began, false), testOutageLimit, time.Now()))
		assert.Equal(t, began.Add(testOutageLimit), o.deadline())
	})
}

// A try connected when the two minutes are up is left to finish its ten seconds. One
// that works then ends the outage; one that breaks first excludes the instance at once
// (cases 9 and 10, G40).
func TestAnOutageLeavesAConnectedTryToFinish(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		then    logsync.FollowState
		exclude bool
	}{
		"it works":  {then: logsync.FollowState{Connected: true}},
		"it breaks": {then: failing(time.Time{}, false), exclude: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var o outage
				began := time.Now()
				then := tc.then
				if then.Failure != nil {
					then.FailingSince = began
				}
				time.Sleep(testOutageLimit - 5*time.Second)
				assert.False(t, o.observe(failing(began, true), testOutageLimit, time.Now()))

				time.Sleep(5 * time.Second)
				assert.False(t, o.observe(failing(began, true), testOutageLimit, time.Now()))

				time.Sleep(time.Second)
				assert.Equal(t, tc.exclude, o.observe(then, testOutageLimit, time.Now()))
			})
		})
	}
}

// An outage that ended in recovery leaves nothing behind: an hour later, a new failure
// has two minutes of its own (case 11, G40).
func TestAnOutageAfterARecoveryHasItsOwnLimit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var o outage
		assert.False(t, o.observe(failing(time.Now(), false), testOutageLimit, time.Now()))
		time.Sleep(10 * time.Second)
		assert.False(t, o.observe(logsync.FollowState{Connected: true}, testOutageLimit, time.Now()))

		time.Sleep(time.Hour)
		again := time.Now()
		assert.False(t, o.observe(failing(again, false), testOutageLimit, time.Now()))
		assert.Equal(t, again.Add(testOutageLimit), o.deadline())
	})
}

// A demand's failure holds the clock from its own first failure: a clock the follow
// held starts again, and a second failure leaves it running. A Retry-After holds the
// next demand back until its time, which the loop wakes for before the deadline, and
// outlasts the follow's clock: it is the demands' own.
func TestAnOutageItsDemandsHold(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		tl := liveTailOf(liveReader(nil, 0, web1Stream(), nil, logstore.Oldest))
		tr := tl.containers[web1App].readers[0]
		o := &tr.outage
		o.observe(failing(time.Now(), false), testOutageLimit, time.Now())
		time.Sleep(time.Minute)
		first := time.Now()

		o.demandFailed(errBroken, testOutageLimit, first)
		assert.Equal(t, demandsHold, o.holder)
		assert.Equal(t, first.Add(testOutageLimit), o.deadline())
		assert.False(t, tr.beforeRetry(first))

		time.Sleep(time.Minute)
		throttled := &kubelet.StatusError{Code: http.StatusTooManyRequests, RetryAfter: 30 * time.Second}
		o.demandFailed(throttled, testOutageLimit, time.Now())
		tr.retryLater(throttled, time.Now(), 10*time.Second)
		assert.Equal(t, first.Add(testOutageLimit), o.deadline(), "a second failure of the demands")
		assert.True(t, tr.beforeRetry(time.Now()))
		assert.Equal(t, time.Now().Add(30*time.Second), tl.nextWake(), "the longer of the waits")
		o.observe(logsync.FollowState{Connected: true}, testOutageLimit, time.Now())
		assert.True(t, tr.beforeRetry(time.Now()), "a follow that works stops the clock, not the wait")
		assert.Zero(t, o.deadline())

		time.Sleep(30 * time.Second)
		assert.False(t, tr.beforeRetry(time.Now()))
	})
}

// outageCluster is web-1's and web-2's logs as one kubelet, each a backend a test
// scripts: a GET goes to the backend of the pod its path names. A tail of web-1 alone
// needs no web2. web1Gone, when set, is
// whether web-1's pod is gone from the mirror, and web1Waiting whether its container
// waits to start.
type outageCluster struct {
	web1, web2  *logstest.Backend
	web1Gone    *atomic.Bool
	web1Waiting *atomic.Bool
}

func (c outageCluster) get(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
	if strings.Contains(path, "/pods/web-1/") {
		return c.web1.Get(ctx, path, q)
	}
	return c.web2.Get(ctx, path, q)
}

// outageBackend is a container's log of a line at each of seconds, whose refusals are
// the kubelet's.
func outageBackend(seconds ...int) *logstest.Backend {
	b := logstest.NewBackend(stampedLines(seconds...)...)
	b.Refused = func(d logstest.Denial) error {
		return &kubelet.StatusError{Code: d.Code, Message: d.Message, PodGone: d.PodGone, RetryAfter: d.RetryAfter}
	}
	return b
}

// unavailableTimes is n answers of 503.
func unavailableTimes(n int) []logstest.Answer {
	a := logstest.Answer{Deny: &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "the node is unreachable"}}
	return slices.Repeat([]logstest.Answer{a}, n)
}

// brokenAfter is a follow's first answer, which sends n lines, then breaks.
func brokenAfter(n int) logstest.Answer { return logstest.Answer{Cut: true, After: n} }

// backingOff is the syncers' default timing with no grace: a follow given back ends
// at once.
func backingOff() logsync.Timing {
	timing := logsync.DefaultTiming
	timing.Grace, timing.Flush = 0, testRetention.WriteTick
	return timing
}

// retryEvery is backingOff with a try every wait.
func retryEvery(wait time.Duration) logsync.Timing {
	timing := backingOff()
	timing.Retry, timing.RetryCap = wait, wait
	return timing
}

// outageService is a service with the outage limit of these tests, whose view's next
// resolve is never due.
func outageService() *Service {
	return &Service{set: settings{outageLimit: testOutageLimit, settle: time.Second, timing: logsync.DefaultTiming}}
}

// requireResolveAsked fails the test unless tl has asked for the view's next resolve.
func requireResolveAsked(t *testing.T, tl *tail) {
	t.Helper()
	select {
	case <-tl.moved:
	default:
		require.Fail(t, "no resolve asked for")
	}
}

// locate reads inst from c's mirror: web-1 is gone or waiting as c says.
func (c outageCluster) locate(_ context.Context, inst logsync.Instance) (kubelet.Log, bool, error) {
	key := logline.StreamKey{Namespace: inst.Namespace, PodName: inst.PodName, ContainerName: inst.ContainerName}
	web1 := inst.PodName == "web-1"
	gone := web1 && c.web1Gone != nil && c.web1Gone.Load()
	waiting := web1 && c.web1Waiting != nil && c.web1Waiting.Load()
	return kubelet.Log{Key: key, Instance: inst.ContainerID, Waiting: waiting}, !gone, nil
}

// outageRegistry is a registry over file whose follows read c under timing, closed
// when the test ends.
func outageRegistry(t *testing.T, file *logstore.Store, c outageCluster, timing logsync.Timing) *logsync.Registry {
	t.Helper()
	backend := kubelet.New(c.get)
	open := func(context.Context) (logsync.FollowClaim, error) {
		return logsync.FollowClaim{Backend: backend, Release: func() {}}, nil
	}
	reg := logsync.NewRegistry(file, c.locate, open, timing)
	t.Cleanup(func() { _ = reg.Close() })
	return reg
}

// outageTail runs, under testing/synctest, the live part of a tail of web-1 and web-2
// from their logs' beginnings over c, each following its log under timing. It answers
// the tail's frames (framesOf).
func outageTail(t *testing.T, c outageCluster, timing logsync.Timing) func() []TailFrame {
	t.Helper()
	file, web1, web2 := liveFile(t, t.TempDir())
	reg := outageRegistry(t, file, c, timing)
	tl := liveTailOf(liveReader(file, web1, web1Stream(), nil, logstore.Oldest), liveReader(file, web2, web2Running(), nil, logstore.Oldest))
	tl.s, tl.reg = outageService(), reg
	for tr := range tl.readers() {
		follow(t, reg, c, tr, logsync.PageTries)
	}
	return framesOf(t, tl)
}

// web1Tail is a tail of web-1 alone from its log's beginning over c. Its reader
// follows its log, a try every five seconds, and demands of demands, or of the
// follow's syncer with none.
func web1Tail(t *testing.T, c outageCluster, demands coverer) (*tail, *tailReader) {
	t.Helper()
	return web1TailIn(t, t.TempDir(), c, demands)
}

// web1TailIn is web1Tail with its log file kept in dir.
func web1TailIn(t *testing.T, dir string, c outageCluster, demands coverer) (*tail, *tailReader) {
	t.Helper()
	file, row := readerFileIn(t, dir)
	reg := outageRegistry(t, file, c, retryEvery(5*time.Second))
	tl := liveTailOf(liveReader(file, row, web1Stream(), demands, logstore.Oldest))
	tl.s, tl.reg = outageService(), reg
	tr := tl.containers[web1App].readers[0]
	follow(t, reg, c, tr, logsync.Tries{})
	return tl, tr
}

// follow has tr hold its instance's syncer in reg and the follow of its log over c,
// until the test ends. A reader with no coverer demands of the syncer, under tries.
func follow(t *testing.T, reg *logsync.Registry, c outageCluster, tr *tailReader, tries logsync.Tries) {
	t.Helper()
	h, err := reg.Handle(tr.r.row, tr.r.st.syncerInstance(), logsync.Caller{Backend: kubelet.New(c.get), Tries: tries})
	require.NoError(t, err)
	tr.syncer = h
	if tr.r.syncer == nil {
		tr.r.syncer = h
	}
	tr.following, err = h.Follow(t.Context(), nil)
	require.NoError(t, err)
	following := tr.following
	t.Cleanup(func() {
		following.Release()
		h.Release()
	})
}

// giveBackFollow gives back tr's follow before its tail is live: it reads with no
// follow.
func giveBackFollow(tr *tailReader) {
	tr.following.Release()
	tr.following = nil
}

// framesOf runs tl's live part until the test ends. It answers the frames the tail has
// sent since it last answered, once the bubble is idle.
func framesOf(t *testing.T, tl *tail) func() []TailFrame {
	t.Helper()
	out := make(chan TailFrame, 1000)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = tl.live(ctx, out)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return func() []TailFrame {
		synctest.Wait()
		var frames []TailFrame
		for {
			select {
			case f := <-out:
				frames = append(frames, f)
			default:
				return frames
			}
		}
	}
}

// passFor lets d pass in the bubble, then waits for the file's writer to commit what
// arrived and the tail to send it.
func passFor(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
	time.Sleep(testRetention.WriteTick)
}

// secondsFrom is the seconds of pod's lines among frames.
func secondsFrom(frames []TailFrame, pod string) []int {
	out := []int{}
	for _, f := range frames {
		if f.Record != nil && f.Record.Stream.PodName == pod {
			out = append(out, int(f.Record.Timestamp.Sub(at(0))/time.Second))
		}
	}
	return out
}

// noticesIn is frames' notices.
func noticesIn(frames []TailFrame) []Notice {
	var out []Notice
	for _, f := range frames {
		if f.Notice != nil {
			out = append(out, *f.Notice)
		}
	}
	return out
}

// requireExcluded checks that notices is the one stream-excluded notice of web-1's
// instance, read-failed.
func requireExcluded(t *testing.T, notices []Notice) {
	t.Helper()
	require.Len(t, notices, 1)
	n := notices[0]
	assert.Equal(t, refusal.CodeStreamExcluded, n.Code)
	require.NotNil(t, n.Exclusion)
	assert.Equal(t, web1Stream().gen.instance, n.Exclusion.Instance)
	assert.Equal(t, refusal.CodeReadFailed, n.Exclusion.Reason)
	assert.Equal(t, new(web1Stream().key), n.Stream)
}

// The connection to web-1 breaks after its third line, and every try fails for a
// minute; the one after works. The tail sent web-2's lines all along and said
// nothing, then web-1's lines written meanwhile, with none missing (case 4, G40).
func TestATailSendsAnInstancesLinesOnceItsOutageEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2), web2: outageBackend(0)}
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, unavailableTimes(11)...)...)
		frames := outageTail(t, c, retryEvery(5*time.Second))
		passFor(0)
		first := frames()
		assert.Equal(t, []int{0, 1, 2}, secondsFrom(first, "web-1"))
		assert.Equal(t, []int{0}, secondsFrom(first, "web-2"))

		c.web1.Add(stampedLines(3, 4)...)
		c.web2.Add(stampedLines(1)...)
		passFor(30 * time.Second)
		during := frames()
		assert.Empty(t, secondsFrom(during, "web-1"))
		assert.Equal(t, []int{1}, secondsFrom(during, "web-2"))

		c.web1.Add(stampedLines(5)...)
		passFor(40 * time.Second)
		after := frames()
		assert.Equal(t, []int{3, 4, 5}, secondsFrom(after, "web-1"))
		assert.Empty(t, noticesIn(slices.Concat(first, during, after)))

		passFor(5 * time.Minute)
		assert.Empty(t, frames())
	})
}

// Every try to web-1 fails for two minutes. The tail excludes web-1 then and not
// before, in a notice that carries the exclusion, and goes on sending web-2's lines
// for an hour. web-1 works again, and the tail sends none of its lines (cases 5 and
// 6, G29, G40).
func TestATailExcludesAnInstanceThatFailsForTheLimit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2), web2: outageBackend(0)}
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, unavailableTimes(30)...)...)
		frames := outageTail(t, c, backingOff())
		began := time.Now()
		passFor(0)
		assert.Equal(t, []int{0, 1, 2}, secondsFrom(frames(), "web-1"))

		passFor(testOutageLimit - time.Second - time.Since(began))
		assert.Empty(t, frames())
		passFor(2 * time.Second)
		requireExcluded(t, noticesIn(frames()))

		c.web2.Add(stampedLines(1)...)
		passFor(time.Hour)
		c.web2.Add(stampedLines(2)...)
		c.web1.Add(stampedLines(3, 4)...)
		passFor(time.Minute)
		later := frames()
		assert.Equal(t, []int{1, 2}, secondsFrom(later, "web-2"))
		assert.Empty(t, secondsFrom(later, "web-1"))
		assert.Empty(t, noticesIn(later))
	})
}

// After web-1's connection breaks, each try hangs with no answer, as a node off the
// network does, until the read gives up waiting for it. web-1 is excluded two minutes
// after the first failed try (case 8, G40).
func TestATailExcludesAnInstanceWhoseTryHangs(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2), web2: outageBackend(0)}
		never := make(chan struct{})
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, slices.Repeat([]logstest.Answer{{Hold: never}}, 60)...)...)
		frames := outageTail(t, c, retryEvery(time.Second))
		began := time.Now()
		passFor(0)
		frames()

		passFor(testOutageLimit - time.Second - time.Since(began))
		assert.Empty(t, frames())
		passFor(2 * time.Second)
		requireExcluded(t, noticesIn(frames()))
	})
}

// Every try to web-1 is answered, then breaks with no new line. web-1 is excluded when
// the two minutes are up (case 9, G40).
func TestATailExcludesAnInstanceWhoseTriesBreakAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2), web2: outageBackend(0)}
		// Each try after the first joins the last line saved, and breaks.
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, slices.Repeat([]logstest.Answer{brokenAfter(1)}, 30)...)...)
		frames := outageTail(t, c, retryEvery(5*time.Second))
		began := time.Now()
		passFor(0)
		frames()

		passFor(testOutageLimit - time.Second - time.Since(began))
		assert.Empty(t, frames())
		passFor(2 * time.Second)
		requireExcluded(t, noticesIn(frames()))
	})
}

// A try to web-1 connects five seconds before the two minutes are up and stays open.
// web-1 is not excluded, and the lines written meanwhile arrive (case 10, G40).
func TestATailLeavesATryConnectedAtTheLimitToFinish(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2), web2: outageBackend(0)}
		// A try every five seconds from the break: the 23rd, at 1:55, works.
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, unavailableTimes(22)...)...)
		frames := outageTail(t, c, retryEvery(5*time.Second))
		passFor(0)
		frames()

		c.web1.Add(stampedLines(3)...)
		passFor(10 * time.Minute)
		after := frames()
		assert.Equal(t, []int{3}, secondsFrom(after, "web-1"))
		assert.Empty(t, noticesIn(after))
		assert.Len(t, c.web1.Requests(), 24)
	})
}

// web-1 is quiet, its connection breaks, and the next try connects and writes no
// line. Ten seconds later it has recovered. An hour later its log ends under every
// try, and it has two minutes again before it is excluded (case 11, G40).
func TestATailGivesEachOutageItsOwnLimit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2), web2: outageBackend(0)}
		c.web1.Script(brokenAfter(3))
		frames := outageTail(t, c, retryEvery(5*time.Second))
		passFor(0)
		frames()

		passFor(time.Hour)
		assert.Empty(t, frames())
		c.web1.End()
		ended := time.Now()
		passFor(testOutageLimit - time.Second)
		assert.Empty(t, frames())
		passFor(testOutageLimit + time.Second - time.Since(ended))
		requireExcluded(t, noticesIn(frames()))
	})
}

// web-1's connection breaks, and its pod goes from the mirror during the outage. The
// next try reads its log to its end, and the follow ends, still reporting the break.
// The outage ends with the follow: nothing is excluded, though the reader reads on
// until the view's next resolve.
func TestAFollowThatEndsEndsItsOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2), web2: outageBackend(0), web1Gone: new(atomic.Bool)}
		c.web1.Script(brokenAfter(3))
		frames := outageTail(t, c, retryEvery(5*time.Second))
		passFor(0)
		assert.Equal(t, []int{0, 1, 2}, secondsFrom(frames(), "web-1"))

		c.web1.End()
		c.web1Gone.Store(true)
		passFor(10 * time.Minute)

		assert.Empty(t, noticesIn(frames()))
	})
}

// The node answers web-1's follow that its container waits to start, try after try,
// for longer than the outage limit, then twice that it is unreachable. The tail waits
// for the container: no outage runs while it waits, the one after it has the limit to
// itself, and nothing is excluded. Once the container starts, the tail sends its
// lines.
func TestAFollowOfAWaitingContainerRunsNoOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2), web1Waiting: new(atomic.Bool)}
		c.web1Waiting.Store(true)
		waiting := logstest.Answer{Deny: &logstest.Denial{Code: http.StatusBadRequest, Message: "waiting to start"}}
		c.web1.Script(append(slices.Repeat([]logstest.Answer{waiting}, 30), unavailableTimes(2)...)...)
		tl, tr := web1Tail(t, c, liveEnd)
		tr.r.st.gen.state = stateWaiting
		frames := framesOf(t, tl)

		passFor(testOutageLimit + 15*time.Second)
		require.Error(t, tr.following.State().Failure)
		assert.Empty(t, frames())

		passFor(10 * time.Minute)
		got := frames()
		assert.Empty(t, noticesIn(got))
		assert.Equal(t, []int{0, 1, 2}, secondsFrom(got, "web-1"))
	})
}

// web-1's pod is deleted during its outage: it leaves the view, and its outage ends
// with it. A change of its follow that comes after starts none (case 12, G27).
func TestAnInstanceThatLeavesTheViewEndsItsOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2)}
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, unavailableTimes(30)...)...)
		tl, tr := web1Tail(t, c, nil)
		tr.state = readerReading
		passFor(time.Second)
		following := tr.following

		tl.observeFollow(tr, time.Now())
		require.Equal(t, followHolds, tr.outage.holder)
		tl.observeOverdue(time.Now())
		require.Equal(t, readerReading, tr.state, "an outage with time left")
		tl.leave(tr)
		tl.running.Wait()
		assert.Equal(t, outage{}, tr.outage)
		tr.following = following
		tl.observeFollow(tr, time.Now())
		assert.Equal(t, outage{}, tr.outage, "a change that comes once it left")
		passFor(5 * time.Minute)
		tl.observeOverdue(time.Now())
		assert.Equal(t, readerLeft, tr.state)
	})
}

// A live demand of web-1 fails with its tries spent while web-1's follow fails too. The
// reader asks for its gap again at the follow's longest backoff, and the outage
// excludes web-1 two minutes after the follow's first failed try.
func TestALiveDemandWhoseTriesAreSpentWaitsOnTheOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2)}
		c.web1.Script(unavailableTimes(1000)...)
		var demands atomic.Int32
		failed := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			demands.Add(1)
			return logsync.Outcome{Ending: logsync.Failed, Cause: errBroken}, nil
		}}
		tl, _ := web1Tail(t, c, failed)
		frames := framesOf(t, tl)

		passFor(time.Minute - time.Second)
		assert.Equal(t, int32(2), demands.Load(), "a demand every 30 seconds")
		assert.Empty(t, frames())

		passFor(2 * time.Minute)
		requireExcluded(t, noticesIn(frames()))
		n := demands.Load()
		passFor(10 * time.Minute)
		assert.Equal(t, n, demands.Load())
	})
}

// spentTries is web-1's demands, counted in demands: while failing, each spends its
// tries for ten seconds and fails, otherwise it finds the log live. The ten seconds are
// latency injected into the fake: they pace a reader that demands again at once.
func spentTries(failing *atomic.Bool, demands *atomic.Int32) liveCoverer {
	return liveCoverer{cover: func(ctx context.Context, _ logsync.Demand) (logsync.Outcome, error) {
		demands.Add(1)
		if !failing.Load() {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		select {
		case <-time.After(10 * time.Second):
			return logsync.Outcome{Ending: logsync.Failed, Cause: errBroken}, nil
		case <-ctx.Done():
			return logsync.Outcome{}, ctx.Err()
		}
	}}
}

// web-1 has no follow, and each of its demands fails with its tries spent. The reader
// demands again at once, and the first failure starts the outage's clock: web-1 is
// excluded when the limit is up, and asked for nothing more.
func TestALiveDemandWithNoFollowRunsTheOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		failing, demands := new(atomic.Bool), new(atomic.Int32)
		failing.Store(true)
		tl, tr := web1Tail(t, c, spentTries(failing, demands))
		giveBackFollow(tr)
		began := time.Now()
		frames := framesOf(t, tl)

		passFor(10*time.Second + testOutageLimit - time.Second - time.Since(began))
		assert.Empty(t, frames())
		assert.Greater(t, demands.Load(), int32(1), "a reader with no follow demands again")
		passFor(2 * time.Second)
		requireExcluded(t, noticesIn(frames()))

		n := demands.Load()
		passFor(10 * time.Minute)
		assert.Equal(t, n, demands.Load())
	})
}

// web-1 has no follow, and its demands fail for a minute; then one finds its log live.
// That demand ends the outage: nothing is excluded.
func TestALiveDemandWithNoFollowThatWorksEndsTheOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2)}
		failing, demands := new(atomic.Bool), new(atomic.Int32)
		failing.Store(true)
		tl, tr := web1Tail(t, c, spentTries(failing, demands))
		giveBackFollow(tr)
		frames := framesOf(t, tl)

		passFor(time.Minute)
		require.Equal(t, demandsHold, tr.outage.holder)
		failing.Store(false)
		passFor(testOutageLimit + 10*time.Minute)
		assert.Empty(t, noticesIn(frames()))
		assert.Equal(t, outage{}, tr.outage)
	})
}

// throttled is a demand of web-1 as logsync's tried ends it when the node answers 429
// with a Retry-After of wait, longer than its tries wait: Failed at once.
func throttled(demands *atomic.Int32, wait time.Duration) liveCoverer {
	return liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
		demands.Add(1)
		se := &kubelet.StatusError{Code: http.StatusTooManyRequests, Message: "slow down", RetryAfter: wait}
		cause := fmt.Errorf("%w: %w", refusal.New(refusal.CodeReadFailed, "reading this log failed"), se)
		return logsync.Outcome{Ending: logsync.Failed, Cause: cause}, nil
	}}
}

// web-1 has no follow, and the node answers each of its demands 429 with a Retry-After
// of 30 seconds. The reader sends its next demand when that time has passed, never
// sooner, and the outage excludes web-1 when the limit is up, in the status's words.
func TestALiveDemandWithNoFollowWaitsForRetryAfter(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		demands := new(atomic.Int32)
		tl, tr := web1Tail(t, c, throttled(demands, 30*time.Second))
		giveBackFollow(tr)
		frames := framesOf(t, tl)

		passFor(0)
		assert.Equal(t, int32(1), demands.Load())
		passFor(29 * time.Second)
		assert.Equal(t, int32(1), demands.Load(), "a demand sent before the Retry-After")
		passFor(2 * time.Second)
		assert.Equal(t, int32(2), demands.Load())

		passFor(testOutageLimit)
		notices := noticesIn(frames())
		requireExcluded(t, notices)
		assert.Equal(t, "reading this log failed: slow down", notices[0].Exclusion.Message)
		assert.Equal(t, int32(4), demands.Load(), "a demand each 30 seconds of the two minutes")
	})
}

// A commit wakes web-1's reader while its demand waits for the Retry-After: the reader
// walks, and sends no demand before the time.
func TestAWakeSendsNoDemandBeforeRetryAfter(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		demands := new(atomic.Int32)
		tl, tr := web1Tail(t, c, throttled(demands, 30*time.Second))
		giveBackFollow(tr)
		framesOf(t, tl)
		passFor(time.Second)
		require.Equal(t, int32(1), demands.Load())

		require.NoError(t, tr.r.file.(*logstore.Store).PingStream(tr.r.row))
		passFor(time.Second)

		assert.Equal(t, int32(1), demands.Load())
	})
}

// web-1's follow fails for most of the limit, then ends, and a demand fails before the
// loop hears of the end. The demand starts a clock of its own: the follow's tries are
// not the demands'. The follow's last change then leaves that clock running.
func TestADemandThatFailsAfterItsFollowEndedStartsItsOwnClock(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2)}
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, unavailableTimes(1000)...)...)
		tl, tr := web1Tail(t, c, nil)
		tr.state = readerReading
		passFor(time.Second)
		tl.observeFollow(tr, time.Now())
		followDeadline := tl.nextWake()
		require.False(t, followDeadline.IsZero())
		passFor(testOutageLimit - 10*time.Second)

		giveBackFollow(tr)
		d := logsync.Demand{At: logstore.Oldest}
		tr.demand = &d
		failed := time.Now()
		walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Cause: errBroken}})
		require.NoError(t, err)
		assert.True(t, walk, "a reader with no follow tries again")
		assert.Equal(t, failed.Add(testOutageLimit), tl.nextWake())
		assert.True(t, tl.nextWake().After(followDeadline))

		tl.observeFollow(tr, time.Now())
		assert.Equal(t, failed.Add(testOutageLimit), tl.nextWake(), "the follow's last change")
		assert.Equal(t, readerReading, tr.state)
	})
}

// web-1 has no follow, and a demand's failure holds its outage's clock. Its next demand
// meets a status that does not answer for the instance, as of its container waiting
// to start: the tail waits for it, and the outage ends with nothing excluded.
func TestADemandThatMeetsAWaitingContainerEndsItsOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		tl, tr := web1Tail(t, c, nil)
		giveBackFollow(tr)
		tr.state = readerReading
		tr.outage.demandFailed(errBroken, testOutageLimit, time.Now())
		d := logsync.Demand{At: logstore.Oldest}
		tr.demand = &d
		cause := fmt.Errorf("%w: %w", refusal.New(refusal.CodeReadFailed, "reading this log failed"), &kubelet.StatusError{Code: http.StatusBadRequest})

		walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Stale: true, Cause: cause}})

		require.NoError(t, err)
		assert.False(t, walk)
		assert.Equal(t, outage{}, tr.outage)
		passFor(testOutageLimit)
		tl.observeOverdue(time.Now())
		assert.Equal(t, readerReading, tr.state)
	})
}

// web-1 has no follow, and a demand's failure holds its outage's clock. Its next demand
// finds the cluster no longer serves its previous log: the outage ends, and the limit
// excludes nothing of the log the tail has named.
func TestADemandThatFindsItsLogUnservedEndsItsOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		tl, tr := web1Tail(t, c, nil)
		giveBackFollow(tr)
		tr.state = readerReading
		tr.outage.demandFailed(errBroken, testOutageLimit, time.Now())
		d := logsync.Demand{At: logstore.Oldest}
		tr.demand = &d
		cause := fmt.Errorf("%w: %w", refusal.New(refusal.CodeStreamSkipped, "the cluster no longer serves this previous log"), &kubelet.StatusError{Code: http.StatusBadRequest})

		walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Ended, Cause: cause}})

		require.NoError(t, err)
		assert.True(t, walk)
		assert.NotNil(t, tr.r.unserved)
		assert.Equal(t, outage{}, tr.outage)
		passFor(testOutageLimit)
		tl.observeOverdue(time.Now())
		assert.Equal(t, readerReading, tr.state)
	})
}

// A live demand of web-1 fails with its tries spent, having saved lines up to an edge,
// while web-1's follow fails too: the reader walks what the read saved, and the
// follow holds the clock.
func TestALiveDemandThatFailsWithAnEdgeWalksWhatItSaved(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2)}
		c.web1.Script(unavailableTimes(1000)...)
		tl, tr := web1Tail(t, c, nil)
		tr.state = readerReading
		passFor(time.Second)
		d := logsync.Demand{At: logstore.Oldest}
		tr.demand = &d
		edge := posAt(time.Second)
		a := demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Cause: errBroken, Edge: &edge}}

		walk, err := tl.answered(t.Context(), a)

		require.NoError(t, err)
		assert.True(t, walk)
		assert.Zero(t, tr.outage.holder, "the follow holds the clock")
		assert.Equal(t, time.Now().Add(logsync.DefaultTiming.RetryCap), tr.retryAt)
	})
}

// web-1's follow is connected and quiet, and the demand for its gap fails with its
// tries spent. No commit will wake the reader: it asks for the gap again once the
// follow's longest backoff has passed, and nothing is excluded.
func TestALiveDemandThatFailsBesideAQuietFollowAsksAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		var demands atomic.Int32
		failOnce := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			if demands.Add(1) == 1 {
				return logsync.Outcome{Ending: logsync.Failed, Cause: errBroken}, nil
			}
			return logsync.Outcome{Ending: logsync.Live}, nil
		}}
		tl, _ := web1Tail(t, c, failOnce)
		frames := framesOf(t, tl)

		passFor(logsync.DefaultTiming.RetryCap - time.Second)
		assert.Equal(t, int32(1), demands.Load())
		passFor(2 * time.Second)
		assert.Equal(t, int32(2), demands.Load())

		passFor(10 * time.Minute)
		assert.Empty(t, noticesIn(frames()))
		assert.Equal(t, int32(2), demands.Load())
	})
}

// web-1's follow fails, and the demand for its gap fails with its tries spent: the
// next demand waits the follow's longest backoff. The follow ends as its pod leaves
// the mirror: the reader asks for the gap again at once.
func TestALiveDemandAsksAgainOnceItsFailingFollowEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(), web1Gone: new(atomic.Bool)}
		c.web1.Script(unavailableTimes(1000)...)
		var demands atomic.Int32
		failOnce := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			if demands.Add(1) == 1 {
				return logsync.Outcome{Ending: logsync.Failed, Cause: errBroken}, nil
			}
			return logsync.Outcome{Ending: logsync.Live}, nil
		}}
		tl, tr := web1Tail(t, c, failOnce)
		framesOf(t, tl)
		passFor(time.Second)
		require.Equal(t, int32(1), demands.Load())

		c.web1Gone.Store(true)
		passFor(10 * time.Second)

		require.True(t, tr.following.State().Ended)
		assert.GreaterOrEqual(t, demands.Load(), int32(2))
	})
}

// A follow's end drops the wait it added to the reader's next demand, and keeps the
// one the server asked for.
func TestAFollowsEndKeepsTheServersRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Now()
	throttled := &kubelet.StatusError{Code: http.StatusTooManyRequests, RetryAfter: 30 * time.Second}
	for _, tc := range []struct {
		name  string
		cause error
		wait  time.Duration
		want  time.Time
		drops bool
	}{
		{"the follow's wait alone", errBroken, time.Minute, time.Time{}, true},
		{"the server's wait, shorter", throttled, time.Minute, now.Add(30 * time.Second), true},
		{"the server's wait, longer", throttled, 10 * time.Second, now.Add(30 * time.Second), false},
		{"the server's wait alone", throttled, 0, now.Add(30 * time.Second), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &tailReader{}
			tr.retryLater(tc.cause, now, tc.wait)

			assert.Equal(t, tc.drops, tr.liftFollowWait())
			assert.Equal(t, tc.want, tr.retryAt)
			assert.False(t, tr.liftFollowWait())
		})
	}
}

// web-1's follow reads on while the node answers its gap's demand 429 with a
// Retry-After of a minute. The follow's commits wake the reader, which sends no demand
// of the gap before the minute is up.
func TestALiveDemandBesideAFollowWaitsForRetryAfter(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0)}
		demands := new(atomic.Int32)
		tl, _ := web1Tail(t, c, throttled(demands, time.Minute))
		framesOf(t, tl)
		passFor(time.Second)
		require.Equal(t, int32(1), demands.Load())

		for n := range 5 {
			c.web1.Add(stampedLines(n + 1)...)
			passFor(10 * time.Second)
		}
		assert.Equal(t, int32(1), demands.Load())
		passFor(10 * time.Second)
		assert.Equal(t, int32(2), demands.Load())
	})
}

// web-1 has no follow, and a demand's failure holds its outage's clock. Its next demand
// ends Replaced, as a moved instance's does: the reader waits for the view's next
// resolve, and the clock ends.
func TestADemandReplacedEndsItsOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		tl, tr := web1Tail(t, c, nil)
		giveBackFollow(tr)
		tr.state = readerReading
		tr.outage.demandFailed(errBroken, testOutageLimit, time.Now())
		d := logsync.Demand{At: logstore.Oldest}
		tr.demand, tr.asked = &d, tr.r.st.ask()

		walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced}})

		require.NoError(t, err)
		assert.False(t, walk)
		assert.Equal(t, outage{}, tr.outage)
	})
}

// web-1 has no follow, and its demands hold its outage's clock. The clock runs out while
// a demand is in flight: the reader asks for the view's next resolve, which excludes
// the instance and cancels the demand (ranOutBy).
func TestADemandInFlightEndsWhenItsOutageRunsOut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		tl, tr := web1Tail(t, c, nil)
		giveBackFollow(tr)
		tr.state = readerReading
		tr.outage.demandFailed(errBroken, testOutageLimit, time.Now())
		tr.demand = &logsync.Demand{At: logstore.Oldest}
		time.Sleep(testOutageLimit)

		tl.observeOverdue(time.Now())
		require.True(t, tr.outage.ranOut)
		requireResolveAsked(t, tl)
		assert.True(t, tl.nextWake().IsZero(), "no wake once the outage ran out")

		require.NoError(t, tl.reconcile(t.Context(), nil))
		assert.Equal(t, readerLeaving, tr.state)
		assert.Nil(t, tr.demand)
	})
}

// web-1's follow fails, and its outage runs out. The view's next resolve still shows
// web-1, which it then excludes: a pod the mirror lost for a while and holds again is
// no deletion (G27).
func TestAnOutageThatRunsOutWaitsForTheView(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2)}
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, unavailableTimes(1000)...)...)
		tl, tr := web1Tail(t, c, nil)
		tr.state = readerReading
		passFor(time.Second)
		tl.observeFollow(tr, time.Now())
		require.Equal(t, followHolds, tr.outage.holder)
		passFor(testOutageLimit)

		tl.observeOverdue(time.Now())
		assert.Equal(t, readerReading, tr.state)
		assert.True(t, tr.outage.ranOut)
		requireResolveAsked(t, tl)

		require.NoError(t, tl.reconcile(t.Context(), nil))
		assert.Equal(t, readerLeaving, tr.state)
		assert.NotNil(t, tr.following, "kept until its turn, for a fatal failure it meets")
	})
}

// web-1 has no follow, and its demands hold its outage's clock, which runs out with a
// demand in flight. A demand that has saved nothing is excluded at the view's next
// resolve. One that has saved a line, as one reading a long backlog, has worked though
// it reads on: the clock ends, and nothing is excluded.
func TestADemandThatSavesALineEndsItsOutage(t *testing.T) {
	t.Parallel()
	for name, saved := range map[string]bool{"saved nothing": false, "saved a line": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				c := outageCluster{web1: outageBackend()}
				tl, tr := web1Tail(t, c, nil)
				giveBackFollow(tr)
				tr.state = readerReading
				tr.outage.demandFailed(errBroken, testOutageLimit, time.Now())
				tr.demand, tr.demandSaved = &logsync.Demand{At: logstore.Oldest}, new(atomic.Bool)
				time.Sleep(testOutageLimit)
				tr.demandSaved.Store(saved)

				tl.observeOverdue(time.Now())
				assert.Equal(t, !saved, tr.outage.ranOut)
				require.NoError(t, tl.reconcile(t.Context(), nil))

				assert.Equal(t, !saved, tr.state == readerLeaving, "state %v", tr.state)
			})
		})
	}
}

// web-1 has no follow, and its demands hold its outage's clock. A demand saves a line,
// then fails: the try worked, so the failure starts a clock of its own.
func TestADemandThatSavesThenFailsStartsANewOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		tl, tr := web1Tail(t, c, nil)
		giveBackFollow(tr)
		tr.state = readerReading
		tr.outage.demandFailed(errBroken, testOutageLimit, time.Now())
		time.Sleep(time.Minute)
		d := logsync.Demand{At: logstore.Oldest}
		tr.demand, tr.demandSaved = &d, new(atomic.Bool)
		tr.demandSaved.Store(true)

		_, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Cause: errBroken}})

		require.NoError(t, err)
		assert.Equal(t, time.Now().Add(testOutageLimit), tr.outage.deadline())
	})
}

// web-1's outage has run out, its reader idle at a gap it asked for nothing of, and its
// follow mends while the view's next resolve reads. The resolve looks at the follow
// again: nothing is excluded, and the reader walks again, since a quiet follow may
// commit nothing to wake it.
func TestAnOutageThatMendsBeforeTheResolveExcludesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2)}
		tl, tr := web1Tail(t, c, nil)
		passFor(time.Second)
		require.NoError(t, tr.following.State().Failure)
		tr.state, tr.idle = readerReading, true
		tr.outage = outage{holder: followHolds, ranOut: true, cause: errBroken}

		require.NoError(t, tl.reconcile(t.Context(), nil))

		assert.Equal(t, readerReading, tr.state)
		assert.False(t, tr.outage.ranOut)
		assert.Contains(t, tl.ready, tr)
	})
}

// web-1's follow fails, its outage runs out, and the view's next resolve cannot read
// the mirror. Nothing is excluded until a resolve has read it.
func TestAnOutageExcludesNothingWhileTheViewDoesNotResolve(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend(0, 1, 2)}
		c.web1.Script(append([]logstest.Answer{brokenAfter(3)}, unavailableTimes(1000)...)...)
		tl, tr := web1Tail(t, c, nil)
		tr.state = readerReading
		passFor(time.Second)
		tl.observeFollow(tr, time.Now())
		passFor(testOutageLimit)
		tl.observeOverdue(time.Now())
		resolve := tl.resolve
		tl.resolve = func(context.Context) (resolvedScope, error) { return resolvedScope{}, ErrSyncing }

		require.NoError(t, tl.reconcile(t.Context(), nil))
		assert.Equal(t, readerReading, tr.state)

		tl.resolve = resolve
		require.NoError(t, tl.reconcile(t.Context(), nil))
		assert.Equal(t, readerLeaving, tr.state)
	})
}

// web-1 has no follow, and its demand fails past its outage's limit. The reader sends
// no other demand: it waits for the view's next resolve.
func TestADemandFailedPastItsLimitAsksNoMore(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		tl, tr := web1Tail(t, c, nil)
		giveBackFollow(tr)
		tr.state = readerReading
		tr.outage.demandFailed(errBroken, testOutageLimit, time.Now())
		d := logsync.Demand{At: logstore.Oldest}
		tr.demand = &d
		time.Sleep(testOutageLimit)

		walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Cause: errBroken}})

		require.NoError(t, err)
		assert.False(t, walk)
		assert.True(t, tr.idle)
		assert.True(t, tr.outage.ranOut)
		requireResolveAsked(t, tl)
		require.NoError(t, tl.demand(t.Context(), tr, d))
		assert.Nil(t, tr.demand, "a demand once the outage ran out")
	})
}

// The file's lines cannot be read as web-1's outage runs out, its reader waiting out a
// Retry-After past the limit: the exclusion cannot send what the file holds of web-1,
// and the tail ends with the file's error.
func TestATailEndsWhenAnOutagesExclusionFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := outageCluster{web1: outageBackend()}
		dir := t.TempDir()
		tl, tr := web1TailIn(t, dir, c, throttled(new(atomic.Int32), time.Hour))
		giveBackFollow(tr)
		ended := make(chan error, 1)
		go func() { ended <- tl.live(t.Context(), make(chan TailFrame, 10)) }()
		passFor(time.Minute)

		dropTable(t, dir, "lines")
		passFor(testOutageLimit)

		select {
		case err := <-ended:
			assert.ErrorContains(t, err, "no such table")
		default:
			require.Fail(t, "the tail did not end")
		}
	})
}

// web-1 is excluded live, then restarts. The tail sends the new instance's lines: the
// exclusion is the old instance's alone (case 7, G28).
func TestALiveTailReadsAnInstanceThatRestartsAfterItsExclusion(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := twoWebs()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	svc.set.timing.Retry = time.Millisecond
	resp, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 4)
	resolves.Drain()
	s.SetRefusal(key, &logstest.Denial{Code: http.StatusForbidden, Message: "forbidden"})
	s.End(key)
	n := takeFrame(t, resp.Frames).Notice
	require.NotNil(t, n)
	require.Equal(t, refusal.CodeStreamExcluded, n.Code)
	require.Equal(t, containerID("uid-web-1", "app", 0), n.Exclusion.Instance)

	s.SetRefusal(key, nil)
	f.store.Apply(t, restartedWeb1())
	s.Restart(key, stampedLines(10, 11)...)
	tell(t, f.pods, bookmark)
	sendPod(t, f, "web-1")
	resolves.Await(t, "the resolve after the restart")

	records := takeRecords(t, resp.Frames, 2)
	assert.Equal(t, []int{10, 11}, secondsOf(records))
	assert.Equal(t, []string{containerID("uid-web-1", "app", 1), containerID("uid-web-1", "app", 1)}, instancesOf(records))
}

// web-1's follow fails, and its pod is deleted during the outage. web-1 leaves the view
// with its follow given back, nothing is excluded, and the tail goes on with web-2 (case
// 12, G27). TestAnInstanceThatLeavesTheViewEndsItsOutage pins the clock it drops.
func TestALiveTailExcludesNothingOfAPodDeletedDuringItsOutage(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := twoWebs()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	svc.set.timing.Retry = time.Millisecond
	resp, _ := tailOf(t, svc, TailRequest{Scope: webScope, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 4)
	resolves.Drain()
	s.SetRefusal(key, &logstest.Denial{Code: http.StatusServiceUnavailable, Message: "the node is unreachable"})
	tried := len(s.RequestsOf(key))
	s.End(key)
	require.Eventually(t, func() bool { return len(s.RequestsOf(key)) >= tried+2 }, testutil.Timeout, time.Millisecond, "web-1's follow failing")

	f.betweenReadings(func() { f.store.Delete(t, webObjects()[2]) })
	tell(t, f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, "web-1", "uid-web-1"))
	resolves.Await(t, "the resolve after web-1's deletion")
	require.Eventually(t, func() bool { return s.FollowsOpened(key) == s.FollowsClosed(key) }, testutil.Timeout, time.Millisecond, "web-1's follow given back")

	writeWeb(s, "web-2", 21)
	records := takeRecords(t, resp.Frames, 1)
	assert.Equal(t, []string{"web-2"}, podsOfRecords(records))
	assert.Equal(t, []int{21}, secondsOf(records))
}
