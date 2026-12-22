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
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/services/foldergrants"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/logswatch"
)

// A notice turn renders no card, so it carries a context block only when the
// chat's switch moved since the newest one: the model then learns where the
// turn's commands run before it runs one.
func TestANoticeTurnSaysWhereCommandsRunWhenTheSwitchMoved(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = sandbox.State{Available: true}
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	sandboxed := newestContextOf(t, s, first.ChatID)

	patchSandbox(t, s, first.ChatID, SandboxSettingsPatch{Enabled: new(false)})
	ft.exit(0)
	answer := awaitNoticeTurn(t, s, first.ChatID, first.ID)

	q := questionOf(t, s, answer)
	require.Equal(t, []llm.BlockType{llm.BlockContext, llm.BlockTaskNotification}, []llm.BlockType{q[0].Type, q[1].Type})
	assertOneTimeBlockBeforeTheNotices(t, wholeQuestionOf(t, s, answer), 1)
	outside := strings.Replace(sandboxed, `{"commands":"sandboxed","network":"unavailable on this machine"}`, `{"commands":"outside"}`, 1)
	assert.Equal(t, outside, newestContextOf(t, s, first.ChatID), "the newest block with the switch swapped")
}

// So does a notice turn whose chat's network switch moved: the model learns
// what its commands reach before it runs one.
func TestANoticeTurnSaysTheNetworkWhenTheSwitchMoved(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = sandbox.State{Available: true, NetworkAvailable: true}
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	off := newestContextOf(t, s, first.ChatID)

	patchSandbox(t, s, first.ChatID, networkPatch(true))
	ft.exit(0)
	answer := awaitNoticeTurn(t, s, first.ChatID, first.ID)

	q := questionOf(t, s, answer)
	require.Equal(t, llm.BlockContext, q[0].Type)
	on := strings.Replace(off, `"network":"off"`, `"network":"on for this chat"`, 1)
	assert.Equal(t, on, newestContextOf(t, s, first.ChatID))
}

// A notice turn whose switch is where the newest context says carries none.
func TestANoticeTurnCarriesNoContextWhenTheSwitchStayed(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = sandbox.State{Available: true}
	first, ft := startTaskTurn(t, s, tt, nil, "1")

	ft.exit(0)
	answer := awaitNoticeTurn(t, s, first.ChatID, first.ID)

	q := questionOf(t, s, answer)
	require.Len(t, q, 1)
	assert.Equal(t, llm.BlockTaskNotification, q[0].Type)
	assertOneTimeBlockBeforeTheNotices(t, wholeQuestionOf(t, s, answer), 0)
}

// assertOneTimeBlockBeforeTheNotices checks that a notice turn's question
// carries exactly one Time block, in UTC, after its at blocks of context and
// ahead of its notices.
func assertOneTimeBlockBeforeTheNotices(t *testing.T, q []llm.Block, at int) {
	t.Helper()
	require.Len(t, timeBlocksOf(q), 1)
	require.Greater(t, len(q), at+1)
	assert.True(t, isTimeBlock(q[at]), "the Time block at %d", at)
	assert.Regexp(t, `"now":"[^"]+Z"`, q[at].Text)
	assert.Equal(t, llm.BlockTaskNotification, q[at+1].Type)
}

// A notice turn makes every check a send makes, the length check included: a
// task that exits in a chat past the ceiling starts no turn, files nothing, and
// its notice waits for a question on a model that can read the chat.
func TestAFullChatStartsNoNoticeTurn(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s, f := windowed(t, 200_000, 64_000, 0, tt)
	f.SetToolCalls(taskCall())
	f.SetUsage(reads(10), reads(150_000))
	first := converse(t, s, nil, "fake", "fake", "start it")
	ft := testutil.Recv(t, tt.ready, "the task to start")
	done := taskDoneOf(t, s, first.ChatID, ft)

	ft.exit(0)
	testutil.Wait(t, done, "the row")

	assert.Nil(t, s.turnOf(first.ChatID), "no turn started")
	msgs, _, err := s.transcript(t.Context(), first.ChatID)
	require.NoError(t, err)
	assert.Len(t, msgs, 2, "nothing filed")
	assert.Equal(t, 1, tableCount(t, s.db, "agent_runs"))
	assert.False(t, taskRows(t, s.db)[0].notified, "the notice waits")
}

// A notice turn whose read fails starts nothing, and its notice waits for the
// next question.
func TestANoticeTurnWhoseReadFailsStartsNothing(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, corrupt string }{
		{name: "the newest context does not parse", corrupt: `UPDATE messages SET content_json = '[' WHERE role = 'user'`},
		{name: "the tool settings do not read", corrupt: `DROP TABLE settings`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := newTaskTool()
			s := startServiceWithTool(t, tt)
			first, ft := startTaskTurn(t, s, tt, nil, "1")
			done := taskDoneOf(t, s, first.ChatID, ft)
			_, err := s.db.Write.Exec(tc.corrupt)
			require.NoError(t, err)

			ft.exit(0)
			// The task's end kicks before done closes.
			testutil.Wait(t, done, "the row")

			assert.Nil(t, s.turnOf(first.ChatID), "no turn started")
			assert.False(t, taskRows(t, s.db)[0].notified, "the notice waits")
		})
	}
}

// A notice names its task in one short line, whatever the model wrote: the first
// line with anything on it, cut to 200 characters, the transcript's rule.
func TestANoticeHoldsOneLine(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "List files…", noticeLine("List files\nthen delete them"))
	assert.Equal(t, strings.Repeat("é", 200)+"…", noticeLine(strings.Repeat("é", 300)))
	assert.Equal(t, "List files", noticeLine("List files"))
	assert.Equal(t, "List files", noticeLine("List files  \n \n"), "no mark for whitespace alone")
	assert.Equal(t, "List files", noticeLine("\n  \nList files"))
	assert.Empty(t, noticeLine(" \n\t "))

	n := noticeOf(waitingNotice{
		id: "t1", toolUseID: "call-1", path: "/p", status: taskExited,
		description: "Serve the site\nand watch it", command: "make serve && " + strings.Repeat("x", 250),
	})
	assert.Equal(t, "Serve the site…", n.Description)
	assert.Equal(t, "make serve && "+strings.Repeat("x", 186)+"…", n.Command)
}

// An agent whose run succeeded with no report could not answer, and its notice
// says so in place of an error.
func TestAnAgentWithNothingToSayIsTold(t *testing.T) {
	t.Parallel()

	n := noticeOf(waitingNotice{id: "t1", path: "/p", status: taskFailed, agent: true, description: "look"})
	assert.Equal(t, "it had nothing to say", n.Error)
	assert.Empty(t, n.OutputFile, "a failed agent's file is empty")
}

// A stopped or lost agent's file is empty, so its notice names none.
func TestAStoppedAgentsNoticeNamesNoFile(t *testing.T) {
	t.Parallel()

	for _, status := range []string{taskStopped, taskLost} {
		n := noticeOf(waitingNotice{id: "t1", path: "/p", status: status, agent: true, description: "look"})
		assert.Empty(t, n.OutputFile, status)
		assert.Empty(t, n.Error, status)
	}
}

// A notice turn also carries the context when the chat's folders changed
// since the newest one, so the model learns what its commands now read.
func TestANoticeTurnListsTheGrantsWhenTheyChanged(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	home := grantable(t, s)
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	before := newestContextOf(t, s, first.ChatID)
	code := filepath.Join(home, "code")

	grantFolder(t, s.grants, first.ChatID, code, foldercheck.Read)
	ft.exit(0)
	answer := awaitNoticeTurn(t, s, first.ChatID, first.ID)

	q := questionOf(t, s, answer)
	require.Equal(t, []llm.BlockType{llm.BlockContext, llm.BlockTaskNotification}, []llm.BlockType{q[0].Type, q[1].Type})
	assertOneTimeBlockBeforeTheNotices(t, wholeQuestionOf(t, s, answer), 1)
	after := newestContextOf(t, s, first.ChatID)
	assert.Equal(t, s.withSandboxReplaced(before, sandboxState{sandbox: inSandbox, folders: []session.Folder{{Path: code}}}), after)
	assert.Contains(t, after, `"read":[`)
}

// A grant made between a notice turn's folder read and its transaction still
// reaches the turn's context.
func TestANoticeTurnListsAGrantMadeAsItStarts(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	home := grantable(t, s)
	// The first turn is taken while the task's start holds it, and the hook set
	// once its goroutine has returned: its kick reads the hook after the slot is
	// released.
	tt.holding, tt.hold = make(chan struct{}), make(chan struct{})
	fakeOf(s).SetToolCalls(taskCall())
	first := send(t, s, nil, "1", "start it")
	testutil.Wait(t, tt.holding, "the task's start")
	turn := heldTurn(t, s, first.ChatID)
	close(tt.hold)
	ft := testutil.Recv(t, tt.ready, "the task to start")
	awaitTurnDone(t, turn)
	before := newestContextOf(t, s, first.ChatID)
	code := filepath.Join(home, "code")

	var once sync.Once
	granted := make(chan error, 1)
	s.onFoldersRead = func() {
		once.Do(func() {
			_, err := s.grants.Grant(t.Context(), foldergrants.Place{ChatID: first.ChatID}, code, foldercheck.Read)
			granted <- err
		})
	}
	ft.exit(0)
	require.NoError(t, testutil.Recv(t, granted, "the grant"))
	answer := awaitNoticeTurn(t, s, first.ChatID, first.ID)

	q := questionOf(t, s, answer)
	require.Len(t, q, 2, "a context block, then the notice")
	require.Equal(t, []llm.BlockType{llm.BlockContext, llm.BlockTaskNotification}, []llm.BlockType{q[0].Type, q[1].Type})
	assert.Equal(t, s.withSandboxReplaced(before, sandboxState{sandbox: inSandbox, folders: []session.Folder{{Path: code}}}), newestContextOf(t, s, first.ChatID))
}

// answersOf is the chat's answers so far, which a notice turn's is not.
func answersOf(t *testing.T, s *service, chatID ChatID) []MessageID {
	t.Helper()
	msgs, _, err := s.transcript(t.Context(), chatID)
	require.NoError(t, err)
	var ids []MessageID
	for _, m := range msgs {
		if m.Role == RoleAssistant {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// A notice turn has no screen behind it: it re-sends the newest block without
// its View, the switch moved or not, so the model reads the view as closed.
// The user attached nothing to it, so it drops the Attachments too.
func TestANoticeTurnDropsTheView(t *testing.T) {
	t.Parallel()

	for name, leave := range map[string]bool{"the switch stayed": false, "the switch moved": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tt := newTaskTool()
			s := startServiceWithTool(t, tt)
			s.sandboxState = sandbox.State{Available: true}
			first := send(t, s, nil, "1", "tail it")
			awaitSettled(t, s, first.ChatID, first.ID)
			action := tailWebapp()
			call := seedViewCall(t, s.db, first.ChatID, "toolu_view", &tools.Action{LogsView: &action})

			fakeOf(s).SetToolCalls(taskCall())
			attached := Attachment{Kind: AttachmentFile, Path: filepath.Join(t.TempDir(), "values.yaml")}
			msg, err := s.Send(t.Context(), &first.ChatID, ModeChat, "1", "fake", "fake", "high", reqID("2"), "what's this?",
				SendContext{Snapshot: &Snapshot{CallID: call, Lines: 1}, Attachments: []Attachment{attached}})
			require.NoError(t, err)
			ft := testutil.Recv(t, tt.ready, "the task to start")
			awaitSettled(t, s, msg.ChatID, msg.ID)
			before := newestContextOf(t, s, first.ChatID)
			require.Contains(t, before, viewHeading)
			require.Contains(t, before, attachmentsHeading)

			if leave {
				patchSandbox(t, s, first.ChatID, SandboxSettingsPatch{Enabled: new(false)})
			}
			seen := answersOf(t, s, first.ChatID)
			ft.exit(0)
			answer := awaitNoticeTurn(t, s, first.ChatID, seen...)

			q := questionOf(t, s, answer)
			require.Equal(t, llm.BlockContext, q[0].Type)
			assert.Equal(t, s.withSandboxReplaced(withoutQuestionSections(before), sandboxState{sandbox: SandboxSettings{Enabled: !leave}}), newestContextOf(t, s, first.ChatID))
			assert.NotContains(t, newestContextOf(t, s, first.ChatID), attached.Path)
		})
	}
}

// A notice turn drops the dashboard's view as it drops a log view's: the page
// was the user's screen, which no notice turn has behind it.
func TestANoticeTurnDropsTheDashboardView(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = sandbox.State{Available: true}
	s.dashboardObjects = podsCache()
	first, err := sendDashboard(t, s, nil, ModeDashboard, "1", &DashboardContext{View: &DashboardView{Page: DashboardPageOverview}})
	require.NoError(t, err)
	awaitSettled(t, s, first.ChatID, first.ID)

	fakeOf(s).SetToolCalls(taskCall())
	msg, err := sendDashboard(t, s, &first.ChatID, ModeDashboard, "2", &DashboardContext{View: podsPage(), Object: aPod()})
	require.NoError(t, err)
	ft := testutil.Recv(t, tt.ready, "the task to start")
	awaitSettled(t, s, msg.ChatID, msg.ID)
	before := newestContextOf(t, s, first.ChatID)
	require.Contains(t, before, viewHeading+`{"dashboard":`)

	seen := answersOf(t, s, first.ChatID)
	ft.exit(0)
	answer := awaitNoticeTurn(t, s, first.ChatID, seen...)

	q := questionOf(t, s, answer)
	require.Equal(t, llm.BlockContext, q[0].Type)
	assert.Equal(t, s.withSandboxReplaced(withoutView(before), sandboxState{sandbox: inSandbox}), newestContextOf(t, s, first.ChatID))
	assert.NotContains(t, newestContextOf(t, s, first.ChatID), "webapp-1")
}

// A watch's notice carries its sample whatever its status, names no file, since
// its file is empty, and counts the lines it held; a failed watch's reason is its
// error, and a lost watch has neither.
func TestAWatchsNoticeCarriesItsSample(t *testing.T) {
	t.Parallel()

	result := &tools.WatchResult{
		Text: "Watched 2 lines.", Lines: []tools.LogsReadLine{{Message: "a"}, {Message: "b"}}, EndedBecause: "it reached its line limit",
	}
	n := noticeOf(waitingNotice{id: "t1", path: "/p", status: taskMatched, watch: true, description: "Panics", result: result})
	assert.Equal(t, llm.TaskNotice{
		Kind: llm.TaskWatch, ID: "t1", Status: llm.TaskMatched, Description: "Panics", Result: "Watched 2 lines.", Matched: 2,
	}, n)

	failed := noticeOf(waitingNotice{id: "t1", path: "/p", status: taskFailed, watch: true, description: "Panics",
		result: &tools.WatchResult{Text: "every container stopped", Lines: []tools.LogsReadLine{}, EndedBecause: "every container stopped"}})
	assert.Equal(t, "every container stopped", failed.Error)

	lost := noticeOf(waitingNotice{id: "t1", path: "/p", status: taskLost, watch: true, description: "Panics"})
	assert.Equal(t, llm.TaskNotice{Kind: llm.TaskWatch, ID: "t1", Status: llm.TaskLost, Description: "Panics"}, lost)
}

// A watch's end starts a turn only under a user's send, and only when it ended on
// its own: matched, expired or failed. A stop never does.
func TestAWatchStartsATurnOnlyUnderASend(t *testing.T) {
	t.Parallel()

	for _, status := range []string{taskMatched, taskExpired, taskFailed} {
		assert.True(t, startsTurn([]waitingNotice{{status: status, watch: true, underSend: true}}), status)
		assert.False(t, startsTurn([]waitingNotice{{status: status, watch: true}}), status)
	}
	for _, status := range []string{taskStopped, taskLost} {
		assert.False(t, startsTurn([]waitingNotice{{status: status, watch: true, underSend: true}}), status)
	}
}

// A notice turn whose folders cannot be read does not start.
func TestANoticeTurnWhoseFoldersCannotBeReadDoesNotStart(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	grantable(t, s)
	chatID, _ := seedWatch(t, s.db, string(logswatch.ContractName), `{"lines":[]}`)
	_, err := s.db.Write.Exec(`DROP TABLE folder_grants`)
	require.NoError(t, err)

	assert.ErrorContains(t, s.tryNoticeTurn(t.Context(), chatID), "folder_grants")
}

// A notice turn whose grant's check cannot read the PATH does not start
// either: a failed read is not a refused grant.
func TestANoticeTurnWhoseGrantCheckCannotReadThePathDoesNotStart(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	svc := filepath.Join(grantable(t, s), "code", "svc")
	chatID, _ := seedWatch(t, s.db, string(logswatch.ContractName), `{"lines":[]}`)
	seedFolderGrant(t, s.db, chatID, "stored", svc, "write")
	_, err := s.db.Write.Exec(`DROP TABLE shell_path`)
	require.NoError(t, err)

	assert.ErrorContains(t, s.tryNoticeTurn(t.Context(), chatID), "shell")
}

// A chat that leaves the sandbox between a notice turn's folder read and its
// transaction starts the turn outside, with no folders.
func TestANoticeTurnTakesTheSandboxItsTransactionReads(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	home := grantable(t, s)
	tt.holding, tt.hold = make(chan struct{}), make(chan struct{})
	fakeOf(s).SetToolCalls(taskCall())
	first := send(t, s, nil, "1", "start it")
	testutil.Wait(t, tt.holding, "the task's start")
	turn := heldTurn(t, s, first.ChatID)
	close(tt.hold)
	ft := testutil.Recv(t, tt.ready, "the task to start")
	awaitTurnDone(t, turn)
	grantFolder(t, s.grants, first.ChatID, filepath.Join(home, "code"), foldercheck.Read)

	var once sync.Once
	switched := make(chan error, 1)
	s.onFoldersRead = func() {
		once.Do(func() {
			_, err := s.SetSandbox(t.Context(), first.ChatID, SandboxSettingsPatch{Enabled: new(false)})
			switched <- err
		})
	}
	ft.exit(0)
	require.NoError(t, testutil.Recv(t, switched, "the switch"))
	answer := awaitNoticeTurn(t, s, first.ChatID, first.ID)

	assert.NotContains(t, newestContextOf(t, s, answer.ChatID), filepath.Join(home, "code"), "no folders outside the sandbox")
}

// A turn outside the sandbox takes no folders, so a notice turn there starts
// though they cannot be read.
func TestANoticeTurnOutsideTheSandboxReadsNoFolders(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	grantable(t, s)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(false)})
	_, err := s.db.Write.Exec(`DROP TABLE folder_grants`)
	require.NoError(t, err)

	assert.ErrorIs(t, s.tryNoticeTurn(t.Context(), c.ID), errNothingToTell)
	assert.ErrorIs(t, s.tryNoticeTurn(t.Context(), ChatID(appdb.NewID())), ErrChatGone)
}

// A notice turn runs on the chat's model, read when it starts: a pick made
// after the task started, with no send, is what the turn runs on, its effort
// included.
func TestNoticeTurn_RunsOnChatModel(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	_, err := s.SetModel(t.Context(), first.ChatID, "fake", "fake-no-tools", "")
	require.NoError(t, err)

	ft.exit(0)
	answer := awaitNoticeTurn(t, s, first.ChatID, first.ID)

	_, _, provider, model, effort := runOf(t, s.db, answer.RunID)
	assert.Equal(t, []string{"fake", "fake-no-tools", ""}, []string{provider, model, effort})
	c, _, err := s.Get(t.Context(), first.ChatID)
	require.NoError(t, err)
	assert.Equal(t, []string{"fake", "fake-no-tools", ""}, []string{c.ProviderID, c.ModelID, c.Effort}, "the turn changed nothing")
}

// A notice turn goes to the picked model's provider: the chat's history goes
// there and nothing is sent to the provider the task started on.
func TestNoticeTurn_GoesToPickedProvider(t *testing.T) {
	t.Parallel()

	local := llm.FakeProvider(llm.NewFake(0))
	local.ID, local.Label = "local", "Local"
	tt := newTaskTool()
	box, lists := testBox(tt)
	s := startServiceWith(t, t.TempDir(), llm.New(llm.FakeProvider(llm.NewFake(0)), local), &stubClusterCards{}, box, lists)
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	_, err := s.SetModel(t.Context(), first.ChatID, "local", "fake", "low")
	require.NoError(t, err)
	asked := fakeOf(s).Asked()

	ft.exit(0)
	answer := awaitNoticeTurn(t, s, first.ChatID, first.ID)

	_, _, provider, model, effort := runOf(t, s.db, answer.RunID)
	assert.Equal(t, []string{"local", "fake", "low"}, []string{provider, model, effort})
	assert.Equal(t, asked, fakeOf(s).Asked(), "nothing sent to the task's provider")
	p, _ := s.llmSvc.Provider("local")
	assert.Equal(t, 1, p.Fake().Asked())
}

// A chain of notice turns does not drift from the chat's model: a send names
// its own model and leaves the chat's, a notice turn after it runs on the
// chat's, and so does the turn its own task's end starts.
func TestNoticeTurn_ChainDoesNotDrift(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	created := sendAndSettle(t, s, nil, "1", "1", "hi")
	chatID := created.ChatID
	_, err := s.SetModel(t.Context(), chatID, "fake", "fake", "low")
	require.NoError(t, err)
	sent, ft := startTaskTurn(t, s, tt, &chatID, "2")
	_, _, _, _, effort := runOf(t, s.db, sent.RunID)
	require.Equal(t, "high", effort, "the send runs on the model it names")

	fakeOf(s).SetToolCalls(taskCall())
	ft.exit(0)
	first := awaitNoticeTurn(t, s, chatID, created.ID, sent.ID)
	next := testutil.Recv(t, tt.ready, "the notice turn's task")
	awaitTurnReleased(t, s, chatID)
	next.exit(0)
	second := awaitNoticeTurn(t, s, chatID, created.ID, sent.ID, first.ID)

	for _, answer := range []ChatMessage{first, second} {
		_, _, provider, model, effort := runOf(t, s.db, answer.RunID)
		assert.Equal(t, []string{"fake", "fake", "low"}, []string{provider, model, effort})
	}
	c, _, err := s.Get(t.Context(), chatID)
	require.NoError(t, err)
	assert.Equal(t, "low", c.Effort)
}

// With the chat's model gone from the catalog, a task's end starts no notice
// turn, and the notice rides the next user message.
func TestNoticeTurn_UnavailableModelWaitsForNextSend(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	first, ft := startTaskTurn(t, s, tt, nil, "1")
	_, err := s.SetModel(t.Context(), first.ChatID, "fake", "fake-no-tools", "")
	require.NoError(t, err)
	fake, _ := s.llmSvc.Provider("fake")
	s.llmSvc.SetCatalog("fake", fake.Catalog[:1])
	done := taskDoneOf(t, s, first.ChatID, ft)

	ft.exit(0)
	// The task's end kicks before done closes.
	testutil.Wait(t, done, "the row")

	assert.Nil(t, s.turnOf(first.ChatID), "no turn started")
	assert.False(t, taskRows(t, s.db)[0].notified, "the notice waits")

	next := sendAndSettle(t, s, &first.ChatID, "1", "2", "and?")
	types := []llm.BlockType{}
	for _, b := range questionOf(t, s, next) {
		types = append(types, b.Type)
	}
	assert.Contains(t, types, llm.BlockTaskNotification, "the notice rides the send")
	assert.True(t, taskRows(t, s.db)[0].notified)
}
