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
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A page writes web-1's lines below the place a live tail stands, then the follow saves
// the next line past it. The tail sends that line alone (step 13, case 22).
func TestALiveTailSendsNoLineAPageWritesBelowIt(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 10, 12)}, false)
	require.NoError(t, err)
	r := liveReader(file, row, web1Stream(), liveEnd, posAt(12*time.Second))
	r.from = new(logsync.PassedLineOf(web1Line(12)))
	frames := runLive(t, liveTailOf(r))
	noFrame(t, frames)

	_, err = file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 9)}, true)
	require.NoError(t, err)
	next := web1Fill(row, 13, 13)
	next.Prev = new(posAt(12 * time.Second))
	_, err = file.Write(t.Context(), []logstore.Fill{next}, false)
	require.NoError(t, err)

	assert.Equal(t, web1Records(13, 13), takeRecords(t, frames, 1))
	noFrame(t, frames)
}

// Over web-1's 10:00:00 to 10:00:05 and 10:00:20 to 10:00:25 saved apart, a live tail
// sends the first span's lines, demands the gap, and sends its lines before the second
// span's. Neither its walks nor its demand's write stamp a chunk (step 13, cases 23 and
// 25).
func TestALiveTailSendsAGapsLinesBeforeTheLinesPastIt(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	head := web1Fill(row, 0, 5)
	head.AtBeginning = true
	_, err := file.Write(t.Context(), []logstore.Fill{head, web1Fill(row, 20, 25)}, false)
	require.NoError(t, err)
	var gaps atomic.Int32
	c := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != posAt(5*time.Second) {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		gaps.Add(1)
		gap := web1Fill(row, 6, 20)
		gap.Prev = &d.From.Pos
		_, err := file.Write(ctx, []logstore.Fill{gap}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	frames := runLive(t, liveTailOf(liveReader(file, row, web1Stream(), c, logstore.Oldest)))

	assert.Equal(t, web1Records(0, 25), takeRecords(t, frames, 26))
	noFrame(t, frames)
	assert.Equal(t, int32(1), gaps.Load())
	require.NoError(t, file.Read(t.Context(), func(rd logstore.Reader) error {
		chunks, err := rd.Chunks(row)
		for _, c := range chunks {
			assert.Zero(t, c.ReadAt, "chunk %d is stamped", c.ID)
		}
		return err
	}))
}

// While a demand for web-1's gap is held open, web-2's lines go on, those saved and
// those its follow saves after. Once the demand is answered, web-1's lines follow
// (step 13, case 24).
func TestALiveTailGoesOnPastAnotherStreamsHeldDemand(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web2Fill(web2, 3, 4)}, false)
	require.NoError(t, err)
	asked, release := testutil.NewSignal(), make(chan struct{})
	held := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != logstore.Oldest {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		asked.Fire()
		select {
		case <-release:
		case <-ctx.Done(): // coverage:ignore the failsafe arm: the test releases the demand
			return logsync.Outcome{}, ctx.Err()
		}
		f := web1Fill(web1, 0, 1)
		f.AtBeginning = true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	r2 := liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev())
	frames := runLive(t, liveTailOf(liveReader(file, web1, web1Stream(), held, logstore.Oldest), r2))

	// The readers start in any order, so web-2's saved lines may come before the
	// demand is sent.
	assert.Equal(t, []int{3, 4}, secondsOf(takeRecords(t, frames, 2)))
	asked.Wait(t, "web-1's demand")
	next := web2Fill(web2, 5, 5)
	next.Prev = new(posAt(4 * time.Second))
	_, err = file.Write(t.Context(), []logstore.Fill{next}, false)
	require.NoError(t, err)
	assert.Equal(t, []int{5}, secondsOf(takeRecords(t, frames, 1)))

	close(release)
	assert.Equal(t, web1Records(0, 1), takeRecords(t, frames, 2))
	noFrame(t, frames)
}

// A line saved while a reader's demand is in flight is sent, though the demand then
// ends Live: the reader walks again for the commit it was told of meanwhile.
func TestALiveTailSendsALineSavedWhileItsDemandRan(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	c := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != logstore.Oldest {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		f := web1Fill(row, 0, 0)
		f.AtBeginning = true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		// Latency injected to make the race determinate: the commit's ping reaches the
		// loop before the answer. The line is sent in either order.
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done(): // coverage:ignore the failsafe arm: the test ends after the answer
		}
		return logsync.Outcome{Ending: logsync.Live}, err
	}}
	frames := runLive(t, liveTailOf(liveReader(file, row, web1Stream(), c, logstore.Oldest)))

	assert.Equal(t, web1Records(0, 0), takeRecords(t, frames, 1))
}

// The live part reads no reader that catching up left done.
func TestALiveTailReadsNoDoneReader(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 5), web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), liveEnd, fromStart),
		liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	tl.containers[web1App].readers[0].state = readerEnded
	frames := runLive(t, tl)

	assert.Equal(t, []int{3}, secondsOf(takeRecords(t, frames, 1)))
	noFrame(t, frames)
}

// A live demand's share of a query's bytes is among the instances still read: web-1
// stands at its log's end, so its first turn ends it, and web-2 is left with a whole
// query.
func TestALiveTailSharesAQueryAmongTheInstancesStillRead(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), liveEnd, logstore.Newest),
		liveReader(file, web2, web2Running(), liveEnd, fromStart))
	runLive(t, tl)

	require.Eventually(t, func() bool { return tl.sharing.Load() == 1 }, time.Second, time.Millisecond)
}

// web-1 restarted, and A's read past what the file holds is slow to answer. B's saved
// lines wait for it, however long. Once it answers with A's last line, that line is
// sent, then B's, with no notice and no hole (case 5, G16).
func TestALaterInstanceWaitsForAnEarlierOnesRead(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	asked, release := testutil.NewSignal(), make(chan struct{})
	slow := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != posAt(2*time.Second) {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		asked.Fire()
		select {
		case <-release:
		case <-ctx.Done(): // coverage:ignore the failsafe arm: the test releases the demand
			return logsync.Outcome{}, ctx.Err()
		}
		f := web1Fill(a, 3, 3)
		f.Prev, f.AtEnd = &d.At, true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	tl := restartedTail(file, a, b, slow)
	frames := runLive(t, tl)

	sent := takeRecords(t, frames, 3)
	assert.Equal(t, []int{0, 1, 2}, secondsOf(sent))
	assert.True(t, sent[0].Stream.Previous, "A's lines are its container's previous")
	asked.Wait(t, "A's demand")
	// A negative assertion: B's saved lines must stay unsent while A's read runs.
	noFrame(t, frames)

	close(release)
	records := takeRecords(t, frames, 3)
	assert.Equal(t, []int{3, 10, 11}, secondsOf(records))
	for _, rec := range records {
		assert.Nil(t, rec.Gap, "a hole on %s", rec.Timestamp)
	}
	noFrame(t, frames)
	assert.Equal(t, int64(1), tl.sharing.Load(), "A no longer shares a query")
}

// A's last read was sent as the running instance's as web-1 restarted, so it ended
// Replaced, and A's follow has ended: no commit wakes its reader. The resolve that
// shows A as the previous instance does, so B's lines are not held for good (G16).
func TestAReaderWhoseDemandWasReplacedWalksAgainAsThePreviousInstance(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	previous := ra.r.st
	running := previous
	running.current, running.last = previous.gen.instance, ""
	ra.r.st = running
	d := logsync.Demand{At: posAt(2 * time.Second)}
	ra.demand, ra.asked = &d, running.ask()

	walk, err := tl.answered(t.Context(), demandAnswer{reader: ra, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced}})
	require.NoError(t, err)
	assert.False(t, walk)
	assert.True(t, ra.idle)

	tl.stay(ra, previous)
	assert.Equal(t, []*tailReader{ra}, tl.ready)
	assert.False(t, ra.idle)

	tl.stay(ra, previous)
	assert.Equal(t, []*tailReader{ra}, tl.ready, "a later resolve wakes it no more")
}

// The mirror showed A nowhere as A's demand looked for it, and shows it as before at
// the next resolve. The demand ended Replaced, and the resolve wakes A's reader though
// the request that serves A is the same: its follow has ended, and B's lines wait
// for it (G16).
func TestAReaderWhoseDemandWasReplacedWalksAgainThoughServedAsBefore(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	d := logsync.Demand{At: posAt(2 * time.Second)}
	ra.demand, ra.asked = &d, ra.r.st.ask()
	walk, err := tl.answered(t.Context(), demandAnswer{reader: ra, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced}})
	require.NoError(t, err)
	require.False(t, walk)

	tl.stay(ra, ra.r.st)

	assert.Equal(t, []*tailReader{ra}, tl.ready)
}

// A's reader waits at its live end with A's last line still to read, and nothing
// wakes it: no commit comes, and no resolve. B's lines are held for it. The tail asks
// for A's lines again each heldWait, so A's last line is sent, then B's (G16, G41).
func TestATailAsksAgainForTheInstanceThatHoldsUpTheNext(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	asks := 0
	quiet := liveCoverer{cover: func(_ context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if asks++; asks == 1 {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		f := web1Fill(a, 3, 3)
		f.Prev, f.AtEnd = &d.At, true
		_, err := file.Write(t.Context(), []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	tl := restartedTail(file, a, b, quiet)
	tl.heldWait = 10 * time.Millisecond
	sa, _ := web1Restarted()
	sa.finishedAt = at(3).UnixNano()
	tl.containers[web1App].readers[0].r.st = sa

	out := runLive(t, tl)

	assert.Equal(t, []int{0, 1, 2, 3, 10, 11}, secondsOf(takeRecords(t, out, 6)))
}

// The tail wakes only the reader others are held for: one that reads, with no demand
// out. A reader nothing waits for, and one still joining, are left as they are.
func TestOnlyAReaderThatHoldsOthersUpIsWoken(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra, rb := tl.containers[web1App].readers[0], tl.containers[web1App].readers[1]
	ra.idle = true

	tl.wakeTurns()
	assert.Empty(t, tl.ready, "no reader is held")

	rb.held = true
	ra.state = readerJoining
	tl.wakeTurns()
	assert.Empty(t, tl.ready, "the earlier reader is joining")

	ra.state = readerReading
	tl.wakeTurns()
	assert.Equal(t, []*tailReader{ra}, tl.ready)
	assert.True(t, tl.holding())
}

// The resolve that shows A as the previous instance came before the answer to A's
// demand, sent as the running instance's. The demand ended Replaced, and A's reader
// asks again at once.
func TestAReaderWhoseDemandWasReplacedAfterTheResolveAsksAgain(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	ra := tl.containers[web1App].readers[0]
	d := logsync.Demand{At: posAt(2 * time.Second)}
	ra.demand, ra.asked = &d, askPlain

	walk, err := tl.answered(t.Context(), demandAnswer{reader: ra, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced}})

	require.NoError(t, err)
	assert.True(t, walk)
	assert.False(t, ra.idle)
}

// A later instance's reader waits, held, while an earlier one reads, and takes its
// turn once the earlier one is done (G16).
func TestALaterInstanceTakesItsTurnOnceTheEarlierIsDone(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	in := tl.containers[web1App]
	ra, rb := in.readers[0], in.readers[1]
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.takeTurn(t.Context(), out, rb))
	assert.True(t, rb.held)
	assert.Empty(t, out)

	tl.stop(ra, readerEnded)
	assert.False(t, rb.held)
	assert.Equal(t, []*tailReader{rb}, tl.ready)
}

// web-1 restarted, and the tail reads A to its end while B runs on: A's reader gives
// back its handle, and A's syncer ends with it, so a sweep may take its row while the
// tail runs.
func TestAnInstanceReadToItsEndLetsGoOfItsRow(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	rest := web1Fill(a, 3, 5)
	prev := posAt(2 * time.Second)
	rest.Prev, rest.AtEnd = &prev, true
	_, err := file.Write(t.Context(), []logstore.Fill{rest}, false)
	require.NoError(t, err)
	reg := logsync.NewRegistry(file, nil, nil, logsync.DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	sa, _ := web1Restarted()
	h, err := reg.Handle(a, sa.syncerInstance(), logsync.Caller{})
	require.NoError(t, err)
	tl := restartedTail(file, a, b, liveEnd)
	tl.containers[web1App].readers[0].syncer = h
	frames := runLive(t, tl)

	assert.Equal(t, []int{0, 1, 2, 3, 4, 5, 10, 11}, secondsOf(takeRecords(t, frames, 8)))

	// A demand at a line the file holds sends no request, and once the syncer has ended
	// it is refused.
	d := logsync.Demand{At: posAt(time.Second), Want: 1, Keep: func(int64, string) bool { return true }}
	require.Eventually(t, func() bool {
		_, err := h.Cover(t.Context(), d)
		return errors.Is(err, logstore.ErrClosed)
	}, testutil.Timeout, time.Millisecond, "A's syncer's end")
}

// web-1 restarted, and the tail reads A to its end while B waits for its turn. A's
// reader gives back its follow and its handle, and B takes the turn.
func TestAnInstanceReadToItsEndGivesBackItsFollow(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl := followedTail(t, svc, f, s)
	defer tl.running.Wait()
	released := watchReleases(tl)
	in := tl.containers[web1App]
	ra := in.readers[0]
	h := ra.syncer
	sa, sb := web1Restarted()
	// No request serves A, so the file's lines are all there is of it, and its follow,
	// which the kubelet still holds open, ends only once it is given back.
	sa.last = ""
	ra.r.st = sa
	rb := &tailReader{r: liveReader(ra.r.file, 0, sb, liveEnd, logstore.Oldest), held: true}
	in.readers = append(in.readers, rb)
	awaitSaved(t, ra.r, 5)
	out := make(chan TailFrame, 8)

	require.NoError(t, tl.takeTurn(t.Context(), out, ra))

	close(out)
	assert.Equal(t, []int{0, 5}, secondsOf(recordsOfFrames(framesIn(out))))
	assert.Equal(t, readerEnded, ra.state)
	assert.Nil(t, ra.following)
	assert.Nil(t, ra.syncer)
	require.Eventually(t, func() bool { return released(h) }, testutil.Timeout, time.Millisecond)
	followClosed(t, s)
	assert.Equal(t, readerReading, rb.state)
	assert.Equal(t, []*tailReader{rb}, tl.ready)
}

// A reconcile finds A and B at once, and B's follow is taken first. B's lines wait
// for A, whose follow is still asked for: A keeps the turn, and takes it once its
// follow is taken (G16).
func TestALaterInstanceWaitsForAnEarlierOneThatIsJoining(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	in := tl.containers[web1App]
	ra, rb := in.readers[0], in.readers[1]
	ra.state, ra.stopJoin = readerJoining, func() {}
	out := make(chan TailFrame, 10)

	require.NoError(t, tl.takeTurn(t.Context(), out, rb))
	assert.True(t, rb.held)
	assert.Empty(t, out)

	require.NoError(t, tl.followed(t.Context(), nil, followAnswer{reader: ra}))
	t.Cleanup(ra.unlisten)
	assert.True(t, rb.held)
	assert.Equal(t, []*tailReader{ra}, tl.ready)
	assert.Equal(t, int64(2), tl.sharing.Load())
}

// A joining instance that leaves the view passes its container's turn to the held
// reader after it (G16).
func TestAJoiningInstanceThatLeavesPassesTheTurnOn(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	tl := restartedTail(file, a, b, liveEnd)
	in := tl.containers[web1App]
	ra, rb := in.readers[0], in.readers[1]
	stopped := false
	ra.state, ra.stopJoin = readerJoining, func() { stopped = true }
	require.NoError(t, tl.takeTurn(t.Context(), make(chan TailFrame), rb))
	require.True(t, rb.held)

	tl.leave(ra)

	assert.True(t, stopped, "the ask for A's follow is cancelled")
	assert.Equal(t, readerLeft, ra.state)
	assert.Equal(t, []*tailReader{rb}, tl.ready)
}

// A reader with a backlog sends a batch a turn: web-2's one line waits for no more
// than web-1's first batch, and web-1's lines come in order.
func TestALiveTailSendsABacklogInTurns(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 5), web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), liveEnd, fromStart),
		liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	tl.batch = 2
	frames := runLive(t, tl)

	records := takeRecords(t, frames, 7)
	i := slices.IndexFunc(records, func(rec logline.Record) bool { return rec.Stream.PodName == "web-2" })
	assert.Contains(t, []int{0, 2}, i)
	assert.Equal(t, web1Records(0, 5), slices.Delete(records, i, i+1))
}

// A reader whose grep rejects a long backlog reads it a turn's bytes at a time: web-2's
// line waits for no more than a turn of web-1's, whose one match ends its backlog.
func TestALiveTailBoundsATurnByTheBytesItReads(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 5), web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	r := liveReader(file, web1, web1Stream(), liveEnd, fromStart)
	r.keep = func(ts int64, _ string) bool { return ts == posAt(5*time.Second).TS }
	tl := liveTailOf(r, liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	// Every line spends a turn.
	tl.batchBytes = 1
	frames := runLive(t, tl)

	records := takeRecords(t, frames, 2)
	assert.Equal(t, "web-2", records[0].Stream.PodName)
	assert.Equal(t, web1Record(5), records[1])
}

// A live tail cuts each message to the request's cap, as a page does.
func TestALiveTailCutsEachMessage(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 0)}, false)
	require.NoError(t, err)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
	tl.req.MaxMessageBytes = 4
	frames := runLive(t, tl)

	rec := takeRecords(t, frames, 1)[0]
	assert.Equal(t, "line", rec.Message)
	assert.Equal(t, 2, rec.TruncatedBytes)
}

// A cancelled tail ends with no Ended frame and no error, whatever the cancel
// interrupts (step 13, case 26).
func TestACancelledTailEndsClean(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// started is the tail of row, and a wait for it to reach what the cancel
		// interrupts.
		started func(t *testing.T, file *logstore.Store, row int64) (*tail, func(frames *cluster.Stream[TailFrame]))
	}{
		{"a send its caller does not take", func(t *testing.T, file *logstore.Store, row int64) (*tail, func(*cluster.Stream[TailFrame])) {
			// More lines than the caller takes and the stream holds for it.
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
			require.NoError(t, err)
			tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, fromStart))
			return tl, func(frames *cluster.Stream[TailFrame]) { takeRecords(t, frames, 1) }
		}},
		{"a demand in flight", func(t *testing.T, file *logstore.Store, row int64) (*tail, func(*cluster.Stream[TailFrame])) {
			asked := testutil.NewSignal()
			held := liveCoverer{cover: func(ctx context.Context, _ logsync.Demand) (logsync.Outcome, error) {
				asked.Fire()
				<-ctx.Done()
				return logsync.Outcome{}, ctx.Err()
			}}
			tl := liveTailOf(liveReader(file, row, web1Stream(), held, logstore.Oldest))
			return tl, func(*cluster.Stream[TailFrame]) { asked.Wait(t, "the demand") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			tl, wait := tc.started(t, file, row)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ended := make(chan struct{})
			frames := cluster.NewStream(ctx, func(ctx context.Context, out chan<- TailFrame) error {
				defer close(ended)
				return tl.live(ctx, out)
			})

			wait(frames)
			cancel()
			// The frames are taken once the tail has ended, so the cancel is all that
			// can end a send.
			testutil.Wait(t, ended, "the tail's end")
			for f := range frames.Frames {
				assert.Nil(t, f.Ended)
			}

			assert.NoError(t, frames.Err())
		})
	}
}

// The file evicted the lines past a live tail's place and the node rotated them away.
// The demand saves what the kubelet still holds below a lost gap, as a read that
// cannot join does, and the tail sends it, the first line with the hole (step 13,
// cases 28 and 30).
func TestALiveTailMarksTheHoleOnTheFirstLinePastALoss(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	c := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != posAt(5*time.Second) {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		f := web1Fill(row, 9, 10)
		f.AtBeginning = true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	r := liveReader(file, row, web1Stream(), c, posAt(5*time.Second))
	r.from = new(logsync.PassedLineOf(web1Line(5)))
	frames := runLive(t, liveTailOf(r))

	want := web1Records(9, 10)
	want[0].Gap = holeFrom(5, 9)
	assert.Equal(t, want, takeRecords(t, frames, 2))
}

// A reader that comes to the end of its instance's lines reads no more. A hole it
// owes, which no line will carry, is a stream-skipped notice (step 13, case 29).
func TestALiveTailNamesAHoleNoLineCarries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		hole *logline.Gap
	}{
		{"a hole", holeFrom(3, 5)},
		{"no hole", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
			require.NoError(t, err)
			// No request serves the instance, so its saved lines are all there is.
			st := web1Stream()
			st.gen.instance = "a gone instance"
			r := liveReader(file, row, st, liveCoverer{}, posAt(5*time.Second))
			r.hole = tc.hole
			frames := runLive(t, liveTailOf(r))

			if tc.hole != nil {
				f := takeFrame(t, frames)
				require.NotNil(t, f.Notice)
				assert.Equal(t, holeNotice(st.lineKey(), *tc.hole), *f.Notice)
			}
			noFrame(t, frames)
		})
	}
}

// A demand Cut at an edge leaves the reader to walk on to it, and demand again past it.
func TestALiveTailWalksOnPastACut(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	c := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		var f logstore.Fill
		switch d.At {
		case logstore.Oldest:
			f = web1Fill(row, 0, 2)
			f.AtBeginning = true
		case posAt(2 * time.Second):
			f = web1Fill(row, 3, 4)
			f.Prev = &d.From.Pos
		default:
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		last := f.Lines[len(f.Lines)-1].Pos
		return logsync.Outcome{Ending: logsync.Cut, Edge: &last}, err
	}}
	frames := runLive(t, liveTailOf(liveReader(file, row, web1Stream(), c, logstore.Oldest)))

	assert.Equal(t, web1Records(0, 4), takeRecords(t, frames, 5))
}

// A live tail ends with an error where it cannot go on: a demand that leaves its reader
// in the gap, a demand cut with no edge, failed by no cause or ended as none does, a
// demand failed by its follow's fatal failure, a demand's error, a file it cannot
// listen to or read.
func TestALiveTailEndsOnAnError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	answer := func(o logsync.Outcome, err error) coverer {
		return liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) { return o, err }}
	}
	for _, tc := range []struct {
		name   string
		c      coverer
		breaks func(t *testing.T, dir string, file *logstore.Store, r *reader)
		want   string
	}{
		{"no progress", answer(logsync.Outcome{Ending: logsync.Covered}, nil), nil, errNoProgress.Error()},
		{"a cut with no edge", answer(logsync.Outcome{Ending: logsync.Cut}, nil), nil, errCutWithNoEdge.Error()},
		{"an ending no demand has", answer(logsync.Outcome{Ending: logsync.Failed}, nil), nil, errUnknownEnding.Error()},
		{"an ending logsync does not have", answer(logsync.Outcome{Ending: logsync.Ending(99)}, nil), nil, errUnknownEnding.Error()},
		{"a demand failed by a revoked follow", answer(logsync.Outcome{Ending: logsync.Failed, Cause: fmt.Errorf("read failed: %w", kubelet.ErrRevoked)}, nil), nil, kubelet.ErrRevoked.Error()},
		{"a demand's error", answer(logsync.Outcome{}, boom), nil, "boom"},
		{"a closed file", liveEnd, func(t *testing.T, _ string, file *logstore.Store, _ *reader) {
			require.NoError(t, file.Close())
		}, "subscribe"},
		{"a walk's read", liveEnd, func(t *testing.T, dir string, _ *logstore.Store, _ *reader) {
			dropTable(t, dir, "chunks")
		}, "no such table"},
		{"a look back's read", liveEnd, func(t *testing.T, dir string, _ *logstore.Store, r *reader) {
			r.lookFrom = &r.at
			dropTable(t, dir, "chunks")
		}, "no such table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file, row := readerFileIn(t, dir)
			r := liveReader(file, row, web1Stream(), tc.c, logstore.Oldest)
			if tc.breaks != nil {
				tc.breaks(t, dir, file, r)
			}

			assert.ErrorContains(t, awaitLive(t, liveTailOf(r)), tc.want)
		})
	}
}

// Two tails of web-1 open at once. The kubelet sees one follow, and each tail gets
// every line, those written before and after (step 13, case 21).
func TestTwoTailsOfOneContainerShareItsFollow(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := webServer()
	svc, f := followService(t, s)
	first := runLive(t, followedTail(t, svc, f, s))
	second := runLive(t, followedTail(t, svc, f, s))

	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, first, 2)))
	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, second, 2)))
	writeWeb(s, "web-1", 13)
	assert.Equal(t, []int{13}, secondsOf(takeRecords(t, first, 1)))
	assert.Equal(t, []int{13}, secondsOf(takeRecords(t, second, 1)))
	assert.Equal(t, 1, followsOf(s, web1))
}

// One tail's caller stops taking frames. A second tail of web-1 gets every line, and
// the follow keeps saving (step 13, case 27).
func TestATailWhoseCallerStopsHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	stuck := followedTail(t, svc, f, s)
	runLive(t, stuck)
	tl := followedTail(t, svc, f, s)
	frames := runLive(t, tl)

	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, frames, 2)))
	for _, n := range []int{13, 14, 15} {
		writeWeb(s, "web-1", n)
	}
	assert.Equal(t, []int{13, 14, 15}, secondsOf(takeRecords(t, frames, 3)))
	tr := stuck.containers[web1App].readers[0]
	awaitFollow(t, svc, f, tr.following, tr.r.row, new(posAt(15*time.Second)), connected)
}

// A rotation puts another line in place of the one web-1's follow went on from, and no
// line comes after. The follow, which cannot join, leaves that moment to a demand and
// commits nothing. The tail, waiting at the live end, walks again and sends the line.
func TestALiveTailSendsTheLinesItsFollowLeavesToADemand(t *testing.T) {
	t.Parallel()
	const web1 = "prod/web-1/app"
	s := webServer()
	svc, f := followService(t, s)
	// The follow tries again at once, however often its GET ends first.
	svc.set.timing.Retry, svc.set.timing.RetryCap = time.Millisecond, time.Millisecond
	frames := runLive(t, followedTail(t, svc, f, s))
	assert.Equal(t, []int{0, 5}, secondsOf(takeRecords(t, frames, 2)))

	// Its GET ended, the follow reads again from the line at 10:00:05.
	s.End(web1)
	require.Eventually(t, func() bool { return s.FollowsClosed(web1) > 0 }, testutil.Timeout, time.Millisecond)
	s.Clear(web1)
	s.Add(web1, at(5*time.Second).Format(logline.KubeletTimeFormat)+" other")
	s.Resume(web1)

	assert.Equal(t, "other", takeRecords(t, frames, 1)[0].Message)
}

// web-1's log holds a line a second from 10:00:00 to 10:00:09, and the file its lines at
// 10:00:03 and 10:00:06, saved apart. Its follow reads from the log's edge, and a fill
// may send one GET. The tail fills each gap below the follow under limits of its own,
// and sends every line.
func TestALiveTailFillsEachGapUnderLimitsOfItsOwn(t *testing.T) {
	t.Parallel()
	s := secondsServer(map[string][]int{"prod/web-1/app": tenSeconds}, nil, 0)
	svc, f := followService(t, s)
	svc.set.quota = quotaOf(kubelet.Quota{Gets: 1})
	seed(t, svc, f, rowOf("web-1", "app"), logstore.Fill{Lines: secondLines(3)}, logstore.Fill{Lines: secondLines(6)})
	frames := runLive(t, followedTailFrom(t, svc, f, s, true))

	assert.Equal(t, tenSeconds, secondsOf(takeRecords(t, frames, 10)))
}

// A live demand ends Replaced, as one of a deleted pod does once the mirror no longer
// shows it: no request serves the instance as the read asked. The reader waits for
// the view's next resolve, which the tail asks for, and the tail goes on, whether or
// not the read saved a line first. A ping the view has yet to take stands for this one
// too (step 14, case 7, G39, G42).
func TestAReplacedDemandWaitsForTheView(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		pending bool
		edge    *logstore.Pos
	}{
		{"no ping waits", false, nil},
		{"a ping waits", true, nil},
		{"the read saved a line", false, new(posAt(21 * time.Second))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
			tr := tl.containers[web1App].readers[0]
			d := logsync.Demand{At: logstore.Oldest}
			tr.demand, tr.covered = &d, &d.At
			if tc.pending {
				tl.moved <- struct{}{}
			}

			walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Replaced, Edge: tc.edge}})

			require.NoError(t, err)
			assert.False(t, walk)
			assert.True(t, tr.idle)
			assert.Nil(t, tr.covered)
			assert.Len(t, tl.moved, 1)
		})
	}
}

// Until a view that did not resolve resolves again, nothing is read: a reader with a
// walk to make, and one a commit wakes, take no turn while the retry waits (G39).
func TestATailReadsNothingUntilItsViewResolvesAgain(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(web1, 0, 2), web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), liveEnd, fromStart),
		liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	tl.retry = make(chan time.Time)
	frames := runLive(t, tl)

	next := web1Fill(web1, 3, 3)
	next.Prev = new(posAt(2 * time.Second))
	_, err = file.Write(t.Context(), []logstore.Fill{next}, false)
	require.NoError(t, err)

	noFrame(t, frames)
}

// A tail cancelled while it names a previous log ends with the cancel.
func TestATailCancelledAsItNamesAnUnservedLogEnds(t *testing.T) {
	t.Parallel()
	s := newLogServer()
	s.Add("prod/web-1/app", stampedLines(8, 9)...)
	tl := unservedWeb1(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.ErrorIs(t, tl.run(ctx, make(chan TailFrame)), context.Canceled)

	a := web1ReaderOf(t, tl, 0)
	a.named, a.demand = false, &logsync.Demand{}
	answer := demandAnswer{reader: a, demand: a.demand, outcome: logsync.Outcome{Ending: logsync.Live}}
	assert.ErrorIs(t, tl.takeAnswer(ctx, make(chan TailFrame), answer), context.Canceled)
}

// A live demand finds A's log gone from the node. The tail names A's log at once, sends
// what the file holds of A past the gap, with its hole, then B's lines (G21, G22, G41).
func TestALiveTailNamesAnUnservedLogWhenItsDemandFindsIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		saved         []logstore.Fill
		before, after []int
	}{
		{"part of A saved", []logstore.Fill{web1Fill(0, 0, 2), web1Fill(0, 4, 5)}, []int{0, 1, 2}, []int{4, 5}},
		{"none of A saved", nil, []int{}, []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, rowA := readerFile(t)
			b := rowOf("web-1", "app")
			b.ContainerID = containerID("uid-web-1", "app", 1)
			ids, err := file.PutStreams(t.Context(), []logstore.Stream{b})
			require.NoError(t, err)
			for i := range tc.saved {
				tc.saved[i].Stream = rowA
			}
			if len(tc.saved) > 0 {
				tc.saved[0].AtBeginning = true
			}
			_, err = file.Write(t.Context(), tc.saved, false)
			require.NoError(t, err)
			// A is web-1's previous instance, finished at 10:00:07, and B its current.
			stA := web1Stream()
			stA.current, stA.last, stA.finishedAt = b.ContainerID, stA.gen.instance, at(7*time.Second).UnixNano()
			stB := stA
			stB.gen.instance = b.ContainerID
			asked := 0
			c := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
				asked++
				return logsync.Outcome{Ending: logsync.Ended, Cause: errSkipped}, nil
			}}
			a := liveReader(file, rowA, stA, c, logstore.Oldest)
			tl := liveTailOf(a)
			tl.containers[web1App].readers = append(tl.containers[web1App].readers, &tailReader{r: liveReader(file, ids[0], stB, liveEnd, logstore.Oldest)})
			frames := runLive(t, tl)

			assert.Equal(t, tc.before, secondsOf(takeRecords(t, frames, len(tc.before))))
			f := takeFrame(t, frames)
			require.NotNil(t, f.Notice)
			assert.Equal(t, unservedNotice(stA, &unservedLog{cause: errSkipped}), *f.Notice)
			assert.True(t, f.Notice.Stream.Previous)
			after := takeRecords(t, frames, len(tc.after))
			assert.Equal(t, tc.after, secondsOf(after))
			if len(after) > 0 {
				assert.Equal(t, holeFrom(2, 4), after[0].Gap)
			}
			_, err = file.Write(t.Context(), []logstore.Fill{{Stream: ids[0], Lines: []logstore.Line{web1Line(9)}, AtBeginning: true}}, false)
			require.NoError(t, err)
			next := takeRecords(t, frames, 1)
			assert.Equal(t, []int{9}, secondsOf(next))
			assert.Nil(t, next[0].Gap)
			assert.Equal(t, 1, asked)
			noFrame(t, frames)
		})
	}
}

// A tail cancelled as a reader comes to the end of its lines ends with the cancel, and
// names no hole.
func TestATailCancelledAsAReaderEndsNamesNothing(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	_, err := file.Write(t.Context(), []logstore.Fill{web1Fill(row, 0, 5)}, false)
	require.NoError(t, err)
	// No request serves the instance, so its saved lines are all there is.
	st := web1Stream()
	st.gen.instance = "a gone instance"
	r := liveReader(readsPastCancel{file}, row, st, liveCoverer{}, posAt(5*time.Second))
	r.hole = holeFrom(3, 5)
	tl := liveTailOf(r)
	tr := tl.containers[web1App].readers[0]
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.ErrorIs(t, tl.walkAndSend(ctx, make(chan TailFrame), tr), context.Canceled)
	assert.Equal(t, readerEnded, tr.state)
}

// A live demand finds the reader's previous log gone from the node. The reader gives
// back its follow, which would ask for the log again, and keeps its handle to walk the
// file (G22).
func TestAReaderFoundUnservedGivesBackItsFollow(t *testing.T) {
	t.Parallel()
	s := webServer()
	svc, f := followService(t, s)
	tl := followedTail(t, svc, f, s)
	tr := tl.containers[web1App].readers[0]
	require.NotNil(t, tr.following)
	require.Eventually(t, func() bool { return s.FollowsOpened("prod/web-1/app") == 1 }, testutil.Timeout, time.Millisecond)
	d := logsync.Demand{At: logstore.Oldest}
	tr.demand = &d

	walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Ended, Cause: errSkipped}})
	tl.running.Wait()

	require.NoError(t, err)
	assert.True(t, walk)
	assert.Nil(t, tr.following)
	assert.NotNil(t, tr.syncer)
	require.Eventually(t, func() bool { return s.FollowsClosed("prod/web-1/app") == 1 }, testutil.Timeout, time.Millisecond)
}

// A demand that ends Replaced with lines saved also proved the stretch before them.
// The reader keeps the proof, so its next walk crosses that stretch to the lines.
func TestAReplacedDemandThatSavedLinesKeepsItsProof(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{At: logstore.Oldest}
	tr.demand = &d
	o := logsync.Outcome{Ending: logsync.Replaced, Edge: new(posAt(2 * time.Second)), Proved: []logsync.Proved{{}}}

	walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: o})

	require.NoError(t, err)
	assert.False(t, walk)
	assert.Equal(t, o.Proved, tr.r.proved)
}

// A live reader starts at 10:00:03, in lines its grep rejects, above a gap. Its demand
// finds the log gone from the node, so the gap below its start is lost, and its first
// line carries that hole with the one it crossed (G21).
func TestALiveReaderFoundUnservedLooksBelowItsStartAgain(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	head := web1Fill(row, 0, 1)
	head.AtBeginning = true
	_, err := file.Write(t.Context(), []logstore.Fill{head, web1Fill(row, 3, 4), web1Fill(row, 6, 7)}, false)
	require.NoError(t, err)
	st := web1Stream()
	st.current, st.last = "the next instance", st.gen.instance
	c := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{Ending: logsync.Ended, Cause: errSkipped}, nil
	}}
	r := liveReader(file, row, st, c, posAt(3*time.Second))
	r.lookFrom = new(posAt(3 * time.Second))
	r.keep = func(ts int64, _ string) bool { return ts >= at(6*time.Second).UnixNano() }
	frames := runLive(t, liveTailOf(r))

	require.NotNil(t, takeFrame(t, frames).Notice)
	sent := takeRecords(t, frames, 2)
	assert.Equal(t, []int{6, 7}, secondsOf(sent))
	assert.Equal(t, holeFrom(1, 6), sent[0].Gap)
}

// A live demand the cluster answers 401 ends the tail as unauthorized, once the tail
// has sent what the file holds of each instance it reads (step 16, case 18, G42).
func TestALiveTailThatMeetsA401SendsWhatItHoldsThenEnds(t *testing.T) {
	t.Parallel()
	file, web1, web2 := liveFile(t, t.TempDir())
	_, err := file.Write(t.Context(), []logstore.Fill{web2Fill(web2, 3, 3)}, false)
	require.NoError(t, err)
	unauthorized := refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log: Unauthorized")
	refused := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
		return logsync.Outcome{}, unauthorized
	}}
	tl := liveTailOf(
		liveReader(file, web1, web1Stream(), refused, logstore.Oldest),
		liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
	// web-2's reader waits for a commit, so only the ending sends its line.
	tl.containers[podContainer{podUID: "uid-web-2", container: "app"}].readers[0].idle = true
	out := make(chan TailFrame, 10)

	err = tl.live(t.Context(), out)
	close(out)

	assert.Equal(t, unauthorized, err)
	var frames []TailFrame
	for f := range out {
		frames = append(frames, f)
	}
	assert.Equal(t, []logline.Record{line("web-2", "app", 3*time.Second, "web-2 3")}, recordsOfFrames(frames))
}

// A live demand that finds its pod gone waits for the view's next resolve, across what
// its read proved: the resolve that no longer shows the pod lets it go (G27, G42).
func TestALiveDemandWhosePodIsGoneWaitsForTheView(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{At: logstore.Oldest}
	tr.demand, tr.covered = &d, &d.At
	proved := []logsync.Proved{{From: posAt(0), To: posAt(time.Second)}}
	gone := logsync.Outcome{Ending: logsync.Ended, Proved: proved, Cause: &kubelet.StatusError{Code: http.StatusNotFound, PodGone: true}}

	walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: gone})

	require.NoError(t, err)
	assert.False(t, walk)
	assert.True(t, tr.replaced)
	assert.True(t, tr.idle)
	assert.Nil(t, tr.covered)
	assert.Equal(t, proved, tr.r.proved)
	assert.Len(t, tl.moved, 1)
}

// A demand answers 401 after its reader stopped waiting on it. The answer still ends
// the tail as unauthorized.
func TestADemandsFatalAnswerEndsTheTailThoughItsReaderWaitsNoMore(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]

	err := tl.takeAnswer(t.Context(), nil, demandAnswer{reader: tr, demand: &logsync.Demand{}, err: &kubelet.StatusError{Code: http.StatusUnauthorized}})

	got, ok := refusal.As(err)
	require.True(t, ok)
	assert.Equal(t, refusal.CodeUnauthorized, got.Code)
}

// What a live demand that ends with an answer from the cluster does to its instance: a
// 403 excludes it as denied, and any other answer under 500 as read-failed. A container
// waiting to start again, and a pod gone, exclude nothing: the reader waits for the
// view's next resolve, and asks for nothing until then (G27, G40).
func TestWhatALiveDemandsAnswerDoesToItsInstance(t *testing.T) {
	t.Parallel()
	failed := func(code refusal.Code, se *kubelet.StatusError) error {
		return fmt.Errorf("%w: %w", refusal.New(code, "the read ended"), se)
	}
	for _, tc := range []struct {
		name    string
		st      stream
		outcome logsync.Outcome
		reason  refusal.Code
	}{
		{"denied", web1Stream(), logsync.Outcome{Ending: logsync.Ended, Cause: failed(refusal.CodeDenied, &kubelet.StatusError{Code: http.StatusForbidden})}, refusal.CodeDenied},
		{"unexplained", web1Stream(), logsync.Outcome{Ending: logsync.Failed, Cause: failed(refusal.CodeReadFailed, &kubelet.StatusError{Code: http.StatusConflict})}, refusal.CodeReadFailed},
		{"not the instance's answer", web1Stream(), logsync.Outcome{Ending: logsync.Failed, Stale: true, Cause: failed(refusal.CodeReadFailed, &kubelet.StatusError{Code: http.StatusBadRequest})}, ""},
		{"pod gone", web1Stream(), logsync.Outcome{Ending: logsync.Ended, Cause: &kubelet.StatusError{Code: http.StatusNotFound, PodGone: true}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, row := readerFile(t)
			var demands atomic.Int32
			c := liveCoverer{cover: func(context.Context, logsync.Demand) (logsync.Outcome, error) {
				demands.Add(1)
				return tc.outcome, nil
			}}
			tl := liveTailOf(liveReader(file, row, tc.st, c, logstore.Oldest))
			// The view's next resolve is never due.
			tl.s = &Service{set: settings{settle: time.Hour}}
			tr := tl.containers[web1App].readers[0]

			frames := runLive(t, tl)

			if tc.reason == "" {
				noFrame(t, frames)
				assert.Equal(t, int32(1), demands.Load())
				return
			}
			f := takeFrame(t, frames)
			require.NotNil(t, f.Notice)
			assert.Equal(t, refusal.CodeStreamExcluded, f.Notice.Code)
			assert.Equal(t, tc.reason, f.Notice.Exclusion.Reason)
			assert.Equal(t, readerExcluded, tr.state)
			assert.Equal(t, *f.Notice.Exclusion, tr.exclusion)
			noFrame(t, frames)
			assert.Equal(t, int32(1), demands.Load())
		})
	}
}

// A live demand of web-1's current instance is refused while its earlier instance
// still holds the turn. The tail sends nothing of the later one until the earlier
// one's read answers: then the earlier one's lines, the later one's saved lines, and
// its stream-excluded notice, in that order.
func TestALiveTailKeepsAHeldInstancesExclusionForItsTurn(t *testing.T) {
	t.Parallel()
	file, a, b := restartedFile(t)
	asked, release := testutil.NewSignal(), make(chan struct{})
	slow := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
		if d.At != posAt(2*time.Second) {
			return logsync.Outcome{Ending: logsync.Live}, nil
		}
		asked.Fire()
		select {
		case <-release:
		case <-ctx.Done(): // coverage:ignore the failsafe arm: the test releases the demand
			return logsync.Outcome{}, ctx.Err()
		}
		f := web1Fill(a, 3, 3)
		f.Prev, f.AtEnd = &d.At, true
		_, err := file.Write(ctx, []logstore.Fill{f}, false)
		return logsync.Outcome{Ending: logsync.Covered}, err
	}}
	tl := restartedTail(file, a, b, slow)
	later := tl.containers[web1App].readers[1]
	// As a demand of the later instance's in flight, which the test answers.
	d := logsync.Demand{}
	later.demand = &d
	frames := runLive(t, tl)
	assert.Equal(t, []int{0, 1, 2}, secondsOf(takeRecords(t, frames, 3)))
	asked.Wait(t, "the earlier instance's demand")

	refused := fmt.Errorf("%w: %w", refusal.New(refusal.CodeDenied, "the read ended"), &kubelet.StatusError{Code: http.StatusForbidden})
	select {
	case tl.answers <- demandAnswer{reader: later, demand: &d, outcome: logsync.Outcome{Ending: logsync.Ended, Cause: refused}}:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: the loop takes the answer
		require.FailNow(t, "the loop did not take the later instance's answer")
	}
	// A negative assertion: the later instance's lines and notice wait for the turn.
	noFrame(t, frames)

	close(release)
	assert.Equal(t, []int{3, 10, 11}, secondsOf(takeRecords(t, frames, 3)))
	n := takeFrame(t, frames).Notice
	require.NotNil(t, n)
	assert.Equal(t, refusal.CodeStreamExcluded, n.Code)
	assert.Equal(t, later.r.st.gen.instance, n.Exclusion.Instance)
}

// web-1's outage runs out with its demand in flight, and the view's next resolve
// excludes it. The demand's cancelled read is slow to return, and web-2 saves a line
// meanwhile. web-2's line goes out before web-1's stream-excluded notice: the loop goes
// on while web-1's reads settle.
func TestALiveTailGoesOnWhileAnExcludedReaderSettles(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		file, web1, web2 := liveFile(t, t.TempDir())
		_, err := file.Write(t.Context(), []logstore.Fill{web2Fill(web2, 3, 3)}, false)
		require.NoError(t, err)
		cancelled, release := make(chan struct{}), make(chan struct{})
		held := liveCoverer{cover: func(ctx context.Context, d logsync.Demand) (logsync.Outcome, error) {
			<-ctx.Done()
			close(cancelled)
			// Latency injected into the fake to make the race determinate: the cancelled
			// read returns once web-2's line is sent, or after a bound.
			select {
			case <-release:
			case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: the test releases the read
			}
			return logsync.Outcome{}, ctx.Err()
		}}
		tl := liveTailOf(
			liveReader(file, web1, web1Stream(), held, logstore.Oldest),
			liveReader(file, web2, web2Running(), liveEnd, posAt(3*time.Second).Prev()))
		tl.s = &Service{set: settings{settle: time.Second}}
		tl.reg = logsync.NewRegistry(file, nil, nil, logsync.DefaultTiming)
		t.Cleanup(func() { _ = tl.reg.Close() })
		// web-1's demands hold an outage's clock, which runs out with the next in flight:
		// time in the bubble moves only once the loop waits.
		tl.containers[web1App].readers[0].outage.demandFailed(errBroken, testOutageLimit, time.Now())
		frames := framesOf(t, tl)
		assert.Equal(t, []int{3}, secondsFrom(frames(), "web-2"))
		select {
		case <-cancelled:
		case <-time.After(testOutageLimit + testutil.Timeout): // coverage:ignore the failsafe arm: the outage runs out first
			require.FailNow(t, "web-1's demand was not cancelled by its exclusion")
		}
		synctest.Wait()

		next := web2Fill(web2, 4, 4)
		next.Prev = new(posAt(3 * time.Second))
		_, err = file.Write(t.Context(), []logstore.Fill{next}, false)
		require.NoError(t, err)
		sent := frames()
		assert.Equal(t, []int{4}, secondsFrom(sent, "web-2"))
		assert.Empty(t, noticesIn(sent))

		close(release)
		notices := noticesIn(frames())
		require.Len(t, notices, 1)
		assert.Equal(t, refusal.CodeStreamExcluded, notices[0].Code)
		assert.Equal(t, web1Stream().gen.instance, notices[0].Exclusion.Instance)
	})
}

// A follow given back with a fatal failure left it with the tail (release), and an
// excluded reader's settle is the loop's next step. That step ends the tail
// unauthorized.
func TestALiveTailEndsAtASettleWithTheFatalFailureItHolds(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	demandDone := make(chan struct{})
	close(demandDone)
	tr.demandDone = demandDone
	tl.exclude(t.Context(), tr, exclusionOf(tr.r.st))
	tl.fatal = unauthorized()

	err := awaitLive(t, tl)

	assert.True(t, isUnauthorized(err), "got %v", err)
}

// The answer to a previous log's follow that the cluster no longer serves it comes
// while the reader's demand is in flight. The reader walks again once the demand is
// answered, though it answers Live: the file's lines are all there is of the log.
func TestAReaderFoundUnservedByItsFollowWalksOnceItsDemandAnswers(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{}
	tr.demand = &d
	out := make(chan TailFrame, 1)

	require.NoError(t, tl.followUnserved(t.Context(), out, tr, logsync.FollowState{Ended: true, EndedBy: errSkipped}))

	assert.NotNil(t, tr.r.unserved)
	assert.Equal(t, refusal.CodeStreamSkipped, (<-out).Notice.Code)
	assert.Empty(t, tl.ready)
	walk, err := tl.answered(t.Context(), demandAnswer{reader: tr, demand: &d, outcome: logsync.Outcome{Ending: logsync.Live}})
	require.NoError(t, err)
	assert.True(t, walk)
}

// A demand is answered 401 or by a revoked claim, whether or not its reader still
// waits on it. The answer ends the tail. A cancel is no failure.
func TestADemandsFatalAnswerEndsTheTail(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		a    demandAnswer
		want func(error) bool
	}{
		"a read's 401":    {demandAnswer{err: unauthorized()}, isUnauthorized},
		"a failure's 401": {demandAnswer{outcome: logsync.Outcome{Ending: logsync.Failed, Cause: fmt.Errorf("read failed: %w", &kubelet.StatusError{Code: http.StatusUnauthorized})}}, isUnauthorized},
		"a revoked claim": {demandAnswer{err: kubelet.ErrRevoked}, func(err error) bool { return errors.Is(err, kubelet.ErrRevoked) }},
		"a cancel":        {demandAnswer{err: context.Canceled}, func(err error) bool { return err == nil }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tl := liveTailOf()
			tc.a.reader, tc.a.demand = &tailReader{r: &reader{st: web1Stream()}}, &logsync.Demand{}

			err := tl.takeAnswer(t.Context(), nil, tc.a)

			assert.True(t, tc.want(err), "got %v", err)
		})
	}
}

// A joiner's follow is answered 403, and the reader leaves the view and comes back
// before the loop takes the answer. The old answer excludes nothing, since the reader
// joins again, but its new follow meets the same 403 and excludes the instance.
func TestAJoinerRefusedThatComesBackBeforeItsAnswerIsTakenIsExcluded(t *testing.T) {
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
		w.WriteHeader(http.StatusForbidden)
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
	tl.containers[web1App] = &instances{readers: []*tailReader{tr}}
	ctx, cancel := context.WithCancel(t.Context())
	defer func() { cancel(); tl.running.Wait(); tl.close() }()
	require.NoError(t, tl.readLive(ctx, tr))
	testutil.Wait(t, opened, "the joiner's GET")
	close(reply)

	tl.leave(tr)
	require.NoError(t, tl.readLive(ctx, tr))
	out := make(chan TailFrame, 10)
	for range 2 {
		require.NoError(t, tl.takeFollow(ctx, out, recvFollow(t, tl)))
	}
	require.Eventually(t, func() bool { return tr.following.State().Ended }, testutil.Timeout, time.Millisecond)
	excluded, err := tl.followEnded(ctx, out, tr)

	require.NoError(t, err)
	assert.True(t, excluded)
	assert.Equal(t, refusal.CodeDenied, tr.exclusion.Reason)
}

// A demand's 401 comes back to the loop, which takes the answer, and the tail ends
// unauthorized.
func TestALiveTailEndsWithAFatalAnswer(t *testing.T) {
	t.Parallel()
	file, row := readerFile(t)
	tl := liveTailOf(liveReader(file, row, web1Stream(), liveEnd, logstore.Oldest))
	tr := tl.containers[web1App].readers[0]
	d := logsync.Demand{}
	tr.demand = &d
	tl.demands = 1
	go func() { tl.answers <- demandAnswer{reader: tr, demand: &d, err: unauthorized()} }()

	err := tl.live(t.Context(), make(chan TailFrame, 10))

	assert.True(t, isUnauthorized(err), "got %v", err)
}

// A read of a live tail meets another server, and the answer it hands the loop is
// dropped or another: the tail ends as revoked all the same.
func TestALiveTailEndsOnceAReadOfItMetAnotherServer(t *testing.T) {
	t.Parallel()
	tl := liveTailOf()
	out := make(chan TailFrame)
	done := make(chan error, 1)
	go func() { done <- tl.live(t.Context(), out) }()

	tl.claim.Move.Note(fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch))

	assert.Equal(t, errIdentityMoved, testutil.Recv(t, done, "the tail's ending"))
}
