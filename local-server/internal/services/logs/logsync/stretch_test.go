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
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// followed is a registry over a fresh file, web1's row, and a handle on web1's syncer
// whose reads go to b under tries. after is the registry's timer: nil fails the test
// when a timer runs.
func followed(t *testing.T, b *logstest.Backend, tries Tries, after func(time.Duration) <-chan time.Time) (*Registry, int64, *Handle) {
	t.Helper()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	return reg, row, followedOn(t, reg, row, b, tries, after)
}

// followedOn is followed over reg's row.
func followedOn(t *testing.T, reg *Registry, row int64, b *logstest.Backend, tries Tries, after func(time.Duration) <-chan time.Time) *Handle {
	t.Helper()
	reg.after = after
	if after == nil {
		reg.after = func(d time.Duration) <-chan time.Time {
			t.Errorf("a timer of %v ran", d)
			fired := make(chan time.Time, 1)
			fired <- time.Now()
			return fired
		}
	}
	h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get), Tries: tries})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	return h
}

// twoClaims is a registry over a fresh file that a second claim also holds open, so
// the registry's close leaves the file open, and web1's row. The manager is files.
func twoClaims(t *testing.T) (files *logstore.Manager, reg *Registry, row int64) {
	t.Helper()
	files = testFiles(t, noJanitor)
	file, row := web1File(t, files)
	other, err := files.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, other.Close()) })
	reg = NewRegistry(file, servesWeb1, nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	return files, reg, row
}

// timers is a registry timer that tells started each wait it starts and fires when
// the test sends on fire. A nil fire never fires, but is no nil channel: a wait holds
// its timer across the follow's changes only while the timer is set.
func timers(started chan<- time.Duration, fire <-chan time.Time) func(time.Duration) <-chan time.Time {
	if fire == nil {
		fire = make(chan time.Time)
	}
	return func(d time.Duration) <-chan time.Time {
		started <- d
		return fire
	}
}

// driveFollow puts on h's syncer a connected follow that the test drives: it starts
// at start, nil for the log's beginning, and saves through a tail of reg's file that
// continues the chunk ending at prev.
func driveFollow(t *testing.T, reg *Registry, row int64, h *Handle, start, prev *logstore.Pos) *follow {
	t.Helper()
	tail, err := reg.file.OpenTail(row, prev, start == nil)
	require.NoError(t, err)
	f := newFollow(place{at: start}, tail, h.s.commits.Load())
	// The tail it writes when the test ends, which a cut has replaced.
	t.Cleanup(func() { _ = f.read().tail.Close(context.Background(), nil) })
	f.setConnected(true)
	h.s.follow.Store(f)
	return f
}

// receive is the follow taking lines off the wire, which it has not saved.
func receive(f *follow, lines []logstore.Line) {
	f.read().received.Store(&lines[len(lines)-1].Pos)
}

// commit is the follow receiving lines and saving them, once they have landed.
func commit(t *testing.T, reg *Registry, row int64, f *follow, lines []logstore.Line) {
	t.Helper()
	rx, err := reg.file.ListenForStreamChanges(row)
	require.NoError(t, err)
	defer rx.Close()
	receive(f, lines)
	tail := f.read().tail
	require.NoError(t, tail.Write(t.Context(), lines))
	last := lines[len(lines)-1].Pos
	for c := tail.Committed(); c == nil || c.Compare(last) < 0; c = tail.Committed() {
		select {
		case <-rx.Chan():
		case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
			t.Fatal("the follow's lines never landed")
		}
	}
}

// setState sets the follow's state and tells its holders.
func setState(f *follow, state FollowState) {
	f.publish(func(v *followView) { v.state = state })
}

// webOneFollowedFrom30 is a follow of web-1 from 10:00:30, the newest saved line,
// that has saved up to 10:00:40.
func webOneFollowedFrom30(t *testing.T, reg *Registry, row int64, h *Handle) *follow {
	t.Helper()
	_, err := reg.file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(20, 30)}}, false)
	require.NoError(t, err)
	f := driveFollow(t, reg, row, h, new(posAt(30)), new(posAt(30)))
	commit(t, reg, row, f, web1Lines(31, 40))
	return f
}

// newerFrom is a demand going newer from the line at second n.
func newerFrom(n int) Demand {
	line := PassedLineOf(web1Line(n))
	return Demand{At: posAt(n), From: &line, Want: 100, Keep: keepAll}
}

// answered is how a Cover call ended.
type answered struct {
	o   Outcome
	err error
}

// covering sends d on h from a goroutine of its own, and is where its end arrives.
func covering(ctx context.Context, h *Handle, d Demand) <-chan answered {
	done := make(chan answered, 1)
	go func() {
		o, err := h.Cover(ctx, d)
		done <- answered{o, err}
	}()
	return done
}

// A demand past what a connected follow has saved, which holds nothing more, ends Live
// at once: it sends no request and starts no timer. One below is the file's, and ends
// Covered.
func TestADemandAtAQuietFollowEndsLiveWithNoWait(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	reg, row, h := followed(t, b, PageTries, nil)
	webOneFollowedFrom30(t, reg, row, h)

	o, err := h.Cover(t.Context(), newerFrom(40))
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Live}, o)

	o, err = h.Cover(t.Context(), newerFrom(35))
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Covered}, o)
	assert.Empty(t, b.Requests())
}

// The follow has saved up to 10:00:40 and holds 10:00:41 and 10:00:42. A demand waits
// for the commit of 10:00:42, the last line it held when the demand came, and no
// further; the next demand there ends Live.
func TestADemandWaitsForTheLinesTheFollowHolds(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started, fire := make(chan time.Duration), make(chan time.Time)
	reg, row, h := followed(t, b, PageTries, timers(started, fire))
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 42))

	done := covering(t.Context(), h, newerFrom(40))
	assert.Equal(t, 2*DefaultTiming.Flush, testutil.Recv(t, started, "the demand's wait"))
	// Received moves on once the demand has noted it: it waits for 10:00:42 alone.
	receive(f, web1Lines(43, 43))
	require.NoError(t, f.read().tail.Write(t.Context(), web1Lines(41, 42)))

	assert.Equal(t, answered{o: Outcome{Ending: Covered}}, testutil.Recv(t, done, "the demand's end"))
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(20, 42), lines)
	assert.Empty(t, b.Requests())

	receive(f, web1Lines(42, 42))
	o, err := h.Cover(t.Context(), newerFrom(42))
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Live}, o)
}

// A demand going newer past every line the follow holds waits for none: they lie
// behind its reader. It ends Live with no timer.
func TestADemandGoingNewerPastWhatTheFollowHoldsEndsLive(t *testing.T) {
	t.Parallel()
	reg, row, h := followed(t, web1Backend(), PageTries, nil)
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 42))

	o, err := h.Cover(t.Context(), newerFrom(45))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Live}, o)
}

// A demand going older waits for the line the follow held when it first looked, and
// for none received during the wait, one below its place included. It ends Covered
// with the stretch from the commit down to the demand proved, so the walk goes on
// below it: a second demand from the same place would fail the reader
// (errNoProgress).
func TestADemandGoingOlderDoesNotWaitForALineReceivedDuringItsWait(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	// Unbuffered and read once: a second wait would never start its timer.
	started := make(chan time.Duration)
	reg, row, h := followed(t, b, PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 41))

	done := covering(t.Context(), h, Demand{At: posAt(50), Dir: logline.Older, Want: 10, Keep: keepAll})
	testutil.Recv(t, started, "the demand's wait")
	receive(f, web1Lines(43, 43))
	require.NoError(t, f.read().tail.Write(t.Context(), web1Lines(41, 41)))

	want := Outcome{Ending: Covered, Proved: []Proved{{From: posAt(41).Next(), To: posAt(50).Prev()}}}
	assert.Equal(t, answered{o: want}, testutil.Recv(t, done, "the demand's end"))
	assert.Empty(t, b.Requests())
}

// A demand whose ctx has ended is refused at a quiet follow, as in the queue: it gets
// no Live answer, sends no request and starts no timer.
func TestADemandWhoseContextHasEndedIsRefusedAtAQuietFollow(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	reg, row, h := followed(t, b, PageTries, nil)
	webOneFollowedFrom30(t, reg, row, h)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := h.Cover(ctx, newerFrom(40))

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, b.Requests())
}

// A follow that reads from a new place while a demand waits on its commit has left
// the lines it held to a demand. The waiting one looks again at once, with no commit
// and before its timer fires. Below the new start it is the queue's, which reads the
// gap up to the start. A start below the last line saved, as a node's fast clock
// gives, is that line instead: the demand stands at the new read, which holds nothing.
func TestADemandWaitingOnAFollowThatReadsFromANewPlaceLooksAgain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cut, start int
		ending     Ending
		requests   int
		saved      []logstore.Line
	}{
		"below the new start":     {50, 50, Covered, 1, web1Lines(20, 50)},
		"a start below the saved": {39, 40, Live, 0, web1Lines(20, 40)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := web1Backend()
			started := make(chan time.Duration)
			// The demand's timer never fires.
			reg, row, h := followed(t, b, PageTries, timers(started, nil))
			f := webOneFollowedFrom30(t, reg, row, h)
			receive(f, web1Lines(41, 42))

			done := covering(t.Context(), h, newerFrom(40))
			testutil.Recv(t, started, "the demand's wait")
			require.NoError(t, f.cutAt(h.s, posAt(tc.cut), false))

			a := testutil.Recv(t, done, "the demand's end")
			require.NoError(t, a.err)
			assert.Equal(t, tc.ending, a.o.Ending)
			assert.Equal(t, new(posAt(tc.start)), f.read().start)
			assert.Len(t, b.Requests(), tc.requests)
			_, lines := saved(t, reg, row)
			assert.Equal(t, tc.saved, lines)
		})
	}
}

// A follow that drops the lines it held as its GET ends says both in one view. A
// demand that waited on them waits on the outage instead, and on the lines the next
// GET brings under a deadline of their own: the first wait's has passed by then.
func TestADemandWaitingOnLinesTheFollowDropsWaitsAfresh(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started := make(chan time.Duration)
	var fires []chan time.Time
	after := func(d time.Duration) <-chan time.Time {
		fire := make(chan time.Time, 1)
		fires = append(fires, fire)
		started <- d
		return fire
	}
	tries := Tries{Waits: []time.Duration{time.Minute}}
	reg, row, h := followed(t, b, tries, after)
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 42))

	done := covering(t.Context(), h, newerFrom(40))
	assert.Equal(t, 2*DefaultTiming.Flush, testutil.Recv(t, started, "the wait for the commit"))
	f.drop()
	assert.Equal(t, FollowState{}, f.view.Load().state)
	assert.Equal(t, time.Minute, testutil.Recv(t, started, "the wait for the follow"))
	// The first wait's deadline passes during the outage.
	fires[0] <- time.Now()
	receive(f, web1Lines(41, 42))
	f.setConnected(true)
	assert.Equal(t, 2*DefaultTiming.Flush, testutil.Recv(t, started, "the second wait for the commit"))
	require.NoError(t, f.read().tail.Write(t.Context(), web1Lines(41, 42)))

	assert.Equal(t, answered{o: Outcome{Ending: Covered}}, testutil.Recv(t, done, "the demand's end"))
	assert.Empty(t, b.Requests())
}

// A follow that ends while a demand waits on it answers the demand no longer: the
// queue reads the stretch it left.
func TestADemandWaitingOnAFollowThatEndsIsTheQueues(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started := make(chan time.Duration)
	// The demand's timer never fires.
	reg, row, h := followed(t, b, PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{})

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	f.leave(h.s)

	a := testutil.Recv(t, done, "the demand's end")
	require.NoError(t, a.err)
	assert.NotEqual(t, Failed, a.o.Ending)
	assert.Len(t, b.Requests(), 1)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(20, 59), lines)
}

// A read's places are loaded as one: a line the writer has saved is held no longer.
func TestAReadsPlacesAreOfOneMoment(t *testing.T) {
	t.Parallel()
	reg, row, h := followed(t, web1Backend(), PageTries, nil)
	f := webOneFollowedFrom30(t, reg, row, h)

	since, held := f.read().places()
	assert.Equal(t, posAt(40), since)
	assert.Nil(t, held)

	receive(f, web1Lines(41, 42))
	since, held = f.read().places()
	assert.Equal(t, posAt(40), since)
	assert.Equal(t, new(posAt(42)), held)
}

// A follow that reads from a new place closes the ReadReplaced its holder took before
// the swap, and hands out the new read's.
func TestAFollowThatReadsFromANewPlaceTellsItsHolder(t *testing.T) {
	t.Parallel()
	reg, row, h := followed(t, web1Backend(), PageTries, nil)
	f := webOneFollowedFrom30(t, reg, row, h)
	hf := &Following{f: f, h: h}
	replaced := hf.ReadReplaced()

	require.NoError(t, f.cutAt(h.s, posAt(50), false))

	testutil.Wait(t, replaced, "the swap")
	assert.NotEqual(t, replaced, hf.ReadReplaced())
}

// A follow that does not save what it holds within two flush intervals fails the
// demand.
func TestADemandWhoseHeldLinesAreNotSavedFails(t *testing.T) {
	t.Parallel()
	started, fire := make(chan time.Duration), make(chan time.Time)
	reg, row, h := followed(t, web1Backend(), PageTries, timers(started, fire))
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 42))

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	fire <- time.Now()

	a := testutil.Recv(t, done, "the demand's end")
	require.NoError(t, a.err)
	assert.Equal(t, Failed, a.o.Ending)
	assert.ErrorIs(t, a.o.Cause, errUnsaved)
	rf, _ := refusal.As(a.o.Cause)
	assert.Equal(t, refusal.CodeReadFailed, rf.Code)
}

// A demand waiting on the follow's commit fails when the registry closes, though
// another claim keeps the file open, and so does one sent after.
func TestADemandWaitingForACommitEndsWhenTheRegistryCloses(t *testing.T) {
	t.Parallel()
	_, reg, row := twoClaims(t)
	started := make(chan time.Duration)
	h := followedOn(t, reg, row, web1Backend(), PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 41))

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, reg.Close())

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, logstore.ErrClosed)
	_, err := h.Cover(t.Context(), newerFrom(40))
	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// A demand waiting on the follow's commit when the registry closes with a cause gets
// that cause, as one in the queue does: a cache's clear reaches it as the clear, not
// as a bare close or a line the follow did not save.
func TestADemandWaitingForACommitEndsWithTheClosesCause(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	_, reg, row := twoClaims(t)
	started := make(chan time.Duration)
	h := followedOn(t, reg, row, web1Backend(), PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 41))

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, reg.CloseWith(boom))

	assert.Equal(t, boom, testutil.Recv(t, done, "the demand's end").err)
}

// A demand waiting on the follow's commit ends with its context.
func TestADemandWaitingForACommitEndsWithItsContext(t *testing.T) {
	t.Parallel()
	started := make(chan time.Duration)
	reg, row, h := followed(t, web1Backend(), PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 41))
	ctx, cancel := context.WithCancel(t.Context())

	done := covering(ctx, h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	cancel()

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, context.Canceled)
}

// A demand waiting on the follow's commit fails when the file closes under the
// registry, as a Clear closes it.
func TestADemandWaitingForACommitEndsWhenTheFileCloses(t *testing.T) {
	t.Parallel()
	files, reg, row := twoClaims(t)
	started := make(chan time.Duration)
	h := followedOn(t, reg, row, web1Backend(), PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 41))

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, files.Clear(1))

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, logstore.ErrClosed)
}

// A demand at the follow's stretch once the registry has closed is refused, though
// the follow it read is still there and connected.
func TestADemandAtTheFollowAfterTheRegistryClosesIsRefused(t *testing.T) {
	t.Parallel()
	reg, row, h := followed(t, web1Backend(), PageTries, nil)
	webOneFollowedFrom30(t, reg, row, h)
	require.NoError(t, reg.Close())

	_, err := h.Cover(t.Context(), newerFrom(40))

	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// A handle that holds a follow which ended holds none of the one that took its place:
// at that one's outage its demand waits, as a page's does.
func TestTheHolderOfAnEndedFollowWaitsAtTheNextOnesOutage(t *testing.T) {
	t.Parallel()
	started := make(chan time.Duration)
	reg, row, h := followed(t, web1Backend(), PageTries, timers(started, nil))
	old := driveFollow(t, reg, row, h, new(posAt(30)), nil)
	old.leave(h.s)
	h.holdFollow(old, 1)
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{Failure: errors.New("the connection broke")})
	ctx, cancel := context.WithCancel(t.Context())

	done := covering(ctx, h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	cancel()

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, context.Canceled)
}

// A page's demand at a follow that stays disconnected waits as long as the page's
// tries wait together, then fails with the follow's failure.
func TestADemandAtADisconnectedFollowFailsAfterItsTries(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started, fire := make(chan time.Duration), make(chan time.Time)
	tries := Tries{Waits: []time.Duration{time.Second, 2 * time.Second}}
	reg, row, h := followed(t, b, tries, timers(started, fire))
	f := webOneFollowedFrom30(t, reg, row, h)
	broke := errors.New("the connection broke")
	setState(f, FollowState{FailingSince: at(41 * time.Second), Failure: broke})

	done := covering(t.Context(), h, newerFrom(40))
	assert.Equal(t, 3*time.Second, testutil.Recv(t, started, "the demand's wait"))
	fire <- time.Now()

	a := testutil.Recv(t, done, "the demand's end")
	require.NoError(t, a.err)
	assert.Equal(t, Failed, a.o.Ending)
	assert.ErrorIs(t, a.o.Cause, broke)
	rf, _ := refusal.As(a.o.Cause)
	assert.Equal(t, refusal.CodeReadFailed, rf.Code)
	assert.Empty(t, b.Requests())
}

// A demand that waits on a follow another server failed notes it for its caller: the
// demand's own failure names only a read that failed.
func TestADemandAtAFollowThatMetAnotherServerNotesItForItsCaller(t *testing.T) {
	t.Parallel()
	started, fire := make(chan time.Duration, 1), make(chan time.Time, 1)
	reg, row, h := followed(t, web1Backend(), Tries{}, timers(started, fire))
	var move kubelet.ServerMove
	h.caller.Move = &move
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{Failure: fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch)})
	fire <- time.Now()

	o, err := h.Cover(t.Context(), newerFrom(40))
	require.NoError(t, err)

	assert.Equal(t, Failed, o.Ending)
	assert.ErrorIs(t, move.Err(), cluster.ErrIdentityMismatch)
}

// A demand that relies on a connected follow whose claim met another server notes it
// for its caller, though the follow has yet to publish it: its GET closes first.
func TestADemandAtAConnectedFollowWhoseClaimMetAnotherServerNotesItForItsCaller(t *testing.T) {
	t.Parallel()
	reg, row, h := followed(t, web1Backend(), PageTries, nil)
	var move, claimed kubelet.ServerMove
	h.caller.Move = &move
	f := webOneFollowedFrom30(t, reg, row, h)
	f.move = &claimed
	claimed.Note(cluster.ErrIdentityMismatch)

	o, err := h.Cover(t.Context(), Demand{At: posAt(50), Dir: logline.Older, Want: 10, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Covered, o.Ending)
	assert.ErrorIs(t, move.Err(), cluster.ErrIdentityMismatch)
}

// A demand with no tries at a follow not yet connected fails with no wait.
func TestADemandWithNoTriesAtAnUnconnectedFollowFailsAtOnce(t *testing.T) {
	t.Parallel()
	started, fire := make(chan time.Duration, 1), make(chan time.Time, 1)
	reg, row, h := followed(t, web1Backend(), Tries{}, timers(started, fire))
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{})
	fire <- time.Now()

	o, err := h.Cover(t.Context(), newerFrom(40))
	require.NoError(t, err)

	assert.Equal(t, Failed, o.Ending)
	assert.ErrorIs(t, o.Cause, errDisconnected)
	assert.Zero(t, testutil.Recv(t, started, "the demand's wait"))
}

// A follow that connects again while a demand waits on it ends the demand Live. A
// failure of the follow meanwhile costs the demand none of its tries.
func TestADemandAtAFollowThatConnectsAgainEndsLive(t *testing.T) {
	t.Parallel()
	started := make(chan time.Duration)
	tries := Tries{Waits: []time.Duration{time.Second}}
	reg, row, h := followed(t, web1Backend(), tries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{})

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	setState(f, FollowState{Failure: errors.New("the connection broke")})
	setState(f, FollowState{Connected: true})

	assert.Equal(t, answered{o: Outcome{Ending: Live}}, testutil.Recv(t, done, "the demand's end"))
}

// A follow that connects as the wait's timer fires ends the demand Live.
func TestADemandAtAFollowThatConnectsAsItsTimerFiresEndsLive(t *testing.T) {
	t.Parallel()
	started, fire := make(chan time.Duration), make(chan time.Time, 1)
	reg, row, h := followed(t, web1Backend(), PageTries, timers(started, fire))
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{Failure: errors.New("the connection broke")})

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	// The state changes with no wake of its own: the timer is what the demand hears.
	v := *f.view.Load()
	v.state = FollowState{Connected: true}
	f.view.Store(&v)
	fire <- time.Now()

	assert.Equal(t, answered{o: Outcome{Ending: Live}}, testutil.Recv(t, done, "the demand's end"))
}

// A follow that saves past a waiting demand, and connects again, hands it to the
// queue, which finds the file holding its place: it ends Covered, not Live, which
// would skip the lines past it.
func TestADemandAtAFollowThatSavesPastItIsCovered(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started := make(chan time.Duration)
	reg, row, h := followed(t, b, PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{})

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	commit(t, reg, row, f, web1Lines(41, 45))
	setState(f, FollowState{Connected: true})

	assert.Equal(t, answered{o: Outcome{Ending: Covered}}, testutil.Recv(t, done, "the demand's end"))
	assert.Empty(t, b.Requests())
}

// A demand waiting on a disconnected follow ends with its context.
func TestADemandWaitingOnADisconnectedFollowEndsWithItsContext(t *testing.T) {
	t.Parallel()
	started := make(chan time.Duration)
	reg, row, h := followed(t, web1Backend(), PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{})
	ctx, cancel := context.WithCancel(t.Context())

	done := covering(ctx, h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	cancel()

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, context.Canceled)
}

// A demand cancelled as its follow meets another server still notes it for its caller,
// whose page or tail ends by it ahead of the cancel.
func TestADemandCancelledAtAFollowThatMetAnotherServerNotesItForItsCaller(t *testing.T) {
	t.Parallel()
	started := make(chan time.Duration)
	reg, row, h := followed(t, web1Backend(), PageTries, timers(started, nil))
	var move kubelet.ServerMove
	h.caller.Move = &move
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{})
	ctx, cancel := context.WithCancel(t.Context())

	done := covering(ctx, h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	setState(f, FollowState{Failure: fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch)})
	cancel()

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, context.Canceled)
	assert.ErrorIs(t, move.Err(), cluster.ErrIdentityMismatch)
}

// A demand waiting on a disconnected follow fails when the registry closes.
func TestADemandWaitingOnADisconnectedFollowEndsWhenTheRegistryCloses(t *testing.T) {
	t.Parallel()
	started := make(chan time.Duration)
	reg, row, h := followed(t, web1Backend(), PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{})

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, reg.Close())

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, logstore.ErrClosed)
}

// A demand waiting on a disconnected follow fails when the file closes under the
// registry, as a Clear closes it.
func TestADemandWaitingOnADisconnectedFollowEndsWhenTheFileCloses(t *testing.T) {
	t.Parallel()
	files, reg, row := twoClaims(t)
	started := make(chan time.Duration)
	h := followedOn(t, reg, row, web1Backend(), PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{})

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, files.Clear(1))

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, logstore.ErrClosed)
}

// A handle that holds the follow gets Live at a disconnected follow, with no wait: its
// tail judges the outage by its own clock.
func TestTheFollowsHolderGetsLiveAtADisconnectedFollow(t *testing.T) {
	t.Parallel()
	reg, row, h := followed(t, web1Backend(), PageTries, nil)
	f := webOneFollowedFrom30(t, reg, row, h)
	setState(f, FollowState{Failure: errors.New("the connection broke")})
	h.holdFollow(f, 1)

	o, err := h.Cover(t.Context(), newerFrom(40))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Live}, o)
}

// Before its first commit the follow's stretch lies past its start.
func TestTheFollowsStretchLiesPastItsStartBeforeItsFirstCommit(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	reg, row, h := followed(t, b, PageTries, nil)
	_, err := reg.file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(20, 30)}}, false)
	require.NoError(t, err)
	driveFollow(t, reg, row, h, new(posAt(30)), new(posAt(30)))

	o, err := h.Cover(t.Context(), newerFrom(30))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Live}, o)
	assert.Empty(t, b.Requests())
}

// A demand going older from the follow's stretch, at a connected follow that holds
// nothing, ends Covered with the stretch down to the last commit proved.
func TestADemandGoingOlderAtAQuietFollowProvesItsStretch(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	reg, row, h := followed(t, b, PageTries, nil)
	webOneFollowedFrom30(t, reg, row, h)

	o, err := h.Cover(t.Context(), Demand{At: posAt(45), Dir: logline.Older, Want: 10, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(40).Next(), To: posAt(45).Prev()}}}, o)
	assert.Empty(t, b.Requests())
}

// A follow from the log's beginning that has saved nothing makes the whole row its
// stretch: a demand going older proves it down to the beginning, where the walk ends.
func TestAFollowFromTheBeginningHoldsTheWholeRowUntilItCommits(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	reg, row, h := followed(t, b, PageTries, nil)
	driveFollow(t, reg, row, h, nil, nil)

	o, err := h.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Live}, o)

	o, err = h.Cover(t.Context(), Demand{At: posAt(10), Dir: logline.Older, Want: 10, Keep: keepAll})
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: logstore.Oldest, To: posAt(10).Prev()}}}, o)
	assert.Empty(t, b.Requests())
}

// A stretch below the follow's start is demanded and read, up to the start and no
// further: the follow reads on from there.
func TestAStretchBelowTheFollowsStartIsRead(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	reg, row, h := followed(t, b, PageTries, nil)
	driveFollow(t, reg, row, h, new(posAt(30)), nil)

	o, err := h.Cover(t.Context(), Demand{At: from(10), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Covered, o.Ending)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 30), lines)
	assert.Len(t, b.Requests(), 1)
}

// A demand the queue meets in the follow's stretch, a follow having started since
// Cover looked, is no answer of its own: a walk that got it as Covered would spend on
// it the one repeat a restart needs.
func TestAQueuedDemandInTheFollowsStretchIsNoAnswer(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	reg, row, h := followed(t, b, PageTries, nil)
	webOneFollowedFrom30(t, reg, row, h)

	_, err := h.s.cover(t.Context(), h, newerFrom(40), nil, false)

	assert.ErrorIs(t, err, errTailed)
	assert.Empty(t, b.Requests())
}

// Cover answers at the follow a demand the queue met in its stretch. Here the span
// that held the demand's place is evicted, and a follow starts below it, while the
// queue serves the demand.
func TestCoverAnswersAtTheFollowADemandTheQueueMetInItsStretch(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.Bytes = 0
	reg, row := testRegistry(t, ret, servesWeb1)
	b := web1Backend()
	h := followedOn(t, reg, row, b, PageTries, nil)
	_, err := reg.file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(31, 40)}}, false)
	require.NoError(t, err)
	reg.beforeHold = func() {
		assert.NoError(t, reg.file.Sweep(t.Context()))
		driveFollow(t, reg, row, h, new(posAt(30)), nil)
	}

	o, err := h.Cover(t.Context(), newerFrom(35))
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Live}, o)
	assert.Empty(t, b.Requests())
}

// A follow saves its first line past a waiting demand, into a chunk linked to
// nothing. The follow proves nothing below its first line, so the queue reads the gap
// the demand stands in.
func TestADemandTheFollowSavesPastReadsTheGapBelowItsFirstLine(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started := make(chan time.Duration)
	reg, row, h := followed(t, b, PageTries, timers(started, nil))
	f := driveFollow(t, reg, row, h, new(posAt(30)), nil)
	receive(f, web1Lines(41, 41))

	done := covering(t.Context(), h, Demand{At: from(35), Want: 100, Keep: keepAll})
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, f.read().tail.Write(t.Context(), web1Lines(41, 41)))

	a := testutil.Recv(t, done, "the demand's end")
	require.NoError(t, a.err)
	assert.Equal(t, Covered, a.o.Ending)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(35, 41), lines)
	assert.Len(t, b.Requests(), 1)
}

// A follow whose held lines the writer leaves out at a timestamp a replacement holds
// does not strand the demand waiting on them: the writer counts them as committed, and
// the queue reads from the backend the one the replacement does not hold. The log has
// two lines at 10:00:42, and the replacement the first alone.
func TestADemandAtLinesLeftOutAtAReplacedTimestampReadsThemAgain(t *testing.T) {
	t.Parallel()
	b := logstest.NewBackend()
	b.Refused = asStatus
	stamp42 := at(42 * time.Second).Format(logline.KubeletTimeFormat)
	for n := range 60 {
		b.Add(fmt.Sprintf("%s line %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n))
		if n == 42 {
			b.Add(stamp42 + " extra")
		}
	}
	extra := logstore.Line{TS: posAt(42).TS, Ord: 1, Message: "extra"}
	started := make(chan time.Duration, 16)
	reg, row, h := followed(t, b, PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	_, err := reg.file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(42, 42), Replace: true}}, false)
	require.NoError(t, err)
	held := append(web1Lines(41, 42), extra)
	receive(f, held)

	done := covering(t.Context(), h, newerFrom(42))
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, f.read().tail.Write(t.Context(), held))

	a := testutil.Recv(t, done, "the demand's end")
	require.NoError(t, a.err)
	assert.NotEqual(t, Failed, a.o.Ending)
	assert.Equal(t, &extra.Pos, f.read().tail.Committed())
	_, lines := saved(t, reg, row)
	assert.Contains(t, lines, extra)
	assert.NotEmpty(t, b.Requests())
}

// What a demand does is a function of one look at the follow. A timer that has fired
// fails it only where the look finds nothing else.
func TestAViewsStep(t *testing.T) {
	t.Parallel()
	broke := errors.New("the connection broke")
	// newer is a demand going newer from 10:00:40 at a connected follow that has saved
	// up to there, and older one going older from 10:00:50.
	newer := demandLook{next: posAt(40).Next(), since: posAt(40), connected: true}
	older := demandLook{dir: logline.Older, next: posAt(50).Prev(), since: posAt(40), connected: true}
	with := func(v demandLook, change func(*demandLook)) demandLook {
		change(&v)
		return v
	}
	proved := func(from logstore.Pos) []Proved { return []Proved{{From: from, To: posAt(50).Prev()}} }
	for name, c := range map[string]struct {
		v      demandLook
		step   step
		ending Ending
		proved []Proved
		cause  error
		err    error
	}{
		"a quiet follow is the live end":                {v: newer, ending: Live},
		"going older a quiet follow proves its stretch": {v: older, proved: proved(posAt(40).Next())},
		"from the log's beginning the proof starts there": {
			v: with(older, func(v *demandLook) { v.since = logstore.Oldest }), proved: proved(logstore.Oldest),
		},
		"a place the follow has saved is the queue's": {
			v: with(newer, func(v *demandLook) { v.since = posAt(41) }), step: stepAskQueue,
		},
		"a held line ahead is waited for": {
			v: with(newer, func(v *demandLook) { v.held = new(posAt(42)) }), step: stepAwaitCommit,
		},
		"going newer a held line behind is not": {
			v: with(newer, func(v *demandLook) { v.next, v.held = posAt(45).Next(), new(posAt(42)) }), ending: Live,
		},
		"going older every held line is waited for": {
			v: with(older, func(v *demandLook) { v.held = new(posAt(42)) }), step: stepAwaitCommit,
		},
		"a demand that has waited waits for no line received since": {
			v:      with(older, func(v *demandLook) { v.since, v.held, v.awaited = posAt(42), new(posAt(43)), new(posAt(42)) }),
			proved: proved(posAt(42).Next()),
		},
		"a wait goes on until its line is saved": {
			v: with(newer, func(v *demandLook) { v.held, v.awaited = new(posAt(42)), new(posAt(42)) }), step: stepAwaitCommit,
		},
		"whatever the follow has saved below it": {
			v:    with(newer, func(v *demandLook) { v.since, v.held, v.awaited = posAt(41), new(posAt(42)), new(posAt(42)) }),
			step: stepAwaitCommit,
		},
		"a line not saved in time fails the demand": {
			v:      with(newer, func(v *demandLook) { v.held, v.awaited, v.unsaved = new(posAt(42)), new(posAt(42)), true }),
			ending: Failed, cause: errUnsaved,
		},
		"though the follow saved a line below it": {
			v:      with(newer, func(v *demandLook) { v.since, v.awaited, v.unsaved = posAt(41), new(posAt(42)), true }),
			ending: Failed, cause: errUnsaved,
		},
		"a commit that lands with the timer is the queue's": {
			v:    with(newer, func(v *demandLook) { v.since, v.awaited, v.unsaved = posAt(42), new(posAt(42)), true }),
			step: stepAskQueue,
		},
		"going older a commit that lands with the timer proves the stretch": {
			v:      with(older, func(v *demandLook) { v.since, v.awaited, v.unsaved = posAt(42), new(posAt(42)), true }),
			proved: proved(posAt(42).Next()),
		},
		"a follow not connected is waited for": {
			v: with(newer, func(v *demandLook) { v.connected, v.failure = false, broke }), step: stepAwaitFollow,
		},
		"its holder gets the live end, going newer": {
			v: with(newer, func(v *demandLook) { v.connected, v.follows = false, true }), ending: Live,
		},
		"its holder waits too, going older": {
			v: with(older, func(v *demandLook) { v.connected, v.follows = false, true }), step: stepAwaitFollow,
		},
		"a follow that stays disconnected fails the demand": {
			v:      with(newer, func(v *demandLook) { v.connected, v.failure, v.disconnected = false, broke, true }),
			ending: Failed, cause: broke,
		},
		"with no failure to name": {
			v:      with(newer, func(v *demandLook) { v.connected, v.disconnected = false, true }),
			ending: Failed, cause: errDisconnected,
		},
		"a follow that connects with the timer is the live end": {
			v: with(newer, func(v *demandLook) { v.disconnected = true }), ending: Live,
		},
		"a close that comes with the commit's timer ends the demand": {
			v:   with(newer, func(v *demandLook) { v.awaited, v.unsaved, v.ended = new(posAt(42)), true, errSyncerEnded }),
			err: errSyncerEnded,
		},
		"a close that comes with the follow's timer ends the demand": {
			v:   with(newer, func(v *demandLook) { v.connected, v.disconnected, v.ended = false, true, errFileClosed }),
			err: errFileClosed,
		},
		"a close ends a demand at a connected follow": {
			v: with(newer, func(v *demandLook) { v.ended = errSyncerEnded }), err: errSyncerEnded,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st, o, err := c.v.step()

			assert.Equal(t, c.step, st)
			assert.ErrorIs(t, err, c.err)
			assert.Equal(t, c.ending, o.Ending)
			assert.Equal(t, c.proved, o.Proved)
			assert.ErrorIs(t, o.Cause, c.cause)
		})
	}
}

// A demand waits for the line the follow held at its first look. What the follow
// receives before the wait starts, or while it lasts, does not move it.
func TestAViewAwaitsTheLineHeldAtItsFirstLook(t *testing.T) {
	t.Parallel()
	v := demandLook{dir: logline.Older, next: posAt(50).Prev(), since: posAt(40), connected: true, held: new(posAt(42))}

	st, _, _ := v.decide()
	require.Equal(t, stepAwaitCommit, st)

	v.held = new(posAt(43))
	st, _, _ = v.decide()
	require.Equal(t, stepAwaitCommit, st)
	assert.Equal(t, new(posAt(42)), v.awaited)

	v.since = posAt(42)
	st, o, err := v.decide()
	require.NoError(t, err)
	assert.Equal(t, stepAnswer, st)
	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: posAt(42).Next(), To: posAt(50).Prev()}}}, o)
}

// A demand that waits for 10:00:41 and 10:00:42 goes on waiting when the follow saves
// 10:00:41 alone: its one wait is for the last line the follow held.
func TestADemandWaitsThroughAPartCommit(t *testing.T) {
	t.Parallel()
	started := make(chan time.Duration)
	reg, row, h := followed(t, web1Backend(), PageTries, timers(started, nil))
	f := webOneFollowedFrom30(t, reg, row, h)
	receive(f, web1Lines(41, 42))
	// A second listener tells the test the first commit has reached the demand's bus.
	rx, err := reg.file.ListenForStreamChanges(row)
	require.NoError(t, err)
	defer rx.Close()

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, f.read().tail.Write(t.Context(), web1Lines(41, 41)))
	testutil.Recv(t, rx.Chan(), "the first commit")
	select {
	case a := <-done:
		t.Fatalf("the demand ended at the part commit: %+v", a)
	// A bounded wait for a negative: the demand must stay waiting.
	case <-time.After(50 * time.Millisecond):
	}
	require.NoError(t, f.read().tail.Write(t.Context(), web1Lines(42, 42)))

	assert.Equal(t, answered{o: Outcome{Ending: Covered}}, testutil.Recv(t, done, "the demand's end"))
}

// A demand waiting on a follow that another replaces answers to the new one: here the
// new follow has saved past the demand's place, so the file holds it.
func TestADemandWaitingOnAReplacedFollowAnswersToTheNewOne(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started := make(chan time.Duration)
	reg, row, h := followed(t, b, PageTries, timers(started, nil))
	old := webOneFollowedFrom30(t, reg, row, h)
	setState(old, FollowState{Failure: errors.New("the connection broke")})

	done := covering(t.Context(), h, newerFrom(40))
	testutil.Recv(t, started, "the demand's wait")
	require.NoError(t, old.read().tail.Close(t.Context(), nil))
	next := driveFollow(t, reg, row, h, new(posAt(40)), new(posAt(40)))
	commit(t, reg, row, next, web1Lines(41, 45))

	assert.Equal(t, answered{o: Outcome{Ending: Covered}}, testutil.Recv(t, done, "the demand's end"))
	assert.Empty(t, b.Requests())
}

// A follow whose writer has failed saves none of the lines it holds. A demand past
// its last commit waits on it as on a follow that is not connected, as long as its
// caller's tries together, and not on a commit no writer will bring.
func TestADemandAtAFollowWhoseWriterFailedWaitsAsAtAnOutage(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started := make(chan time.Duration)
	reg, row, dir := bubbleFile(t, b, servesWeb1)
	h := followedOn(t, reg, row, b, PageTries, timers(started, nil))
	f := driveFollow(t, reg, row, h, new(posAt(30)), new(posAt(30)))
	commit(t, reg, row, f, web1Lines(31, 40))
	refuseLines(t, dir)
	receive(f, web1Lines(41, 41))
	require.NoError(t, f.read().tail.Write(t.Context(), web1Lines(41, 41)))
	testutil.Wait(t, f.read().tail.Failed(), "the writer's failure")
	ctx, cancel := context.WithCancel(t.Context())

	done := covering(ctx, h, newerFrom(40))

	assert.Equal(t, 750*time.Millisecond, testutil.Recv(t, started, "the demand's wait"))
	cancel()
	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, context.Canceled)
	assert.Empty(t, b.Requests())
}

// A demand waiting on a commit when the writer fails stops waiting for it once its
// timer fires, and waits on the follow as at an outage: it does not fail for a line
// no writer will save.
func TestADemandWaitingForACommitTheWriterFailsWaitsAsAtAnOutage(t *testing.T) {
	t.Parallel()
	b := web1Backend()
	started, fire := make(chan time.Duration), make(chan time.Time, 1)
	reg, row, dir := bubbleFile(t, b, servesWeb1)
	h := followedOn(t, reg, row, b, PageTries, timers(started, fire))
	f := driveFollow(t, reg, row, h, new(posAt(30)), new(posAt(30)))
	commit(t, reg, row, f, web1Lines(31, 40))
	receive(f, web1Lines(41, 41))
	ctx, cancel := context.WithCancel(t.Context())

	done := covering(ctx, h, newerFrom(40))
	require.Equal(t, 2*reg.timing.Flush, testutil.Recv(t, started, "the wait for the commit"))
	refuseLines(t, dir)
	require.NoError(t, f.read().tail.Write(t.Context(), web1Lines(41, 41)))
	testutil.Wait(t, f.read().tail.Failed(), "the writer's failure")
	fire <- time.Now()

	assert.Equal(t, 750*time.Millisecond, testutil.Recv(t, started, "the wait for the follow"))
	cancel()
	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end").err, context.Canceled)
}

// A handle counts its instance's follows' commits: none with no follow, none while the
// follow only holds a line it received, one for each commit, and all of them once the
// follow has ended. The next follow counts on from there.
func TestFollowCommitsMovesWithTheFollowsCommits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := backendUpTo(30)
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		saveUpTo(t, reg, row, 30)
		h := handleOn(t, reg, row, b)
		assert.Zero(t, h.FollowCommits())

		hf := followOn(t, h, nil)
		tick()
		assert.Zero(t, h.FollowCommits(), "a follow's start is no commit")

		b.Add(web1Text(31))
		synctest.Wait()
		require.Equal(t, new(posAt(31)), hf.f.read().received.Load())
		assert.Zero(t, h.FollowCommits(), "a line received is not yet saved")
		tick()
		assert.Equal(t, uint64(1), h.FollowCommits())

		hf.Release()
		tick()
		require.Nil(t, followOf(h))
		assert.Equal(t, uint64(1), h.FollowCommits(), "an ended follow's commits stay counted")

		next := followOn(t, h, nil)
		tick()
		require.NotSame(t, hf.f, next.f)
		assert.Equal(t, uint64(1), h.FollowCommits(), "the next follow counts on from the last")
		b.Add(web1Text(32))
		tick()
		assert.Equal(t, uint64(2), h.FollowCommits())
	})
}

// A follow's commits never go down: a new writer counts on from the one it replaced,
// a read that drops what it held keeps the count, and a follow that ends leaves it to
// the syncer.
func TestFollowCommitsOutlastAWritersReplacementAndTheFollowsEnd(t *testing.T) {
	t.Parallel()
	reg, row, h := followed(t, web1Backend(), PageTries, nil)
	f := webOneFollowedFrom30(t, reg, row, h)
	assert.Equal(t, uint64(1), h.FollowCommits())

	require.NoError(t, f.cutAt(h.s, posAt(40), false))
	assert.Equal(t, uint64(1), h.FollowCommits(), "a new writer counts on from the old")
	commit(t, reg, row, f, web1Lines(41, 42))
	assert.Equal(t, uint64(2), h.FollowCommits())

	f.drop()
	assert.Equal(t, uint64(2), h.FollowCommits(), "a read that drops what it held keeps the count")

	f.leave(h.s)
	require.Nil(t, followOf(h))
	assert.Equal(t, uint64(2), h.FollowCommits(), "an ended follow's commits stay counted")
}
