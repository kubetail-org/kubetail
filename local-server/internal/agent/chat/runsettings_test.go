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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// outsideReadOnly is settings no seeded chat starts with, so a run that has them
// took them from what was set.
var outsideReadOnly = RunSettings{Sandbox: SandboxSettings{Capabilities: SandboxCapabilities{FullNetwork: true, AWS: true}}, PermissionMode: permissions.ModeReadOnly}

// setChatSettings sets the chat's mode and sandbox as the composer does, on a build
// with AWS. It fails
// the test without ending it, as patchSandbox does.
func setChatSettings(t *testing.T, s *service, id ChatID, to RunSettings) {
	t.Helper()
	patchSandbox(t, s, id, SandboxSettingsPatch{Enabled: &to.Sandbox.Enabled, Capabilities: SandboxCapabilitiesPatch{FullNetwork: &to.Sandbox.Capabilities.FullNetwork, AWS: &to.Sandbox.Capabilities.AWS}})
	_, err := s.SetPermissionMode(context.Background(), id, to.PermissionMode)
	assert.NoError(t, err)
}

// runSettingsOf is the settings on the run's row, the mode as it is stored.
func runSettingsOf(t *testing.T, s *service, id RunID) RunSettings {
	t.Helper()
	var stored, mode string
	require.NoError(t, s.db.Read.QueryRow(`SELECT sandbox_json, permission_mode FROM agent_runs WHERE id = ?`, string(id)).Scan(&stored, &mode))
	return RunSettings{Sandbox: storedSandbox(stored), PermissionMode: permissions.Mode(mode)}
}

// startRun is a run of the chat, inserted queued with the chat's settings as they
// are, as a send inserts one.
func startRun(t *testing.T, s *service, id ChatID) RunID {
	t.Helper()
	run := seedTurn(t, s.db, id, time.UnixMilli(1_000).UTC()).Run
	exec(t, s.db, `UPDATE agent_runs SET (sandbox_json, permission_mode) = (SELECT sandbox_json, permission_mode FROM chats WHERE id = ?) WHERE id = ?`, string(id), string(run))
	return run
}

// sessionOf is the session of a run of c that starts now.
func sessionOf(t *testing.T, s *service, c Chat) session.Session {
	t.Helper()
	return s.sessionFor(startRun(t, s, c.ID), c.ID, c.ClusterID)
}

// setRunMode writes a run's stored permission mode as is, past the check a set
// makes.
func setRunMode(t *testing.T, s *service, id RunID, mode string) {
	t.Helper()
	exec(t, s.db, `UPDATE agent_runs SET permission_mode = ? WHERE id = ?`, mode, string(id))
}

// patchRunSandbox sets a run's sandbox. It fails the test without ending it, so
// a tool may call it on its turn's goroutine.
func patchRunSandbox(t *testing.T, s *service, id RunID, patch SandboxSettingsPatch) {
	t.Helper()
	_, err := s.SetRunSandbox(context.Background(), id, patch)
	assert.NoError(t, err)
}

// runAsking is the run whose "sh" is running now. An Agent call can still be
// running beside its subagent's first command.
func runAsking(t *testing.T, s *service) RunID {
	t.Helper()
	var id string
	assert.NoError(t, s.db.Read.QueryRow(`SELECT c.run_id FROM tool_calls t JOIN llm_calls c ON c.id = t.llm_call_id WHERE t.status = 'running' AND t.tool_name = 'sh'`).Scan(&id))
	return RunID(id)
}

// --- what a run starts with ---

// A send, a resend and a notice turn each start with the chat's settings as they
// are then. A notice turn does not inherit from the run whose task ended.
func TestTheNextRunStartsWithTheChatsSettings(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = withNetwork
	s.cloudTargets = buildPlatforms
	first, task := startTaskTurn(t, s, tt, nil, "1")
	manual := RunSettings{Sandbox: inSandbox, PermissionMode: permissions.ModeManual}
	assert.Equal(t, manual, runSettingsOf(t, s, first.RunID), "a create's, the ones it names")

	setChatSettings(t, s, first.ChatID, outsideReadOnly)
	task.exit(0)
	notice := awaitNoticeTurn(t, s, first.ChatID, first.ID)
	assert.Equal(t, outsideReadOnly, runSettingsOf(t, s, notice.RunID), "a notice turn's")

	setChatSettings(t, s, first.ChatID, manual)
	sent := sendAndSettle(t, s, &first.ChatID, "1", "2", "and?")
	assert.Equal(t, manual, runSettingsOf(t, s, sent.RunID), "a send's")

	setChatSettings(t, s, first.ChatID, outsideReadOnly)
	msgs := transcriptOf(t, s, first.ChatID)
	again := resend(t, s, first.ChatID, msgs[len(msgs)-2].ID, "3", "and now?")
	awaitSettled(t, s, first.ChatID, again.ID)
	assert.Equal(t, outsideReadOnly, runSettingsOf(t, s, again.RunID), "a resend's")
	assert.Equal(t, manual, runSettingsOf(t, s, first.RunID), "a run keeps what it started with")
}

// A subagent starts with its parent run's settings: it takes no change the chat
// made after its parent started.
func TestASubagentStartsWithItsParentRunsSettings(t *testing.T) {
	t.Parallel()

	var s *service
	sh := &commandTool{name: "sh", ran: func(rt tools.Runtime, _ int) { setChatSettings(t, s, rt.ChatID, outsideReadOnly) }}
	s = startServiceWithAgent(t, sh)
	s.sandboxState = withNetwork
	s.cloudTargets = buildPlatforms
	fakeOf(s).SetToolCalls(commandCall, agentCall("Look."))

	msg := sendAndSettle(t, s, nil, "1", "1", "look")
	awaitTasks(t, s, msg.ChatID)

	runs := subagentRuns(t, s.db, msg.RunID)
	require.Len(t, runs, 1)
	assert.Equal(t, runSettingsOf(t, s, msg.RunID), runSettingsOf(t, s, runs[0].id))
	assert.Equal(t, permissions.ModeManual, runSettingsOf(t, s, runs[0].id).PermissionMode)
}

// A monitor's run is read-only, in the sandbox, with every capability off.
func TestAMonitorRunsSettingsAreTheNarrowest(t *testing.T) {
	t.Parallel()

	s := startMonitorService(t, "card-7", testTool{name: "echo"})
	res, err := s.RunMonitor(t.Context(), "7", "uid-1", fakeTarget(s), "look", admitted)
	require.NoError(t, err)

	assert.Equal(t, RunSettings{Sandbox: SandboxSettings{Enabled: true}, PermissionMode: permissions.ModeReadOnly}, runSettingsOf(t, s, res.RunID))
}

// --- a set of a run ---

// seedRun is a run of a chat of its own, inserted queued as a send does.
func seedRun(t *testing.T, s *service) RunID {
	t.Helper()
	return startRun(t, s, seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC())).ID)
}

// A set writes what it names on that run's row and nothing else: not the rest of
// the record, not another run, not the chat.
func TestASetWritesOneRunsRow(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC()))
	run, other := seedTurn(t, s.db, c.ID, time.UnixMilli(1_000).UTC()).Run, seedTurn(t, s.db, c.ID, time.UnixMilli(1_000).UTC()).Run
	before := runSettingsOf(t, s, other)

	set, err := s.SetRunSandbox(t.Context(), run, networkPatch(true))
	require.NoError(t, err)
	want := RunSettings{Sandbox: SandboxSettings{Enabled: true, Capabilities: platformsOn(true)}, PermissionMode: permissions.ModeManual}
	assert.Equal(t, want, set.RunSettings)
	assert.Equal(t, want, runSettingsOf(t, s, run))

	set, err = s.SetRunSandbox(t.Context(), run, SandboxSettingsPatch{Enabled: new(false)})
	require.NoError(t, err)
	want.Sandbox.Enabled = false
	assert.Equal(t, want, set.RunSettings, "network is kept outside")

	set, err = s.SetRunPermissionMode(t.Context(), run, permissions.ModeReadOnly)
	require.NoError(t, err)
	want.PermissionMode = permissions.ModeReadOnly
	assert.Equal(t, want, set.RunSettings)
	assert.Equal(t, want, runSettingsOf(t, s, run))

	assert.Equal(t, before, runSettingsOf(t, s, other), "another run of the chat")
	stored, _, err := s.Get(t.Context(), c.ID)
	require.NoError(t, err)
	assert.Equal(t, c, stored, "the chat")
}

// A set returns the whole run as its transaction left it, which the watch then
// delivers: a set or a delete that lands before the response changes nothing in
// it.
func TestASetReturnsTheRunItCommitted(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	run := seedRun(t, s)
	c := chatOfRun(t, s, run)
	st := watchRuns(t, s, c)
	want := runSnapshot(t, st)[run]

	want.PermissionMode = permissions.ModeReadOnly
	want.Revision = 1
	set, err := s.SetRunPermissionMode(t.Context(), run, permissions.ModeReadOnly)
	require.NoError(t, err)
	assert.Equal(t, want, set)
	assert.Equal(t, want, awaitRun(t, st, CollectionWatchFrameModified, run, anyRun))

	want.Sandbox.Capabilities.FullNetwork = true
	want.Revision = 2
	s.beforeWithdraw = func() {
		_, err := s.SetRunPermissionMode(context.Background(), run, permissions.ModeManual)
		assert.NoError(t, err)
		assert.NoError(t, s.Delete(context.Background(), c))
	}
	set, err = s.SetRunSandbox(t.Context(), run, networkPatch(true))
	require.NoError(t, err)
	assert.Equal(t, want, set)
}

// A set moves the run's revision even when it changes nothing, so the watch
// still brings a frame at or past the revision it returned.
func TestASetThatChangesNothingStillMovesTheRevision(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	run := seedRun(t, s)
	st := watchRuns(t, s, chatOfRun(t, s, run))
	before := runSnapshot(t, st)[run]

	set, err := s.SetRunPermissionMode(t.Context(), run, before.PermissionMode)
	require.NoError(t, err)
	assert.Equal(t, before.Revision+1, set.Revision)
	assert.Equal(t, set, awaitRun(t, st, CollectionWatchFrameModified, run, anyRun))
}

// setEither is each setter with a change it takes.
var setEither = map[string]func(s *service, id RunID) error{
	"the mode": func(s *service, id RunID) error {
		_, err := s.SetRunPermissionMode(context.Background(), id, permissions.ModeReadOnly)
		return err
	},
	"the sandbox": func(s *service, id RunID) error {
		_, err := s.SetRunSandbox(context.Background(), id, SandboxSettingsPatch{Enabled: new(false)})
		return err
	},
}

// A monitor's run and an unknown id are not found, and a run that has finished is
// not active. Each writes nothing.
func TestASetRefusesARunItCannotChange(t *testing.T) {
	t.Parallel()

	s := startMonitorService(t, "card-7", testTool{name: "echo"})
	s.sandboxState = withNetwork
	res, err := s.RunMonitor(t.Context(), "7", "uid-1", fakeTarget(s), "look", admitted)
	require.NoError(t, err)
	live := agentRun{ID: newRunID(), ClusterID: "7", RunSettings: monitorSettings, ProviderID: "fake", ModelID: "fake", Dialect: "fake", CreatedAt: time.UnixMilli(0)}
	require.NoError(t, s.store.InTx(t.Context(), func(st stmts) error { return insertMonitorRun(t.Context(), st, live) }))

	for name, set := range setEither {
		assert.ErrorIs(t, set(s, res.RunID), ErrRunGone, "%s of a monitor's run", name)
		assert.ErrorIs(t, set(s, live.ID), ErrRunGone, "%s of a monitor's run in flight", name)
		assert.ErrorIs(t, set(s, "gone"), ErrRunGone, "%s of an unknown id", name)
		for _, status := range []RunStatus{RunSucceeded, RunFailed, RunCancelled} {
			run := seedRun(t, s)
			settleSeededRun(t, s.db, run, status, time.UnixMilli(2_000))
			before := runSettingsOf(t, s, run)
			assert.ErrorIs(t, set(s, run), ErrRunNotActive, "%s of a run %s", name, status)
			assert.Equal(t, before, runSettingsOf(t, s, run))
		}
		for _, status := range []RunStatus{RunQueued, RunRunning, RunWaitingApproval} {
			run := seedRun(t, s)
			setRunStatus(t, s.db, run, status)
			assert.NoError(t, set(s, run), "%s of a run %s", name, status)
		}
	}
	assert.Equal(t, monitorSettings, runSettingsOf(t, s, live.ID))
}

// A set refuses what the chat's setters refuse, and writes nothing.
func TestASetRefusesWhatTheChatsRefuses(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	run := seedRun(t, s)
	before := runSettingsOf(t, s, run)

	for _, mode := range []permissions.Mode{permissions.ModeAuto, "", "bogus"} {
		_, err := s.SetRunPermissionMode(t.Context(), run, mode)
		assert.ErrorIs(t, err, ErrBadRequest, "%q", mode)
	}
	_, err := s.SetRunSandbox(t.Context(), run, SandboxSettingsPatch{})
	assert.ErrorIs(t, err, ErrBadRequest, "an empty patch")
	for name, tc := range refusedSandboxes {
		s.sandboxState = tc.state
		_, err := s.SetRunSandbox(t.Context(), run, tc.patch)
		assert.ErrorIs(t, err, ErrBadRequest, name)
	}
	assert.Equal(t, before, runSettingsOf(t, s, run))
}

// A finished run is active while a background task it started still runs, and
// not once the last has ended.
func TestAFinishedRunIsActiveWhileItsTaskRuns(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = withNetwork
	msg, task := startTaskTurn(t, s, tt, nil, "1")
	require.Equal(t, RunSucceeded, runStatusOf(t, s.db, msg.RunID))
	done := taskDoneOf(t, s, msg.ChatID, task)

	for name, set := range setEither {
		assert.NoError(t, set(s, msg.RunID), name)
	}
	assert.Equal(t, RunSettings{PermissionMode: permissions.ModeReadOnly}, runSettingsOf(t, s, msg.RunID))

	task.exit(0)
	testutil.Wait(t, done, "the task's row")
	for name, set := range setEither {
		assert.ErrorIs(t, set(s, msg.RunID), ErrRunNotActive, name)
	}
}

// The session a background command holds reads its run's mode after the run has
// finished, so a set then reaches its next action.
func TestAFinishedRunsSessionReadsItsModeLive(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	setChatMode(t, s, c.ID, string(permissions.ModeReadOnly))
	msg, _ := startTaskTurn(t, s, tt, &c.ID, "1")
	require.Equal(t, RunSucceeded, runStatusOf(t, s.db, msg.RunID))
	require.Equal(t, permissions.ModeReadOnly, tt.session.Policy(t.Context(), permissions.Kubernetes, "1").Mode)

	_, err := s.SetRunPermissionMode(t.Context(), msg.RunID, permissions.ModeManual)
	require.NoError(t, err)

	assert.Equal(t, permissions.ModeManual, tt.session.Policy(t.Context(), permissions.Kubernetes, "1").Mode)
}

// A set withdraws what its run left before the next set commits, so none withdraws
// a request opened under a later one.
func TestASetWithdrawsBeforeTheNextSetCommits(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	run := seedRun(t, s)
	patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: new(false)})
	next := make(chan struct{})
	var hooked atomic.Bool
	s.beforeWithdraw = func() {
		if hooked.Swap(true) {
			return // the next set's own
		}
		go func() {
			defer close(next)
			patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: new(false)})
		}()
		// A bounded wait for what must not happen: the next set stays out until this
		// one has withdrawn.
		select {
		case <-next:
			t.Error("the next set committed before this one's withdrawal")
		case <-time.After(100 * time.Millisecond):
		}
		assert.True(t, runSettingsOf(t, s, run).Sandbox.Enabled, "what this set committed")
	}

	patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: new(true)})

	testutil.Wait(t, next, "the next set")
	assert.False(t, runSettingsOf(t, s, run).Sandbox.Enabled)
}

// A set the store refuses is the store's error, and writes nothing.
func TestARunsSetThatCannotWriteWritesNothing(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	run := seedRun(t, s)
	before := runSettingsOf(t, s, run)
	refuse(t, s, "UPDATE", "agent_runs")

	for name, set := range setEither {
		assert.ErrorContains(t, set(s, run), "refused", name)
	}
	assert.Equal(t, before, runSettingsOf(t, s, run))
}

func TestASetOfARunThatCannotBeReadIsRefused(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	run := seedRun(t, s)
	exec(t, s.db, `ALTER TABLE agent_runs RENAME COLUMN permission_mode TO renamed`)

	for name, set := range setEither {
		assert.ErrorContains(t, set(s, run), "permission_mode", name)
	}
}

// --- a chat's change reaches no active run ---

// A turn, a subagent and a background command keep their mode and sandbox after
// the chat's switch, network and mode all change.
func TestAChatsChangeReachesNoActiveRun(t *testing.T) {
	t.Parallel()

	var s *service
	sessions := make(chan session.Session, 2)
	sh := &commandTool{name: "sh", ran: func(rt tools.Runtime, n int) {
		if n%2 == 0 {
			setChatSettings(t, s, rt.ChatID, outsideReadOnly)
			sessions <- rt.Session
		}
	}}
	s = startServiceWithAgent(t, sh)
	s.sandboxState = withNetwork
	s.cloudTargets = buildPlatforms
	fakeOf(s).SetToolCalls(commandCall)
	fakeOf(s).QueueToolCalls([]llm.Block{commandCall}, []llm.Block{agentCall("Look.")})
	looker := subagentFake(s, "Look.")
	looker.SetToolCalls(commandCall)
	looker.QueueToolCalls([]llm.Block{commandCall})

	msg := sendAndSettle(t, s, nil, "1", "1", "look")
	awaitTasks(t, s, msg.ChatID)

	inside := []string{"ran in the sandbox, network=", "ran in the sandbox, network="}
	assert.Equal(t, inside, resultsOf(t, s, msg.RunID)[:2], "the turn's")
	runs := subagentRuns(t, s.db, msg.RunID)
	require.Len(t, runs, 1)
	assert.Equal(t, inside, resultsOf(t, s, runs[0].id), "the subagent's")
	// A run's first request opens with its context block. That of the notice turn
	// the subagent's end starts says the chat's new settings.
	for _, r := range fakeOf(s).Requests() {
		if r.Messages[len(r.Messages)-1].Blocks[0].Type != llm.BlockContext {
			assert.Empty(t, sectionsIn(r.Messages), "nor is a model told of it")
		}
	}
	// A background command holds its run's session past the run's end.
	for range 2 {
		sess := testutil.Recv(t, sessions, "a run's session")
		sb, err := sess.ReadSandbox(t.Context())
		require.NoError(t, err)
		assert.Equal(t, session.Sandbox{Enabled: true}, sb)
		assert.Equal(t, permissions.ModeManual, sess.Policy(t.Context(), permissions.Kubernetes, "1").Mode)
	}
}

// A command that waits to run outside the sandbox still waits after the chat
// comes in, and approving it runs it outside.
func TestAChatsChangeWithdrawsNothing(t *testing.T) {
	t.Parallel()

	s := startServiceWithTool(t, &commandTool{name: "sh"})
	s.sandboxState = withNetwork
	c := outsideChat(t, s)
	fakeOf(s).SetToolCalls(commandCall)
	msg := send(t, s, &c.ID, "1", "hi")
	_, id := awaitRequest(t, s, msg)

	patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(true)})
	approve(t, s, id, true)

	awaitSettled(t, s, c.ID, msg.ID)
	assert.Equal(t, []string{"ran outside"}, resultsOf(t, s, msg.RunID))
	assert.Equal(t, ApprovalApproved, approvalRows(t, s.db)[0].status)
}

// A set that meets the run's end lands before the settle commits, or is refused
// after it.
func TestASetRacingTheRunsEndIsWrittenOrRefused(t *testing.T) {
	t.Parallel()

	s := startService(t, t.TempDir())
	s.sandboxState = withNetwork
	settle := s.settleWrite
	s.settleWrite = func(ctx context.Context, tn *turn) error {
		for name, set := range setEither {
			assert.NoError(t, set(s, tn.runID), "%s before the end commits", name)
		}
		if err := settle(ctx, tn); err != nil {
			return err
		}
		for name, set := range setEither {
			assert.ErrorIs(t, set(s, tn.runID), ErrRunNotActive, "%s after it", name)
		}
		return nil
	}

	msg := sendAndSettle(t, s, nil, "1", "1", "hi")

	assert.Equal(t, RunSettings{PermissionMode: permissions.ModeReadOnly}, runSettingsOf(t, s, msg.RunID))
}
