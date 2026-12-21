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
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// resend replaces chatID's tail from the question from with text, under key, on
// the fake's names.
func resend(t *testing.T, s *service, chatID ChatID, from MessageID, key, text string) ChatMessage {
	t.Helper()
	switches := SendSwitches{PermissionModeInEffect: modeShown(t, s, &chatID, "")}
	msg, err := s.Resend(t.Context(), chatID, from, switches, "fake", "fake", "high", reqID(key), text, nil)
	require.NoError(t, err)
	return msg
}

// settledTurn sends text into chatID, or a new chat, and waits out its turn.
func settledTurn(t *testing.T, s *service, chatID *ChatID, key, text string) ChatMessage {
	t.Helper()
	msg := send(t, s, chatID, key, text)
	return awaitSettled(t, s, msg.ChatID, msg.ID)
}

// transcriptOf is the chat's messages as a reader is served them.
func transcriptOf(t *testing.T, s *service, chatID ChatID) []ChatMessage {
	t.Helper()
	msgs, _, err := s.readMessages(t.Context(), chatID)
	require.NoError(t, err)
	return msgs
}

// textOfQuestion is a question's text, past any context block.
func textOfQuestion(t *testing.T, msg ChatMessage) string {
	t.Helper()
	blocks := blocksOf(t, msg)
	return blocks[len(blocks)-1].Text
}

// A resend from a question takes it and everything after it, and files the new
// text as one turn in its place.
func TestAResendReplacesTheTailWithOneTurn(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	chatID := first.ChatID
	settledTurn(t, s, &chatID, "2", "and?")
	settledTurn(t, s, &chatID, "3", "and then?")
	question := transcriptOf(t, s, chatID)[2]

	got := resend(t, s, chatID, question.ID, "4", "and now?")
	awaitSettled(t, s, chatID, got.ID)

	msgs := transcriptOf(t, s, chatID)
	require.Len(t, msgs, 4)
	assert.Equal(t, first.ID, msgs[1].ID)
	assert.Equal(t, RoleUser, msgs[2].Role)
	assert.NotEqual(t, question.ID, msgs[2].ID)
	assert.Equal(t, "and now?", textOfQuestion(t, msgs[2]))
	assert.Equal(t, int64(2), msgs[2].Seq)
	assert.Equal(t, got.ID, msgs[3].ID)
	assert.Equal(t, StatusComplete, msgs[3].Status)
	assert.Equal(t, 2, tableCount(t, s.db, "agent_runs"))
	assert.Equal(t, 2, tableCount(t, s.db, "llm_calls"))
}

// A resend deletes and inserts in one transaction, so it adds one to the chat's
// revision, which its new question and answer carry.
func TestAResendAddsOneToTheChatsRevision(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]

	got := resend(t, s, first.ChatID, question.ID, "2", "hello")
	awaitSettled(t, s, first.ChatID, got.ID)

	assert.Equal(t, int64(2), got.CommitRevision)
	assert.Equal(t, int64(2), revisionOf(t, s.db, first.ChatID))
	assert.Equal(t, int64(2), transcriptOf(t, s, first.ChatID)[0].CommitRevision)
}

// A resend into a chat whose turn is running is refused, and nothing goes.
func TestAResendIsRefusedWhileATurnIsInFlight(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	gate := make(chan struct{})
	fakeOf(s).SetGate(gate)
	running := send(t, s, &first.ChatID, "2", "and?")

	_, err := s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("3"), "again", nil)

	assert.ErrorIs(t, err, ErrTurnInFlight)
	assert.Equal(t, 4, tableCount(t, s.db, "messages"))
	close(gate)
	awaitSettled(t, s, first.ChatID, running.ID)
}

// A repeat of a resend's key answers the first attempt's message, deletes
// nothing more and starts nothing, though its question is gone by then.
func TestAResendIsIdempotentOnItsKey(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	got := resend(t, s, first.ChatID, question.ID, "2", "hello")
	awaitSettled(t, s, first.ChatID, got.ID)

	again := resend(t, s, first.ChatID, question.ID, "2", "something else")

	assert.Equal(t, got.ID, again.ID)
	assert.Nil(t, s.turnOf(first.ChatID))
	assert.Len(t, transcriptOf(t, s, first.ChatID), 2)
	assert.Equal(t, 1, tableCount(t, s.db, "agent_runs"))
}

// A resend names a question of its own chat: an answer is a bad request, and a
// message the chat does not hold is gone.
func TestAResendFromAnythingButTheChatsQuestionIsRefused(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	other := settledTurn(t, s, nil, "2", "elsewhere")
	question := transcriptOf(t, s, first.ChatID)[0]
	for _, tc := range []struct {
		name string
		from MessageID
		want error
	}{
		{"an answer", first.ID, ErrBadRequest},
		{"another chat's question", transcriptOf(t, s, other.ChatID)[0].ID, ErrMessageGone},
		{"no message", MessageID(appdb.NewID()), ErrMessageGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Resend(t.Context(), first.ChatID, tc.from, SendSwitches{}, "fake", "fake", "high", reqID(tc.name), "again", nil)

			assert.ErrorIs(t, err, tc.want)
		})
	}
	assert.Equal(t, question.ID, transcriptOf(t, s, first.ChatID)[0].ID)
	assert.Equal(t, 4, tableCount(t, s.db, "messages"))

	_, err := s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", "not-a-uuid", "again", nil)
	assert.ErrorIs(t, err, ErrBadRequest)
}

// A send the transaction refuses after the tail went takes the tail back with
// it: the rows stay as they were.
func TestARefusedResendDeletesNothing(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]

	_, err := s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{SandboxDisabled: true}, "fake", "fake", "high", reqID("2"), "again", nil)

	assert.ErrorIs(t, err, ErrChatSandboxChanged)
	assert.Equal(t, question.ID, transcriptOf(t, s, first.ChatID)[0].ID)
	assert.Equal(t, 1, tableCount(t, s.db, "agent_runs"))
	assert.Nil(t, s.turnOf(first.ChatID))
}

// Every window's transcript drops the deleted rows: the watch sends a Deleted
// for each, then the new turn.
func TestAResendReachesTheWatchAsDeletions(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	w, err := s.WatchMessageCollection(t.Context(), first.ChatID)
	require.NoError(t, err)
	require.Len(t, collectSnapshot(t, w.Frames), 2)

	got := resend(t, s, first.ChatID, question.ID, "2", "hello")

	deleted := map[MessageID]bool{}
	awaitFrame(t, w.Frames, func(f ChatMessageCollectionWatchFrame) bool {
		if f.Type == CollectionWatchFrameDeleted {
			deleted[f.Message.ID] = true
		}
		return len(deleted) == 2
	})
	assert.Equal(t, map[MessageID]bool{question.ID: true, first.ID: true}, deleted)
	awaitSettled(t, s, first.ChatID, got.ID)
}

// The turns a resend deletes may have read files the new one has not, so the
// chat's stamps go with them.
func TestAResendForgetsTheFilesTheChatRead(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	s.chatFiles(first.ChatID).SetStamp("a", tools.Stamp{})

	got := resend(t, s, first.ChatID, question.ID, "2", "hello")
	awaitSettled(t, s, first.ChatID, got.ID)

	s.stampsMu.Lock()
	defer s.stampsMu.Unlock()
	assert.Empty(t, s.stamps[first.ChatID])
}

// The tasks of the runs a resend deletes are stopped at once and joined before
// their rows go; a task of a run it keeps runs on. While it waits, the chat
// takes no other turn and starts no task.
func TestAResendStopsAndJoinsTheTasksOfTheRunsItDeletes(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, kept := startTaskTurn(t, s, tt, nil, "1")
	chatID := first.ChatID
	_, dropped := startTaskTurn(t, s, tt, &chatID, "2")
	question := transcriptOf(t, s, chatID)[2]
	var during sync.Once
	s.finishWrite = func(ctx context.Context, id TaskID, end taskEnd) error {
		during.Do(func() { checkDuringResend(t, s, chatID, question.ID) })
		return s.finishRow(ctx, id, end)
	}

	got := resend(t, s, chatID, question.ID, "5", "never mind")

	assert.Equal(t, []bool{true}, dropped.stopsSeen(), "at once")
	assert.Empty(t, kept.stopsSeen())
	rows := taskRows(t, s.db)
	require.Len(t, rows, 1)
	assert.Equal(t, "running", rows[0].status)
	awaitSettled(t, s, chatID, got.ID)
	s.turnsMu.Lock()
	assert.Len(t, s.tasks[chatID], 1)
	s.turnsMu.Unlock()
	kept.exit(0)
}

// checkDuringResend asserts what holds while a resend of chatID from question
// waits on a task: the rows are all there, and the chat takes no task, send or
// second resend.
func checkDuringResend(t *testing.T, s *service, chatID ChatID, question MessageID) {
	t.Helper()
	assert.Equal(t, 4, tableCount(t, s.db, "messages"), "the rows are there while the task's row is written")
	err := s.registerTask(&task{id: newTaskID(), chatID: chatID, done: make(chan struct{})})
	assert.ErrorIs(t, err, errRewinding, "a start during the resend")
	_, err = s.Send(t.Context(), &chatID, ModeChat, "1", SendSwitches{}, "fake", "fake", "high", reqID("3"), "and?", SendContext{})
	assert.ErrorIs(t, err, ErrTurnInFlight, "a send during the resend")
	_, err = s.Resend(t.Context(), chatID, question, SendSwitches{}, "fake", "fake", "high", reqID("4"), "and?", nil)
	assert.ErrorIs(t, err, ErrTurnInFlight, "a second resend")
}

// A resend refused for what it names stops none of the tasks it would have
// deleted: the refusals send would make come before any stop.
// Setting the sandbox or network switch of a chat that a resend holds is
// refused, so the switches the resend checked before it stopped the tail's
// tasks are the ones its transaction finds. Otherwise the flip would make the
// transaction refuse the resend after it had stopped work it did not replace.
func TestSettingASwitchDuringAResendIsRefused(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = sandbox.State{Available: true, NetworkAvailable: true}
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	chatID := first.ChatID
	question := transcriptOf(t, s, chatID)[0]
	var during sync.Once
	s.finishWrite = func(ctx context.Context, id TaskID, end taskEnd) error {
		during.Do(func() {
			_, err := s.SetNetworkEnabled(t.Context(), chatID, true)
			assert.ErrorIs(t, err, ErrTurnInFlight, "a network switch during the resend")
			_, err = s.SetSandboxDisabled(t.Context(), chatID, true)
			assert.ErrorIs(t, err, ErrTurnInFlight, "a sandbox switch during the resend")
		})
		return s.finishRow(ctx, id, end)
	}

	got := resend(t, s, chatID, question.ID, "2", "never mind")

	assert.Equal(t, []bool{true}, ft.stopsSeen())
	c, ok, err := getChat(t.Context(), s.store.Stmts(), chatID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.False(t, c.SandboxDisabled, "the chat's row is unchanged")
	assert.False(t, c.NetworkEnabled, "the chat's row is unchanged")
	assert.Equal(t, "never mind", textOfQuestion(t, transcriptOf(t, s, chatID)[0]), "the resend saves its question")
	awaitSettled(t, s, chatID, got.ID)
}

// A resend is refused while the chat's sandbox or network switch is being set,
// before it stops any task, and is accepted once the write has returned.
func TestAResendWhileASwitchIsSetStopsNoTask(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	chatID := first.ChatID
	question := transcriptOf(t, s, chatID)[0]
	require.NoError(t, s.guardSwitch(chatID))

	_, err := s.Resend(t.Context(), chatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("2"), "never mind", nil)

	assert.ErrorIs(t, err, ErrTurnInFlight)
	assert.Empty(t, ft.stopsSeen(), "the task is still running")
	assert.Equal(t, "running", taskRows(t, s.db)[0].status)

	s.releaseSwitch(chatID)
	got := resend(t, s, chatID, question.ID, "3", "never mind")
	assert.Equal(t, []bool{true}, ft.stopsSeen())
	awaitSettled(t, s, chatID, got.ID)
}

// An Edit or a Reload carries the mode in effect its sender saw, as a send
// does: a chat whose own mode another window changed refuses it before any
// task is stopped, and nothing is deleted.
func TestAResendIsRefusedWhenItsChatsModeChanged(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = sandbox.State{Available: true}
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	ctx := t.Context()
	_, err := s.SetPermissionMode(ctx, first.ChatID, permissions.ModeReadOnly)
	require.NoError(t, err)
	question := transcriptOf(t, s, first.ChatID)[0]
	_, err = s.SetPermissionMode(ctx, first.ChatID, permissions.ModeManual)
	require.NoError(t, err)

	_, err = s.Resend(ctx, first.ChatID, question.ID, SendSwitches{PermissionModeInEffect: permissions.ModeReadOnly}, "fake", "fake", "high", reqID("2"), "never mind", nil)

	assert.ErrorIs(t, err, ErrChatPermissionModeChanged)
	assert.Empty(t, ft.stopsSeen())
	assert.Len(t, transcriptOf(t, s, first.ChatID), 2, "nothing deleted")
	got := resend(t, s, first.ChatID, question.ID, "3", "never mind")
	awaitSettled(t, s, first.ChatID, got.ID)
}

// A mode that changes after a resend is admitted refuses it in the
// transaction, its tasks already stopped: the turn starts under the mode its
// sender saw or not at all.
func TestAResendIsRefusedWhenTheModeChangesAfterItsAdmission(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = sandbox.State{Available: true}
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	ctx := t.Context()
	question := transcriptOf(t, s, first.ChatID)[0]
	ft.mu.Lock()
	ft.onStop = func() {
		_, err := s.SetPermissionMode(ctx, first.ChatID, permissions.ModeReadOnly)
		assert.NoError(t, err)
	}
	ft.mu.Unlock()

	_, err := s.Resend(ctx, first.ChatID, question.ID, SendSwitches{PermissionModeInEffect: permissions.ModeManual}, "fake", "fake", "high", reqID("2"), "never mind", nil)

	assert.ErrorIs(t, err, ErrChatPermissionModeChanged)
	assert.Equal(t, []bool{true}, ft.stopsSeen())
	assert.Len(t, transcriptOf(t, s, first.ChatID), 2, "nothing deleted")
}

func TestARefusedResendStopsNoTask(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	question := transcriptOf(t, s, first.ChatID)[0]
	for _, tc := range []struct {
		name           string
		switches       SendSwitches
		model, content string
		want           error
	}{
		{"an empty question", SendSwitches{}, "fake", "  ", ErrBadRequest},
		{"a model the catalog lacks", SendSwitches{}, "gone", "again", llm.ErrUnknownModel},
		{"another sandbox switch", SendSwitches{SandboxDisabled: true}, "fake", "again", ErrChatSandboxChanged},
		{"another network switch", SendSwitches{NetworkEnabled: true}, "fake", "again", ErrChatNetworkChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Resend(t.Context(), first.ChatID, question.ID, tc.switches, "fake", tc.model, "high", reqID(tc.name), tc.content, nil)

			assert.ErrorIs(t, err, tc.want)
			assert.Empty(t, ft.stopsSeen())
		})
	}
	_, err := s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "max", reqID("effort"), "again", nil)
	assert.ErrorIs(t, err, llm.ErrBadEffort, "an effort the model does not list")
	fake, _ := s.llmSvc.Provider("fake")
	s.llmSvc.SetCatalog("fake", nil)
	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("no models"), "again", nil)
	assert.ErrorIs(t, err, llm.ErrProviderHasNoModels, "a provider with no models")
	s.llmSvc.SetCatalog("fake", fake.Catalog)
	disableCluster(t, s.db, "1")
	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("disabled"), "again", nil)
	assert.ErrorIs(t, err, ErrClusterDisabled, "a disabled cluster")
	_, err = s.db.Write.Exec(`UPDATE clusters SET is_enabled = 1 WHERE id = '1'`)
	require.NoError(t, err)
	s.clusterCards.(*stubClusterCards).leaveKubeconfig("1")
	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("kubeconfig"), "again", nil)
	assert.ErrorIs(t, err, ErrClusterNotInKubeconfig, "a cluster gone from the kubeconfig")
	errRead := errors.New("read failed")
	s.clusterCards.(*stubClusterCards).failKubeconfig(errRead)
	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("unread"), "again", nil)
	assert.ErrorIs(t, err, errRead, "a cluster record that cannot be read")
	s.clusterCards.(*stubClusterCards).failKubeconfig(nil)
	assert.Len(t, transcriptOf(t, s, first.ChatID), 2, "the tail is in place")
	_, err = s.Resend(t.Context(), ChatID(appdb.NewID()), question.ID, SendSwitches{}, "fake", "fake", "high", reqID("gone"), "again", nil)
	assert.ErrorIs(t, err, ErrChatGone)
	markClusterIn(s, "1")
	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("marked"), "again", nil)
	assert.ErrorIs(t, err, ErrClusterGone, "a cluster marked for deletion")
	assert.Empty(t, ft.stopsSeen())
	ft.exit(0)
}

// A resend is admitted once, before it stops a task: a cluster disabled or gone
// from the kubeconfig, and a model that leaves the catalog, while it stops the
// tail's tasks refuse it no more. The tail goes and the turn is filed on the
// model the resend named, as a send a moment before the change would be.
func TestAResendAdmittedBeforeItsStopLands(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	question := transcriptOf(t, s, first.ChatID)[0]
	var during sync.Once
	s.finishWrite = func(ctx context.Context, id TaskID, end taskEnd) error {
		during.Do(func() {
			disableCluster(t, s.db, "1")
			s.clusterCards.(*stubClusterCards).leaveKubeconfig("1")
			s.llmSvc.SetCatalog("fake", []llm.Model{{ID: "other"}})
		})
		return s.finishRow(ctx, id, end)
	}

	got, err := s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("2"), "never mind", nil)

	require.NoError(t, err)
	assert.Equal(t, []bool{true}, ft.stopsSeen(), "the tail's task is stopped")
	assert.Equal(t, "fake", got.ModelID)
	msgs := transcriptOf(t, s, first.ChatID)
	require.Len(t, msgs, 2, "the tail is deleted")
	assert.Equal(t, "never mind", textOfQuestion(t, msgs[0]))
	awaitSettled(t, s, first.ChatID, got.ID)
}

// A resend into a chat being deleted is refused as gone, and one after stop
// began as stopping.
func TestAResendIsRefusedWhileTheChatOrServiceGoes(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	s.guardDelete(first.ChatID)

	_, err := s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("2"), "again", nil)
	assert.ErrorIs(t, err, ErrChatGone)

	s.releaseDelete(first.ChatID)
	stopNow(t, s)
	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("2"), "again", nil)
	assert.ErrorIs(t, err, ErrStopping)
}

// A store that fails a resend's reads fails it with nothing deleted.
func TestAResendOverAFailingStoreDeletesNothing(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		id   stmtID
		swap string
	}{
		{"the replay lookup", stmtSelectAnswerByRequestKey, `SELECT 1`},
		{"the chat", stmtSelectChat, `SELECT 1, 2`},
		{"the question", stmtSelectQuestion, `SELECT 1`},
		{"the disabled tools", stmtSelectToolSettings, `SELECT 1`},
		{"the room", stmtSelectNewestRun, `SELECT ?3`},
		{"the runs", stmtSelectTailRuns, `SELECT ?3`},
		{"a run's row", stmtSelectTailRuns, `SELECT 1, 2`},
		{"the runs' rows", stmtSelectTailRuns, `SELECT 'a' UNION ALL SELECT abs(-9223372036854775808)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startServiceOn(t, swapped(map[stmtID]string{tc.id: tc.swap}))
			c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC()))
			seeded := seedTurn(t, s.db, c.ID, time.UnixMilli(1_000).UTC())

			_, err := s.Resend(t.Context(), c.ID, seeded.User, SendSwitches{}, "fake", "fake", "high", reqID("1"), "again", nil)

			assert.Error(t, err)
			assert.NotErrorIs(t, err, ErrMessageGone)
			assert.Equal(t, 2, tableCount(t, s.db, "messages"))
			assert.Nil(t, s.rewinding[c.ID])
		})
	}
}

// A tail the store will not delete fails the resend whole.
func TestAResendWhoseDeleteFailsKeepsTheTail(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	_, err := s.db.Write.Exec(`CREATE TRIGGER refuse BEFORE DELETE ON agent_runs BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)

	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("2"), "again", nil)

	assert.ErrorContains(t, err, "delete tail")
	assert.Len(t, transcriptOf(t, s, first.ChatID), 2)
}

// The guard lifts with the commit, before the new turn starts: its own calls
// start tasks.
func TestAResendsTurnStartsItsTasks(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	fakeOf(s).SetToolCalls(taskCall())

	got := resend(t, s, first.ChatID, question.ID, "2", "start it")

	ft := testutil.Recv(t, tt.ready, "the new turn's task")
	awaitSettled(t, s, first.ChatID, got.ID)
	ft.exit(0)
}

// A retry of a send whose question a resend deleted runs nothing: the retry
// would ask its question again on a history that no longer holds it.
func TestARetryOfARewoundSendDoesNotRunAgain(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	chatID := first.ChatID
	settledTurn(t, s, &chatID, "2", "and?")
	question := transcriptOf(t, s, chatID)[0]
	got := resend(t, s, chatID, question.ID, "3", "hello")
	awaitSettled(t, s, chatID, got.ID)

	_, err := s.Send(t.Context(), &chatID, ModeChat, "1", SendSwitches{}, "fake", "fake", "high", reqID("2"), "and?", SendContext{})
	assert.ErrorIs(t, err, ErrTurnRewound, "a send's retry")
	_, err = s.Resend(t.Context(), chatID, got.ID, SendSwitches{}, "fake", "fake", "high", reqID("1"), "hi", nil)
	assert.ErrorIs(t, err, ErrTurnRewound, "a resend's retry, looked up before its question")

	assert.Nil(t, s.turnOf(chatID))
	assert.Len(t, transcriptOf(t, s, chatID), 2)
	assert.Equal(t, 1, tableCount(t, s.db, "agent_runs"))
}

// A resend's own key is kept when a later resend deletes its question, too.
func TestARetryOfARewoundResendDoesNotRunAgain(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	got := resend(t, s, first.ChatID, question.ID, "2", "hello")
	awaitSettled(t, s, first.ChatID, got.ID)
	again := resend(t, s, first.ChatID, transcriptOf(t, s, first.ChatID)[0].ID, "3", "hey")
	awaitSettled(t, s, first.ChatID, again.ID)

	_, err := s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("2"), "hello", nil)

	assert.ErrorIs(t, err, ErrTurnRewound)
	assert.Equal(t, again.ID, transcriptOf(t, s, first.ChatID)[1].ID)
}

// A store that fails the rewound lookup fails the send, which runs nothing.
func TestASendWhoseRewoundLookupFailsRunsNothing(t *testing.T) {
	t.Parallel()

	s := startServiceOn(t, swapped(map[stmtID]string{stmtSelectRewoundRequest: `SELECT 1, 2`}))

	_, err := s.Send(t.Context(), nil, ModeChat, "1", SendSwitches{}, "fake", "fake", "high", reqID("1"), "hi", SendContext{})

	assert.ErrorContains(t, err, "select rewound request")
	assert.Equal(t, 0, tableCount(t, s.db, "messages"))
}

// A resend lifts its own hold alone: by the time it returns, its turn may have
// ended and another resend may hold the chat.
func TestAResendReleasesOnlyItsOwnHold(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	chatID := ChatID(appdb.NewID())
	first, err := s.guardRewind(chatID)
	require.NoError(t, err)
	s.releaseRewind(chatID, first)
	second, err := s.guardRewind(chatID)
	require.NoError(t, err)

	s.releaseRewind(chatID, first)

	assert.Same(t, second, s.rewinding[chatID])
	_, err = s.reserveTurn(chatID, newRunID(), fakeTarget(s), first)
	assert.ErrorIs(t, err, ErrTurnInFlight, "a stale hold reserves no turn")
	s.releaseRewind(chatID, second)
	assert.Nil(t, s.rewinding[chatID])
}

// A resend whose model could not read the messages it keeps is refused before
// any task is stopped, as its send would be once the tail went. The tail's own
// turn, on a model with no stated window, read little, so only the kept
// messages' count refuses it.
func TestAResendTheModelCannotReadStopsNoTask(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s, f := windowed(t, 200_000, 64_000, 0, tt)
	f.SetUsage(reads(150_000), reads(10))
	first := converse(t, s, nil, "fake", "fake", "what is a pod?")
	f.SetToolCalls(taskCall())
	sent, err := ask(t, s, &first.ChatID, "fake", "fake-wide", "start it")
	require.NoError(t, err)
	ft := testutil.Recv(t, tt.ready, "the task to start")
	awaitSettled(t, s, first.ChatID, sent.ID)
	question := transcriptOf(t, s, first.ChatID)[2]
	target, err := s.llmSvc.Resolve("fake", "fake", "")
	require.NoError(t, err)
	require.NoError(t, roomFor(t.Context(), s.store.Stmts(), first.ChatID, wholeChat, target, s.boxFor(target, nil), 0),
		"the whole chat's newest count fits")

	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "", reqID("3"), "again", nil)

	assert.ErrorIs(t, err, ErrChatContextFull)
	assert.Empty(t, ft.stopsSeen())
	assert.Len(t, transcriptOf(t, s, first.ChatID), 4)
	ft.exit(0)
}

// A notice the tail told reached the model only in rows the resend deletes, so
// a task the resend keeps tells it again, on the question filed in their place.
func TestAResendTellsTheKeptTasksNoticesAgain(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	stepClock(s)
	first, _ := startTaskTurn(t, s, tt, nil, "1")
	tk := taskOf(t, s, first.ChatID)
	_, err := s.StopBackgroundTask(t.Context(), tk.toolCallID)
	require.NoError(t, err)
	testutil.Wait(t, tk.done, "the task's row")
	told := settledTurn(t, s, &first.ChatID, "2", "and now?")
	require.Equal(t, llm.BlockTaskNotification, questionOf(t, s, told)[0].Type, "the notice rode the question")
	question := transcriptOf(t, s, first.ChatID)[2]

	got := resend(t, s, first.ChatID, question.ID, "3", "never mind")
	awaitSettled(t, s, first.ChatID, got.ID)

	q := questionOf(t, s, got)
	require.Len(t, q, 2)
	assert.Equal(t, llm.BlockTaskNotification, q[0].Type)
	assert.Equal(t, string(tk.id), q[0].Task.ID)
	assert.True(t, taskRows(t, s.db)[0].notified)
}

// A kept task the model stopped in a turn the resend deletes was told so only by
// that turn's TaskStop result, so the question filed in its place tells it again.
func TestAResendTellsAStopItsTailMadeAgain(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, _ := startTaskTurn(t, s, tt, nil, "1")
	tk := taskOf(t, s, first.ChatID)
	stopper := settledTurn(t, s, &first.ChatID, "2", "stop it")
	require.True(t, s.chatTasks(first.ChatID, &runJournal{runID: stopper.RunID}).Stop(string(tk.id)))
	testutil.Wait(t, tk.done, "the task's row")
	require.True(t, taskRows(t, s.db)[0].notified, "the model's stop is told by its result")
	question := transcriptOf(t, s, first.ChatID)[2]

	got := resend(t, s, first.ChatID, question.ID, "3", "never mind")
	awaitSettled(t, s, first.ChatID, got.ID)

	q := questionOf(t, s, got)
	require.Len(t, q, 2)
	assert.Equal(t, llm.BlockTaskNotification, q[0].Type)
	assert.Equal(t, llm.TaskStoppedByModel, q[0].Task.StoppedBy)
}

// A notice a kept question told stays told: the kept history still holds it.
func TestAResendLeavesTheKeptQuestionsNoticesTold(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, _ := startTaskTurn(t, s, tt, nil, "1")
	tk := taskOf(t, s, first.ChatID)
	_, err := s.StopBackgroundTask(t.Context(), tk.toolCallID)
	require.NoError(t, err)
	testutil.Wait(t, tk.done, "the task's row")
	settledTurn(t, s, &first.ChatID, "2", "and now?")
	settledTurn(t, s, &first.ChatID, "3", "and then?")
	question := transcriptOf(t, s, first.ChatID)[4]

	got := resend(t, s, first.ChatID, question.ID, "4", "never mind")
	awaitSettled(t, s, first.ChatID, got.ID)

	assert.Len(t, questionOf(t, s, got), 1, "no notice rides it")
	assert.True(t, taskRows(t, s.db)[0].notified)
}

// A caller that gives up once a task is stopped still gets its resend: the task
// cannot be started again, so the tail goes and the new turn is filed. One that
// gave up before any stop gets nothing done.
func TestAResendFinishesOnceItHasStoppedATask(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	question := transcriptOf(t, s, first.ChatID)[0]

	gone, cancelGone := context.WithCancel(t.Context())
	cancelGone()
	_, err := s.Resend(gone, first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("2"), "again", nil)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, ft.stopsSeen())

	ctx, cancel := context.WithCancel(t.Context())
	s.finishWrite = func(wctx context.Context, id TaskID, end taskEnd) error {
		cancel()
		return s.finishRow(wctx, id, end)
	}
	got, err := s.Resend(ctx, first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "high", reqID("3"), "again", nil)

	require.NoError(t, err)
	assert.Equal(t, []bool{true}, ft.stopsSeen())
	awaitSettled(t, s, first.ChatID, got.ID)
	assert.Equal(t, "again", textOfQuestion(t, transcriptOf(t, s, first.ChatID)[0]))
}

// A retry racing its own first attempt, whose turn now holds the chat, is
// answered by that attempt rather than refused as a second turn.
func TestARetryOfAResendWhoseTurnRunsIsAnswered(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	question := transcriptOf(t, s, first.ChatID)[0]
	gate := make(chan struct{})
	fakeOf(s).SetGate(gate)
	got := resend(t, s, first.ChatID, question.ID, "2", "hello")

	again := resend(t, s, first.ChatID, question.ID, "2", "hello")

	assert.Equal(t, got.ID, again.ID)
	close(gate)
	awaitSettled(t, s, first.ChatID, got.ID)
}

// A command the model stopped can end after a resend deleted the run whose
// TaskStop stopped it, the command's own run kept: nothing in the kept history
// told the model, so its notice waits.
func TestALateEndOfAStopWhoseRunWentWaits(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, _ := startTaskTurn(t, s, tt, nil, "1")
	tk := taskOf(t, s, first.ChatID)
	stopper := settledTurn(t, s, &first.ChatID, "2", "stop it")
	release := make(chan struct{})
	s.finishWrite = func(ctx context.Context, id TaskID, end taskEnd) error {
		<-release
		return s.finishRow(ctx, id, end)
	}
	require.True(t, s.chatTasks(first.ChatID, &runJournal{runID: stopper.RunID}).Stop(string(tk.id)))

	got := resend(t, s, first.ChatID, transcriptOf(t, s, first.ChatID)[2].ID, "3", "never mind")
	awaitSettled(t, s, first.ChatID, got.ID)
	close(release)
	testutil.Wait(t, tk.done, "the task's row")

	rows := taskRows(t, s.db)
	require.Len(t, rows, 1)
	assert.Equal(t, "stopped", rows[0].status)
	assert.False(t, rows[0].notified, "the notice waits")
}

// A resend under a key a send is running under is refused before it stops
// anything, since that send could land as its answer.
func TestAResendUnderARunningSendsKeyIsRefused(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	first := settledTurn(t, s, nil, "1", "hi")
	require.True(t, s.claimRequest(reqID("2")))
	defer s.releaseRequest(reqID("2"))

	_, err := s.Resend(t.Context(), first.ChatID, first.ID, SendSwitches{}, "fake", "fake", "high", reqID("2"), "again", nil)

	assert.ErrorIs(t, err, ErrRequestInFlight)
}
