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
	"net/http"
	"slices"
	"sync"
	"testing"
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

// The file holds A's lines past a gap its read never filled. A drain sends them all,
// the first past the gap carrying its hole (G21).
func TestADrainSendsLinesPastAGap(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(a, 4, 5)}, false)
	require.NoError(t, err)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tailReaderOf(t, tl, web1A)
	ra.r.at = posAt(2 * time.Second)
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.drain(t.Context(), out, []*tailReader{ra}))
	close(out)

	var records []logline.Record
	for f := range out {
		require.NotNil(t, f.Record, "a frame that is not a record: %s", describeFrame(f))
		records = append(records, *f.Record)
	}
	want := web1Records(4, 5)
	want[0].Gap = holeFrom(2, 4)
	for i := range want {
		want[i].Stream.Previous = true
	}
	assert.Equal(t, want, records)
}

// The file holds A's lines at 10:00:00 to 10:00:02 and, past a gap, at 10:00:10, and
// A's reader started at 10:00:07, inside the gap. A drain sends the line past the gap
// with a hole that starts at the reader's place, not at the line before the gap, and
// its look back reports nothing below its start (G21, G38).
func TestADrainsHoleStartsNoOlderThanTheReadersPlace(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(a, 10, 10)}, false)
	require.NoError(t, err)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tailReaderOf(t, tl, web1A)
	start := posAt(7 * time.Second).Prev()
	ra.r.at, ra.r.lookFrom = start, &start
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.drain(t.Context(), out, []*tailReader{ra}))
	close(out)

	var records []logline.Record
	for f := range out {
		require.NotNil(t, f.Record, "a frame that is not a record: %s", describeFrame(f))
		records = append(records, *f.Record)
	}
	require.Equal(t, []int{10}, secondsOf(records))
	assert.Equal(t, holeOver(start.TS, at(10*time.Second).UnixNano()), records[0].Gap)
}

// A and B joined together, and B's follow was taken while A's is still asked for. The
// tail ends. It sends what the file holds of A, then of B: a joining reader's saved
// lines are not dropped (G42).
func TestATailThatEndsSendsAJoiningInstancesSavedLines(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tailReaderOf(t, tl, web1A)
	ra.state, ra.stopJoin = readerJoining, func() {}
	out := make(chan TailFrame, 10)

	assert.ErrorIs(t, tl.end(t.Context(), out, errIdentityMoved), errIdentityMoved)
	close(out)

	var records []logline.Record
	for f := range out {
		require.NotNil(t, f.Record, "a frame that is not a record: %s", describeFrame(f))
		records = append(records, *f.Record)
	}
	assert.Equal(t, []int{0, 1, 2, 10, 11}, secondsOf(records))
}

// Once a tail's log file has closed, the tail ends with the close's cause, whichever
// error its loop met the close as. An ending the tail had reached stands: a refusal,
// one whose drain the close cut short, and a cluster that answers as another server.
// So do the tail's own cancel and any error under a file still open. Another server's
// answer a read of the tail met ends it in place of any of them but its own cancel.
func TestATailEndsWithTheCauseOfItsLogFilesClose(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	closedFile := fmt.Errorf("reading: %w", logstore.ErrClosed)
	moved := fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch)
	for _, tc := range []struct {
		name      string
		err       error
		refused   error
		cause     error
		cancelled bool
		// met is another server's answer a read of the tail met, whatever the loop
		// ended with.
		met  error
		want error
	}{
		{"the file's error", closedFile, nil, errCacheCleared, false, nil, errCacheCleared},
		{"the cancel the close forces", context.Canceled, nil, errCacheCleared, false, nil, errCacheCleared},
		{"another failure", boom, nil, errCacheCleared, false, nil, errCacheCleared},
		{"the service's close", closedFile, nil, errServiceClosed, false, nil, errServiceClosed},
		{"a refusal", ErrTooMany, ErrTooMany, errCacheCleared, false, nil, ErrTooMany},
		{"a refusal whose drain the close cut short", closedFile, errIdentityMoved, errCacheCleared, false, nil, errIdentityMoved},
		{"another server", moved, nil, errCacheCleared, false, nil, moved},
		{"the tail's own cancel", context.Canceled, nil, errCacheCleared, true, nil, context.Canceled},
		{"an open file", boom, nil, nil, false, nil, boom},
		{"another server a read met, under the close", context.Canceled, nil, errCacheCleared, false, moved, moved},
		{"another server a read met, under a refusal", ErrTooMany, ErrTooMany, nil, false, moved, moved},
		{"another server a read met, under the tail's own cancel", context.Canceled, nil, nil, true, moved, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, _ := readerFile(t)
			tl := liveTailOf()
			tl.refused = tc.refused
			tl.reg = logsync.NewRegistry(file, nil, nil, logsync.Timing{})
			t.Cleanup(func() { _ = tl.reg.Close() })
			if tc.cause != nil {
				require.NoError(t, tl.reg.CloseWith(tc.cause))
			}
			tl.claim.Move.Note(tc.met)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelled {
				cancel()
			}

			assert.Equal(t, tc.want, tl.endingAtClose(ctx, tc.err))
		})
	}
}

// A tail that ends sends what the file held of each instance as it ended, and no line
// a follow saves while it sends: a busy stream would keep its drain going for good.
func TestATailThatEndsSendsNoLineSavedAfterItsEnding(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.batch = 2
	out := make(chan TailFrame)
	frames := &cluster.Stream[TailFrame]{Frames: out}
	done := make(chan error, 1)
	go func() { done <- tl.end(t.Context(), out, ErrTooMany) }()

	records := takeRecords(t, frames, 1)
	// As a follow saves: on from the last line saved, with no gap between.
	more := web1Fill(row, 6, 9)
	more.Prev = new(posAt(5 * time.Second))
	_, err = file.Write(t.Context(), []logstore.Fill{more}, false)
	require.NoError(t, err)
	records = append(records, takeRecords(t, frames, 5)...)

	assert.Equal(t, ErrTooMany, testutil.Recv(t, done, "the ending"))
	assert.Equal(t, web1Records(0, 5), records)
}

// A tail that ends right after a live turn spent its reader's bytes still sends all
// the file holds: each walk of the drain reads under bytes of its own, and the drain
// goes on past a walk its bytes cut.
func TestATailThatEndsAfterASpentTurnSendsWhatItHolds(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	r := liveReader(file, row, web1Stream(), liveEnd, fromStart)
	spent := &walkBudget{}
	r.budget = spent
	tl := liveTailOf(r)
	// A line a walk: the drain goes on past each walk its bytes cut.
	tl.batchBytes = 1
	out := make(chan TailFrame, 100)

	require.Equal(t, ErrTooMany, tl.end(t.Context(), out, ErrTooMany))
	close(out)

	assert.NotSame(t, spent, r.budget)

	var records []logline.Record
	for f := range out {
		records = append(records, *f.Record)
	}
	assert.Equal(t, web1Records(0, 5), records)
}

// A deleted pod's reader whose lines cannot all be sent, its caller gone after the
// first or its file closed, fails with that error.
func TestADeletedPodsReaderThatCannotSendWhatTheFileHoldsFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// spoil breaks the ending of a tail over file, kept in dir, whose frames go to
		// out under a context cancel ends.
		spoil func(t *testing.T, out chan TailFrame, cancel context.CancelFunc, file *logstore.Store, dir string)
		want  string
	}{
		{"cancelled", func(_ *testing.T, out chan TailFrame, cancel context.CancelFunc, _ *logstore.Store, _ string) {
			go func() {
				<-out
				cancel()
			}()
		}, context.Canceled.Error()},
		{"closed", func(t *testing.T, _ chan TailFrame, _ context.CancelFunc, file *logstore.Store, _ string) {
			require.NoError(t, file.Close())
		}, logstore.ErrClosed.Error()},
		// The newest line is read, and the walk up to it fails.
		{"a walk's read", func(t *testing.T, _ chan TailFrame, _ context.CancelFunc, _ *logstore.Store, dir string) {
			dropTable(t, dir, "chunks")
		}, "no such table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file, row := readerFileIn(t, dir)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
			require.NoError(t, err)
			tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := make(chan TailFrame)
			tc.spoil(t, out, cancel, file, dir)

			err = tl.drain(ctx, out, []*tailReader{tailReaderOf(t, tl, web1A)})

			require.ErrorContains(t, err, tc.want)
		})
	}
}

// A tail that ends revoked, whose log file closes under the drain of what it holds,
// still ends revoked: its caller must not resume it on another server.
func TestARevokedTailWhoseDrainItsLogFilesCloseCutsShortEndsRevoked(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.start.scope, tl.outlooks = web1Scope, []outlook{outlookRestarts}
	tl.reg = logsync.NewRegistry(file, nil, nil, logsync.Timing{})
	require.NoError(t, tl.reg.CloseWith(errCacheCleared))

	err = tl.end(t.Context(), make(chan TailFrame), errIdentityMoved)

	require.ErrorIs(t, err, logstore.ErrClosed)
	assert.Equal(t, errIdentityMoved, tl.endingAtClose(t.Context(), err))
}

// A tail that ends past MaxStreams has taken a demand's 401 (tail.fatal), and its log
// file closes under the drain. It still ends unauthorized.
func TestATailThatTookAFatalFailureEndsWithItThoughItsDrainIsCutShort(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.start.scope, tl.outlooks = web1Scope, []outlook{outlookRestarts}
	tl.reg = logsync.NewRegistry(file, nil, nil, logsync.Timing{})
	require.NoError(t, tl.reg.CloseWith(errCacheCleared))
	tl.fatal = unauthorized()

	err = tl.end(t.Context(), make(chan TailFrame), refusal.New(refusal.CodeTooMany, "too many"))

	require.ErrorIs(t, err, logstore.ErrClosed)
	assert.True(t, isUnauthorized(tl.endingAtClose(t.Context(), err)))
}

// A tail ends with a demand's 401. The 401 is kept for the ending (tail.fatal), so a
// drain that fails after it, the log file still open, ends the tail unauthorized too.
func TestATailThatEndsUnauthorizedEndsSoThoughItsDrainFails(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.start.scope, tl.outlooks = web1Scope, []outlook{outlookRestarts}

	err := tl.end(t.Context(), make(chan TailFrame, 10), unauthorized())

	assert.True(t, isUnauthorized(err), "got %v", err)
	assert.True(t, isUnauthorized(tl.endingAtClose(t.Context(), errors.New("the drain failed"))))
}

// A refusal ends a tail with an Ended frame and no error. Any other error is the
// tail's.
func TestATailEndsOnARefusalWithAnEndedFrame(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		err   error
		ended *refusal.Refusal
		want  error
	}{
		{"a refusal", ErrTooMany, &ErrTooMany, nil},
		{"a wrapped refusal", fmt.Errorf("resolving: %w", errCut), &errCut, nil},
		{"a failure", boom, nil, boom},
		{"no error", nil, nil, nil},
		// As a catch-up page's read meets the other server before the mirror says so.
		{"another server", fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch), &errIdentityMoved, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := make(chan TailFrame, 1)

			err := sendEnded(t.Context(), out, tc.err)
			close(out)

			assert.Equal(t, tc.want, err)
			assert.Equal(t, tc.ended, endOf(t, out))
		})
	}
}

// A catch-up page excludes a reader after grep rejected the line past a hole.
// The tail names the hole before it ends (G21, G42).
func TestATailNamesAHoleCrossedByThePageThatExcludesItsReader(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), twoWebs())
	seed(t, svc, f, rowOf("web-1", "app"),
		logstore.Fill{Lines: []logstore.Line{web1Line(0)}, AtBeginning: true},
		logstore.Fill{Lines: []logstore.Line{web1Line(2)}, AtBeginning: true})
	scope := web1Scope
	scope.Grep = "keep"
	tl := catchingUp(t, svc, scope, 0)
	svc.covering = func(_ int64, c coverer) coverer {
		return coverFunc{h: c.(*logsync.Handle), cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
			return logsync.Outcome{Ending: logsync.Failed, Cause: refusal.New(refusal.CodeReadFailed, "failed")}, nil
		}}
	}
	out := make(chan TailFrame, 10)

	require.NoError(t, sendEnded(t.Context(), out, tl.run(t.Context(), out)))
	close(out)

	require.Len(t, out, 3)
	require.Equal(t, refusal.CodeStreamExcluded, (<-out).Notice.Code)
	hole := logline.Gap{After: at(0), Before: at(2 * time.Second)}
	assert.Equal(t, new(holeNotice(web1Stream().lineKey(), hole)), (<-out).Notice)
	assert.Equal(t, refusal.CodeReadFailed, (<-out).Ended.Code)
}

// A joiner's follow meets a 401, and its reader leaves the view before the loop takes
// the follow. The answer that comes late gives the follow back, and its failure still
// ends the tail as unauthorized (step 16, case 18, G42).
func TestAJoinerThatLeavesBeforeItsFollowIsTakenLosesNoFatalFailure(t *testing.T) {
	t.Parallel()
	opened, reply := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc, f := serviceOver(t, webMirror(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(opened) })
		select {
		case <-reply:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	reg, err := svc.registry("7", f.active.Cache.ID, f.active.Cache.Spec.ServerUID)
	require.NoError(t, err)
	claim, err := kubelet.Open(t.Context(), svc.clusters, "7", f.active.Cache.Spec.ServerUID, svc.set.retry)
	require.NoError(t, err)
	tl := newTail(svc, "7", claim, reg, pageCursor{scope: webScope}, nil, TailRequest{})
	tl.outlooks[0] = outlookMore
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
	require.NoError(t, err)
	tr := tl.newReader(web1Stream(), ids[0])
	tl.byKey[web1A] = tr
	ctx, cancel := context.WithCancel(t.Context())
	defer func() { cancel(); tl.running.Wait(); tl.close() }()
	require.NoError(t, tl.readLive(ctx, tr))
	testutil.Wait(t, opened, "the joiner's GET")
	// A second holder of the follow, to see its failure before the reader leaves.
	observer, err := tr.syncer.Follow(ctx, nil)
	require.NoError(t, err)
	defer observer.Release()
	close(reply)
	require.Eventually(t, func() bool { return observer.State().Ended }, testutil.Timeout, time.Millisecond)
	require.Equal(t, kubelet.FailFatal, kubelet.FailureKind(observer.State().EndedBy))

	tl.leave(tr)
	a := recvFollow(t, tl)
	require.NotNil(t, a.following)
	err = tl.end(ctx, make(chan TailFrame, 10), tl.followed(ctx, nil, a))

	got, _ := refusal.As(err)
	assert.Equal(t, refusal.CodeUnauthorized, got.Code)
}

// web-1's demand is refused 403 under a Deployment, and its follow, which another tail
// shares, then meets a 401. The follow is the tail's until the excluded reader's turn
// gives it back: a 401 met before ends the tail, and one met after does not. The tail
// then waits for the Deployment's next pod.
func TestASharedFollowsFatalFailureIsTheTailsUntilItsReaderGivesItBack(t *testing.T) {
	t.Parallel()
	for name, givenBack := range map[string]bool{"before the turn": false, "after the turn": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reply := make(chan struct{})
			// The follow's GET waits for its answer until the test gives it.
			tl, ctx := reconcilingTail(t, webMirror(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-reply:
				case <-r.Context().Done():
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
			}), TailRequest{Scope: zoneScope, Since: timeAt(0)})
			require.NoError(t, tl.reconcile(ctx, nil))
			takeFollows(t, ctx, tl, 1)
			web1 := tailReaderOf(t, tl, web1A)
			other, err := tl.reg.Handle(web1.r.row, web1.r.st.syncerInstance(), logsync.Caller{Backend: tl.backend})
			require.NoError(t, err)
			defer other.Release()
			shared, err := other.Follow(ctx, nil)
			require.NoError(t, err)
			defer shared.Release()
			d := &logsync.Demand{}
			web1.demand = d
			denied := fmt.Errorf("%w: %w", refusal.New(refusal.CodeDenied, "the cluster refused to show this log"), &kubelet.StatusError{Code: http.StatusForbidden})
			out := make(chan TailFrame, 8)
			require.NoError(t, tl.takeAnswer(ctx, out, demandAnswer{reader: web1, demand: d, outcome: logsync.Outcome{Ending: logsync.Ended, Cause: denied}}))
			tl.takeSettle(testutil.Recv(t, tl.settles, "web-1's settle"))
			require.NoError(t, tl.end(ctx, out, nil))

			if givenBack {
				require.NoError(t, tl.takeTurn(ctx, out, web1))
				require.Equal(t, readerExcluded, web1.state)
			}
			close(reply)
			require.Eventually(t, func() bool { return shared.State().Ended }, testutil.Timeout, time.Millisecond)
			require.Equal(t, kubelet.FailFatal, kubelet.FailureKind(shared.State().EndedBy))
			err = tl.end(ctx, out, nil)

			if givenBack {
				assert.NoError(t, err)
			} else {
				assert.True(t, isUnauthorized(err), "got %v", err)
			}
			close(out)
			_, notices := linesOf(framesIn(out))
			assert.Equal(t, []refusal.Code{refusal.CodeStreamExcluded}, notices)
		})
	}
}

// The tail ends as finished while an excluded reader's demand is answered 401. The
// tail still sends the reader's notice, and ends unauthorized.
func TestATailThatEndsAsAnExcludedReadersDemandIsRefusedEndsUnauthorized(t *testing.T) {
	t.Parallel()
	tl, tr := excludedSettling(t, demandAnswer{reader: &tailReader{}, demand: &logsync.Demand{}, err: unauthorized()})
	out := make(chan TailFrame, 10)

	err := tl.end(t.Context(), out, refusal.New(refusal.CodeFinished, "finished"))

	assert.True(t, isUnauthorized(err), "got %v", err)
	close(out)
	var notices []refusal.Code
	for f := range out {
		if f.Notice != nil {
			notices = append(notices, f.Notice.Code)
		}
	}
	assert.Contains(t, notices, refusal.CodeStreamExcluded)
	assert.Equal(t, readerLeaving, tr.state)
}

// A reader's 403 answer is still out as a fatal failure ends the tail. The tail takes
// the answer first: the instance's lines, then its stream-excluded notice, so the
// caller holds the exclusion.
func TestATailThatEndsFatallyTakesARefusalStillOut(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tailReaderOf(t, tl, web1A)
	d := logsync.Demand{}
	tr.demand = &d
	denied := fmt.Errorf("read failed: %w", &kubelet.StatusError{Code: http.StatusForbidden})
	tl.demands = 1
	go func() {
		tl.answers <- demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Cause: denied}}
	}()
	tl.fatal = unauthorized()
	out := make(chan TailFrame, 10)

	err := tl.end(t.Context(), out, nil)

	assert.True(t, isUnauthorized(err), "got %v", err)
	close(out)
	frames := framesIn(out)
	require.NotEmpty(t, frames)
	last := frames[len(frames)-1].Notice
	require.NotNil(t, last)
	assert.Equal(t, refusal.CodeStreamExcluded, last.Code)
	assert.Equal(t, refusal.CodeDenied, tr.exclusion.Reason)
	assert.Zero(t, tl.demands)
}

// A joiner's follow is answered 401 as the view ends past MaxStreams, before the loop
// takes the answer. The tail takes it as it ends, and ends unauthorized.
func TestATailThatEndsTakesAJoinersFatalAnswer(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tailReaderOf(t, tl, web1A)
	tr.state = readerJoining
	tl.joins = 1
	go func() { tl.follows <- followAnswer{reader: tr, syncer: tr.syncer, err: unauthorized()} }()

	err := tl.end(t.Context(), make(chan TailFrame, 10), refusal.New(refusal.CodeTooMany, "too many"))

	assert.True(t, isUnauthorized(err), "got %v", err)
	assert.Zero(t, tl.joins)
}

// web-1 is excluded and settled, and web-2's demand is answered 403 as the tail ends,
// before the loop takes the answer. The tail takes it as it ends: web-2 is excluded as
// denied, and its notice goes out.
func TestATailThatEndsTakesADemandsRefusalThatComes(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web2Running(), liveEnd, logstore.Oldest))
	tr := slices.Collect(tl.readers())[0]
	d := logsync.Demand{}
	tr.demand, tr.state = &d, readerReading
	tl.demands = 1
	denied := fmt.Errorf("read failed: %w", &kubelet.StatusError{Code: http.StatusForbidden})
	go func() {
		tl.answers <- demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Failed, Cause: denied}}
	}()
	out := make(chan TailFrame, 10)

	err := tl.end(t.Context(), out, refusal.New(refusal.CodeTooMany, "too many"))

	rf, ok := refusal.As(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, refusal.CodeTooMany, rf.Code)
	assert.Equal(t, refusal.CodeDenied, tr.exclusion.Reason)
	close(out)
	var codes []refusal.Code
	for _, f := range framesIn(out) {
		if f.Notice != nil {
			codes = append(codes, f.Notice.Code)
		}
	}
	assert.Contains(t, codes, refusal.CodeStreamExcluded)
}

// A joiner finds the cluster no longer serves its previous log, and the tail ends
// past MaxStreams before the loop takes the answer. The tail takes it as it ends, and
// names the log in a stream-skipped notice.
func TestATailThatEndsNamesAJoinersUnservedLog(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, posAt(3*time.Second)))
	tl.reg = logsync.NewRegistry(file, nil, nil, logsync.DefaultTiming)
	t.Cleanup(func() { _ = tl.reg.Close() })
	tr := tailReaderOf(t, tl, web1A)
	t.Cleanup(tr.unlisten)
	tr.state = readerJoining
	tl.joins = 1
	go func() { tl.follows <- followAnswer{reader: tr, syncer: tr.syncer, unserved: errSkipped} }()
	out := make(chan TailFrame, 10)

	err := tl.end(t.Context(), out, refusal.New(refusal.CodeTooMany, "too many"))

	rf, ok := refusal.As(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, refusal.CodeTooMany, rf.Code)
	close(out)
	var codes []refusal.Code
	for _, f := range framesIn(out) {
		if f.Notice != nil {
			codes = append(codes, f.Notice.Code)
		}
	}
	assert.Contains(t, codes, refusal.CodeStreamSkipped)
}

// The ending of a view whose sources finished or are gone names each once: those that
// finished, then those gone.
func TestTheFinishedEndingNamesEachSourceOnce(t *testing.T) {
	t.Parallel()
	web1 := ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "web-1"}
	for _, tc := range []struct {
		name           string
		sources        []ScopeSource
		gone, finished []bool
		reason         string
	}{
		{"one gone", []ScopeSource{web1}, []bool{true}, []bool{false}, "pods/web-1 in prod was deleted"},
		{"the same gone twice", []ScopeSource{web1, web1}, []bool{true, true}, []bool{false, false}, "pods/web-1 in prod was deleted"},
		{"two gone", web1Web2.Sources, []bool{true, true}, []bool{false, false}, "pods/web-1 in prod, pods/web-2 in prod were deleted"},
		{"one finished", []ScopeSource{web1}, []bool{false}, []bool{true}, "pods/web-1 in prod finished"},
		{"the same finished twice", []ScopeSource{web1, web1}, []bool{false, false}, []bool{true, true}, "pods/web-1 in prod finished"},
		{"two finished", web1Web2.Sources, []bool{false, false}, []bool{true, true}, "pods/web-1 in prod, pods/web-2 in prod finished"},
		{"one gone, then one finished", web1Web2.Sources, []bool{true, false}, []bool{false, true}, "pods/web-2 in prod finished; pods/web-1 in prod was deleted"},
		{"one finished and then gone", []ScopeSource{web1}, []bool{true}, []bool{true}, "pods/web-1 in prod was deleted"},
		{"one finished, one excluded", web1Web2.Sources, []bool{false, false}, []bool{true, false}, "pods/web-1 in prod finished"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, refusal.New(refusal.CodeFinished, tc.reason), finishedEnding(tc.sources, outlooksOf(Scope{Sources: tc.sources}, tc.gone, tc.finished)))
		})
	}
}

// A previous instance that finished before the tail's start is skipped though the
// start excludes it, at its add and where catching up stands it: the tail was never
// going to read it, so its old exclusion decides no ending. A finished pod whose only
// other instance is denied then ends the tail as unauthorized, not read-failed (G42).
func TestAnExcludedInstanceTheTailIsPastIsSkipped(t *testing.T) {
	t.Parallel()
	st := sourced(web1Stream(), 0)
	previous := st
	previous.gen.instance, previous.last = containerID("uid-web-1", "app", 9), containerID("uid-web-1", "app", 9)
	previous.finishedAt = at(time.Second).UnixNano()
	failed, denied := exclusionOf(previous), exclusionOf(st)
	failed.Reason, denied.Reason = refusal.CodeReadFailed, refusal.CodeDenied
	start := pageCursor{scope: web1Scope, dir: logline.Newer, start: logline.Bound{At: logline.Cursor{Timestamp: at(time.Minute)}}, excluded: []Exclusion{failed, denied}}
	tl := newTail(nil, "7", &kubelet.Claim{}, nil, start, nil, TailRequest{Scope: web1Scope, Since: timeAt(time.Minute)})
	tl.outlooks = outlooksOf(web1Scope, nil, []bool{true})
	current, old := &tailReader{r: &reader{st: st}}, &tailReader{r: &reader{st: previous}}
	streams := []stream{previous, st}

	tl.add(old, streams)
	tl.add(current, streams)
	tl.stand(start, streams, true)

	assert.Equal(t, readerSkipped, old.state)
	assert.Equal(t, readerExcluded, current.state)
	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view"), tl.viewEnding())
}

// A reader the tail does not read keeps the hole the start cursor owes its instance,
// which none of its lines will carry, and the tail names it as it ends (G21).
func TestAReaderTheTailDoesNotReadKeepsTheHoleItsCursorOwes(t *testing.T) {
	t.Parallel()
	st := sourced(web1Stream(), 0)
	hole := &logline.Gap{After: at(time.Second), Before: at(2 * time.Second)}
	start := pageCursor{scope: web1Scope, dir: logline.Newer, positions: map[InstanceKey]position{keyOf(st): {hole: hole}}, excluded: []Exclusion{exclusionOf(st)}}
	tl := newTail(nil, "7", &kubelet.Claim{}, nil, start, nil, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	tl.outlooks = outlooksOf(web1Scope, nil, nil)
	tr := &tailReader{r: &reader{st: st}}
	// As newReader leaves it: the hole is the reader's from there.
	delete(tl.unread, keyOf(st))

	tl.add(tr, []stream{st})

	require.Equal(t, readerExcluded, tr.state)
	assert.Equal(t, hole, tr.r.hole)
	assert.Empty(t, tl.unread)

	out := make(chan TailFrame, 10)
	err := tl.end(t.Context(), out, nil)
	close(out)
	got, _ := refusal.As(err)
	assert.Equal(t, refusal.CodeReadFailed, got.Code)
	assert.Equal(t, new(holeNotice(st.lineKey(), *hole)), (<-out).Notice)
	assert.Empty(t, out)
}

// A tail ends once nothing more can come from its view: each source is gone, or no
// reader of it still reads and it is finished or a pod whose instances are all
// excluded. A view whose every instance is excluded ends unauthorized or read-failed,
// naming each container once; any other ends finished. A workload that can get new
// pods never ends it (G42).
func TestATailEndsOnceNothingMoreCanComeFromItsView(t *testing.T) {
	t.Parallel()
	web1, web2 := sourced(web1Stream(), 0), sourced(web2Running(), 1)
	web1Previous := web1
	web1Previous.gen.instance = containerID("uid-web-1", "app", 9)
	// web-1's app waits to restart: a plain request serves its last instance.
	web1Waiting := web1
	web1Waiting.current, web1Waiting.last = "", web1.gen.instance
	web1Sidecar := web1
	web1Sidecar.key.ContainerName = "istio-proxy"
	readFailed := refusal.New(refusal.CodeReadFailed, "no container of this view could be read: prod/web-1/app, prod/web-2/app")
	job := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceJob, Name: "batch"}}}
	// web-1 named by itself, then by its container.
	web1Twice := Scope{Sources: []ScopeSource{web1Web2.Sources[0], web1Web2.Sources[0]}}
	web1Twice.Sources[0].Containers = nil
	for _, tc := range []struct {
		name           string
		scope          Scope
		gone, finished []bool
		readers        []endingReader
		want           error
	}{
		{"both excluded", web1Web2, nil, nil, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"one denied, one failed", web1Web2, nil, nil, []endingReader{{web1, readerExcluded, refusal.CodeDenied}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"both denied", web1Web2, nil, nil, []endingReader{{web1, readerExcluded, refusal.CodeDenied}, {web2, readerExcluded, refusal.CodeDenied}}, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view")},
		{"one excluded, one reading", web1Web2, nil, nil, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerReading, ""}}, nil},
		{"a previous instance read to its end", web1Web2, nil, nil, []endingReader{{web1Previous, readerEnded, ""}, {web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"a previous instance excluded too", web1Web2, nil, nil, []endingReader{{web1Previous, readerExcluded, refusal.CodeReadFailed}, {web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"a workload's pods all excluded", webScope, nil, nil, []endingReader{{sourced(web1, 0), readerExcluded, refusal.CodeReadFailed}, {sourced(web2, 0), readerExcluded, refusal.CodeReadFailed}}, nil},
		{"both finished", web1Web2, nil, []bool{true, true}, []endingReader{{web1, readerEnded, ""}, {web2, readerEnded, ""}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod finished")},
		{"finished, one still reading", web1Web2, nil, []bool{true, true}, []endingReader{{web1, readerEnded, ""}, {web2, readerReading, ""}}, nil},
		{"a container waiting to restart, read to its end, beside an excluded one", web1Scope, nil, nil, []endingReader{{web1Waiting, readerEnded, ""}, {web1Sidecar, readerExcluded, refusal.CodeReadFailed}}, nil},
		{"a stopped container in a running pod", web1Web2, nil, []bool{false, true}, []endingReader{{web1, readerEnded, ""}, {web2, readerEnded, ""}}, nil},
		{"both gone", web1Web2, []bool{true, true}, nil, []endingReader{{web1, readerReading, ""}, {web2, readerReading, ""}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod were deleted")},
		{"one finished, one gone", web1Web2, []bool{false, true}, []bool{true, false}, []endingReader{{web1, readerEnded, ""}, {web2, readerLeft, ""}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod finished; pods/web-2 in prod was deleted")},
		{"one excluded, one gone", web1Web2, []bool{false, true}, nil, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerReading, ""}}, refusal.New(refusal.CodeFinished, "pods/web-2 in prod was deleted")},
		{"a finished pod's earlier instance read, its current one excluded", web1Web2, nil, []bool{true, true}, []endingReader{{web1Previous, readerEnded, ""}, {web1, readerExcluded, refusal.CodeDenied}, {web2, readerExcluded, refusal.CodeDenied}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod, pods/web-2 in prod finished")},
		{"finished pods whose instances are all excluded", web1Web2, nil, []bool{true, true}, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerExcluded, refusal.CodeReadFailed}}, readFailed},
		{"one excluded, one finished", web1Web2, nil, []bool{false, true}, []endingReader{{web1, readerExcluded, refusal.CodeReadFailed}, {web2, readerEnded, ""}}, refusal.New(refusal.CodeFinished, "pods/web-2 in prod finished")},
		{"a finished Job", job, nil, []bool{true}, []endingReader{{web1, readerEnded, ""}}, refusal.New(refusal.CodeFinished, "jobs/batch in prod finished")},
		{"a Job not finished", job, nil, nil, []endingReader{{web1, readerEnded, ""}}, nil},
		{"no source", Scope{}, nil, nil, []endingReader{{web1, readerEnded, ""}}, nil},
		{"a pod named twice, its instance excluded", web1Twice, nil, nil, []endingReader{{sourced(web1, 0, 1), readerExcluded, refusal.CodeReadFailed}}, refusal.New(refusal.CodeReadFailed, "no container of this view could be read: prod/web-1/app")},
		{"a pod named twice, its instance reading", web1Twice, nil, []bool{true, true}, []endingReader{{sourced(web1, 0, 1), readerReading, ""}}, nil},
		{"a pod named twice, finished and read", web1Twice, nil, []bool{true, true}, []endingReader{{sourced(web1, 0, 1), readerEnded, ""}}, refusal.New(refusal.CodeFinished, "pods/web-1 in prod finished")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tl := endingTail(tc.scope, tc.gone, tc.finished, tc.readers)

			assert.Equal(t, tc.want, tl.viewEnding())
		})
	}
}

// The cluster denies the one pod of a view live. The stream-excluded notice names the
// instance, and the tail ends unauthorized, in words that name none: the cluster denied
// the whole view (G42).
func TestATailWhoseOnePodIsDeniedLiveEndsUnauthorized(t *testing.T) {
	t.Parallel()
	const key = "prod/web-1/app"
	s := twoWebs()
	svc, _ := followService(t, s)
	svc.set.timing.Retry = time.Millisecond
	resp, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	takeRecords(t, resp.Frames, 2)

	// The follow's connection closes, and its next try is refused.
	s.SetRefusal(key, &logstest.Denial{Code: http.StatusForbidden, Message: "no"})
	s.End(key)

	n := takeFrame(t, resp.Frames).Notice
	require.NotNil(t, n)
	assert.Equal(t, refusal.CodeStreamExcluded, n.Code)
	require.NotNil(t, n.Exclusion)
	assert.Equal(t, exclusionOf(web1Stream()).Key(), n.Exclusion.Key())
	assert.Equal(t, refusal.CodeDenied, n.Exclusion.Reason)
	assert.Equal(t, new(refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view")), endedFrame(t, resp.Frames))
}

// A pod named by itself whose one container is excluded and another not yet started
// does not end the tail: the second's instance will be read (G42).
func TestATailOfAPodWithAContainerStartingDoesNotEnd(t *testing.T) {
	t.Parallel()
	tl := endingTail(web1Scope, nil, nil, []endingReader{{sourced(web1Stream(), 0), readerExcluded, refusal.CodeReadFailed}})
	tl.outlooks[0] = outlookMore

	assert.NoError(t, tl.viewEnding())
}

// A previous instance the tail does not read, as one that finished before its start,
// was not read: a finished pod whose only other instance is denied ends the tail as
// unauthorized, not finished (G42).
func TestAnInstanceTheTailSkipsIsNotRead(t *testing.T) {
	t.Parallel()
	web1 := sourced(web1Stream(), 0)
	previous := web1
	previous.gen.instance = containerID("uid-web-1", "app", 9)
	tl := endingTail(web1Scope, nil, []bool{true}, []endingReader{{previous, readerSkipped, ""}, {web1, readerExcluded, refusal.CodeDenied}})

	assert.Equal(t, refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view"), tl.viewEnding())
}

// A resolve that could not apply the view's filters, for want of nodes, shows no
// instance, so a source that finished meanwhile does not end the tail: its lines may
// match once the nodes are back. A source that is gone still does (G39, G42).
func TestAFinishedSourceDoesNotEndATailWhoseFiltersCouldNotBeApplied(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	tl := viewTail(t, f, Scope{Sources: web1Scope.Sources, Filters: zoneScope.Filters})
	require.Equal(t, []outlook{outlookRestarts}, tl.outlooks)

	for _, n := range webNodes() {
		f.store.Delete(t, n)
	}
	f.store.Apply(t, inPhase(webPod("web-1", "node-a", container{name: "app"}, container{name: "istio-proxy"}), "Succeeded"))
	noteAgain(t, tl, f)

	assert.Equal(t, []outlook{outlookUnknown}, tl.outlooks)
	assert.NoError(t, tl.viewEnding())

	for _, n := range webNodes() {
		f.store.Apply(t, n)
	}
	noteAgain(t, tl, f)

	assert.Equal(t, refusal.New(refusal.CodeFinished, "pods/web-1 in prod finished"), tl.viewEnding())

	for _, n := range webNodes() {
		f.store.Delete(t, n)
	}
	f.store.Delete(t, webObjects()[2])
	noteAgain(t, tl, f)

	assert.Equal(t, []outlook{outlookGone}, tl.outlooks)
	assert.Equal(t, refusal.New(refusal.CodeFinished, "pods/web-1 in prod was deleted"), tl.viewEnding())
}

// The file holds web-1's last line, which the tail has not sent, when the mirror loses
// its nodes and records web-1's deletion. The view's zone filter cannot be applied, and
// the tail still sends the line, then ends finished (G42).
func TestATailOfADeletedPodSendsItsLastLineThoughTheNodesAreMissing(t *testing.T) {
	t.Parallel()
	tl, f := heldWeb1(t, Scope{Sources: web1Scope.Sources, Filters: zoneScope.Filters}, 21)
	for _, n := range webNodes() {
		f.store.Delete(t, n)
	}
	f.store.Delete(t, webObjects()[2])
	out := make(chan TailFrame, 8)

	require.NoError(t, sendEnded(t.Context(), out, tl.end(t.Context(), out, tl.reconcile(t.Context(), out))))

	close(out)
	require.NotNil(t, tl.retry, "the resolve waits for the nodes")
	frames := framesIn(out)
	require.Len(t, frames, 2)
	assert.Equal(t, []int{21}, secondsOf(frameRecords(t, frames[:1])))
	assert.Equal(t, new(refusal.New(refusal.CodeFinished, "pods/web-1 in prod was deleted")), frames[1].Ended)
}

// A tail that met a 401 on one instance and another server on a second ends by the
// server, whichever it met first: the 401 says nothing the caller can act on there.
func TestATailThatMetAnotherServerEndsByItThoughA401CameFirst(t *testing.T) {
	t.Parallel()
	moved := fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch)
	tl := liveTailOf()
	out := make(chan TailFrame, 1)

	tl.keepFatal(unauthorized())
	tl.keepFatal(moved)
	err := tl.endingAtClose(t.Context(), tl.end(t.Context(), out, nil))

	assert.Equal(t, moved, err)
	require.NoError(t, sendEnded(t.Context(), out, err))
	assert.Equal(t, &errIdentityMoved, (<-out).Ended)
}

// A follow the tail holds ends on another server, and a step then answers another
// failure, as a second follow that cannot start does: the tail ends as revoked, not by
// that failure.
func TestATailEndsAsRevokedOnceAFollowOfItMetAnotherServer(t *testing.T) {
	t.Parallel()
	server := webServer()
	svc, f := followService(t, server)
	f.lease.serverUID = "uid-2"
	tl := followedTailFrom(t, svc, f, server, false)
	hf := tailReaderOf(t, tl, web1A).following
	require.Eventually(t, func() bool { return hf.State().EndedBy != nil }, testutil.Timeout, time.Millisecond)

	err := tl.endingAtClose(t.Context(), tl.end(t.Context(), make(chan TailFrame, 10), errors.New("boom")))

	assert.ErrorIs(t, err, cluster.ErrIdentityMismatch)
}

// A tail whose loop ended before it looked at a follow it holds ends by the other
// server that follow met: a watch's ending skips the look, and a follow can end during
// a refusal's drain.
func TestATailEndsByAnotherServerAFollowMetThoughItsLoopNeverLooked(t *testing.T) {
	t.Parallel()
	server := webServer()
	svc, f := followService(t, server)
	f.lease.serverUID = "uid-2"
	tl := followedTailFrom(t, svc, f, server, false)
	hf := tailReaderOf(t, tl, web1A).following
	require.Eventually(t, func() bool { return hf.State().EndedBy != nil }, testutil.Timeout, time.Millisecond)

	err := tl.endingAtClose(t.Context(), ErrTooMany)

	assert.ErrorIs(t, err, cluster.ErrIdentityMismatch)
}

// A follow the tail lets go of without its loop having taken it, as a joiner's is when
// the tail ends first, still tells the tail of another server it ended on.
func TestATailNotesAnotherServerOfAFollowItLetsGoUntaken(t *testing.T) {
	t.Parallel()
	server := webServer()
	svc, f := followService(t, server)
	f.lease.serverUID = "uid-2"
	tl := followedTailFrom(t, svc, f, server, false)
	tr := tailReaderOf(t, tl, web1A)
	hf := tr.following
	tr.following = nil
	require.Eventually(t, func() bool { return hf.State().EndedBy != nil }, testutil.Timeout, time.Millisecond)

	tl.releaseNow(hf, nil)

	assert.ErrorIs(t, tl.claim.Move.Err(), cluster.ErrIdentityMismatch)
}

// A step of the loop that answers another failure ends the tail as revoked once a
// read of it has met another server, and sends what the tail holds first.
func TestATailEndsAsRevokedOnceAReadOfItMetAnotherServer(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 2)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	out := make(chan TailFrame, 10)
	tl.claim.Move.Note(fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch))

	err = tl.end(t.Context(), out, errors.New("boom"))
	close(out)

	assert.Equal(t, errIdentityMoved, err)
	var records []logline.Record
	for f := range out {
		require.NotNil(t, f.Record, "a frame that is not a record: %s", describeFrame(f))
		records = append(records, *f.Record)
	}
	assert.Equal(t, []int{0, 1, 2}, secondsOf(records))
}

// web-1's and web-2's follows both meet a 401. Whichever change the loop takes first,
// the tail ends by web-1's, the first instance by key (G42).
func TestFollowsThatFailTogetherEndTheTailByTheFirstInstance(t *testing.T) {
	t.Parallel()
	for _, first := range []InstanceKey{web1A, web2A} {
		t.Run(first.PodName, func(t *testing.T) {
			t.Parallel()
			s := webServer()
			s.SetRefusal("prod/web-1/app", &logstest.Denial{Code: http.StatusUnauthorized, Message: "web-1"})
			s.SetRefusal("prod/web-2/app", &logstest.Denial{Code: http.StatusUnauthorized, Message: "web-2"})
			tl, ctx := reconcilingTail(t, webMirror(t), s, TailRequest{Scope: webScope, Since: timeAt(0)})
			require.NoError(t, tl.reconcile(ctx, nil))
			takeFollows(t, ctx, tl, 2)
			for _, key := range []InstanceKey{web1A, web2A} {
				tr := tailReaderOf(t, tl, key)
				require.Eventually(t, func() bool { return tr.following.State().Ended }, testutil.Timeout, time.Millisecond)
			}
			want := followFailure(tailReaderOf(t, tl, web1A).following)
			require.Error(t, want)
			_, changed := tl.followEnded(ctx, nil, tailReaderOf(t, tl, first))
			require.Error(t, changed)

			err := tl.end(ctx, make(chan TailFrame, 64), changed)

			assert.Equal(t, want, err)
		})
	}
}
