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

	"github.com/kubetail-org/kubetail/local-server/internal/agent/loop"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
)

// cancelRun cancels the run and answers what the cancel did. It fails the test
// without ending it, so a hook may call it on the service's goroutine.
func cancelRun(t *testing.T, s *service, id RunID) bool {
	t.Helper()
	claimed, err := s.CancelRun(context.Background(), id)
	assert.NoError(t, err)
	return claimed
}

// answerSettle answers the settle attempt settleSeam holds, or the next one.
func answerSettle(t *testing.T, settles chan<- error, answer error) {
	t.Helper()
	select {
	case settles <- answer:
	case <-time.After(testutil.Timeout):
		t.Fatal("timed out waiting for a settle attempt")
	}
}

// claimCancel claims the run's outcome for a cancel, holding the lock no longer, so
// the caller may end the test on its answer.
func claimCancel(j *runJournal) bool {
	j.s.turnsMu.Lock()
	defer j.s.turnsMu.Unlock()
	return j.claimCancelLocked()
}

// cancelChatOf cancels the turn of the chat the run is in. It fails the test as
// cancelRun does.
func cancelChatOf(t *testing.T, s *service, id RunID) {
	t.Helper()
	assert.NoError(t, s.Cancel(context.Background(), chatOfRun(t, s, id)))
}

// --- a chat's run ---

// A cancel stops a turn's run in flight, and the watch delivers it cancelled. A
// second cancel before the end lands says the same.
func TestACancelStopsATurnsRun(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	s := startServiceWithTool(t, holdTool(started, make(chan struct{})))
	settles := settleSeam(s)
	fakeOf(s).SetToolCalls(llm.StagedCall("hold", `{}`))
	msg := send(t, s, nil, "1", "hi")
	testutil.Wait(t, started, "the held call")
	st := watchRuns(t, s, msg.ChatID)
	runSnapshot(t, st)

	assert.True(t, cancelRun(t, s, msg.RunID))
	assert.True(t, cancelRun(t, s, msg.RunID))
	answerSettle(t, settles, nil)

	assert.False(t, awaitRun(t, st, CollectionWatchFrameModified, msg.RunID, inStatus(RunCancelled)).Active)
	assert.Equal(t, StatusCancelled, awaitSettled(t, s, msg.ChatID, msg.ID).Status)
}

// A cancel that claims first decides the run, whatever its loop returns after: a
// cancel of the run and one of its chat alike.
func TestACancelThatClaimsFirstWinsOverATurnsAnswer(t *testing.T) {
	t.Parallel()

	for name, cancel := range map[string]func(*service, RunID){
		"the run's":  func(s *service, id RunID) { require.True(t, cancelRun(t, s, id)) },
		"the chat's": func(s *service, id RunID) { cancelChatOf(t, s, id) },
	} {
		s := newTestService(t)
		c := seedChat(t, s.db, aChat("1", time.Now()))
		seeded := seedTurn(t, s.db, c.ID, time.Now())
		tn, err := s.reserveTurn(c.ID, seeded.Run, fakeTarget(s), nil)
		require.NoError(t, err, name)
		tn.msg = ChatMessage{ID: seeded.Assistant, ChatID: c.ID, Content: emptyContent}

		cancel(s, seeded.Run)
		tn.settle(loop.Result{Blocks: []llm.Block{llm.TextBlock("Two pods.")}}, nil)

		assert.Equal(t, RunCancelled, runStatusOf(t, s.db, seeded.Run), name)
		assert.False(t, tn.succeeded, name)
		s.abandonTurn(tn)
	}
}

// A cancel after the outcome is fixed changes nothing, though the row still says
// the run is running.
func TestACancelAfterATurnsEndIsFixedAnswersFalse(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	settles := settleSeam(s)
	msg := send(t, s, nil, "1", "hi")
	answerSettle(t, settles, errRefused)
	require.Equal(t, RunRunning, runStatusOf(t, s.db, msg.RunID))

	assert.False(t, cancelRun(t, s, msg.RunID))
	answerSettle(t, settles, nil)

	awaitSettled(t, s, msg.ChatID, msg.ID)
	assert.Equal(t, RunSucceeded, runStatusOf(t, s.db, msg.RunID))
}

// A cancel of a finished run answers false, and its background command keeps
// running.
func TestACancelOfAFinishedRunLeavesItsTask(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	msg, task := startTaskTurn(t, s, tt, nil, "1")

	assert.False(t, cancelRun(t, s, msg.RunID))

	assert.Empty(t, task.stopsSeen())
	assert.Equal(t, RunSucceeded, runStatusOf(t, s.db, msg.RunID))
	assert.Equal(t, taskRunning, taskRows(t, s.db)[0].status)
}

// A cancel names its run: the chat's turn in flight is not another run's to stop.
func TestACancelOfAnEarlierRunLeavesTheTurn(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := sendAndSettle(t, s, nil, "1", "1", "hi")
	settles := settleSeam(s)
	second := send(t, s, &first.ChatID, "2", "and?")

	assert.False(t, cancelRun(t, s, first.RunID))
	answerSettle(t, settles, nil)

	awaitSettled(t, s, first.ChatID, second.ID)
	assert.Equal(t, RunSucceeded, runStatusOf(t, s.db, second.RunID))
}

// A monitor's run, in flight or not, and an unknown id are not found, and a run
// that cannot be read is the store's error.
func TestACancelRefusesARunItCannotName(t *testing.T) {
	t.Parallel()

	s := startMonitorService(t, "card-7", testTool{name: "echo"})
	res, err := s.RunMonitor(t.Context(), "7", "uid-1", fakeTarget(s), "look", admitted)
	require.NoError(t, err)
	live := agentRun{ID: newRunID(), ClusterID: "7", RunSettings: monitorSettings, ProviderID: "fake", ModelID: "fake", Dialect: "fake", CreatedAt: time.UnixMilli(0)}
	require.NoError(t, s.store.InTx(t.Context(), func(st stmts) error { return insertMonitorRun(t.Context(), st, live) }))

	for _, id := range []RunID{res.RunID, live.ID, "gone"} {
		_, err := s.CancelRun(t.Context(), id)
		assert.ErrorIs(t, err, ErrRunGone)
	}

	exec(t, s.db, `ALTER TABLE agent_runs RENAME COLUMN permission_mode TO renamed`)
	_, err = s.CancelRun(t.Context(), "gone")
	assert.ErrorContains(t, err, "permission_mode")
}

// A second cancel once the cancelled end is written answers false, though the
// service still holds the turn.
func TestACancelAfterATurnsCancelledEndIsWrittenAnswersFalse(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	s := startServiceWithTool(t, holdTool(started, make(chan struct{})))
	written, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	write := s.settleWrite
	s.settleWrite = func(ctx context.Context, tn *turn) error {
		err := write(ctx, tn)
		close(written)
		<-release
		return err
	}
	fakeOf(s).SetToolCalls(llm.StagedCall("hold", `{}`))
	msg := send(t, s, nil, "1", "hi")
	testutil.Wait(t, started, "the held call")

	assert.True(t, cancelRun(t, s, msg.RunID))
	testutil.Wait(t, written, "the turn's end")

	assert.Equal(t, RunCancelled, runStatusOf(t, s.db, msg.RunID))
	assert.False(t, cancelRun(t, s, msg.RunID))
}

// --- a subagent's run ---

// heldSubagent is holdingAgent, with the id of the subagent's run.
func heldSubagent(t *testing.T, s *service, started chan struct{}) (ChatMessage, RunID) {
	t.Helper()
	msg := holdingAgent(t, s, started)
	return msg, subagentRuns(t, s.db, msg.RunID)[0].id
}

// A cancel stops a subagent as the user's stop of its Agent call does, and the
// watch delivers it cancelled.
func TestACancelStopsASubagentsRun(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	s := startServiceWithAgent(t, holdToolNamed("wait", started, make(chan struct{})))
	msg, sub := heldSubagent(t, s, started)
	st := watchRuns(t, s, msg.ChatID)
	runSnapshot(t, st)

	assert.True(t, cancelRun(t, s, sub))

	assert.False(t, awaitRun(t, st, CollectionWatchFrameModified, sub, inStatus(RunCancelled)).Active)
	row := agentStopped(t, s, msg)
	assert.Equal(t, stoppedByUser, row.stoppedBy.String)
	assert.False(t, row.notified)
	assert.Equal(t, RunSucceeded, runStatusOf(t, s.db, msg.RunID), "its parent's")
}

// A cancel of one subagent leaves another of the same parent working.
func TestACancelReachesOneSubagentAlone(t *testing.T) {
	t.Parallel()

	startedA, startedB, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s := startServiceWithAgent(t, holdToolNamed("a", startedA, make(chan struct{})), holdToolNamed("b", startedB, release))
	subagentFake(s, "Hold a.").SetToolCalls(llm.StagedCall("a", `{}`))
	subagentFake(s, "Hold b.").SetToolCalls(llm.StagedCall("b", `{}`))
	fakeOf(s).SetToolCalls(agentCall("Hold a."), agentCall("Hold b."))
	msg := sendAndSettle(t, s, nil, "1", "1", "hold")
	testutil.Wait(t, startedA, "the first agent's call")
	testutil.Wait(t, startedB, "the second agent's call")
	byTask := map[string]RunID{}
	for _, r := range subagentRuns(t, s.db, msg.RunID) {
		byTask[r.task] = r.id
	}
	st := watchRuns(t, s, msg.ChatID)
	runSnapshot(t, st)

	assert.True(t, cancelRun(t, s, byTask["Hold a."]))
	awaitRun(t, st, CollectionWatchFrameModified, byTask["Hold a."], inStatus(RunCancelled))
	assert.Equal(t, RunRunning, runStatusOf(t, s.db, byTask["Hold b."]))
	close(release)

	awaitRun(t, st, CollectionWatchFrameModified, byTask["Hold b."], inStatus(RunSucceeded))
}

// A cancel that claims first decides a subagent's run, whether its loop then
// answers or panics.
func TestACancelThatClaimsFirstWinsOverASubagentsEnd(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	for name, end := range map[string]func(*briefedRun){
		"an answer": func(c *briefedRun) {
			assert.NoError(t, c.Settled(t.Context(), loop.Result{Blocks: []llm.Block{llm.TextBlock("Two pods.")}}, nil))
		},
		"a panic": func(c *briefedRun) {
			c.loop(t.Context(), loop.Turn{Tell: func(context.Context) string { panic("boom") }}, nil)
		},
	} {
		c := &briefedRun{runJournal: &runJournal{s: s}}
		require.True(t, claimCancel(c.runJournal), name)

		end(c)

		assert.Equal(t, RunCancelled, c.status, name)
		assert.Empty(t, c.report, name)
		assert.Empty(t, c.errText, name)
	}
}

// A cancel after a subagent's outcome is fixed changes nothing, though its last
// write has yet to land.
func TestACancelAfterASubagentsEndIsFixedAnswersFalse(t *testing.T) {
	t.Parallel()

	s := startServiceWithAgent(t)
	subagentFake(s, "Count the pods.")
	fakeOf(s).SetToolCalls(agentCall("Count the pods."))
	writing, write := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(write) })
	defer release()
	s.finishWrite = func(ctx context.Context, id TaskID, end taskEnd) error {
		close(writing)
		<-write
		return s.finishRow(ctx, id, end)
	}
	msg := sendAndSettle(t, s, nil, "1", "1", "how many pods?")
	testutil.Wait(t, writing, "the subagent's last write")
	sub := subagentRuns(t, s.db, msg.RunID)[0].id

	assert.False(t, cancelRun(t, s, sub))
	release()

	awaitTasks(t, s, msg.ChatID)
	assert.Equal(t, RunSucceeded, runStatusOf(t, s.db, sub))
}

// A second cancel once a subagent's cancelled end is written answers false, though
// the service still holds its task.
func TestACancelAfterASubagentsCancelledEndIsWrittenAnswersFalse(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	s := startServiceWithAgent(t, holdToolNamed("wait", started, make(chan struct{})))
	written, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	s.finishWrite = func(ctx context.Context, id TaskID, end taskEnd) error {
		err := s.finishRow(ctx, id, end)
		close(written)
		<-release
		return err
	}
	_, sub := heldSubagent(t, s, started)

	assert.True(t, cancelRun(t, s, sub))
	testutil.Wait(t, written, "the subagent's end")

	assert.Equal(t, RunCancelled, runStatusOf(t, s.db, sub))
	assert.False(t, cancelRun(t, s, sub))
}

// True promises the claim, not the write: a cancelled subagent whose last write
// never lands stays running, a second cancel answers false, and the next start
// fails it.
func TestACancelledSubagentWhoseEndIsUnwrittenStaysRunning(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	s := startServiceWithAgent(t, holdToolNamed("wait", started, make(chan struct{})))
	s.finishWrite = func(context.Context, TaskID, taskEnd) error { return errRefused }
	msg, sub := heldSubagent(t, s, started)

	assert.True(t, cancelRun(t, s, sub))
	awaitTasks(t, s, msg.ChatID)

	assert.Equal(t, RunRunning, runStatusOf(t, s.db, sub))
	assert.False(t, cancelRun(t, s, sub))

	require.NoError(t, s.store.InTx(t.Context(), func(st stmts) error {
		_, err := failStrandedRuns(t.Context(), st, strandedReason, time.UnixMilli(2_000))
		return err
	}))
	assert.Equal(t, RunFailed, runStatusOf(t, s.db, sub))
}

// --- a subagent that has yet to start ---

// atTheStart sends a question whose answer calls Agent, runs hook once the
// subagent's rows have landed and before its loop launches, and returns the
// answer once its turn and the subagent's task have ended. hook runs on the
// turn's goroutine, so it must not end the test.
func atTheStart(t *testing.T, s *service, hook func(sub RunID)) ChatMessage {
	t.Helper()
	s.onRecorded = func() {
		var sub RunID
		assert.NoError(t, s.db.Read.QueryRow(`SELECT id FROM agent_runs WHERE parent_run_id IS NOT NULL`).Scan(&sub))
		hook(sub)
	}
	fakeOf(s).SetToolCalls(agentCall("Count the pods."))
	msg := sendAndSettle(t, s, nil, "1", "k", "how many pods?")
	awaitTasks(t, s, msg.ChatID)
	return msg
}

// A cancel of a subagent that has yet to start, or a stop of its Agent call, wins
// over its parent's cancel, whichever is asked first: its model is never asked,
// and its run, its task and its call's link are kept.
func TestACancelBeforeASubagentStartsKeepsItsRun(t *testing.T) {
	t.Parallel()

	// ask is one cancel or stop, asked once the subagent sub's rows have landed.
	type ask func(t *testing.T, s *service, sub RunID)
	var (
		cancelSub ask = func(t *testing.T, s *service, sub RunID) { assert.True(t, cancelRun(t, s, sub)) }
		stopCall  ask = func(t *testing.T, s *service, sub RunID) {
			var call ToolCallID
			assert.NoError(t, s.db.Read.QueryRow(`SELECT id FROM tool_calls WHERE spawned_run_id = ?`, string(sub)).Scan(&call))
			ok, err := s.StopBackgroundTask(context.Background(), call)
			assert.NoError(t, err)
			assert.True(t, ok)
		}
		cancelParent ask = cancelChatOf
		stopApp      ask = func(_ *testing.T, s *service, _ RunID) { s.stopAllTasks() }
	)
	for name, tc := range map[string]struct {
		asked  []ask
		parent RunStatus
	}{
		"the subagent's alone":                  {[]ask{cancelSub}, RunSucceeded},
		"a stop of its call":                    {[]ask{stopCall}, RunSucceeded},
		"the subagent's, then its parent's":     {[]ask{cancelSub, cancelParent}, RunCancelled},
		"its parent's, then the subagent's":     {[]ask{cancelParent, cancelSub}, RunCancelled},
		"its parent's, then a stop of its call": {[]ask{cancelParent, stopCall}, RunCancelled},
		"the app's stop, then the subagent's":   {[]ask{stopApp, cancelSub}, RunSucceeded},
		"the app's stop, then one of its call":  {[]ask{stopApp, stopCall}, RunSucceeded},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := startServiceWithAgent(t)
			model := subagentFake(s, "Count the pods.")

			msg := atTheStart(t, s, func(sub RunID) {
				for _, ask := range tc.asked {
					ask(t, s, sub)
				}
			})

			assert.Zero(t, model.Asked(), "the subagent's model")
			assert.Equal(t, tc.parent, runStatusOf(t, s.db, msg.RunID))
			runs := subagentRuns(t, s.db, msg.RunID)
			require.Len(t, runs, 1)
			assert.Equal(t, string(RunCancelled), runs[0].status)
			assert.Equal(t, runs[0].id, spawnedRunOf(t, s.db, msg.RunID))
			rows := taskRows(t, s.db)
			require.Len(t, rows, 1)
			assert.Equal(t, taskStopped, rows[0].status)
			assert.Equal(t, stoppedByUser, rows[0].stoppedBy.String)
			assert.Contains(t, toolCallRows(t, s.db, msg.RunID)[0].result, rows[0].id, "the call answers its task's id")
		})
	}
}

// A cancel once the start has decided to launch, and before the loop's goroutine
// runs, still reaches the loop: the subagent's model is never asked.
func TestACancelAsASubagentLaunchesAsksNoModel(t *testing.T) {
	t.Parallel()

	s := startServiceWithAgent(t)
	model := subagentFake(s, "Count the pods.")
	s.onLaunching = func(sub RunID) { assert.True(t, cancelRun(t, s, sub)) }
	fakeOf(s).SetToolCalls(agentCall("Count the pods."))

	msg := sendAndSettle(t, s, nil, "1", "k", "how many pods?")
	awaitTasks(t, s, msg.ChatID)

	assert.Zero(t, model.Asked())
	runs := subagentRuns(t, s.db, msg.RunID)
	require.Len(t, runs, 1)
	assert.Equal(t, string(RunCancelled), runs[0].status)
	assert.Equal(t, stoppedByUser, taskRows(t, s.db)[0].stoppedBy.String)
}

// From the moment a subagent's start decides to launch, a cancel or a stop of its
// call ends the context its loop is about to run under, so its model is not asked.
func TestAStopAfterTheLaunchIsDecidedReachesTheLoop(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	run := seedRun(t, s)
	c := chatOfRun(t, s, run)
	for name, stop := range map[string]func() bool{
		"a cancel":           func() bool { return cancelRun(t, s, run) },
		"a stop of its call": func() bool { return s.stopTaskOf("call", stoppedByUser) },
	} {
		sub := &subagent{briefedRun{runJournal: &runJournal{s: s, chatID: c, runID: run}}}
		tk := &task{id: newTaskID(), chatID: c, toolCallID: "call", agent: sub.runJournal, done: make(chan struct{})}
		require.NoError(t, s.registerTask(tk), name)
		a, ctx := newAgentTask(sub)
		launch, err := sub.claimStart(t.Context(), tk, a)
		require.NoError(t, err, name)
		require.True(t, launch, name)

		assert.True(t, stop(), name)

		assert.ErrorIs(t, ctx.Err(), context.Canceled, name)
		assert.ErrorIs(t, sub.LLMCallStarted(ctx, "fake"), context.Canceled, name)
		s.unregisterTask(tk)
	}
}

// Once a cancelled parent's start has claimed the rollback, neither a cancel of the
// subagent nor a stop of its call reaches it.
func TestACancelAfterTheRollbackIsClaimedAnswersFalse(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	run := seedRun(t, s)
	c := chatOfRun(t, s, run)
	sub := &runJournal{s: s, chatID: c, runID: run}
	tk := &task{id: newTaskID(), chatID: c, toolCallID: "call", agent: sub, done: make(chan struct{})}
	require.NoError(t, s.registerTask(tk))
	defer s.unregisterTask(tk)
	parent, cancel := context.WithCancel(t.Context())
	cancel()

	launch, err := sub.claimStart(parent, tk, &fakeTask{})

	assert.False(t, launch)
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, cancelRun(t, s, run))
	assert.False(t, s.stopTaskOf("call", stoppedByUser))
	assert.False(t, tk.stopPending)
}

// A cancel of a subagent whose start was rolled back finds no run.
func TestACancelOfARolledBackSubagentIsNotFound(t *testing.T) {
	t.Parallel()

	s := startServiceWithAgent(t)
	var rolledBack RunID
	msg := atTheStart(t, s, func(sub RunID) {
		rolledBack = sub
		cancelChatOf(t, s, sub)
	})

	_, err := s.CancelRun(t.Context(), rolledBack)

	assert.ErrorIs(t, err, ErrRunGone)
	assert.Empty(t, subagentRuns(t, s.db, msg.RunID))
}

// A cancel of the first try's task holds for a start tried again, whose own task was
// never stopped: it does not launch, and its task is the user's stop.
func TestACancelHoldsForAStartTriedAgain(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	sub := &runJournal{s: s}
	require.True(t, claimCancel(sub))
	again := &task{agent: sub}

	launch, err := sub.claimStart(t.Context(), again, &fakeTask{})

	require.NoError(t, err)
	assert.False(t, launch)
	assert.Equal(t, stoppedByUser, again.stoppedBy)
}

// A stop after a subagent has ended by itself, as when a provider's sign-in timed
// out, is not what ended it: its task fails and names nobody. One that came
// before still stopped it.
func TestAStopAfterASubagentsEndIsFixedIsNotRecorded(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := chatOfRun(t, s, seedRun(t, s))
	for name, stop := range map[string]func(*task){
		"the user's":   func(tk *task) { s.stopTaskOf(tk.toolCallID, stoppedByUser) },
		"the model's":  func(tk *task) { s.chatTasks(c, nil).Stop(string(tk.id)) },
		"the delete's": func(*task) { s.stopChatTasks(c, nil) },
		"the app's":    func(*task) { s.stopAllTasks() },
	} {
		for _, late := range []bool{true, false} {
			sub := &subagent{briefedRun{runJournal: &runJournal{s: s, chatID: c}}}
			a, ctx := newAgentTask(sub)
			tk := &task{id: newTaskID(), chatID: c, toolCallID: "call", agent: sub.runJournal, proc: a, done: make(chan struct{})}
			require.NoError(t, s.registerTask(tk), name)

			if !late {
				stop(tk)
			}
			require.NoError(t, sub.Settled(ctx, loop.Result{}, context.DeadlineExceeded), name)
			if late {
				stop(tk)
			}

			end := sub.end(tk.stoppedBy, time.UnixMilli(1_000).UTC())
			if late {
				assert.Equal(t, taskFailed, end.Status, name)
				assert.Empty(t, end.StoppedBy, name)
				assert.False(t, end.Notified, name)
			} else {
				assert.Equal(t, taskStopped, end.Status, name)
				assert.NotEmpty(t, end.StoppedBy, name)
			}
			s.unregisterTask(tk)
		}
	}
}

// registeredSubagent registers a subagent's task whose process exists, in the
// chat of a seeded run.
func registeredSubagent(t *testing.T, s *service) (*subagent, *task) {
	t.Helper()
	sub := &subagent{briefedRun{runJournal: &runJournal{s: s, chatID: chatOfRun(t, s, seedRun(t, s))}}}
	a, _ := newAgentTask(sub)
	tk := &task{id: newTaskID(), chatID: sub.chatID, toolCallID: "call", agent: sub.runJournal, proc: a, done: make(chan struct{})}
	require.NoError(t, s.registerTask(tk))
	t.Cleanup(func() { s.unregisterTask(tk) })
	return sub, tk
}

// A stop of a subagent's Agent call that claims first decides its run, whatever
// its loop returns after.
func TestAStopThatClaimsFirstWinsOverASubagentsAnswer(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	sub, tk := registeredSubagent(t, s)

	assert.True(t, s.stopTaskOf(tk.toolCallID, stoppedByUser))
	require.NoError(t, sub.Settled(t.Context(), loop.Result{Blocks: []llm.Block{llm.TextBlock("Two pods.")}}, nil))

	assert.Equal(t, RunCancelled, sub.status)
	assert.Equal(t, stoppedByUser, tk.stoppedBy)
}

// A stop of a subagent's Agent call after its run claimed its own end answers
// false and records nobody, though its task is not yet reaped.
func TestAStopAfterASubagentsEndIsFixedAnswersFalse(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	sub, tk := registeredSubagent(t, s)

	require.NoError(t, sub.Settled(t.Context(), loop.Result{Blocks: []llm.Block{llm.TextBlock("Two pods.")}}, nil))
	assert.False(t, s.stopTaskOf(tk.toolCallID, stoppedByUser))

	assert.Equal(t, RunSucceeded, sub.status)
	assert.Empty(t, tk.stoppedBy)
}

// A stop that reaches a subagent's loop as the timeout of what it cut off still
// settles the run cancelled: its context ended, so the stop is what ended it.
func TestAStopSeenAsATimeoutIsACancel(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	sub := &subagent{briefedRun{runJournal: &runJournal{s: s, chatID: chatOfRun(t, s, seedRun(t, s))}}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.NoError(t, sub.Settled(ctx, loop.Result{}, llm.SignError("fake", context.DeadlineExceeded)))

	assert.Equal(t, RunCancelled, sub.status)
	assert.Empty(t, sub.errText)
}
