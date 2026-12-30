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
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

func TestAHandleKeepsEachWritesHoldUntilItLetsGo(t *testing.T) {
	t.Parallel()
	var released []int
	h := &Handle{}

	h.hold(func() { released = append(released, 1) })
	h.hold(func() { released = append(released, 2) })

	assert.Empty(t, released)
	h.held()
	assert.Equal(t, []int{1, 2}, released)
}

func TestAWriteThatCommitsAfterReleaseIsLetGoAtOnce(t *testing.T) {
	t.Parallel()
	released := false
	h := &Handle{released: true}

	h.hold(func() { released = true })

	assert.True(t, released)
	assert.Nil(t, h.held)
}

// Two callers of one instance share its syncer, which ends once both have released
// it; the next caller starts another (case 1).
func TestCallersOfOneInstanceShareItsSyncer(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()

	a, other := handleOn(t, reg, row, b), handleOn(t, reg, row, b)
	require.Same(t, a.s, other.s)

	a.Release()
	a.Release()
	assert.Equal(t, 1, a.s.holds, "a second release does nothing")
	other.Release()
	testutil.Wait(t, a.s.done, "the syncer's end")

	next := handleOn(t, reg, row, b)
	assert.NotSame(t, a.s, next.s)
}

// A syncer whose last handle is released while it reads is the one the next caller
// takes: no second syncer reads the row beside it, and it goes on once its read ends.
func TestASyncerTakenWhileItReadsForACallerThatLeftGoesOn(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	hold := make(chan struct{})
	b.Script(logstest.Answer{Hold: hold})
	first := handleOn(t, reg, row, b)

	done := make(chan error, 1)
	go func() {
		_, err := first.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		done <- err
	}()
	require.Eventually(t, func() bool { return len(b.Requests()) == 1 }, testutil.Timeout, time.Millisecond)
	first.Release()
	second := handleOn(t, reg, row, b)
	require.Same(t, first.s, second.s)
	// Released and taken again before the syncer has looked.
	second.Release()
	third := handleOn(t, reg, row, b)
	require.Same(t, first.s, third.s)

	close(hold)
	require.NoError(t, testutil.Recv(t, done, "the first demand's end"))
	_, err := third.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
	require.NoError(t, err, "the syncer still serves")
	assert.Len(t, b.Requests(), 1)
}

// A panic of a demand's read is raised on its caller's goroutine, and the syncer
// serves the next demand.
func TestAPanicOfADemandsReadIsRaisedOnItsCaller(t *testing.T) {
	t.Parallel()
	calls := 0
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
		if calls++; calls == 1 {
			panic("locate broke")
		}
		return web1Log, true, nil
	}
	reg, row := testRegistry(t, noJanitor, locate)
	h := handleOn(t, reg, row, web1Backend())
	d := Demand{At: from(10), Want: 10, Keep: keepAll}

	assert.PanicsWithValue(t, "locate broke", func() { _, _ = h.Cover(t.Context(), d) })
	_, err := h.Cover(t.Context(), d)
	assert.NoError(t, err)
}

// A demand whose gap another demand's read filled while it waited ends Covered with
// no request.
func TestADemandWhoseGapWasFilledSendsNoRequest(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	d := Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keepAll}

	_, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)
	o, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered}, o)
	assert.Len(t, b.Requests(), 1)
}

// A demand below a chunk that another read found to begin the log ends Covered with
// no request, proves the lost gap before it, and holds that chunk until its caller
// walks: the walk crosses the gap to the chunk. Until then a sweep, over a budget of
// that chunk, takes an unheld chunk in its place.
func TestADemandBeforeTheLogsBeginningSendsNoRequest(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.Bytes = bytesOf(web1Lines(10, 12))
	file, row := testFile(t, ret)
	reg := NewRegistry(file, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(10, 12), AtBeginning: true}})
	require.NoError(t, err)
	saveUnheld(t, file, row, 20, 22)
	b := web1Backend()
	h := handleOn(t, reg, row, b)

	o, err := h.Cover(t.Context(), Demand{At: from(5), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered, Proved: []Proved{{From: from(5).Next(), To: posAt(10).Prev()}}}, o)
	assert.Empty(t, b.Requests())
	require.NoError(t, file.Sweep(t.Context()))
	chunks, _ := saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.Equal(t, posAt(10), chunks[0].From)
	h.Walked()
	saveUnheld(t, file, row, 20, 22)
	require.NoError(t, file.Sweep(t.Context()))
	chunks, _ = saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.Equal(t, posAt(20), chunks[0].From)
}

// Two demands for one gap, sent at once, run one after the other: the second waits
// while the first's read is held open, then finds the gap filled and sends no request.
func TestTwoDemandsForOneGapShareOneRead(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	hold := make(chan struct{})
	b.Script(logstest.Answer{Hold: hold})
	d := Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keepAll}
	cover := func(h *Handle) <-chan Outcome {
		done := make(chan Outcome, 1)
		go func() {
			o, err := h.Cover(t.Context(), d)
			assert.NoError(t, err)
			done <- o
		}()
		return done
	}

	first := cover(handleOn(t, reg, row, b))
	require.Eventually(t, func() bool { return len(b.Requests()) == 1 }, testutil.Timeout, time.Millisecond)
	second := cover(handleOn(t, reg, row, b))
	// A bounded wait for what must not happen: the second demand reads beside the
	// held one.
	testutil.NoRecv(t, second, 50*time.Millisecond, "the second demand, while the first's read is held")
	assert.Len(t, b.Requests(), 1)

	close(hold)
	assert.Equal(t, Covered, testutil.Recv(t, first, "the first demand's end").Ending)
	assert.Equal(t, Outcome{Ending: Covered}, testutil.Recv(t, second, "the second demand's end"))
	assert.Len(t, b.Requests(), 1)
}

// A demand cancelled after its first batch leaves the lines its read received saved,
// and the rest of its gap a live gap.
func TestACancelledDemandLeavesWhatItReadSaved(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.WriteBatch = 3
	reg, row := testRegistry(t, ret, servesWeb1)
	ctx, cancel := context.WithCancel(t.Context())
	keep := func(ts int64, _ string) bool {
		if ts == posAt(14).TS {
			cancel()
		}
		return true
	}

	_, err := handleOn(t, reg, row, web1Backend()).Cover(ctx, Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keep})

	assert.ErrorIs(t, err, context.Canceled)
	chunks, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 14), lines, "the first batch and the one it was in")
	gap, ok := logstore.CoverageOf(chunks, true, nil).GapAt(posAt(15))
	require.True(t, ok)
	assert.True(t, gap.Live())
	assert.Nil(t, gap.Before)
}

// A demand cancelled while its read waits for the kubelet's next line leaves the lines
// the read received saved.
func TestADemandCancelledWhileItsReadWaitsLeavesWhatItReadSaved(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(stallAfter(web1Backend().Get, 5))})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	ctx, cancel := context.WithCancel(t.Context())
	received := make(chan struct{})
	keep := func(ts int64, _ string) bool {
		if ts == posAt(14).TS {
			close(received)
		}
		return true
	}
	done := make(chan error, 1)
	go func() {
		_, err := h.Cover(ctx, Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keep})
		done <- err
	}()

	testutil.RecvClosed(t, received, "the read's fifth line")
	cancel()

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end"), context.Canceled)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 14), lines)
}

// A registry that closes under a read writes what the read received before it closes
// the file.
func TestARegistryThatClosesWritesWhatItsReadReceived(t *testing.T) {
	t.Parallel()
	files := testFiles(t, noJanitor)
	file, row := web1File(t, files)
	reg := NewRegistry(file, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
	h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(stallAfter(web1Backend().Get, 5))})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	received := make(chan struct{})
	keep := func(ts int64, _ string) bool {
		if ts == posAt(14).TS {
			close(received)
		}
		return true
	}
	done := make(chan error, 1)
	go func() {
		_, err := h.Cover(t.Context(), Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keep})
		done <- err
	}()

	testutil.RecvClosed(t, received, "the read's fifth line")
	require.NoError(t, reg.Close())

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end"), logstore.ErrClosed)
	again, _ := web1File(t, files)
	after := NewRegistry(again, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
	t.Cleanup(func() { assert.NoError(t, after.Close()) })
	_, lines := saved(t, after, row)
	assert.Equal(t, web1Lines(10, 14), lines)
}

// A cancelled demand whose last batch fails to write ends with that failure.
func TestACancelledDemandFailsWhenItsLastWriteFails(t *testing.T) {
	t.Parallel()
	errMirror := errors.New("mirror closed")
	var failing atomic.Bool
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
		if failing.Load() {
			return kubelet.Log{}, false, errMirror
		}
		return web1Log, true, nil
	}
	reg, row := testRegistry(t, noJanitor, locate)
	ctx, cancel := context.WithCancel(t.Context())
	keep := func(int64, string) bool {
		failing.Store(true)
		cancel()
		return true
	}

	_, err := handleOn(t, reg, row, web1Backend()).Cover(ctx, Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keep})

	assert.ErrorIs(t, err, errMirror)
}

// A demand cancelled during its read's last write ends with the context's error, and
// what the read received is saved.
func TestADemandCancelledDuringItsLastWriteEndsWithTheContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	// The first locate is before the GET, the second before the read's one write.
	locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
		if calls++; calls == 2 {
			cancel()
		}
		return web1Log, true, nil
	}
	reg, row := testRegistry(t, noJanitor, locate)

	_, err := handleOn(t, reg, row, web1Backend()).Cover(ctx, Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keepAll})

	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 2, calls)
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 19), lines)
}

// A write still running WriteGrace after its demand ended fails the demand, so a
// stalled locate cannot hold up the registry's close.
func TestAWriteThatOutlivesItsDemandByTheGraceFails(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	// The first locate is before the GET; the second, before the read's one write,
	// stalls until its context ends.
	locate := func(ctx context.Context, _ Instance) (kubelet.Log, bool, error) {
		if calls++; calls == 2 {
			cancel()
			<-ctx.Done()
			return kubelet.Log{}, false, ctx.Err()
		}
		return web1Log, true, nil
	}
	file, row := testFile(t, noJanitor)
	timing := DefaultTiming
	timing.WriteGrace = time.Millisecond
	reg := NewRegistry(file, locate, servesBy(locate), nil, timing)
	t.Cleanup(func() { _ = reg.Close() })

	_, err := handleOn(t, reg, row, web1Backend()).Cover(ctx, Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keepAll})

	assert.ErrorIs(t, err, errWriteGraceSpent)
	_, lines := saved(t, reg, row)
	assert.Empty(t, lines)
}

// A demand whose gap another demand's read filled holds the span that filled it until
// its own caller has walked, though the other caller has walked and let go. Until
// then a sweep, over a budget of that span, takes an unheld chunk in its place.
func TestADemandWhoseGapWasFilledHoldsItUntilItsCallerWalks(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.Bytes = bytesOf(web1Lines(10, 19))
	file, row := testFile(t, ret)
	reg := NewRegistry(file, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	b := web1Backend()
	d := Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keepAll}
	first, second := handleOn(t, reg, row, b), handleOn(t, reg, row, b)

	_, err := first.Cover(t.Context(), d)
	require.NoError(t, err)
	saveUnheld(t, file, row, 30, 32)
	_, err = second.Cover(t.Context(), d)
	require.NoError(t, err)
	first.Walked()

	require.NoError(t, file.Sweep(t.Context()))
	chunks, _ := saved(t, reg, row)
	require.Len(t, chunks, 1, "the span the demand stood in alone is held")
	assert.Equal(t, posAt(10), chunks[0].From)

	second.Walked()
	saveUnheld(t, file, row, 30, 39)
	require.NoError(t, file.Sweep(t.Context()))
	chunks, _ = saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.Equal(t, posAt(30), chunks[0].From)
}

// A demand whose gap was filled, then evicted before the demand could hold it, reads
// the gap again.
func TestADemandWhoseFilledGapIsEvictedBeforeItsHoldReadsIt(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.Bytes = 0
	file, row := testFile(t, ret)
	reg := NewRegistry(file, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	b := web1Backend()
	d := Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keepAll}
	first, second := handleOn(t, reg, row, b), handleOn(t, reg, row, b)
	_, err := first.Cover(t.Context(), d)
	require.NoError(t, err)
	first.Walked()
	reg.beforeHold = func() { assert.NoError(t, file.Sweep(t.Context())) }

	o, err := second.Cover(t.Context(), d)
	require.NoError(t, err)

	assert.Equal(t, Covered, o.Ending)
	assert.Len(t, b.Requests(), 2, "the evicted gap is read again")
	_, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 19), lines)
}

// A demand standing between two linked chunks holds both: the span holds its place
// only while both stay. Until its caller walks, a sweep over a budget of the two takes
// an unheld chunk in their place.
func TestADemandBetweenTwoLinkedChunksHoldsBoth(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.Bytes = bytesOf(web1Lines(10, 15))
	file, row := testFile(t, ret)
	reg := NewRegistry(file, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	_, err := file.Write(t.Context(), []logstore.Fill{{Stream: row, Lines: web1Lines(10, 12)}})
	require.NoError(t, err)
	_, err = file.Write(t.Context(), []logstore.Fill{{Stream: row, Prev: new(posAt(12)), Lines: web1Lines(14, 16)}})
	require.NoError(t, err)
	h := handleOn(t, reg, row, web1Backend())

	o, err := h.Cover(t.Context(), Demand{At: from(13), Want: 100, Keep: keepAll})
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Covered}, o)

	saveUnheld(t, file, row, 20, 22)
	require.NoError(t, file.Sweep(t.Context()))
	chunks, _ := saved(t, reg, row)
	assert.Len(t, chunks, 2)

	h.Walked()
	saveUnheld(t, file, row, 20, 25)
	require.NoError(t, file.Sweep(t.Context()))
	chunks, _ = saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.Equal(t, posAt(20), chunks[0].From)
}

// What a demand wrote is held until its caller has walked it, and a walk lets go of
// it.
func TestADemandsWriteIsHeldUntilItsCallerWalks(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	h := handleOn(t, reg, row, web1Backend())

	_, err := h.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
	require.NoError(t, err)
	assert.NotNil(t, h.held)

	h.Walked()
	assert.Nil(t, h.held)
	h.Walked()
}

// A demand whose context ends while its read waits ends with the context's error.
func TestADemandEndsWithItsContext(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	b.Script(logstest.Answer{Hold: make(chan struct{})})
	ctx, cancel := context.WithCancel(t.Context())

	done := make(chan error, 1)
	go func() {
		_, err := handleOn(t, reg, row, b).Cover(ctx, Demand{At: from(10), Want: 10, Keep: keepAll})
		done <- err
	}()
	require.Eventually(t, func() bool { return len(b.Requests()) == 1 }, testutil.Timeout, time.Millisecond)
	cancel()

	assert.ErrorIs(t, testutil.Recv(t, done, "the demand's end"), context.Canceled)
}

// A demand whose context has ended is not queued.
func TestADemandWithAnEndedContextIsNotQueued(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := handleOn(t, reg, row, b).Cover(ctx, Demand{At: from(10), Want: 10, Keep: keepAll})

	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, b.Requests())
}

// The registry's close ends a demand waiting on its read, and a demand sent after.
func TestTheRegistrysCloseEndsADemand(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	b.Script(logstest.Answer{Hold: make(chan struct{})})
	h := handleOn(t, reg, row, b)

	done := make(chan error, 1)
	go func() {
		_, err := h.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
		done <- err
	}()
	require.Eventually(t, func() bool { return len(b.Requests()) == 1 }, testutil.Timeout, time.Millisecond)
	require.NoError(t, reg.Close())

	assert.Error(t, testutil.Recv(t, done, "the demand's end"))
	_, err := h.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// A closed registry starts no syncer.
func TestAClosedRegistryStartsNoSyncer(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	require.NoError(t, reg.Close())

	_, err := reg.Handle(row, web1, Caller{})

	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// A registry made over a file that has closed starts no syncer.
func TestARegistryOverAClosedFileStartsNoSyncer(t *testing.T) {
	t.Parallel()
	files := testFiles(t, noJanitor)
	file, row := web1File(t, files)
	require.NoError(t, files.Clear(1))
	reg := NewRegistry(file, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })

	_, err := reg.Handle(row, web1, Caller{})

	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// The file closing under a syncer, as a cache's clear closes it, ends the syncer: a
// demand waiting on its read and one waiting in its queue each end with an error, and
// the registry starts no syncer after.
func TestTheFilesCloseEndsEveryWaitingDemand(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		files := testFiles(t, noJanitor)
		file, row := web1File(t, files)
		reg := NewRegistry(file, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
		t.Cleanup(func() { _ = reg.Close() })
		b := web1Backend()
		b.Script(logstest.Answer{Hold: make(chan struct{})})
		reading, queued := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
			reading <- err
		}()
		synctest.Wait()
		go func() {
			_, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(30), Want: 10, Keep: keepAll})
			queued <- err
		}()
		synctest.Wait()
		require.Len(t, b.Requests(), 1, "the second demand waits behind the first")

		require.NoError(t, files.Clear(1))

		assert.ErrorIs(t, <-reading, logstore.ErrClosed)
		assert.ErrorIs(t, <-queued, logstore.ErrClosed)
		_, err := reg.Handle(row, web1, Caller{})
		assert.ErrorIs(t, err, logstore.ErrClosed)
	})
}

// The registry's close waits for a write stalled in a Locate that does not honour its
// context, as the mirror's reopen does not, past WriteGrace, then returns once the
// Locate does, with no goroutine of the registry left (synctest's end checks it).
func TestTheRegistrysCloseWaitsForAStalledLocateThenReturns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := web1Backend()
		stalled, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
			// The locate before the read's write, its GET sent, stalls.
			if len(b.Requests()) > 0 {
				once.Do(func() { close(stalled) })
				<-release
			}
			return web1Log, true, nil
		}
		reg, row := testRegistry(t, noJanitor, locate)
		done := make(chan error, 1)
		go func() {
			_, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})
			done <- err
		}()
		<-stalled
		closed := make(chan error, 1)
		go func() { closed <- reg.Close() }()

		// Fake time, past the write's grace: the close still waits.
		time.Sleep(2 * DefaultTiming.WriteGrace)
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("the close returned under a stalled locate")
		default:
		}
		close(release)

		require.NoError(t, <-closed)
		assert.ErrorIs(t, <-done, logstore.ErrClosed)
	})
}

// A file that fails a read fails the demand.
func TestADemandFailsWhenTheFileFailsARead(t *testing.T) {
	t.Parallel()
	file, row := testFile(t, noJanitor)
	reg := NewRegistry(file, servesWeb1, servesBy(servesWeb1), nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	h := handleOn(t, reg, row, web1Backend())
	require.NoError(t, file.Close())

	_, err := h.Cover(t.Context(), Demand{At: from(10), Want: 10, Keep: keepAll})

	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// A demand whose caller has sent its GETs reads no further gap: with one GET, after a
// demand from 10:00:10 for three lines, a demand from 10:00:12, the last line saved,
// ends Cut there with no request, and one from a place that is no line ends Cut at
// the nearest cut place back from it (G24).
func TestADemandThatHasSentItsGETsReadsNoFurtherGap(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	h := limitedHandleOn(t, reg, row, b, limitsOf(kubelet.Quota{Gets: 1, Query: 1 << 20}))
	_, err := h.Cover(t.Context(), Demand{At: from(10), Want: 3, Keep: keepAll})
	require.NoError(t, err)

	o, err := h.Cover(t.Context(), Demand{At: posAt(12), From: passed(web1Line(12)), Want: 3, Keep: keepAll})
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Cut, Edge: new(posAt(12)), Cause: errSpent}, o)

	o, err = h.Cover(t.Context(), Demand{At: from(20), Want: 3, Keep: keepAll})
	require.NoError(t, err)
	assert.Equal(t, Outcome{Ending: Cut, Edge: new(posAt(20).Prev()), Cause: errSpent}, o)
	assert.Len(t, b.Requests(), 1)
}

// A try after one that failed reads its gap though its caller has sent its GETs: with
// one GET, which a 503 answers, the try after reads, and the limits cut it past what
// they leave every read. Going newer the one GET holds the demand's lines. Going older
// the read is cut after its one-second window, at 10:00:59. Neither is cut where it
// stands (G19, G24).
func TestARetryReadsThoughItsCallerHasSentItsGETs(t *testing.T) {
	t.Parallel()
	retried := func(t *testing.T, d Demand) (Outcome, []logstore.Line) {
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		b := web1Backend()
		b.Script(unavailable())
		caller := Caller{
			Backend: kubelet.New(b.Get),
			Limits:  limitsOf(kubelet.Quota{Gets: 1, Query: 1 << 20}),
			Tries:   Tries{Waits: []time.Duration{time.Millisecond}},
		}
		h, err := reg.Handle(row, web1, caller)
		require.NoError(t, err)
		t.Cleanup(h.Release)
		o, err := h.Cover(t.Context(), d)
		require.NoError(t, err)
		_, lines := saved(t, reg, row)
		return o, lines
	}
	t.Run("newer", func(t *testing.T) {
		t.Parallel()
		o, lines := retried(t, Demand{At: from(10), Want: 3, Keep: keepAll})
		assert.Equal(t, Outcome{Ending: Covered}, o)
		assert.Equal(t, web1Lines(10, 12), lines)
	})
	t.Run("older", func(t *testing.T) {
		t.Parallel()
		o, lines := retried(t, older(from(60), 3))
		assert.Equal(t, Cut, o.Ending)
		assert.Equal(t, new(posAt(59)), o.Edge)
		assert.Equal(t, web1Lines(59, 59), lines)
	})
}

// A cut that is no line stands at ordinal 0 or math.MaxInt of a timestamp, back the
// way its read goes from the place it is cut at, so the lines between lie past the
// cut.
func TestACutStandsAtACutPlace(t *testing.T) {
	t.Parallel()
	const ts = 5_000
	pos := func(ts int64, ord int) logstore.Pos { return logstore.Pos{TS: ts, Ord: ord} }
	for _, tc := range []struct {
		name string
		at   logstore.Pos
		dir  logline.Direction
		want logstore.Pos
	}{
		{"ordinal 0 stands", pos(ts, 0), logline.Newer, pos(ts, 0)},
		{"the last ordinal stands", pos(ts, math.MaxInt), logline.Older, pos(ts, math.MaxInt)},
		{"before a timestamp, going newer", pos(ts, -1), logline.Newer, pos(ts-1, math.MaxInt)},
		{"inside a timestamp, going newer", pos(ts, 3), logline.Newer, pos(ts, 0)},
		{"before a timestamp, going older", pos(ts, -1), logline.Older, pos(ts, 0)},
		{"inside a timestamp, going older", pos(ts, 3), logline.Older, pos(ts, math.MaxInt)},
		{"before the first moment, going newer", pos(math.MinInt64, -1), logline.Newer, pos(math.MinInt64, -1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, nearestCutPlace(tc.at, tc.dir))
		})
	}
}

// A demand that stands in a gap the file now holds lost, past a finished instance's
// end, sends no request and ends Covered: the walk ends at the gap.
func TestADemandInALostGapSendsNoRequest(t *testing.T) {
	t.Parallel()
	reg, row := savedRegistry(t, noJanitor, servesFinishedWeb1, logstore.Fill{Lines: web1Lines(50, 59), AtEnd: true})
	b := web1Backend()

	o, err := handleOn(t, reg, row, b).Cover(t.Context(), Demand{At: posAt(59), Want: 10, Keep: keepAll})
	require.NoError(t, err)

	assert.Equal(t, Outcome{Ending: Covered}, o)
	assert.Empty(t, b.Requests())
}

// The mirror shows web-1's restart late, so a read of its current log files the next
// instance's first line, written in the second web-1 finished in, under web-1. Once the
// restart is filed the line is gone from web-1, and a read of the next instance files
// it once, under its own (G25).
func TestALineOfTheNextInstanceFiledUnderTheLastIsReadOnceUnderItsOwn(t *testing.T) {
	t.Parallel()
	file, row := testFile(t, noJanitor)
	locate := func(_ context.Context, inst Instance) (kubelet.Log, bool, error) {
		log := web1Log
		log.Instance = inst.ContainerID
		return log, true, nil
	}
	reg := NewRegistry(file, locate, servesBy(locate), nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	b := logstest.NewBackend(stamped(10*time.Second+500*time.Millisecond, "next"))
	d := Demand{At: from(10), Far: upTo(11), Want: 10, Keep: keepAll}
	_, err := handleOn(t, reg, row, b).Cover(t.Context(), d)
	require.NoError(t, err)
	_, lines := saved(t, reg, row)
	require.Len(t, lines, 1)

	next := web1
	next.ContainerID = "id-web-1b"
	done := logstore.Stream{
		Namespace: web1.Namespace, PodName: web1.PodName, PodUID: web1.PodUID, ContainerName: web1.ContainerName,
		ContainerID: web1.ContainerID, FinishedAt: at(10 * time.Second).UnixNano(), LastID: web1.ContainerID, CurrentID: next.ContainerID,
	}
	started := done
	started.ContainerID, started.FinishedAt, started.StartedAt = next.ContainerID, 0, at(10*time.Second).UnixNano()
	ids, err := reg.PutStreams(t.Context(), []logstore.Stream{done, started})
	require.NoError(t, err)
	h, err := reg.Handle(ids[1], next, Caller{Backend: kubelet.New(b.Get)})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	_, err = h.Cover(t.Context(), d)
	require.NoError(t, err)

	_, lines = saved(t, reg, row)
	assert.Empty(t, lines)
	_, lines = saved(t, reg, ids[1])
	assert.Equal(t, []logstore.Line{{TS: at(10*time.Second + 500*time.Millisecond).UnixNano(), Message: "next"}}, lines)
}

// A tail's demand holds its chunks until its caller walks: until then a sweep, over a
// budget of what the demand wrote, takes an unheld chunk in their place.
func TestATailsDemandHoldsItsChunksUntilItsCallerWalks(t *testing.T) {
	t.Parallel()
	ret := noJanitor
	ret.Bytes = bytesOf(web1Lines(10, 19))
	reg, row := testRegistry(t, ret, servesWeb1)
	h := tailHandleOn(t, reg, row, web1Backend(), kubelet.Quota{})

	_, err := h.Cover(t.Context(), Demand{At: from(10), Far: upTo(19), Want: 100, Keep: keepAll})
	require.NoError(t, err)

	chunks, lines := saved(t, reg, row)
	assert.Equal(t, web1Lines(10, 19), lines)
	require.NotEmpty(t, chunks)
	saveUnheld(t, reg.file, row, 30, 32)
	require.NoError(t, reg.file.Sweep(t.Context()))
	held, _ := saved(t, reg, row)
	assert.Equal(t, chunks, held, "the unheld chunk goes in their place")

	h.Walked()
	saveUnheld(t, reg.file, row, 30, 39)
	require.NoError(t, reg.file.Sweep(t.Context()))
	chunks, _ = saved(t, reg, row)
	require.Len(t, chunks, 1)
	assert.Equal(t, posAt(30), chunks[0].From)
}

// A tail's demand reads a second louder than the loud limit whole: over a log with 100
// more lines at 10:00:05, past the 1000 bytes a page reads of a second, a demand from
// 10:00:00 saves every line and ends Covered. One from 10:00:05 that spends its bytes
// on its first line is cut at the second's end, its last line (G38).
func TestATailsDemandReadsALoudSecondWhole(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		from  int
		query int64
		want  Ending
		lines int
	}{
		"within its bytes":      {from: 0, query: 1 << 20, want: Covered, lines: 160},
		"its bytes spent in it": {from: 5, query: 1, want: Cut, lines: 101},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg, row := testRegistry(t, noJanitor, servesWeb1)
			b := backendOf(secondsFrom(0, 59), map[int]int{5: 100})
			h := tailHandleOn(t, reg, row, b, kubelet.Quota{Second: 1000, Query: tc.query})

			o, err := h.Cover(t.Context(), Demand{At: from(tc.from), Want: 1000, Keep: keepAll})
			require.NoError(t, err)

			assert.Equal(t, tc.want, o.Ending)
			assert.NotErrorAs(t, o.Cause, new(kubelet.LoudSecond))
			_, lines := saved(t, reg, row)
			require.Len(t, lines, tc.lines)
			assert.Equal(t, web1Line(tc.from), lines[0])
			if tc.want == Cut {
				assert.Equal(t, &lines[len(lines)-1].Pos, o.Edge)
				assert.Less(t, o.Edge.TS, at(6*time.Second).UnixNano())
			}
		})
	}
}

// Each demand of a tail reads under limits of its own: with one GET a demand, two
// demands each read their gap, where a page's second would end Cut with no request.
func TestEachDemandOfATailReadsUnderLimitsOfItsOwn(t *testing.T) {
	t.Parallel()
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	b := web1Backend()
	h := tailHandleOn(t, reg, row, b, kubelet.Quota{Gets: 1})

	for _, sec := range []int{10, 30} {
		o, err := h.Cover(t.Context(), Demand{At: from(sec), Want: 3, Keep: keepAll})
		require.NoError(t, err)
		assert.Equal(t, Covered, o.Ending)
	}

	assert.Len(t, b.Requests(), 2)
	_, lines := saved(t, reg, row)
	assert.Equal(t, append(web1Lines(10, 12), web1Lines(30, 32)...), lines)
}
