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

// A resend: the user asks a chat again from one of its questions, which rewinds
// the chat, deleting that question and everything after it, and files the new one
// in its place. The transcript stays one line; what the deleted turns ran stays
// done.
package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
)

// errRewinding is a task start in a chat whose tail a resend is deleting.
var errRewinding = errors.New("chat: the chat is being asked again")

// rewindHold is one resend's hold on its chat, the seq of the question it asks
// again from, and the target checkResend admitted, which the turn runs on. A
// resend lifts only its own hold.
type rewindHold struct {
	seq    int64
	target llm.Target
}

// Resend holds the chat against any other turn or task, stops and joins the
// tasks of the runs it deletes, then deletes them and files the new turn in one
// transaction. The key is looked up under the hold, before every other check,
// so no attempt under it can commit between the lookup and the stops.
func (s *service) Resend(ctx context.Context, chatID ChatID, from MessageID, switches SendSwitches, providerID, modelID, effort, requestID, content string, attachments []Attachment) (ChatMessage, error) {
	if err := s.enter(); err != nil {
		return ChatMessage{}, err
	}
	defer s.wg.Done()
	if appdb.ValidateUUID(requestID) != nil {
		return ChatMessage{}, ErrBadRequest
	}
	// A key replays across chats, so a Send under it would otherwise land between
	// this resend's stop and its turn, and be its answer.
	if !s.claimRequest(requestID) {
		return ChatMessage{}, ErrRequestInFlight
	}
	defer s.releaseRequest(requestID)
	hold, err := s.guardRewind(chatID)
	if err != nil {
		// A retry racing its own first attempt, whose turn holds the chat, is
		// answered by it.
		if errors.Is(err, ErrTurnInFlight) {
			if prior, retried, err := s.replay(ctx, requestID); err != nil || retried {
				return prior, err
			}
		}
		return ChatMessage{}, err
	}
	// A send that lands lifts the hold before its turn starts, and another resend
	// can take the chat before this returns: the release is a no-op then.
	defer s.releaseRewind(chatID, hold)
	if prior, retried, err := s.replay(ctx, requestID); err != nil || retried {
		return prior, err
	}
	if hold.target, err = s.checkResend(ctx, chatID, switches, providerID, modelID, effort, content, attachments); err != nil {
		return ChatMessage{}, err
	}

	if hold.seq, err = questionSeq(ctx, s.store.Stmts(), chatID, from); err != nil {
		return ChatMessage{}, err
	}
	if err := s.checkRoom(ctx, chatID, hold.seq, hold.target, attachmentTokens(attachments)); err != nil {
		return ChatMessage{}, err
	}
	runs, err := tailRuns(ctx, s.store.Stmts(), chatID, hold.seq)
	if err != nil {
		return ChatMessage{}, err
	}
	if err := ctx.Err(); err != nil {
		return ChatMessage{}, err
	}
	// From the first stop on, the resend finishes whether or not its caller waits,
	// as Delete does: the tasks it stops cannot be started again. It ends with the
	// service.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	// Joined before the rows go, so no watcher writes to a row the transaction
	// deleted. The guard refuses a start from here on.
	inTail := func(tk *task) bool { return slices.Contains(runs, tk.runID) }
	for _, done := range s.stopChatTasks(chatID, inTail) {
		<-done
	}
	// The mode is a create's alone, and this chat exists. The seq holds until the
	// transaction: only a turn or a resend adds or deletes a message, and the
	// guard holds both off; a delete of the chat fails the transaction's check.
	return s.send(ctx, &chatID, ModeChat, "", switches, providerID, modelID, effort, requestID, content, SendContext{Attachments: attachments}, hold)
}

// checkResend refuses, before any task is stopped, what send would refuse for
// what the resend names: an empty question, attachments it cannot carry, a
// model the catalog cannot run, a chat that is gone, whose cluster is gone,
// disabled or not in the kubeconfig,
// or whose switches or mode in effect the sender saw otherwise. It answers the model's
// target. The resend is admitted here: a stopped task cannot be started again,
// so a model or a cluster that changes after this refuses it no more. The
// transaction checks the rest again, the mode in effect included: a mode that
// changes after this refuses the resend with its tasks already stopped, since
// a turn starts under the mode its sender saw or not at all.
func (s *service) checkResend(ctx context.Context, chatID ChatID, switches SendSwitches, providerID, modelID, effort, content string, attachments []Attachment) (llm.Target, error) {
	if strings.TrimSpace(content) == "" {
		return llm.Target{}, ErrBadRequest
	}
	if err := checkAttachments(attachments); err != nil {
		return llm.Target{}, err
	}
	target, err := s.llmSvc.Resolve(providerID, modelID, effort)
	if err != nil {
		return llm.Target{}, err
	}
	c, err := s.checkChat(ctx, s.store.Stmts(), &chatID, "", false)
	if err != nil {
		return llm.Target{}, err
	}
	if c.SandboxDisabled != switches.SandboxDisabled {
		return llm.Target{}, ErrChatSandboxChanged
	}
	if c.NetworkEnabled != switches.NetworkEnabled {
		return llm.Target{}, ErrChatNetworkChanged
	}
	if s.sandboxState.Available && !c.SandboxDisabled {
		if err := checkModeInEffect(ctx, s.store.Stmts(), c.ClusterID, c.PermissionMode, switches.PermissionModeInEffect); err != nil {
			return llm.Target{}, err
		}
	}
	notInKubeconfig, err := s.clusterCards.NotInKubeconfig(ctx, c.ClusterID)
	switch {
	case err != nil:
		return llm.Target{}, err
	case notInKubeconfig:
		return llm.Target{}, ErrClusterNotInKubeconfig
	}
	return target, nil
}

// checkRoom refuses, before any task is stopped, a resend whose target could not
// read the messages it keeps, those before seq, and the attached tokens its
// question's attachments add: send's roomFor, which the transaction runs again
// once the tail has gone.
func (s *service) checkRoom(ctx context.Context, chatID ChatID, seq int64, target llm.Target, attached int) error {
	off, err := disabledTools(ctx, s.store.Stmts())
	if err != nil {
		return err
	}
	return roomFor(ctx, s.store.Stmts(), chatID, seq, target, s.boxFor(target, off), attached)
}

// guardRewind marks the chat as being rewound and answers the hold, refusing a
// chat whose turn is in flight, that another resend is rewinding or whose
// sandbox or network switch is being set, in one critical section: no
// reservation can slip in between.
func (s *service) guardRewind(chatID ChatID) (*rewindHold, error) {
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	if s.deleting[chatID] > 0 {
		return nil, ErrChatGone
	}
	if s.turns[chatID] != nil || s.rewinding[chatID] != nil || s.switching[chatID] > 0 {
		return nil, ErrTurnInFlight
	}
	hold := &rewindHold{}
	s.rewinding[chatID] = hold
	return hold, nil
}

// releaseRewind lifts hold once the resend's write has returned, and leaves a
// later resend's hold in place. A write that lands lifts it before its turn
// starts, so the resend's own release then finds it gone.
func (s *service) releaseRewind(chatID ChatID, hold *rewindHold) {
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	if s.rewinding[chatID] == hold {
		delete(s.rewinding, chatID)
	}
}

// guardSwitch marks the chat's sandbox or network switch as being set, refusing
// a chat a resend holds, in one critical section. The resend checked the switches
// before it stopped its tail's tasks, and a flip before its transaction would
// make it refuse after stopping work it did not replace. An ordinary turn does
// not refuse it.
func (s *service) guardSwitch(chatID ChatID) error {
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	if s.rewinding[chatID] != nil {
		return ErrTurnInFlight
	}
	s.switching[chatID]++
	return nil
}

// releaseSwitch lifts the mark once the switch's write has returned.
func (s *service) releaseSwitch(chatID ChatID) {
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	if s.switching[chatID]--; s.switching[chatID] == 0 {
		delete(s.switching, chatID)
	}
}

// questionSeq is the seq of the chat's question id: ErrMessageGone when the
// chat holds no such message, ErrBadRequest when it is an answer.
func questionSeq(ctx context.Context, st stmts, chatID ChatID, id MessageID) (int64, error) {
	var (
		seq  int64
		role Role
	)
	err := st.QueryRow(ctx, stmtSelectQuestion, string(id), string(chatID)).Scan(&seq, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrMessageGone
	}
	if err != nil {
		return 0, fmt.Errorf("select question: %w", err)
	}
	if role != RoleUser {
		return 0, ErrBadRequest
	}
	return seq, nil
}

// tailRuns is every run under the chat's messages from seq on, subagents'
// included.
func tailRuns(ctx context.Context, st stmts, chatID ChatID, seq int64) ([]RunID, error) {
	return collectIDs[RunID](ctx, st, stmtSelectTailRuns, "select tail runs", string(chatID), seq)
}

// isRewound is whether a resend deleted the question that carried the key.
func isRewound(ctx context.Context, st stmts, requestKey string) (bool, error) {
	var one int
	err := st.QueryRow(ctx, stmtSelectRewoundRequest, requestKey).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("select rewound request: %w", err)
	}
	return true, nil
}

// deleteTail deletes the chat's messages from seq on, with the runs they
// triggered and all that hangs off those runs. It keeps their request keys, so
// a retry is told its turn is gone, and makes every notice the tail told wait
// again, so the kept tasks' notices reach the next question.
func deleteTail(ctx context.Context, st stmts, chatID ChatID, seq int64) error {
	for _, id := range []stmtID{stmtRequeueTailNotices, stmtInsertRewoundRequests, stmtDeleteTailAnswers, stmtDeleteTailRuns, stmtDeleteTail} {
		if _, err := st.Exec(ctx, id, string(chatID), seq); err != nil {
			return fmt.Errorf("delete tail: %w", err)
		}
	}
	return nil
}
