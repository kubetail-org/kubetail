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
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
)

// policyFor is the policy an action of the run on target's account is decided
// under, read in one snapshot and never cached, so a mode or rule written
// while a command runs applies to its next request.
func (s *service) policyFor(ctx context.Context, runID RunID, chatID ChatID, target permissions.Target, account string) permissions.Policy {
	var p permissions.Policy
	err := s.store.InReadTx(ctx, func(st stmts) error {
		p = s.readPolicy(ctx, st, runID, chatID, target, account)
		return nil
	})
	if err != nil {
		slog.Warn("run policy not read", "run", runID, "err", err)
		return permissions.Policy{Mode: permissions.ModeReadOnly, Rules: permissions.Unread()}
	}
	return p
}

// readPolicy is the run's policy for target's account as st reads it: the run's
// own mode, and on a cloud account the stricter of it and the account's, then
// its chat's rules ahead of the always rules. A cluster account's mode only
// starts a new chat, so it never reaches one here. A mode that fails to read, or
// a run that is gone, is read-only; rules that fail to read may have hidden a
// deny, so they read as permissions.Unread, which refuses the run's writes and
// data reads until a read succeeds.
func (s *service) readPolicy(ctx context.Context, st stmts, runID RunID, chatID ChatID, target permissions.Target, account string) permissions.Policy {
	mode := permissions.ModeReadOnly
	if run, err := requireRunSettings(ctx, st, runID); err != nil {
		slog.Warn("run permission mode not read", "run", runID, "err", err)
	} else {
		mode = run.PermissionMode
	}
	if target != permissions.Kubernetes {
		if s.betweenPolicyReads != nil {
			s.betweenPolicyReads()
		}
		mode = permissions.Stricter(mode, accountMode(ctx, st, target, account))
	}
	always, err := readAlwaysRules(ctx, st)
	if err != nil {
		slog.Warn("always rules not read", "err", err)
		always = permissions.Unread()
	}
	return permissions.Policy{Mode: mode, Rules: append(decidingRules(ctx, st, chatID), always...)}
}

// accountMode is target's account's mode as st reads it, read-only when the
// read fails.
func accountMode(ctx context.Context, st stmts, target permissions.Target, account string) permissions.Mode {
	rows, err := st.Query(ctx, stmtSelectAccountModes, settings.AccountModesArgs(target, account)...)
	if err == nil {
		var m settings.ModeState
		if m, err = settings.ScanModeFor(rows, target, account); err == nil {
			return m.Mode
		}
	}
	slog.Warn("approval mode not read", "target", target, "err", err)
	return permissions.ModeReadOnly
}

// decidingRules is chatID's rules as a decision reads them: permissions.Unread
// when their read fails.
func decidingRules(ctx context.Context, st stmts, chatID ChatID) []permissions.Rule {
	rules, err := readRules(ctx, st, chatID)
	if err != nil {
		slog.Warn("chat rules not read", "chat", chatID, "err", err)
		return permissions.Unread()
	}
	return rules
}

// checkPermissionMode refuses a chat's mode that no write may store: auto, and
// one Kubetail lacks, the empty string included.
func checkPermissionMode(mode permissions.Mode) error {
	if !slices.Contains(permissions.Settable, mode) {
		return ErrBadRequest
	}
	return nil
}

// SetPermissionMode writes the chat's mode and returns the record it
// committed.
func (s *service) SetPermissionMode(ctx context.Context, chatID ChatID, mode permissions.Mode) (Chat, error) {
	if err := checkPermissionMode(mode); err != nil {
		return Chat{}, err
	}
	var set Chat
	err := s.store.InTx(ctx, func(st stmts) error {
		c, ok, err := setPermissionMode(ctx, st, chatID, mode)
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
	s.notify(chatsKey)
	return set, nil
}

// readRules is chatID's rules in the order written.
func readRules(ctx context.Context, st stmts, chatID ChatID) ([]permissions.Rule, error) {
	rows, err := st.Query(ctx, stmtSelectChatRules, string(chatID))
	if err != nil {
		return nil, err
	}
	return settings.ScanRules(rows)
}

// readAlwaysRules is the always rules in the order written.
func readAlwaysRules(ctx context.Context, st stmts) ([]permissions.Rule, error) {
	rows, err := st.Query(ctx, stmtSelectAlwaysRules)
	if err != nil {
		return nil, err
	}
	return settings.ScanRules(rows)
}

// ErrGrantGone is a rule id the chat does not hold.
var ErrGrantGone = errors.New("chat: no grant has this id")

// ChatRules is chatID's rules, each as Settings spells a rule; none for a chat
// that is gone.
func (s *service) ChatRules(ctx context.Context, chatID ChatID) ([]permissions.Rule, error) {
	return readRules(ctx, s.store.Stmts(), chatID)
}

// addRule writes rule as one of chatID's under a fresh id, and answers it as
// written, unless the chat holds the same rule already, which it answers
// instead, unwritten and with no ping: a settings.RuleRefusal for a rule
// Kubetail cannot apply. The lookup and the write are one transaction.
func (s *service) addRule(ctx context.Context, chatID ChatID, rule permissions.Rule) (permissions.Rule, error) {
	written := false
	err := s.store.InTx(ctx, func(st stmts) error {
		var err error
		rule, written, err = s.addRuleIn(ctx, st, chatID, rule)
		return err
	})
	if err != nil {
		return permissions.Rule{}, err
	}
	if written {
		s.notify(grantsKey(chatID))
	}
	return rule, nil
}

// addRuleIn is addRule's write in st, and whether it wrote: its caller
// notifies grantsKey(chatID) once st commits, if it did.
func (s *service) addRuleIn(ctx context.Context, st stmts, chatID ChatID, rule permissions.Rule) (permissions.Rule, bool, error) {
	if err := settings.CheckRule(rule); err != nil {
		return rule, false, err
	}
	if _, err := requireChat(ctx, st, chatID); err != nil {
		return rule, false, err
	}
	held, err := readRules(ctx, st, chatID)
	if err != nil {
		return rule, false, err
	}
	if i := slices.IndexFunc(held, rule.Same); i >= 0 {
		return held[i], false, nil
	}
	rule.ID = appdb.NewID()
	now := millis(normalizeTime(s.now()))
	args := append(settings.RuleValues(rule), string(chatID), now, now)
	if _, err := st.Exec(ctx, stmtInsertChatRule, args...); err != nil {
		return rule, false, err
	}
	return rule, true, nil
}

// RemoveChatRule removes chatID's rule id, and answers the rules left:
// ErrChatGone for a chat that is gone, ErrGrantGone for an id it does not
// hold.
func (s *service) RemoveChatRule(ctx context.Context, chatID ChatID, id string) ([]permissions.Rule, error) {
	var left []permissions.Rule
	err := s.store.InTx(ctx, func(st stmts) error {
		if err := deleteChatRow(ctx, st, stmtDeleteChatRule, chatID, id); err != nil {
			return err
		}
		var err error
		left, err = readRules(ctx, st, chatID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.notify(grantsKey(chatID))
	return left, nil
}

// requireChat is chatID's row: ErrChatGone for a chat that is gone.
func requireChat(ctx context.Context, st stmts, chatID ChatID) (Chat, error) {
	c, ok, err := getChat(ctx, st, chatID)
	if err != nil || !ok {
		return Chat{}, cmp.Or(err, ErrChatGone)
	}
	return c, nil
}

// deleteChatRow deletes chatID's row id with stmt: ErrChatGone for a chat that
// is gone, ErrGrantGone when it removed nothing.
func deleteChatRow(ctx context.Context, st stmts, stmt stmtID, chatID ChatID, id string) error {
	if _, err := requireChat(ctx, st, chatID); err != nil {
		return err
	}
	res, err := st.Exec(ctx, stmt, string(chatID), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil { // coverage:ignore modernc.org/sqlite's RowsAffected never fails
		return err
	}
	if n == 0 {
		return ErrGrantGone
	}
	return nil
}

// ListenForGrantChanges notifies of each change to chatID's rules.
func (s *service) ListenForGrantChanges(chatID ChatID) GrantChangeNotifications {
	return s.db.ListenForChanges(grantsKey(chatID))
}

// sessionFor is a run's session, in its chat on the chat's cluster. Every part is
// read live: the policy at every decision (policyFor) and the sandbox as each
// command is authorized, both off the run's row, so a set of the run reaches its
// next decision or command and a set of its chat reaches neither; and the
// folders at each use, the chat's, then its cluster's, then every cluster's.
func (s *service) sessionFor(runID RunID, chatID ChatID, clusterID apimeta.ClusterID) session.Session {
	return session.Session{
		Kind: session.Chat,
		Sandbox: func(ctx context.Context) (session.Sandbox, error) {
			run, err := s.storedRunSettings(ctx, runID)
			if err != nil {
				return session.Sandbox{}, err
			}
			return session.Sandbox{
				Enabled: run.Sandbox.Enabled,
				Capabilities: session.SandboxCapabilities{
					FullNetwork: run.Sandbox.Capabilities.FullNetwork,
					Platforms:   run.Sandbox.Capabilities.platformsOn(),
				},
			}, nil
		},
		Folders: func(ctx context.Context) ([]session.Folder, error) {
			return s.grants.ForRun(ctx, clusterID, chatID)
		},
		Policy: func(ctx context.Context, target permissions.Target, account string) permissions.Policy {
			return s.policyFor(ctx, runID, chatID, target, account)
		},
	}
}

// monitorSession is the monitor's session: it reads the cluster through the
// proxy and nothing else, which its kind's row of the boundary holds it to.
// Every field it leaves zero is read by something: no Policy is read-only at
// the proxy, no Sandbox is always sandboxed with no network, no Folders is none.
func monitorSession() session.Session {
	return session.Session{Kind: session.Monitor}
}
