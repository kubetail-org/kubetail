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

package chat

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
)

// watchRuns is the chat's run watch, ended with the test.
func watchRuns(t *testing.T, s *service, id ChatID) *Stream[ChatRunCollectionWatchFrame] {
	t.Helper()
	st, err := s.WatchRunCollection(t.Context(), id)
	require.NoError(t, err)
	return st
}

// runSnapshot is the runs of a watch's snapshot, by id, up to its Bookmark.
func runSnapshot(t *testing.T, st *Stream[ChatRunCollectionWatchFrame]) map[RunID]ChatRun {
	t.Helper()
	runs := map[RunID]ChatRun{}
	for {
		f := testutil.Recv(t, st.Frames, "a frame of the snapshot")
		if f.Type == CollectionWatchFrameBookmark {
			assert.Nil(t, f.Run)
			return runs
		}
		require.Equal(t, CollectionWatchFrameAdded, f.Type)
		require.NotContains(t, runs, f.Run.ID)
		runs[f.Run.ID] = *f.Run
	}
}

// awaitRun waits for a frame of type typ whose run is id and passes want, and
// returns the run. A status in between may never be sent, so it counts no frames.
func awaitRun(t *testing.T, st *Stream[ChatRunCollectionWatchFrame], typ CollectionWatchFrameType, id RunID, want func(ChatRun) bool) ChatRun {
	t.Helper()
	return *awaitFrame(t, st.Frames, func(f ChatRunCollectionWatchFrame) bool {
		return f.Type == typ && f.Run.ID == id && want(*f.Run)
	}).Run
}

// anyRun passes every run.
func anyRun(ChatRun) bool { return true }

// inStatus passes a run in that status.
func inStatus(status RunStatus) func(ChatRun) bool {
	return func(r ChatRun) bool { return r.Status == status }
}

// chatOfRun is the chat the run is in. It asserts, since a hook calls it off the
// test's goroutine.
func chatOfRun(t *testing.T, s *service, id RunID) ChatID {
	t.Helper()
	var chatID ChatID
	assert.NoError(t, s.db.Read.QueryRow(`SELECT chat_id FROM agent_runs WHERE id = ?`, string(id)).Scan(&chatID))
	return chatID
}

// --- the snapshot ---

// The snapshot is every run of the chat, each whole: a turn's, finished or not,
// and a subagent's, which names its parent and its Agent call.
func TestTheRunSnapshotIsEveryRunOfTheChat(t *testing.T) {
	t.Parallel()

	s := startServiceWithAgent(t)
	subagentFake(s, "Count the pods.")
	fakeOf(s).SetToolCalls(agentCall("Count the pods."))
	msg := sendAndSettle(t, s, nil, "1", "k", "how many pods?")
	notice := awaitNoticeTurn(t, s, msg.ChatID, msg.ID)
	queued := startRun(t, s, msg.ChatID)
	other := seedRun(t, s)

	runs := runSnapshot(t, watchRuns(t, s, msg.ChatID))

	sub := subagentRuns(t, s.db, msg.RunID)[0].id
	require.Len(t, runs, 4)
	assert.NotContains(t, runs, other, "another chat's")
	assert.Contains(t, runs, notice.RunID)
	assert.Equal(t, ChatRun{
		ID: queued, ChatID: msg.ChatID, Status: RunQueued, Active: true, ProviderID: "fake", ModelID: "fake", Effort: "high",
		Sandbox: inSandbox, PermissionMode: permissions.ModeManual, CreatedAt: time.UnixMilli(1_000).UTC(),
	}, runs[queued])

	turn := runs[msg.RunID]
	assert.Equal(t, RunSucceeded, turn.Status)
	assert.False(t, turn.Active)
	assert.False(t, turn.StartedAt.IsZero())
	assert.False(t, turn.FinishedAt.IsZero())
	assert.Nil(t, turn.ParentRunID())
	assert.Nil(t, turn.ParentToolCallID())

	assert.Equal(t, RunSucceeded, runs[sub].Status)
	assert.Equal(t, new(msg.RunID), runs[sub].ParentRunID())
	assert.Equal(t, new(agentCallIDOf(t, s.db, msg.RunID)), runs[sub].ParentToolCallID())
}

// A chat with no run, and an id naming no chat, send the Bookmark alone.
func TestTheRunSnapshotOfNoRunIsABookmark(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	empty := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000)))

	assert.Empty(t, runSnapshot(t, watchRuns(t, s, empty.ID)))
	assert.Empty(t, runSnapshot(t, watchRuns(t, s, "gone")))
}

// A monitor's run belongs to no chat: an empty id is not served it.
func TestAMonitorsRunIsNeverServed(t *testing.T) {
	t.Parallel()

	s := startMonitorService(t, "card-7", testTool{name: "echo"})
	_, err := s.RunMonitor(t.Context(), "7", "uid-1", fakeTarget(s), "look", admitted)
	require.NoError(t, err)

	assert.Empty(t, runSnapshot(t, watchRuns(t, s, "")))
}

// A finished run says when it finished, and an unfinished one does not.
func TestARunSaysWhenItFinished(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000)))
	want := map[RunID]RunStatus{}
	for _, status := range []RunStatus{RunQueued, RunRunning, RunWaitingApproval} {
		id := startRun(t, s, c.ID)
		setRunStatus(t, s.db, id, status)
		want[id] = status
	}
	for _, status := range []RunStatus{RunSucceeded, RunFailed, RunCancelled} {
		id := startRun(t, s, c.ID)
		settleSeededRun(t, s.db, id, status, time.UnixMilli(2_000))
		want[id] = status
	}

	runs := runSnapshot(t, watchRuns(t, s, c.ID))

	require.Len(t, runs, len(want))
	for id, status := range want {
		finished := status == RunSucceeded || status == RunFailed || status == RunCancelled
		assert.Equal(t, status, runs[id].Status)
		assert.Equal(t, finished, !runs[id].FinishedAt.IsZero(), status)
		assert.Equal(t, !finished, runs[id].Active, status)
	}
}

// --- how the watch ends ---

// A read that fails ends the watch with its error, before the Bookmark and after it.
func TestAFailedRunReadEndsTheWatch(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	run := seedRun(t, s)
	c := chatOfRun(t, s, run)
	live := watchRuns(t, s, c)
	runSnapshot(t, live)
	exec(t, s.db, `ALTER TABLE agent_runs RENAME COLUMN permission_mode TO renamed`)

	s.notify(runsKey(c))
	for name, st := range map[string]*Stream[ChatRunCollectionWatchFrame]{"after": live, "before": watchRuns(t, s, c)} {
		testutil.RecvClosed(t, st.Frames, "the watch failing "+name+" its Bookmark")
		assert.ErrorContains(t, st.Err(), "permission_mode", name)
	}
}

// A run that cannot be built ends the watch with an error.
func TestARunThatCannotBeBuiltEndsTheWatch(t *testing.T) {
	t.Parallel()

	s := startServiceOn(t, swapped(map[stmtID]string{stmtSelectChatRuns: `SELECT 1, 2 WHERE ?1 = ?1`}))

	st := watchRuns(t, s, "c")
	testutil.RecvClosed(t, st.Frames, "the run watch")
	assert.ErrorContains(t, st.Err(), "chat runs")
}

// A read that breaks off partway ends the watch with its error, serving no run.
func TestARunReadThatBreaksOffEndsTheWatch(t *testing.T) {
	t.Parallel()

	s := startServiceOn(t, swapped(map[stmtID]string{stmtSelectChatRuns: selectChatRuns(`?1`, `r.chat_id = ?1`) + `
		UNION ALL SELECT r.id, '', '', '', '', json(r.id), '', '', '', '', '', 0, 0, 0, 0 FROM agent_runs r WHERE r.chat_id = ?1`}))
	c := chatOfRun(t, s, seedRun(t, s))

	st := watchRuns(t, s, c)
	testutil.RecvClosed(t, st.Frames, "the run watch")
	assert.ErrorContains(t, st.Err(), "malformed JSON")
}

// A watch nobody reads does not hold the service's stop, which its cleanup waits
// for: one that is sending its snapshot, and one that is sending a change.
func TestARunWatchNobodyReadsDoesNotHoldTheStop(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := chatOfRun(t, s, seedRun(t, s))
	startRun(t, s, c)
	// Its buffer full, a stream has another frame to send.
	full := func(st *Stream[ChatRunCollectionWatchFrame]) func() bool {
		return func() bool { return len(st.Frames) == cap(st.Frames) }
	}
	changing := watchRuns(t, s, c)
	runSnapshot(t, changing)

	require.Eventually(t, full(watchRuns(t, s, c)), testutil.Timeout, time.Millisecond)
	require.NoError(t, s.Delete(t.Context(), c))
	require.Eventually(t, full(changing), testutil.Timeout, time.Millisecond)
}

// The watch ends cleanly with its context.
func TestTheRunWatchEndsWithItsContext(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx, cancel := context.WithCancel(t.Context())
	st, err := s.WatchRunCollection(ctx, "c")
	require.NoError(t, err)
	runSnapshot(t, st)

	cancel()

	testutil.RecvClosed(t, st.Frames, "the run watch")
	assert.NoError(t, st.Err())
}

// --- a later change ---

// A turn's run is Added once its send commits, and a request it waits on, the
// answer to it and its end each reach the watch.
func TestATurnsRunReachesTheWatch(t *testing.T) {
	t.Parallel()

	started, release := make(chan struct{}), make(chan struct{})
	s := startServiceWithTool(t, &commandTool{name: "sh"}, holdTool(started, release))
	s.sandboxState = withNetwork
	c := outsideChat(t, s)
	st := watchRuns(t, s, c.ID)
	require.Empty(t, runSnapshot(t, st))
	fakeOf(s).SetToolCalls(commandCall, llm.StagedCall("hold", `{}`))

	msg := send(t, s, &c.ID, "1", "hi")
	added := awaitRun(t, st, CollectionWatchFrameAdded, msg.RunID, anyRun)
	assert.True(t, added.Active)
	if added.Status != RunWaitingApproval {
		awaitRun(t, st, CollectionWatchFrameModified, msg.RunID, inStatus(RunWaitingApproval))
	}

	_, id := awaitRequest(t, s, msg)
	approve(t, s, id, true)
	awaitRun(t, st, CollectionWatchFrameModified, msg.RunID, inStatus(RunRunning))

	testutil.Wait(t, started, "the held call")
	close(release)
	ended := awaitRun(t, st, CollectionWatchFrameModified, msg.RunID, inStatus(RunSucceeded))
	assert.False(t, ended.Active)
	assert.False(t, ended.FinishedAt.IsZero())
}

// A turn's run is running once its first round claims it.
func TestATurnsClaimReachesTheWatch(t *testing.T) {
	t.Parallel()

	started, release := make(chan struct{}), make(chan struct{})
	s := startServiceWithTool(t, holdTool(started, release))
	defer close(release)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	st := watchRuns(t, s, c.ID)
	runSnapshot(t, st)
	fakeOf(s).SetToolCalls(llm.StagedCall("hold", `{}`))

	msg := send(t, s, &c.ID, "1", "hi")

	run := *awaitFrame(t, st.Frames, func(f ChatRunCollectionWatchFrame) bool {
		return f.Run.ID == msg.RunID && f.Run.Status == RunRunning
	}).Run
	assert.False(t, run.StartedAt.IsZero())
}

// A finished run stays active while its background command runs, and the
// command's end reaches the watch, as does the turn it starts.
func TestATasksEndReachesTheRunWatch(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	msg, task := startTaskTurn(t, s, tt, nil, "1")
	st := watchRuns(t, s, msg.ChatID)
	before := runSnapshot(t, st)[msg.RunID]
	assert.Equal(t, RunSucceeded, before.Status)
	assert.True(t, before.Active)

	task.exit(0)

	ended := awaitRun(t, st, CollectionWatchFrameModified, msg.RunID, func(r ChatRun) bool { return !r.Active })
	assert.Equal(t, RunSucceeded, ended.Status)
	awaitFrame(t, st.Frames, func(f ChatRunCollectionWatchFrame) bool {
		return f.Type == CollectionWatchFrameAdded && f.Run.ID != msg.RunID
	})
}

// A subagent's run is Added as it starts, and its end reaches the watch.
func TestASubagentsRunReachesTheWatch(t *testing.T) {
	t.Parallel()

	started, release := make(chan struct{}), make(chan struct{})
	s := startServiceWithAgent(t, holdToolNamed("wait", started, release))
	msg := holdingAgent(t, s, started)
	st := watchRuns(t, s, msg.ChatID)
	sub := subagentRuns(t, s.db, msg.RunID)[0].id
	require.Equal(t, RunRunning, runSnapshot(t, st)[sub].Status)

	close(release)

	ended := awaitRun(t, st, CollectionWatchFrameModified, sub, inStatus(RunSucceeded))
	assert.False(t, ended.Active)
}

// The watch serves a subagent's run before its loop starts, and its Deleted when
// the start is rolled back.
func TestARolledBackStartIsDeletedFromTheRunWatch(t *testing.T) {
	t.Parallel()

	s := startServiceWithAgent(t)
	// The turn's own end wakes the watch too, so it is held until the Deleted.
	settles := settleSeam(s)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	st := watchRuns(t, s, c.ID)
	runSnapshot(t, st)
	fakeOf(s).SetToolCalls(agentCall("Count the pods."))
	// The start waits on this goroutine, which alone may end the test.
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	s.onRecorded = func() { <-resume }

	msg := send(t, s, &c.ID, "1", "how many pods?")
	sub := *awaitFrame(t, st.Frames, func(f ChatRunCollectionWatchFrame) bool {
		return f.Type == CollectionWatchFrameAdded && f.Run.ParentID != ""
	}).Run
	require.NoError(t, s.Cancel(t.Context(), c.ID))
	release()

	assert.Equal(t, sub, awaitRun(t, st, CollectionWatchFrameDeleted, sub.ID, anyRun), "its last-known state")
	answerSettle(t, settles, nil)
	awaitTurnReleased(t, s, c.ID)
	assert.Empty(t, subagentRuns(t, s.db, msg.RunID))
}

// A resend's deleted runs and every run of a deleted chat are Deleted, each with
// its last-known state.
func TestADeletedRunIsDeletedFromTheWatch(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	kept := sendAndSettle(t, s, nil, "1", "1", "hi")
	gone := sendAndSettle(t, s, &kept.ChatID, "1", "2", "and?")
	st := watchRuns(t, s, kept.ChatID)
	before := runSnapshot(t, st)

	msgs := transcriptOf(t, s, kept.ChatID)
	again := resend(t, s, kept.ChatID, msgs[2].ID, "3", "and now?")
	assert.Equal(t, before[gone.RunID], awaitRun(t, st, CollectionWatchFrameDeleted, gone.RunID, anyRun))
	awaitSettled(t, s, kept.ChatID, again.ID)

	require.NoError(t, s.Delete(t.Context(), kept.ChatID))
	left := map[RunID]bool{kept.RunID: true, again.RunID: true}
	awaitFrame(t, st.Frames, func(f ChatRunCollectionWatchFrame) bool {
		if f.Type == CollectionWatchFrameDeleted {
			assert.True(t, left[f.Run.ID])
			delete(left, f.Run.ID)
		}
		return len(left) == 0
	})
}

// A watch opened before Start is told of the runs Start fails.
func TestAStrandedRunReachesTheWatch(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s, err := newServiceOn(t, openTestDB(t, dir), chatsDirIn(dir), monitorDirIn(dir), fakeLLM(), &stubClusterCards{}, nil, testReaders, noLists)
	require.NoError(t, err)
	run := seedRun(t, s)
	st := watchRuns(t, s, chatOfRun(t, s, run))
	require.True(t, runSnapshot(t, st)[run].Active)

	startPrepared(t, s)

	assert.False(t, awaitRun(t, st, CollectionWatchFrameModified, run, inStatus(RunFailed)).Active)
}
