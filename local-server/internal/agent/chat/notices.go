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

// Notices: how a background task ended, told to the model on a user message.
// A finished task whose row has no notified_at is a waiting notice; it rides the
// chat's next question, and an exit also starts a turn of its own. An agent's
// notice is its report, a watch's its sample.
package chat

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/services/foldergrants"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// errNothingToTell is a kick that finds no notice that starts a turn: it starts
// nothing.
var errNothingToTell = errors.New("chat: no notice that starts a turn is waiting")

// errFoldersMoved is a turn whose folder grants, or whose sandbox switch,
// changed between their read and its transaction: it reads them again.
var errFoldersMoved = errors.New("chat: the chat's folder grants changed")

// storedChat is chatID's row as it is now: ErrChatGone for a chat that is
// gone.
func (s *service) storedChat(ctx context.Context, chatID ChatID) (Chat, error) {
	return requireChat(ctx, s.store.Stmts(), chatID)
}

// noticeLineMax is how many characters of a line a notice keeps.
const noticeLineMax = 200

// nothingToSay is a failed agent's error when its run succeeded with no report.
const nothingToSay = "it had nothing to say"

// waitingNotice is a finished task whose notice has not reached the model, with
// the call that started it, and agentDescription, the description of the Agent
// call whose subagent made that call, empty for the answer's own. agent marks an
// agent's task, whose run gave report and runError; watch a watch's, with result
// its row's, nil when it has none the box reads; underSend, that the turn whose
// call started it was a user's send.
type waitingNotice struct {
	id, toolUseID, path, status, stoppedBy string
	exitCode                               *int
	description, command, agentDescription string
	agent, watch, underSend                bool
	report, runError                       string
	result                                 *tools.WatchResult
}

// noticeOf is the notice a waiting task gives the model. A completed agent's
// report goes through tools.Fit with a saver that answers the task's file, which
// already holds it, so a long report is previewed and names the file and
// building a notice writes nothing. Any other agent's file is empty, so its
// notice names none.
func noticeOf(w waitingNotice) llm.TaskNotice {
	n := llm.TaskNotice{
		Kind: llm.TaskCommand, ID: w.id, ToolUseID: w.toolUseID, OutputFile: w.path, Status: llm.TaskStatus(w.status),
		StoppedBy: w.stoppedBy, ExitCode: w.exitCode,
		Description: noticeLine(w.description), Command: noticeLine(w.command), AgentDescription: noticeLine(w.agentDescription),
	}
	if w.watch {
		return watchNoticeOf(n, w.result)
	}
	if !w.agent {
		return n
	}
	n.Kind = llm.TaskAgent
	switch w.status {
	case taskCompleted:
		n.Result = tools.Fit(func(string) (string, bool) { return w.path, true }, "", w.report, "", 0, "report")
	case taskFailed:
		n.OutputFile, n.Error = "", noticeLine(w.runError)
		if n.Error == "" {
			n.Error = nothingToSay
		}
	default:
		n.OutputFile = ""
	}
	return n
}

// watchNoticeOf is n as a watch's: its sample, the lines it held counted, and a
// failed watch's reason as its error. Its file is empty, so it names none. A lost
// watch's row has no result.
func watchNoticeOf(n llm.TaskNotice, r *tools.WatchResult) llm.TaskNotice {
	n.Kind, n.OutputFile = llm.TaskWatch, ""
	if r == nil {
		return n
	}
	n.Result, n.Matched = r.Text, len(r.Lines)
	if n.Status == llm.TaskFailed {
		n.Error = r.EndedBecause
	}
	return n
}

// noticeBlocks is each waiting task's notice as a block, in the order they ended.
func noticeBlocks(waiting []waitingNotice) []llm.Block {
	out := make([]llm.Block, 0, len(waiting))
	for _, w := range waiting {
		out = append(out, llm.TaskNotificationBlock(noticeOf(w)))
	}
	return out
}

// withNotices is a question with the notices riding it: after its context
// blocks, which always lead a question, and ahead of its text.
func withNotices(question []llm.Block, waiting []waitingNotice) []llm.Block {
	at := 0
	for at < len(question) && question[at].Type == llm.BlockContext {
		at++
	}
	out := append([]llm.Block{}, question[:at]...)
	out = append(out, noticeBlocks(waiting)...)
	return append(out, question[at:]...)
}

// startsTurn is whether any waiting notice starts a turn: an exit, the end of an
// agent a user's send launched, or the end of a watch a user's send started that
// was not stopped. Neither Agent nor LogsWatch is gated, so one a turn the server
// started began rides the next question instead: otherwise its end could start a
// turn that begins another, with no one asking anything.
func startsTurn(waiting []waitingNotice) bool {
	for _, w := range waiting {
		switch {
		case w.status == taskExited:
			return true
		case w.agent && w.underSend && (w.status == taskCompleted || w.status == taskFailed):
			return true
		case w.watch && w.underSend && (w.status == taskMatched || w.status == taskExpired || w.status == taskFailed):
			return true
		}
	}
	return false
}

// noticeLine is what a notice keeps of the model's text: its first line with
// anything on it, cut to noticeLineMax characters, `…` marking a cut only when
// more than whitespace was cut. The transcript's descriptionLine is the same rule.
func noticeLine(s string) string {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	head, rest := s, ""
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		head, rest = s[:i], s[i:]
	}
	if utf8.RuneCountInString(head) > noticeLineMax {
		r := []rune(head)
		head, rest = string(r[:noticeLineMax]), string(r[noticeLineMax:])+rest
	}
	head = strings.TrimRightFunc(head, unicode.IsSpace)
	if strings.TrimFunc(rest, unicode.IsSpace) != "" {
		return head + "…"
	}
	return head
}

// takeNotices puts the chat's waiting notices on the question and marks them
// told by the turn runID, inside the send's transaction.
func (s *service) takeNotices(ctx context.Context, st stmts, chatID ChatID, runID RunID, question []llm.Block, at time.Time) ([]llm.Block, error) {
	waiting, err := waitingNotices(ctx, st, chatID, s.tools)
	if err != nil || len(waiting) == 0 {
		return question, err
	}
	if err := markNotified(ctx, st, chatID, runID, at); err != nil {
		return nil, err
	}
	return withNotices(question, waiting), nil
}

// kick starts a turn on the chat's waiting notices when one starts a turn
// (startsTurn) and its slot is free. It runs after a task's end and after a turn
// settles succeeded, so a slot held now kicks again when its turn settles. Any refusal
// leaves the notices waiting for the next question or the next exit.
func (s *service) kick(chatID ChatID) {
	if s.turnOf(chatID) != nil {
		return
	}
	err := s.startNoticeTurn(chatID)
	switch {
	// A full chat stays full on its model until the user picks another, so a line
	// per finished task would say nothing new.
	case err == nil, errors.Is(err, errNothingToTell), errors.Is(err, ErrTurnInFlight),
		errors.Is(err, ErrChatGone), errors.Is(err, ErrStopping), errors.Is(err, ErrChatContextFull):
	default:
		slog.Info("a background task's end started no turn; its notice waits for the next question", "chat", chatID, "err", err)
	}
}

// startNoticeTurn is a send without a sender: a question of the waiting notices
// alone, no request key and no cluster card, on the chat's model, with every
// check a send makes. It carries a context block only when the chat's sandbox or
// folders changed since the model was last told, so it knows where its commands
// run and what they read. One transaction reserves the turn, files the
// message, marks the notices told and moves the chat up its list.
func (s *service) startNoticeTurn(chatID ChatID) error {
	if err := s.enter(); err != nil {
		return err
	}
	defer s.wg.Done()
	ctx := s.ctx
	for {
		err := s.tryNoticeTurn(ctx, chatID)
		if !errors.Is(err, errFoldersMoved) {
			return err
		}
	}
}

// tryNoticeTurn is one attempt at startNoticeTurn. The folders are checked
// outside the transaction, since checking each reads the disk, and their rows
// read again inside it (foldergrants' StoredIn), so the context names every grant
// made before the notices it carries.
func (s *service) tryNoticeTurn(ctx context.Context, chatID ChatID) error {
	at := normalizeTime(s.now())
	stored, err := s.storedChat(ctx, chatID)
	if err != nil {
		return err
	}
	notInKubeconfig, err := s.clusterCards.NotInKubeconfig(ctx, stored.ClusterID)
	switch {
	case err != nil:
		return err
	case notInKubeconfig:
		return ErrClusterNotInKubeconfig
	}
	// Outside the sandbox no folder applies, so none is checked. The error stops
	// the turn only once the transaction finds the chat in the sandbox.
	var (
		grants     []foldergrants.Grant
		folders    []session.Folder
		foldersErr = errFoldersMoved
	)
	if stored.Sandbox.Enabled {
		if grants, foldersErr = s.grants.Stored(ctx, stored.ClusterID, chatID); foldersErr == nil {
			folders, foldersErr = s.grants.Folders(ctx, chatID, grants)
		}
	}
	if s.onFoldersRead != nil {
		s.onFoldersRead()
	}
	// Read before the transaction, which would hold the writer while it waits
	// for a reader.
	cloudOn := s.cloudTargetsOn(ctx)
	timeBlock := s.timeBlock(ctx)

	var (
		t         *turn
		assistant ChatMessage
	)
	err = s.store.InTx(ctx, func(st stmts) error {
		waiting, err := waitingNotices(ctx, st, chatID, s.tools)
		if err != nil {
			return err
		}
		if !startsTurn(waiting) {
			return errNothingToTell
		}
		c, err := s.checkChat(ctx, st, &chatID, "", false)
		if err != nil {
			return err
		}
		if c.Sandbox.Enabled {
			if foldersErr != nil {
				return foldersErr
			}
			again, err := s.grants.StoredIn(ctx, st.Tx(), c.ClusterID, chatID)
			if err != nil { // coverage:ignore the same read answered just before the transaction; only a race fails it here
				return err
			}
			if !slices.Equal(again, grants) {
				return errFoldersMoved
			}
		}
		// The chat's model as the user last picked it: one that cannot run
		// starts nothing, and the notices ride the next question.
		target, err := s.llmSvc.Resolve(c.ProviderID, c.ModelID, c.Effort)
		if err != nil {
			return err
		}
		newest, stale, err := newestContext(ctx, st, chatID)
		if err != nil {
			return err
		}
		// A notice turn renders no card, so a moved switch or a changed grant
		// reaches the model by re-sending the newest context with its Sandbox
		// section replaced. It has no screen behind it, so it drops the View,
		// and the user attached nothing to it, so it drops the Attachments,
		// which ride their own message.
		question := []llm.Block{timeBlock}
		state := sandboxState{sandbox: c.Sandbox, folders: folders, cloudTargetsOn: cloudOn}
		replaced := s.withSandboxReplaced(withoutQuestionSections(newest), state)
		if replaced != newest || stale {
			question = []llm.Block{llm.ContextBlock(replaced), timeBlock}
		}
		off, err := disabledTools(ctx, st)
		if err != nil {
			return err
		}
		if err := roomFor(ctx, st, chatID, wholeChat, target, s.boxFor(target, off), 0); err != nil {
			return err
		}
		if t, err = s.reserveTurn(chatID, newRunID(), target, nil); err != nil {
			return err
		}
		t.disabledTools = off
		t.briefing = s.newBriefing(t.runID, chatID, c.ClusterID, replaced, c.Sandbox)
		if err := markNotified(ctx, st, chatID, t.runID, at); err != nil {
			return err
		}
		if err := touchChat(ctx, st, chatID, at); err != nil {
			return err
		}
		assistant, err = s.writeTurnRows(ctx, st, t, "", c.Effort, runSettingsOfChat(c), withNotices(question, waiting), at)
		return err
	})
	if err != nil {
		if t != nil {
			s.abandonTurn(t)
		}
		return err
	}
	s.startTurn(t, assistant)
	s.notify(messagesKey(chatID))
	s.notifyRunMoved(chatID)
	return nil
}
