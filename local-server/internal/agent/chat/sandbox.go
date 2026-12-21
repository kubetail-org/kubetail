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
	"log/slog"

	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// ChatSandboxPatch is a change to a chat's sandbox: nil leaves a field as it is.
type ChatSandboxPatch struct {
	Enabled *bool
	Network *bool
}

// SetSandbox writes the fields of the chat's sandbox the patch names and
// returns the record it committed. Once the write commits, the commands waiting
// on a side the chat left are withdrawn.
func (s *service) SetSandbox(ctx context.Context, chatID ChatID, patch ChatSandboxPatch) (Chat, error) {
	if patch == (ChatSandboxPatch{}) {
		return Chat{}, ErrBadRequest
	}
	// A field the patch leaves out asks nothing of the machine.
	asked := ChatSandbox{
		Enabled: patch.Enabled == nil || *patch.Enabled,
		Network: patch.Network != nil && *patch.Network,
	}
	if err := s.checkSandbox(asked); err != nil {
		return Chat{}, err
	}
	var set Chat
	err := s.store.InTx(ctx, func(st stmts) error {
		c, ok, err := setSandbox(ctx, st, chatID, patch)
		if err != nil {
			return err
		}
		if !ok {
			return ErrChatGone
		}
		set = c
		return nil
	})
	if err != nil {
		return Chat{}, err
	}
	s.withdrawStale(set)
	s.notify(chatsKey)
	return set, nil
}

// checkSandbox refuses what this machine cannot do: to leave a sandbox it does
// not have, or network where none is available.
func (s *service) checkSandbox(sandbox ChatSandbox) error {
	if !sandbox.Enabled && !s.sandboxState.Available || sandbox.Network && !s.sandboxState.NetworkAvailable {
		return ErrBadRequest
	}
	return nil
}

// errSandboxMoved is a command whose chat's sandbox was turned on or off after
// its gate read it.
var errSandboxMoved = errors.New("chat: the chat's sandbox moved past the command's gate")

// checkGeneration is errSandboxMoved when w is a command's and its chat's sandbox
// has moved past the generation its gate read. Read in the transaction that
// writes what it allows, so a set lands before both or after both.
func checkGeneration(ctx context.Context, st stmts, w *waiter) error {
	if !w.isCommand {
		return nil
	}
	c, err := requireChat(ctx, st, w.chatID)
	if err != nil {
		return err
	}
	if w.stale(c) {
		return errSandboxMoved
	}
	return nil
}

// stale is whether w is a command's request that c's sandbox has moved past.
func (w *waiter) stale(c Chat) bool { return w.isCommand && w.generation < c.SandboxGeneration }

// withdrawStale ends the wait of every command of c that waits on an older
// generation, a subagent's included.
func (s *service) withdrawStale(c Chat) {
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	for id, w := range s.pending {
		if w.chatID == c.ID && w.stale(c) {
			delete(s.pending, id)
			w.decided <- decision{status: ApprovalWithdrawn} // buffered, and claimed as Approve claims
		}
	}
}

// withdrawn is the refusal a withdrawn command's model reads: why it did not
// run, and where the chat's commands run now.
func (s *service) withdrawn(ctx context.Context, chatID ChatID) error {
	where := ""
	c, err := s.storedChat(context.WithoutCancel(ctx), chatID)
	switch {
	case err != nil:
		slog.Warn("chat sandbox not read for a withdrawn command", "chat", chatID, "err", err)
	case c.Sandbox.Enabled:
		where = "Commands now run in the sandbox. "
	default:
		where = "Commands now run outside the sandbox, each after the user approves it. "
	}
	return &tools.Refusal{Result: "The chat's sandbox setting changed before this command was approved, so it did not run. " +
		where + "Send it again if it is still needed."}
}

// sandboxStateOf is what the Sandbox section says of the chat now.
func (s *service) sandboxStateOf(ctx context.Context, chatID ChatID) (sandboxState, error) {
	c, err := s.storedChat(ctx, chatID)
	if err != nil || !c.Sandbox.Enabled {
		return sandboxState{sandbox: c.Sandbox}, err
	}
	folders, err := s.grants.ForRun(ctx, c.ClusterID, chatID)
	return sandboxState{sandbox: c.Sandbox, folders: folders, cloudTargetsOn: s.cloudTargetsOn(ctx)}, err
}

// briefing is what one run's model was last told of its chat's sandbox: the
// Sandbox section, "" for none, and the sandbox it says. The run's own goroutine
// alone reads and writes it.
type briefing struct {
	s       *service
	chatID  ChatID
	section string
	sandbox ChatSandbox
}

// newBriefing is the briefing of a run that starts from the context block text,
// whose Sandbox section says sandbox.
func (s *service) newBriefing(chatID ChatID, text string, sandbox ChatSandbox) *briefing {
	return &briefing{s: s, chatID: chatID, section: sandboxSectionOf(text), sandbox: sandbox}
}

// update is the Sandbox section when it says something else than the run was
// last told, and "" otherwise. A read that fails tells nothing: the gate reads
// the sandbox for itself.
func (b *briefing) update(ctx context.Context) string {
	state, err := b.s.sandboxStateOf(ctx, b.chatID)
	if err != nil {
		slog.Warn("chat sandbox not read before a model call", "chat", b.chatID, "err", err)
		return ""
	}
	section := b.s.withSandbox("", state)
	if section == b.section {
		return ""
	}
	b.section, b.sandbox = section, state.sandbox
	return section
}

// told is the sandbox the run was last told its commands run under, false when
// it was told none: network only where it applies.
func (b *briefing) told() (session.Sandbox, bool) {
	if b.section == "" {
		return session.Sandbox{}, false
	}
	network := b.sandbox.Enabled && b.sandbox.Network && b.s.sandboxState.NetworkAvailable
	return session.Sandbox{Enabled: b.sandbox.Enabled, Network: network}, true
}
