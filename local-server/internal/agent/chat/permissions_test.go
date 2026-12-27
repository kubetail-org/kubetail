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
	"database/sql"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// ruleRecorderTool records, once start closes, allowedPatch twice: allowed by
// the rule "rule-a", then by a mode.
type ruleRecorderTool struct {
	testTool
	start chan struct{}
}

func (r ruleRecorderTool) Run(ctx context.Context, rt tools.Runtime, _ json.RawMessage) (string, bool) {
	<-r.start
	if err := rt.ActionAsker.Record(ctx, allowedPatch, permissions.Verdict{Effect: permissions.Allow, RuleID: "rule-a"}, "a rule allows it"); err != nil {
		return err.Error(), true
	}
	if err := rt.ActionAsker.Record(ctx, allowedPatch, permissions.Verdict{Effect: permissions.Allow}, "auto mode"); err != nil {
		return err.Error(), true
	}
	return "recorded", false
}

// ruleIDs is each action approval's rule_id, "" for NULL, in the order written.
func ruleIDs(t *testing.T, db *appdb.DB) []string {
	t.Helper()
	rows, err := db.Read.Query(`SELECT rule_id FROM approvals WHERE kind = 'action' ORDER BY created_at, id`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id sql.NullString
		require.NoError(t, rows.Scan(&id))
		out = append(out, id.String)
	}
	require.NoError(t, rows.Err())
	return out
}

// An action a rule allowed unasked stores the rule's id; one a mode allowed
// stores none. Its record pings the chat's rule uses.
func TestARecordedActionStoresTheRuleThatAllowedIt(t *testing.T) {
	t.Parallel()

	start := make(chan struct{})
	s := startServiceWithTool(t, ruleRecorderTool{name: "RuleRecorder", start: start})
	fakeOf(s).SetToolCalls(llm.StagedCall("RuleRecorder", `{}`))
	msg := send(t, s, nil, "1", "hi")
	rx := s.ListenForPermissionChanges(msg.ChatID)
	defer rx.Close()
	close(start)

	testutil.Recv(t, rx.Chan(), "a ping for the rule's use")
	awaitSettled(t, s, msg.ChatID, msg.ID)
	assert.Equal(t, []string{"rule-a", ""}, ruleIDs(t, s.db))
}

// The approval whose Chat or Always answer wrote a rule stores that rule's id,
// its first use; Once and Command store none.
func TestAnApprovalStoresTheRuleItsAnswerWrote(t *testing.T) {
	t.Parallel()

	s, _ := askOnce(t, DecisionChat)
	rules := decidingRules(t.Context(), s.store.Stmts(), chatOf(t, s))
	require.Len(t, rules, 1)
	assert.Equal(t, []string{rules[0].ID}, ruleIDs(t, s.db))

	s, _ = askOnce(t, DecisionAlways)
	always := storedAlwaysRules(t, s)
	require.Len(t, always, 1)
	assert.Equal(t, []string{always[0].ID}, ruleIDs(t, s.db))

	for _, d := range []ApprovalDecision{DecisionOnce, DecisionCommand} {
		s, _ = askOnce(t, d)
		assert.Equal(t, []string{""}, ruleIDs(t, s.db), d)
	}
}

// An approval of an action a rule allows by the time it is answered stores
// that rule's id: the action ran under it.
func TestAnApprovalStoresTheRuleThatAllowsItByThen(t *testing.T) {
	t.Parallel()

	s := startWriter(t, writerTool{})
	msg := send(t, s, nil, "1", "hi")
	id := toolCallsOf(t, awaitWrite(t, s, msg, ApprovalPending))[0].SandboxActions[0].Approval.ID
	insertRule(t, s.db, msg.ChatID, allowRule("held", permissions.Write, permissions.Kubernetes, "1/web"), 1)
	ok, err := s.Approve(t.Context(), id, DecisionOnce)
	require.NoError(t, err)
	require.True(t, ok)
	awaitSettled(t, s, msg.ChatID, msg.ID)

	assert.Equal(t, []string{"held"}, ruleIDs(t, s.db))
}

// chatOf is the one chat s holds.
func chatOf(t *testing.T, s *service) ChatID {
	t.Helper()
	chats, err := s.List(t.Context())
	require.NoError(t, err)
	require.Len(t, chats, 1)
	return chats[0].ID
}

// insertRule writes r as an always rule, or as chatID's when it is set, at
// millis, bypassing the checks a write makes.
func insertRule(t *testing.T, db *appdb.DB, chatID ChatID, r permissions.Rule, millis int64) {
	t.Helper()
	chat := sql.NullString{String: string(chatID), Valid: chatID != ""}
	args := append(settings.RuleValues(r), chat, millis, millis)
	_, err := db.Write.Exec(`INSERT INTO permission_rules (`+settings.RuleColumns+`, chat_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...)
	require.NoError(t, err)
}

// insertUse writes an action approval under call, decided status by rule.
func insertUse(t *testing.T, db *appdb.DB, call ToolCallID, status ApprovalStatus, rule string) {
	t.Helper()
	_, err := db.Write.Exec(`INSERT INTO approvals (id, tool_call_id, kind, request_json, status, rule_id, created_at)
		VALUES (?, ?, 'action', '{}', ?, ?, 0)`, appdb.NewID(), string(call), status, rule)
	require.NoError(t, err)
}

// allowRule is an allow of level on target in scope, for every principal.
func allowRule(id string, level permissions.AccessLevel, target permissions.Target, scope string) permissions.Rule {
	return permissions.Rule{
		ID: id, Effect: permissions.Allow, AccessLevel: level, Principal: "*", Target: string(target),
		Scope: scope, Service: "*", Operation: "*", Resource: "*",
	}
}

// The chat's permissions are, per target in the panel's order, the allow
// rules that apply to it, the chat's own and the always ones, and those its
// actions used, with where each lives and how often it ran.
func TestTheChatsPermissionsAreTheAllowRulesItsActionsUsed(t *testing.T) {
	t.Parallel()

	s, msg := askOnce(t, DecisionChat)
	own := decidingRules(t.Context(), s.store.Stmts(), msg.ChatID)
	require.Len(t, own, 1)
	call := toolCallsOf(t, msg)[0].ID

	unusedHere := allowRule("unused-here", permissions.Write, permissions.Kubernetes, "1/other")
	otherCluster := allowRule("other-cluster", permissions.Write, permissions.Kubernetes, "2/web")
	aws := allowRule("aws", permissions.Write, permissions.AWS, "123456789012/eu-west-1")
	github := allowRule("github", permissions.Write, permissions.GitHub, "kubetail-org/kubetail")
	deny := allowRule("deny", permissions.Write, permissions.GitHub, "*")
	deny.Effect = permissions.Deny
	// A row Kubetail cannot apply reads as a refusal, so it is no allow rule.
	unreadable := allowRule("unreadable", "no-such-level", permissions.GitHub, "*")
	for i, r := range []permissions.Rule{unusedHere, otherCluster, aws, github, deny, unreadable} {
		insertRule(t, s.db, "", r, int64(i+1))
	}
	insertUse(t, s.db, call, ApprovalAllowed, "aws")
	insertUse(t, s.db, call, ApprovalAllowed, "aws")
	insertUse(t, s.db, call, ApprovalRefused, "aws")
	insertUse(t, s.db, call, ApprovalApproved, "github")
	insertUse(t, s.db, call, ApprovalAllowed, "removed")

	got, err := s.GetPermissions(t.Context(), msg.ChatID)
	require.NoError(t, err)
	assert.Equal(t, []TargetPermissions{
		{Target: permissions.Kubernetes, Applicable: 2, Used: []RuleUse{{Rule: own[0], Place: PlaceChat, Uses: 1}}},
		{Target: permissions.GitHub, Applicable: 1, Used: []RuleUse{{Rule: github, Place: PlaceAlways, Uses: 1}}},
		{Target: permissions.AWS, Applicable: 1, Used: []RuleUse{{Rule: aws, Place: PlaceAlways, Uses: 2}}},
		{Target: permissions.GCP, Applicable: 0, Used: []RuleUse{}},
		{Target: permissions.Azure, Applicable: 0, Used: []RuleUse{}},
	}, got)
	assert.Equal(t, 1, got[0].Unused())
	assert.Equal(t, "Write in web", got[0].Used[0].Label())

	_, err = s.GetPermissions(t.Context(), ChatID(appdb.NewID()))
	assert.ErrorIs(t, err, ErrChatGone)
}

// The chat's rules and the always rules list together in the order written,
// whatever their place.
func TestTheChatsPermissionsListInTheOrderWritten(t *testing.T) {
	t.Parallel()

	s, msg := askOnce(t, DecisionChat)
	own := decidingRules(t.Context(), s.store.Stmts(), msg.ChatID)
	require.Len(t, own, 1)
	call := toolCallsOf(t, msg)[0].ID
	earlier := allowRule("earlier", permissions.Write, permissions.Kubernetes, "1/other")
	later := allowRule("later", permissions.Write, permissions.Kubernetes, "1/more")
	insertRule(t, s.db, "", earlier, 1)
	insertRule(t, s.db, "", later, math.MaxInt64)
	insertUse(t, s.db, call, ApprovalAllowed, "earlier")
	insertUse(t, s.db, call, ApprovalAllowed, "later")

	got, err := s.GetPermissions(t.Context(), msg.ChatID)
	require.NoError(t, err)
	assert.Equal(t, []RuleUse{
		{Rule: earlier, Place: PlaceAlways, Uses: 1},
		{Rule: own[0], Place: PlaceChat, Uses: 1},
		{Rule: later, Place: PlaceAlways, Uses: 1},
	}, got[0].Used)
}

// A chat's delete pings its permissions' listeners, whose next read finds it
// gone.
func TestDeletingAChatPingsItsPermissionListeners(t *testing.T) {
	t.Parallel()

	s, msg := askOnce(t, DecisionOnce)
	rx := s.ListenForPermissionChanges(msg.ChatID)
	defer rx.Close()
	require.NoError(t, s.Delete(t.Context(), msg.ChatID))
	testutil.Recv(t, rx.Chan(), "a ping for the chat's delete")
	_, err := s.GetPermissions(t.Context(), msg.ChatID)
	assert.ErrorIs(t, err, ErrChatGone)
}

// A resend deletes the tail's runs and their approvals with them: the chat's
// listeners are pinged, and the next read counts no use the tail made.
func TestAResendPingsItsPermissionListenersAndDropsTheTailsUses(t *testing.T) {
	t.Parallel()

	s, msg := askOnce(t, DecisionChat)
	got, err := s.GetPermissions(t.Context(), msg.ChatID)
	require.NoError(t, err)
	require.Len(t, got[0].Used, 1)

	rx := s.ListenForPermissionChanges(msg.ChatID)
	defer rx.Close()
	fakeOf(s).SetToolCalls()
	question := transcriptOf(t, s, msg.ChatID)[0]
	again := resend(t, s, msg.ChatID, question.ID, "2", "again")
	testutil.Recv(t, rx.Chan(), "a ping for the resend")
	awaitSettled(t, s, msg.ChatID, again.ID)

	got, err = s.GetPermissions(t.Context(), msg.ChatID)
	require.NoError(t, err)
	assert.Equal(t, 1, got[0].Applicable, "the rule stays")
	assert.Empty(t, got[0].Used)
}

// A Chat answer whose approval write fails is recorded by the settle, which
// pings the chat's listeners: the next read counts its use.
func TestASettleThatRecordsARuleUsePingsItsListeners(t *testing.T) {
	t.Parallel()

	hold := make(chan struct{})
	s := startWriter(t, writerTool{hold: hold})
	_, err := s.db.Write.Exec(`CREATE TRIGGER refuse BEFORE UPDATE ON approvals WHEN NEW.status != 'pending'
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	msg := send(t, s, nil, "1", "hi")
	rx := s.ListenForPermissionChanges(msg.ChatID)
	defer rx.Close()
	id := toolCallsOf(t, awaitWrite(t, s, msg, ApprovalPending))[0].SandboxActions[0].Approval.ID
	ok, err := s.Approve(t.Context(), id, DecisionChat)
	require.NoError(t, err)
	require.True(t, ok)
	awaitWrite(t, s, msg, ApprovalApproved)
	testutil.Recv(t, rx.Chan(), "a ping for the chat rule")
	got, err := s.GetPermissions(t.Context(), msg.ChatID)
	require.NoError(t, err)
	require.Equal(t, 1, got[0].Applicable)
	require.Empty(t, got[0].Used, "the approval's write failed")

	_, err = s.db.Write.Exec(`DROP TRIGGER refuse`)
	require.NoError(t, err)
	close(hold)
	awaitSettled(t, s, msg.ChatID, msg.ID)
	testutil.Recv(t, rx.Chan(), "a ping for the settle's record")
	got, err = s.GetPermissions(t.Context(), msg.ChatID)
	require.NoError(t, err)
	require.Len(t, got[0].Used, 1)
	assert.Equal(t, 1, got[0].Used[0].Uses)
}

// A subagent's settle records the same way, as its task ends.
func TestASubagentsSettleThatRecordsARuleUsePingsItsListeners(t *testing.T) {
	t.Parallel()

	hold := make(chan struct{})
	s := startServiceWithAgent(t, writerTool{name: "Writer", hold: hold})
	fakeOf(s).SetToolCalls(agentCall("Delete the pod."))
	subagentFake(s, "Delete the pod.").SetToolCalls(llm.StagedCall("Writer", `{}`))
	_, err := s.db.Write.Exec(`CREATE TRIGGER refuse BEFORE UPDATE ON approvals WHEN NEW.status != 'pending'
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	msg := send(t, s, nil, "k", "delete pod x")
	rx := s.ListenForPermissionChanges(msg.ChatID)
	defer rx.Close()
	var id string
	require.Eventually(t, func() bool {
		return s.db.Read.QueryRow(`SELECT id FROM approvals WHERE status = 'pending'`).Scan(&id) == nil
	}, testutil.Timeout, time.Millisecond)
	ok, err := s.Approve(t.Context(), ApprovalID(id), DecisionChat)
	require.NoError(t, err)
	require.True(t, ok)
	testutil.Recv(t, rx.Chan(), "a ping for the chat rule")
	got, err := s.GetPermissions(t.Context(), msg.ChatID)
	require.NoError(t, err)
	require.Empty(t, got[0].Used, "the approval's write failed")

	_, err = s.db.Write.Exec(`DROP TRIGGER refuse`)
	require.NoError(t, err)
	close(hold)
	awaitAgentOf(t, s, msg.ChatID, msg.RunID)
	testutil.Recv(t, rx.Chan(), "a ping for the settle's record")
	got, err = s.GetPermissions(t.Context(), msg.ChatID)
	require.NoError(t, err)
	require.Len(t, got[0].Used, 1)
	assert.Equal(t, 1, got[0].Used[0].Uses)
}

// A read of the chat's permissions that fails is an error, never a list that
// leaves out what it could not read.
func TestAChatsPermissionsReadThatFailsIsAnError(t *testing.T) {
	t.Parallel()

	for name, statements := range map[string][]string{
		"the uses":  {`DROP TABLE approvals`},
		"the rules": {`DROP TABLE permission_rules`},
		// A NULL principal fails its rule's scan.
		"a rule": {
			`DROP TABLE permission_rules`,
			`CREATE TABLE permission_rules (` + settings.RuleColumns + `, chat_id, created_at, updated_at)`,
			`INSERT INTO permission_rules (id, effect, created_at) VALUES ('r', 'allow', 1)`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, msg := askOnce(t, DecisionOnce)
			for _, q := range statements {
				exec(t, s.db, q)
			}
			_, err := s.GetPermissions(t.Context(), msg.ChatID)
			assert.Error(t, err)
		})
	}
}

// decidingTool decides deleteX under its run's policy each time next
// receives, and hands the verdict to verdicts, until next closes or its context
// ends: a test that fails midway leaves it to the service's stop.
type decidingTool struct {
	testTool
	next     chan struct{}
	verdicts chan permissions.Verdict
}

func (decidingTool) CallTimeout(json.RawMessage) time.Duration { return testutil.Timeout }

func (d decidingTool) Run(ctx context.Context, rt tools.Runtime, _ json.RawMessage) (string, bool) {
	act := deleteX.Action
	for {
		select {
		case _, ok := <-d.next:
			if !ok {
				return "done", false
			}
		case <-ctx.Done():
			return "cancelled", true
		}
		v, _ := rt.Session.PolicyFor(ctx, act.Target, act.Account(), nil).Authorize(act)
		select {
		case d.verdicts <- v:
		case <-ctx.Done():
			return "cancelled", true
		}
	}
}

// A revoke reaches the next action of a turn already running: its policy is
// read at every decision, so the action the revoked rule allowed asks again.
func TestRevokedRuleNoLongerAllowsARunningTurnsNextAction(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	d := decidingTool{name: "Decider", next: make(chan struct{}, 1), verdicts: make(chan permissions.Verdict)}
	s := startServiceWithTool(t, d)
	fakeOf(s).SetToolCalls(llm.StagedCall("Decider", `{}`))
	msg := send(t, s, nil, "1", "hi")
	decide := func() permissions.Verdict {
		d.next <- struct{}{}
		return testutil.Recv(t, d.verdicts, "its verdict")
	}
	require.Equal(t, permissions.Ask, decide().Effect)

	insertRule(t, s.db, msg.ChatID, allowRule("own", permissions.Write, permissions.Kubernetes, "1/web"), 1)
	require.Equal(t, permissions.Verdict{Effect: permissions.Allow, RuleID: "own"}, decide())
	rx := s.ListenForPermissionChanges(msg.ChatID)
	defer rx.Close()
	_, err := s.RemoveChatRule(ctx, msg.ChatID, "own")
	require.NoError(t, err)
	testutil.Recv(t, rx.Chan(), "a ping for the chat rule's removal")
	assert.Equal(t, permissions.Ask, decide().Effect)

	insertRule(t, s.db, "", allowRule("always", permissions.Write, permissions.Kubernetes, "1/web"), 2)
	require.Equal(t, permissions.Verdict{Effect: permissions.Allow, RuleID: "always"}, decide())
	require.NoError(t, s.settings.RemoveRule(ctx, "always"))
	assert.Equal(t, permissions.Ask, decide().Effect)

	close(d.next)
	awaitSettled(t, s, msg.ChatID, msg.ID)
}
