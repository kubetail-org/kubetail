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
	"slices"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// SetSandbox writes the fields of the chat's sandbox the patch names and
// returns the record it committed, which the chat's next run starts with. It
// reaches no active run.
func (s *service) SetSandbox(ctx context.Context, chatID ChatID, patch SandboxSettingsPatch) (Chat, error) {
	if err := s.checkSandboxPatch(patch); err != nil {
		return Chat{}, err
	}
	var set Chat
	err := s.store.InTx(ctx, func(st stmts) (err error) {
		set, err = setSandbox(ctx, st, chatID, patch)
		return err
	})
	if err != nil {
		return Chat{}, err
	}
	s.notify(chatsKey)
	return set, nil
}

// checkSandboxPatch refuses a patch that names nothing or what this machine
// cannot do: to leave a sandbox it does not have, network where none is
// available, or a cloud platform the build lacks. A field it leaves out asks
// nothing of the machine, and a platform whose Settings switch is off is kept
// for when it is back on.
func (s *service) checkSandboxPatch(patch SandboxSettingsPatch) error {
	if patch == (SandboxSettingsPatch{}) {
		return ErrBadRequest
	}
	sandbox := patch.appliedTo(SandboxSettings{Enabled: true})
	if !sandbox.Enabled && !s.sandboxState.Available || sandbox.Capabilities.FullNetwork && !s.sandboxState.NetworkAvailable {
		return ErrBadRequest
	}
	for _, platform := range patch.Capabilities.Platforms() {
		if !slices.Contains(s.cloudTargets, platform) {
			return ErrBadRequest
		}
	}
	return nil
}

// errSandboxMoved is a command whose run has left the side its gate read.
var errSandboxMoved = errors.New("chat: the run left the command's side of the sandbox")

// checkSide is errSandboxMoved when w is a command's and its run has left its
// side. Read in the transaction that writes what it allows, so a set lands
// before both or after both.
func (s *service) checkSide(ctx context.Context, st stmts, w *waiter) error {
	if w.side == 0 {
		return nil
	}
	run, err := requireRunSettings(ctx, st, w.runID)
	if err != nil {
		return err
	}
	if w.side != s.sideOf(run.Sandbox) {
		return errSandboxMoved
	}
	return nil
}

// sideOf is where commands under sandbox run on this machine.
func (s *service) sideOf(sandbox SandboxSettings) tools.Side {
	return tools.SideOf(s.sandboxState.Available, sandbox.Enabled)
}

// withdrawLeft ends the wait of every command of the run for a side sandbox does
// not put it on.
func (s *service) withdrawLeft(runID RunID, sandbox SandboxSettings) {
	side := s.sideOf(sandbox)
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	for id, w := range s.pending {
		if w.runID == runID && w.side != 0 && w.side != side {
			delete(s.pending, id)
			w.decided <- decision{status: ApprovalWithdrawn} // buffered, and claimed as Approve claims
		}
	}
}

// withdrawn is the refusal a withdrawn command's model reads: why it did not
// run, and where its run's commands run now.
func (s *service) withdrawn(ctx context.Context, runID RunID) error {
	where := ""
	run, err := s.storedRunSettings(context.WithoutCancel(ctx), runID)
	switch {
	case err != nil:
		slog.Warn("run sandbox not read for a withdrawn command", "run", runID, "err", err)
	case s.sideOf(run.Sandbox) == tools.InSandbox:
		where = "Commands now run in the sandbox. "
	default:
		where = "Commands now run outside the sandbox, each after the user approves it. "
	}
	return &tools.Refusal{Result: "Your commands' sandbox setting changed before this command was approved, so it did not run. " +
		where + "Send it again if it is still needed."}
}

// sandboxStateOf is what the Sandbox section says of a run under sandbox now.
func (s *service) sandboxStateOf(ctx context.Context, sandbox SandboxSettings, chatID ChatID, clusterID apimeta.ClusterID) (sandboxState, error) {
	if !sandbox.Enabled {
		return sandboxState{sandbox: sandbox}, nil
	}
	folders, err := s.grants.ForRun(ctx, clusterID, chatID)
	return sandboxState{sandbox: sandbox, folders: folders, cloudTargetsOn: s.cloudTargetsOn(ctx)}, err
}

// briefing is what one run's model was last told of its own sandbox: the
// Sandbox section, "" for none, and the sandbox it says. The run's own goroutine
// alone reads and writes it.
type briefing struct {
	s         *service
	runID     RunID
	chatID    ChatID
	clusterID apimeta.ClusterID
	section   string
	sandbox   SandboxSettings
}

// newBriefing is the briefing of a run that starts from the context block text,
// whose Sandbox section says sandbox.
func (s *service) newBriefing(runID RunID, chatID ChatID, clusterID apimeta.ClusterID, text string, sandbox SandboxSettings) *briefing {
	return &briefing{s: s, runID: runID, chatID: chatID, clusterID: clusterID, section: sandboxSectionOf(text), sandbox: sandbox}
}

// update is the Sandbox section when it says something else than the run was
// last told, and "" otherwise. A read that fails tells nothing: the gate reads
// the sandbox for itself.
func (b *briefing) update(ctx context.Context) string {
	run, err := b.s.storedRunSettings(ctx, b.runID)
	if err != nil {
		slog.Warn("run sandbox not read before a model call", "run", b.runID, "err", err)
		return ""
	}
	state, err := b.s.sandboxStateOf(ctx, run.Sandbox, b.chatID, b.clusterID)
	if err != nil {
		slog.Warn("run folders not read before a model call", "run", b.runID, "err", err)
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
	network := b.sandbox.Enabled && b.sandbox.Capabilities.FullNetwork && b.s.sandboxState.NetworkAvailable
	return session.Sandbox{Enabled: b.sandbox.Enabled, Capabilities: session.SandboxCapabilities{FullNetwork: network}}, true
}
