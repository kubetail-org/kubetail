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

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
)

// RulePlace is where a rule lives: the chat's own, or every chat's.
type RulePlace string

const (
	PlaceChat   RulePlace = "chat"
	PlaceAlways RulePlace = "always"
)

// TargetPermissions is one target's allow rules as a chat used them.
type TargetPermissions struct {
	Target permissions.Target
	// Applicable counts the allow rules that can apply to the chat's actions
	// on Target, used or not.
	Applicable int
	// Used is each applicable rule that allowed one of the chat's actions, in
	// the order the rules were written.
	Used []RuleUse
}

// Unused counts the applicable rules the chat has not used.
func (t TargetPermissions) Unused() int { return t.Applicable - len(t.Used) }

// RuleUse is one rule and how many of the chat's actions it allowed.
type RuleUse struct {
	Rule  permissions.Rule
	Place RulePlace
	Uses  int
}

// Label is the rule as what it lets an agent do.
func (u RuleUse) Label() string { return u.Rule.Label() }

// permissionTargets are the targets GetPermissions answers, in the order the
// chat's panel lists them.
var permissionTargets = []permissions.Target{permissions.Kubernetes, permissions.GitHub, permissions.AWS, permissions.GCP, permissions.Azure}

// GetPermissions is, for each target, the allow rules that can apply to the
// chat's actions and those its actions used: the chat's own and the always
// rules, on Kubernetes those whose scope's first segment matches the chat's
// cluster and on a cloud platform every account's. A use is an action that ran
// under the rule, allowed unasked or approved. ErrChatGone for a chat that is
// gone.
func (s *service) GetPermissions(ctx context.Context, chatID ChatID) ([]TargetPermissions, error) {
	var out []TargetPermissions
	err := s.store.InReadTx(ctx, func(st stmts) error {
		c, err := requireChat(ctx, st, chatID)
		if err != nil {
			return err
		}
		uses, err := readRuleUses(ctx, st, chatID)
		if err != nil {
			return err
		}
		rules, err := readAllowRules(ctx, st, chatID)
		if err != nil {
			return err
		}
		for _, target := range permissionTargets {
			tp := TargetPermissions{Target: target, Used: []RuleUse{}}
			for _, r := range rules {
				if !appliesToChat(r.Rule, target, c) {
					continue
				}
				tp.Applicable++
				if r.Uses = uses[r.Rule.ID]; r.Uses > 0 {
					tp.Used = append(tp.Used, r)
				}
			}
			out = append(out, tp)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// readAllowRules is chatID's allow rules and the always ones together, in the
// order written, each with its place and no uses. A row Kubetail cannot apply
// reads as a refusal elsewhere, so it is no allow rule here.
func readAllowRules(ctx context.Context, st stmts, chatID ChatID) ([]RuleUse, error) {
	rows, err := st.Query(ctx, stmtSelectAllowRules, string(chatID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RuleUse
	for rows.Next() {
		var r permissions.Rule
		var always bool
		if err := rows.Scan(&r.ID, &r.Effect, &r.AccessLevel, &r.Principal, &r.Target, &r.Scope, &r.Service, &r.Operation, &r.Resource, &always); err != nil {
			return nil, err
		}
		if settings.CheckRule(r) != nil {
			continue
		}
		u := RuleUse{Rule: r, Place: PlaceChat}
		if always {
			u.Place = PlaceAlways
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// appliesToChat is whether r, an allow rule, can match an action of c's on
// target. An allow rule names one target and, in its scope's first segment,
// one account: on Kubernetes that is c's cluster, and on a cloud platform any
// account applies.
func appliesToChat(r permissions.Rule, target permissions.Target, c Chat) bool {
	if target == permissions.Kubernetes {
		return r.MayApply(target, string(c.ClusterID))
	}
	return r.Target == string(target)
}

// readRuleUses is how many of chatID's actions each rule allowed, by rule id.
func readRuleUses(ctx context.Context, st stmts, chatID ChatID) (map[string]int, error) {
	rows, err := st.Query(ctx, stmtSelectRuleUses, string(chatID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil { // coverage:ignore a non-NULL id and a count always scan
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// ListenForPermissionChanges pings, coalesced, after each commit that changes
// chatID's rules, the always rules or the rules its actions used: re-read on
// each. Close it when done.
func (s *service) ListenForPermissionChanges(chatID ChatID) ChangeNotifications {
	return s.db.ListenForChanges(grantsKey(chatID), appdb.KeyPermissions, ruleUsesKey(chatID))
}
