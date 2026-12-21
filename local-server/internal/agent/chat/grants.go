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

// policyFor is the policy chatID's action on target's account is decided
// under, read in one snapshot and never cached, so a mode or rule written
// while a command runs applies to its next request.
func (s *service) policyFor(ctx context.Context, chatID ChatID, target permissions.Target, account string) permissions.Policy {
	var p permissions.Policy
	err := s.store.InReadTx(ctx, func(st stmts) error {
		p = s.readPolicy(ctx, st, chatID, target, account)
		return nil
	})
	if err != nil {
		slog.Warn("chat policy not read", "chat", chatID, "err", err)
		return permissions.Policy{Mode: permissions.ModeReadOnly, Rules: permissions.Unread()}
	}
	return p
}

// readPolicy is chatID's policy for target's account as st reads it: the
// stricter of the chat's own mode and the account's, so the chat's can only
// tighten, then the chat's rules ahead of the always rules. A mode that fails
// to read, or a chat that is gone, is read-only; rules that fail to read may
// have hidden a deny, so they read as permissions.Unread, which refuses the
// chat's writes and data reads until a read succeeds.
func (s *service) readPolicy(ctx context.Context, st stmts, chatID ChatID, target permissions.Target, account string) permissions.Policy {
	mode, err := readAccountMode(ctx, st, target, account)
	if err != nil {
		slog.Warn("approval mode not read", "target", target, "err", err)
		mode = permissions.ModeReadOnly
	}
	if s.betweenPolicyReads != nil {
		s.betweenPolicyReads()
	}
	c, ok, err := getChat(ctx, st, chatID)
	switch {
	case err != nil:
		slog.Warn("chat permission mode not read", "chat", chatID, "err", err)
		mode = permissions.ModeReadOnly
	case !ok:
		mode = permissions.ModeReadOnly
	case c.PermissionMode != "":
		mode = permissions.Stricter(c.PermissionMode, mode)
	}
	always, err := readAlwaysRules(ctx, st)
	if err != nil {
		slog.Warn("always rules not read", "err", err)
		always = permissions.Unread()
	}
	return permissions.Policy{Mode: mode, Rules: append(decidingRules(ctx, st, chatID), always...)}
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

// readAccountMode is the mode of target's account as st reads it: the
// account's own, else its target's default.
func readAccountMode(ctx context.Context, st stmts, target permissions.Target, account string) (permissions.Mode, error) {
	rows, err := st.Query(ctx, stmtSelectAccountModes, settings.AccountModesArgs(target, account)...)
	if err != nil {
		return "", err
	}
	m, err := settings.ScanModeFor(rows, target, account)
	if err != nil {
		return "", err
	}
	return m.Mode, nil
}

// modeInEffect is the mode a chat's actions on its cluster run under, the
// word the composer's button shows: the stricter of the chat's own mode and
// its cluster's, the cluster's alone while the chat follows it.
func modeInEffect(own, cluster permissions.Mode) permissions.Mode {
	if own == "" {
		return cluster
	}
	return permissions.Stricter(own, cluster)
}

// checkModeInEffect refuses a send whose sender saw another mode in effect
// than st reads for a chat whose own mode is own on clusterID
// (ErrChatPermissionModeChanged), and one that names none (ErrBadRequest).
// It compares the word, not the two modes behind it.
func checkModeInEffect(ctx context.Context, st stmts, clusterID apimeta.ClusterID, own, seen permissions.Mode) error {
	if seen == "" {
		return ErrBadRequest
	}
	cluster, err := readAccountMode(ctx, st, permissions.Kubernetes, string(clusterID))
	if err != nil {
		return err
	}
	if modeInEffect(own, cluster) != seen {
		return ErrChatPermissionModeChanged
	}
	return nil
}

// checkPermissionMode refuses a chat's mode on clusterID that Kubetail lacks
// (ErrBadRequest) or that is looser than the cluster's account allows
// (ErrPermissionModeNotAllowed). "" follows the cluster and passes. The
// account's mode can tighten after the check; a decision takes the stricter of
// the two, so a stored mode never loosens it.
func (s *service) checkPermissionMode(ctx context.Context, clusterID apimeta.ClusterID, mode permissions.Mode) error {
	if mode == "" {
		return nil
	}
	if !slices.Contains(permissions.Modes, mode) {
		return ErrBadRequest
	}
	account, err := s.settings.ModeFor(ctx, permissions.Kubernetes, string(clusterID))
	if err != nil {
		return err
	}
	if permissions.Stricter(mode, account.Mode) != mode {
		return ErrPermissionModeNotAllowed
	}
	return nil
}

// SetPermissionMode writes the chat's own mode, "" to follow its cluster, and
// returns the record it committed.
func (s *service) SetPermissionMode(ctx context.Context, chatID ChatID, mode permissions.Mode) (Chat, error) {
	c, err := s.storedChat(ctx, chatID)
	if err != nil {
		return Chat{}, err
	}
	if err := s.checkPermissionMode(ctx, c.ClusterID, mode); err != nil {
		return Chat{}, err
	}
	var set Chat
	err = s.store.InTx(ctx, func(st stmts) error {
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
	if err := requireChat(ctx, st, chatID); err != nil {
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

// requireChat is ErrChatGone for a chat that is gone.
func requireChat(ctx context.Context, st stmts, chatID ChatID) error {
	if _, ok, err := getChat(ctx, st, chatID); err != nil || !ok {
		return cmp.Or(err, ErrChatGone)
	}
	return nil
}

// deleteChatRow deletes chatID's row id with stmt: ErrChatGone for a chat that
// is gone, ErrGrantGone when it removed nothing.
func deleteChatRow(ctx context.Context, st stmts, stmt stmtID, chatID ChatID, id string) error {
	if err := requireChat(ctx, st, chatID); err != nil {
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

// sessionFor is a chat's session: its policy read live on every decision, so
// a mode or rule changed in Settings applies to the next one, a running turn's
// and a running subagent's included (policyFor). Its network is the chat's switch, read at each command the
// same way, else the turn's toggle. Its folders are read live too, the chat's,
// then its cluster's, then every cluster's, and none applies outside the
// sandbox. clusterID is the chat's stored cluster.
func (s *service) sessionFor(clusterID apimeta.ClusterID, chatID ChatID, outside, networkThisTurn bool) session.Session {
	folders := func(ctx context.Context) ([]session.Folder, error) { return s.grants.ForRun(ctx, clusterID, chatID) }
	if outside {
		folders = func(context.Context) ([]session.Folder, error) { return nil, nil }
	}
	return session.Session{
		Kind:    session.Chat,
		Outside: outside,
		Folders: folders,
		Policy: func(ctx context.Context, target permissions.Target, account string) permissions.Policy {
			return s.policyFor(ctx, chatID, target, account)
		},
		Network: func(ctx context.Context) session.Network {
			switch {
			case s.networkEnabled(ctx, chatID):
				return session.NetworkChat
			case networkThisTurn:
				return session.NetworkTurn
			}
			return session.NoNetwork
		},
	}
}

// monitorSession is the monitor's session: it reads the cluster through the
// proxy and nothing else, which its kind's row of the boundary holds it to.
// Every field it leaves zero is read by something: no Policy is read-only at
// the proxy, no Network is none, no Folders is none.
func monitorSession() session.Session {
	return session.Session{Kind: session.Monitor}
}

// networkEnabled is the chat's network switch as stored now. A read that
// fails, or a chat that is gone, answers false, so a broken read gives no
// network.
func (s *service) networkEnabled(ctx context.Context, chatID ChatID) bool {
	c, ok, err := getChat(ctx, s.store.Stmts(), chatID)
	if err != nil {
		slog.Warn("chat network switch not read", "chat", chatID, "err", err)
		return false
	}
	return ok && c.NetworkEnabled
}
