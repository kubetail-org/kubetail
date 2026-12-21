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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amorey/gobus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/services/foldergrants"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
)

// exec runs q on db's writer.
func exec(t *testing.T, db *appdb.DB, q string, args ...any) {
	t.Helper()
	_, err := db.Write.Exec(q, args...)
	require.NoError(t, err)
}

// kubeRule is a rule of effect over writes on cluster 1.
func kubeRule(id string, effect permissions.Effect) permissions.Rule {
	return permissions.Rule{ID: id, Effect: effect, AccessLevel: permissions.Write, Principal: "*", Target: "kubernetes",
		Scope: "1/**", Service: "*", Operation: "*", Resource: "*"}
}

// seedRule writes a permission_rules row of chatID's.
func seedRule(t *testing.T, db *appdb.DB, chatID ChatID, r permissions.Rule) {
	t.Helper()
	now := time.Now().UnixMilli()
	exec(t, db, `INSERT INTO permission_rules (`+settings.RuleColumns+`, chat_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		append(settings.RuleValues(r), string(chatID), now, now)...)
}

// seedFolderGrant writes a folder_grants row of chatID's, or with no chat an
// always one, as given and unchecked.
func seedFolderGrant(t *testing.T, db *appdb.DB, chatID ChatID, id, folder, access string) {
	t.Helper()
	exec(t, db, `INSERT INTO folder_grants (id, chat_id, folder, access, created_at) VALUES (?, nullif(?, ''), ?, ?, ?)`,
		id, string(chatID), folder, access, time.Now().UnixMilli())
}

// rowsIn is how many rows table holds.
func rowsIn(t *testing.T, db *appdb.DB, table string) int {
	t.Helper()
	var n int
	require.NoError(t, db.Read.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&n))
	return n
}

// grantedFolders is sess's folders, which must read.
func grantedFolders(t *testing.T, sess session.Session) []session.Folder {
	t.Helper()
	folders, err := sess.GrantedFolders(t.Context())
	require.NoError(t, err)
	return folders
}

func TestAChatsGrantsGoWithTheChat(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	other := seedChat(t, s.db, aChat("1", time.Now()))
	assert.Empty(t, decidingRules(t.Context(), s.store.Stmts(), c.ID))

	allow := kubeRule("a", permissions.Allow)
	seedRule(t, s.db, c.ID, allow)
	seedFolderGrant(t, s.db, c.ID, "f", "/srv/code", "read")
	assert.Equal(t, []permissions.Rule{allow}, decidingRules(t.Context(), s.store.Stmts(), c.ID), "a row is read live, and a folder grant is no rule")
	assert.Empty(t, decidingRules(t.Context(), s.store.Stmts(), other.ID), "another chat's rows are its own")

	exec(t, s.db, `DELETE FROM chats WHERE id = ?`, string(c.ID))
	assert.Zero(t, rowsIn(t, s.db, "permission_rules"), "the rows go with the chat")
	assert.Zero(t, rowsIn(t, s.db, "folder_grants"))
}

// Every field of a rule survives its row.
func TestAChatsRuleRoundTripsThroughItsRow(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	rule := permissions.Rule{Effect: permissions.Deny, AccessLevel: permissions.Destructive, Principal: "subagent", Target: "aws",
		Scope: "123456789012/*", Service: "ec2", Operation: "TerminateInstances", Resource: "instance"}
	added, err := s.addRule(t.Context(), c.ID, rule)
	require.NoError(t, err)
	rule.ID = added.ID
	assert.Equal(t, []permissions.Rule{rule}, decidingRules(t.Context(), s.store.Stmts(), c.ID))
}

// withSettingsOnItsDB gives s settings over its own app.db, holding the
// clusters dev and prod.
func withSettingsOnItsDB(t *testing.T, s *service) {
	t.Helper()
	for id, context := range map[string]string{"dev": "dev-eks", "prod": "prod-eu"} {
		exec(t, s.db, `INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES (?, 'kubeconfig', ?, 0, 0)`, id, context)
	}
	s.settings = settings.NewService(settingsStore(t, s.db), nil, nil, nil, "")
}

// A session's policy is the chat's mode, read live, capped on a cloud account
// by that account's mode, then the chat's rules and the always rules.
func TestASessionReadsItsModeAndRules(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	withSettingsOnItsDB(t, s)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	setChatMode(t, s, c.ID, string(permissions.ModeAuto))
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)
	k8s := permissions.Kubernetes

	assert.Equal(t, permissions.ModeAuto, sess.Policy(ctx, k8s, "dev").Mode)
	require.NoError(t, s.settings.SetMode(ctx, k8s, "prod", permissions.ModeReadOnly))
	assert.Equal(t, permissions.ModeAuto, sess.Policy(ctx, k8s, "prod").Mode, "a cluster's mode never reaches the chat")
	assert.Equal(t, permissions.ModeManual, sess.Policy(ctx, permissions.AWS, "123456789012").Mode, "a cloud account caps it")
	setAccountMode(t, s, permissions.AWS, "123456789012", permissions.ModeAuto)
	assert.Equal(t, permissions.ModeAuto, sess.Policy(ctx, permissions.AWS, "123456789012").Mode)
	assert.Empty(t, sess.Policy(ctx, k8s, "dev").Rules)

	always, err := s.settings.AddRule(ctx, permissions.Rule{Effect: permissions.Allow, AccessLevel: permissions.Write, Principal: "*",
		Target: "kubernetes", Scope: "dev/**", Service: "*", Operation: "*", Resource: "*"})
	require.NoError(t, err)
	seedRule(t, s.db, c.ID, kubeRule("g", permissions.Deny))
	ids := []string{}
	for _, r := range sess.Policy(ctx, k8s, "dev").Rules {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []string{"g", always.ID}, ids, "the chat's rules, then the always rules")
}

// A policy whose account mode cannot be read is read-only, and one whose rules
// cannot be read refuses every write and data read.
func TestAPolicyThatCannotBeReadRefuses(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	withSettingsOnItsDB(t, s)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	_, err := s.settings.AddRule(t.Context(), permissions.Rule{Effect: permissions.Allow, AccessLevel: permissions.DataRead, Principal: "*",
		Target: "kubernetes", Scope: "dev/**", Service: "*", Operation: "*", Resource: "*"})
	require.NoError(t, err)
	for _, table := range []string{"permission_modes", "permission_rules"} {
		exec(t, s.db, `DROP TABLE `+table)
	}

	sess := s.sessionFor(c.ClusterID, c.ID, false, false)
	assert.Equal(t, permissions.ModeReadOnly, sess.Policy(t.Context(), permissions.AWS, "123456789012").Mode, "an account mode that cannot be read")
	p := sess.Policy(t.Context(), permissions.Kubernetes, "dev")
	for _, level := range []permissions.AccessLevel{permissions.Write, permissions.DataRead} {
		got, _ := p.Authorize(permissions.Action{Principal: permissions.Chat, Target: permissions.Kubernetes, AccessLevel: level,
			Scope: "dev/web", AccountName: "dev-eks", Operation: "get", Resource: "secrets"})
		assert.Equal(t, permissions.Deny, got.Effect, "%s", level)
	}
}

// A read of the chat's rules that fails may have hidden a deny, so it refuses
// the chat's writes and data reads, and a rule that cannot read them is not
// written.
func TestAGrantsReadThatFailsRefuses(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	seedRule(t, s.db, c.ID, kubeRule("a", permissions.Allow))
	exec(t, s.db, `DROP TABLE permission_rules`)

	assert.Equal(t, permissions.Unread(), decidingRules(t.Context(), s.store.Stmts(), c.ID))
	_, err := s.addRule(t.Context(), c.ID, kubeRule("", permissions.Allow))
	assert.Error(t, err)
}

// A rule's write or removal that fails reaches the caller.
func TestAGrantsWriteThatFailsRefuses(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	rule := kubeRule("", permissions.Allow)
	added, err := s.addRule(t.Context(), c.ID, rule)
	require.NoError(t, err)
	for _, kind := range []string{"INSERT", "DELETE"} {
		exec(t, s.db, `CREATE TRIGGER refuse_`+kind+` BEFORE `+kind+` ON permission_rules
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	}

	rule.Scope = "2/**"
	_, err = s.addRule(t.Context(), c.ID, rule)
	assert.ErrorContains(t, err, "refused")
	_, err = s.RemoveChatRule(t.Context(), c.ID, added.ID)
	assert.ErrorContains(t, err, "refused")
	assert.Equal(t, []permissions.Rule{added}, decidingRules(t.Context(), s.store.Stmts(), c.ID))
}

// A chat's rules are written, listed and removed by id, and the command's next
// decision reads each change. Its folder grants are no rules.
func TestAChatsRulesAreListedAndRemoved(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	rule := kubeRule("", permissions.Allow)
	rule.Scope = "1/web"
	seedFolderGrant(t, s.db, c.ID, "f", "/srv/code", "read")

	added, err := s.addRule(ctx, c.ID, rule)
	require.NoError(t, err)
	require.NotEmpty(t, added.ID)
	listed, err := s.ChatRules(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, []permissions.Rule{added}, listed)

	again, err := s.addRule(ctx, c.ID, rule)
	require.NoError(t, err)
	assert.Equal(t, added, again, "a rule the chat holds is not written twice")
	assert.Len(t, decidingRules(ctx, s.store.Stmts(), c.ID), 1)

	_, err = s.RemoveChatRule(ctx, c.ID, "f")
	assert.ErrorIs(t, err, ErrGrantGone, "a folder grant is not a rule")

	left, err := s.RemoveChatRule(ctx, c.ID, added.ID)
	require.NoError(t, err)
	assert.Empty(t, left)
	assert.Empty(t, decidingRules(ctx, s.store.Stmts(), c.ID), "the command's next decision no longer finds it")
	_, err = s.RemoveChatRule(ctx, c.ID, added.ID)
	assert.ErrorIs(t, err, ErrGrantGone)

	exec(t, s.db, `DELETE FROM chats WHERE id = ?`, string(c.ID))
	_, err = s.RemoveChatRule(ctx, c.ID, appdb.NewID())
	assert.ErrorIs(t, err, ErrChatGone)
	_, err = s.addRule(ctx, c.ID, rule)
	assert.ErrorIs(t, err, ErrChatGone)
}

// Each write or removal of a chat's rules pings its grants key once it
// commits, and a refused one pings nothing.
func TestAChatsGrantWritesPingItsKey(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	other := seedChat(t, s.db, aChat("1", time.Now()))
	rx := s.ListenForGrantChanges(c.ID)
	t.Cleanup(rx.Close)
	pinged := func(what string) {
		t.Helper()
		_, err := rx.TryRecv()
		require.NoError(t, err, what)
	}
	quiet := func(what string) {
		t.Helper()
		_, err := rx.TryRecv()
		require.ErrorIs(t, err, gobus.ErrEmpty, what)
	}

	added, err := s.addRule(ctx, c.ID, kubeRule("", permissions.Allow))
	require.NoError(t, err)
	pinged("a rule an approval wrote")
	_, err = s.addRule(ctx, c.ID, kubeRule("", permissions.Allow))
	require.NoError(t, err)
	quiet("a rule the chat holds already")
	_, err = s.RemoveChatRule(ctx, c.ID, added.ID)
	require.NoError(t, err)
	pinged("a rule removed")

	_, err = s.RemoveChatRule(ctx, c.ID, added.ID)
	require.ErrorIs(t, err, ErrGrantGone)
	quiet("a refused removal")
	_, err = s.addRule(ctx, ChatID(appdb.NewID()), kubeRule("", permissions.Allow))
	require.ErrorIs(t, err, ErrChatGone)
	quiet("a rule for a chat that is gone")
	_, err = s.addRule(ctx, other.ID, kubeRule("", permissions.Allow))
	require.NoError(t, err)
	quiet("another chat's rule")
}

// The chat's network switch is read at each command, so one turned on or off
// mid-turn reaches the next command; a read that fails, or a chat that is gone,
// gives no network.
func TestTheSwitchIsReadLive(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = sandbox.State{Available: true, NetworkAvailable: true}
	c := seedChat(t, s.db, aChat("1", time.Now()))
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)
	assert.Empty(t, sess.Network(t.Context()))

	_, err := s.SetNetworkEnabled(t.Context(), c.ID, true)
	require.NoError(t, err)
	assert.Equal(t, session.NetworkChat, sess.Network(t.Context()))
	assert.Equal(t, session.NetworkChat, s.sessionFor(c.ClusterID, c.ID, false, true).Network(t.Context()), "the switch names itself over the toggle")

	failed, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Empty(t, sess.Network(failed))
	assert.Empty(t, s.sessionFor("1", ChatID(appdb.NewID()), false, false).Network(t.Context()))

	_, err = s.SetNetworkEnabled(t.Context(), c.ID, false)
	require.NoError(t, err)
	assert.Empty(t, sess.Network(t.Context()))
	assert.Equal(t, session.NetworkTurn, s.sessionFor(c.ClusterID, c.ID, false, true).Network(t.Context()))
}

// A chat's session reads the chat's folders, then its cluster's, then every
// cluster's, live, so a grant made or revoked mid-turn reaches the next
// command. Another cluster's grants never reach it.
func TestAChatsSessionReadsItsFoldersLive(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	home := grantable(t, s)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	code, svc, prod, staging := filepath.Join(home, "code"), filepath.Join(home, "code", "svc"), filepath.Join(home, "prod"), filepath.Join(home, "staging")
	for _, d := range []string{prod, staging} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)

	grantFolder(t, s.grants, c.ID, code, foldercheck.Read)
	assert.Equal(t, []session.Folder{{Path: code, Access: foldercheck.Read}}, grantedFolders(t, sess), "a chat's grant is read live")
	grantFolder(t, s.grants, "", svc, foldercheck.Write)
	grantClusterFolder(t, s.grants, "1", prod, foldercheck.Read)
	grantClusterFolder(t, s.grants, "2", staging, foldercheck.Read)
	assert.Equal(t, []session.Folder{{Path: code, Access: foldercheck.Read}, {Path: prod, Access: foldercheck.Read}, {Path: svc, Access: foldercheck.Write}}, grantedFolders(t, sess),
		"the chat's, then its cluster's, then every cluster's, and no other cluster's")

	stored, err := s.grants.Stored(ctx, c.ClusterID, c.ID)
	require.NoError(t, err)
	require.NoError(t, s.grants.Revoke(ctx, foldergrants.Place{ChatID: c.ID}, stored[0].ID))
	assert.Equal(t, []session.Folder{{Path: prod, Access: foldercheck.Read}, {Path: svc, Access: foldercheck.Write}}, grantedFolders(t, sess))
}

// A chat switched outside the sandbox takes no folders, nor does any chat on
// a machine with no sandbox.
func TestNoFolderAppliesWithoutASandbox(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	home := grantable(t, s)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	grantFolder(t, s.grants, "", home, foldercheck.Read)
	require.NotEmpty(t, grantedFolders(t, s.sessionFor(c.ClusterID, c.ID, false, false)))

	assert.Empty(t, grantedFolders(t, s.sessionFor(c.ClusterID, c.ID, true, false)), "a chat switched outside the sandbox gets none")
	s.grants = grantsOn(t, s.db, s.settings, false)
	assert.Empty(t, grantedFolders(t, s.sessionFor(c.ClusterID, c.ID, false, false)))
}

func TestFoldersForAnswersNoneWithNoSnapshot(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.settings = settings.NewService(settingsStore(t, s.db), nil, nil, nil, "")
	s.grants = grantsOn(t, s.db, s.settings, true)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	seedFolderGrant(t, s.db, "", "stored", testutil.GrantableDir(t), "read")
	assert.Empty(t, grantedFolders(t, s.sessionFor(c.ClusterID, c.ID, false, false)), "a service with no boundaries checks no folder")
}

// A read of the folder grants that fails is an error wherever a chat reads
// them: a run, a send, never an empty list.
func TestAFoldersReadThatFailsIsAnError(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	home := grantable(t, s)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	grantFolder(t, s.grants, "", home, foldercheck.Read)
	exec(t, s.db, `DROP TABLE folder_grants`)

	_, err := s.sessionFor(c.ClusterID, c.ID, false, false).GrantedFolders(t.Context())
	assert.Error(t, err)
	_, err = s.Send(t.Context(), &c.ID, ModeChat, "1", SendSwitches{}, "fake", "fake", "high", reqID("1"), "hi", SendContext{})
	assert.ErrorContains(t, err, "folder_grants", "a turn does not start")
}

// A read of the PATH that fails inside a grant's check is an error where a
// chat's run reads its folders, never a grant left out.
func TestAFailedFolderCheckReadFailsTheRun(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	svc := filepath.Join(grantable(t, s), "code", "svc")
	c := seedChat(t, s.db, aChat("1", time.Now()))
	// Only a write grant is compared with the PATH.
	seedFolderGrant(t, s.db, c.ID, "stored", svc, "write")
	exec(t, s.db, `DROP TABLE shell_path`)

	_, err := s.sessionFor(c.ClusterID, c.ID, false, false).GrantedFolders(t.Context())
	assert.Error(t, err)
	_, err = s.Send(t.Context(), &c.ID, ModeChat, "1", SendSwitches{}, "fake", "fake", "high", reqID("1"), "hi", SendContext{})
	assert.ErrorContains(t, err, "shell_path", "a turn does not start")
}

// A chat's session is the chat's, and a subagent's under it the subagent's:
// each a principal that asks and reads data under its rules.
func TestAChatsSessionAsksAndReadsSecretData(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	assert.Equal(t, session.Chat, s.sessionFor(c.ClusterID, c.ID, false, false).Kind)
	assert.Equal(t, session.Subagent, session.Narrow(s.sessionFor(c.ClusterID, c.ID, false, false)).Kind)
}

// The monitor's session holds less than any chat's: no switch, no policy (the
// proxy reads read-only), no network, no folders, and its kind alone, which
// the boundary holds to reads. Under any policy, every write, every data read
// and every action a rule would ask about is refused.
func TestTheMonitorSessionIsReadOnlyAndAsksNobody(t *testing.T) {
	t.Parallel()

	sess := monitorSession()

	assert.Equal(t, session.Monitor, sess.Kind)
	assert.False(t, sess.Outside)
	assert.Nil(t, sess.Policy)
	assert.Nil(t, sess.Network)
	assert.Nil(t, sess.Folders)
	assert.Empty(t, grantedFolders(t, sess))

	allow := func(level permissions.AccessLevel) permissions.Rule {
		return permissions.Rule{Effect: permissions.Allow, AccessLevel: level, Principal: "*", Target: "*", Scope: "*", Service: "*", Operation: "*", Resource: "*"}
	}
	asks := allow(permissions.Read)
	asks.Effect = permissions.Ask
	for _, mode := range permissions.Modes {
		for _, level := range permissions.Levels {
			policy := permissions.Policy{Mode: mode, Rules: []permissions.Rule{asks, allow(level)}}
			got, why := policy.Authorize(permissions.Action{Principal: sess.Kind, Target: permissions.Kubernetes, Scope: "1/web",
				AccessLevel: level, Operation: "patch", Service: "apps", Resource: "deployments"})
			assert.Equal(t, permissions.Deny, got.Effect, "%s %s: %s", mode, level, why)
		}
	}
}

// A read of a chat's rules that fails after some rows were read is a failed
// read: the rules refuse.
func TestAChatsReadThatFailsPartwayAnswersNone(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	for _, q := range []string{
		`DROP TABLE permission_rules`,
		`CREATE TABLE permission_rules (id, chat_id, effect, access_level, principal, target, scope, service, operation, resource, created_at)`,
	} {
		exec(t, s.db, q)
	}
	exec(t, s.db, `INSERT INTO permission_rules VALUES ('a', ?1, 'allow', 'write', '*', 'kubernetes', '1', '*', '*', '*', 1), ('b', ?1, 'deny', 'write', '*', '*', NULL, '*', '*', '*', 2)`, string(c.ID))

	assert.Equal(t, permissions.Unread(), decidingRules(t.Context(), s.store.Stmts(), c.ID))
}

// A chat's rule is checked as an always rule is, so one Kubetail cannot apply
// is refused in the user's words and nothing is written.
func TestAChatsRuleKubetailCannotApplyIsRefused(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	rule := kubeRule("", permissions.Allow)
	rule.AccessLevel = permissions.Destructive
	_, err := s.addRule(t.Context(), c.ID, rule)
	var refusal settings.RuleRefusal
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "allows a destructive change, which always asks", string(refusal))
	assert.Zero(t, rowsIn(t, s.db, "permission_rules"))
}

// A send outside the sandbox takes no folders, so it starts though they cannot
// be read.
func TestASendOutsideTheSandboxReadsNoFolders(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	grantable(t, s)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	_, err := s.SetSandboxDisabled(t.Context(), c.ID, true)
	require.NoError(t, err)
	_, err = s.db.Write.Exec(`DROP TABLE folder_grants`)
	require.NoError(t, err)

	_, err = s.Send(t.Context(), &c.ID, ModeChat, "1", SendSwitches{SandboxDisabled: true}, "fake", "fake", "high", reqID("1"), "hi", SendContext{})
	assert.NoError(t, err)
}

// setChatMode writes chatID's stored permission mode as is, past the check a
// set makes: what an older account mode, or another build, can leave behind.
func setChatMode(t *testing.T, s *service, chatID ChatID, mode string) {
	t.Helper()
	exec(t, s.db, `UPDATE chats SET permission_mode = ? WHERE id = ?`, mode, string(chatID))
}

// setAccountMode writes an account's stored mode as is, past the check a set
// makes: auto, which no set takes, can be stored from before.
func setAccountMode(t *testing.T, s *service, target permissions.Target, account string, mode permissions.Mode) {
	t.Helper()
	exec(t, s.db, `INSERT INTO permission_modes (target, account, mode, created_at, updated_at) VALUES (?, ?, ?, 0, 0)
	ON CONFLICT (target, account) DO UPDATE SET mode = excluded.mode`, string(target), account, string(mode))
}

// A chat's mode is read at each decision, so a set reaches a running turn's
// next action, and it caps every account the chat acts on, another target's
// included.
func TestAChatsPermissionModeIsReadAtEachDecision(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	setAccountMode(t, s, permissions.AWS, "123456789012", permissions.ModeAuto)
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)
	require.Equal(t, permissions.ModeManual, sess.Policy(ctx, permissions.Kubernetes, "1").Mode)

	_, err := s.SetPermissionMode(ctx, c.ID, permissions.ModeReadOnly)
	require.NoError(t, err)

	assert.Equal(t, permissions.ModeReadOnly, sess.Policy(ctx, permissions.Kubernetes, "1").Mode)
	assert.Equal(t, permissions.ModeReadOnly, sess.Policy(ctx, permissions.AWS, "123456789012").Mode)
	got, _ := sess.Policy(ctx, permissions.Kubernetes, "1").Authorize(permissions.Action{Principal: permissions.Chat, Target: permissions.Kubernetes,
		AccessLevel: permissions.Write, Scope: "1/web", AccountName: "ctx-1", Operation: "patch", Resource: "deployments"})
	assert.Equal(t, permissions.Deny, got.Effect)

	setChatMode(t, s, c.ID, string(permissions.ModeAuto))
	assert.Equal(t, permissions.ModeAuto, sess.Policy(ctx, permissions.Kubernetes, "1").Mode)
	assert.Equal(t, permissions.ModeAuto, sess.Policy(ctx, permissions.AWS, "123456789012").Mode)
}

// A decision on a cloud account reads the chat's mode, the account's and the
// rules from one snapshot, so it never pairs a chat mode from before a write
// with an account mode from after another. With the chat at auto and the
// account read-only, the chat going read-only and then the account going auto
// between the two reads leave read-only in effect throughout; reads apart
// would answer auto.
func TestAPolicyIsReadFromOneSnapshot(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	setChatMode(t, s, c.ID, string(permissions.ModeAuto))
	require.NoError(t, s.settings.SetMode(ctx, permissions.AWS, "123456789012", permissions.ModeReadOnly))
	s.betweenPolicyReads = func() {
		s.betweenPolicyReads = nil
		_, err := s.SetPermissionMode(ctx, c.ID, permissions.ModeReadOnly)
		require.NoError(t, err)
		setAccountMode(t, s, permissions.AWS, "123456789012", permissions.ModeAuto)
	}

	assert.Equal(t, permissions.ModeReadOnly, s.policyFor(ctx, c.ID, permissions.AWS, "123456789012").Mode)
	assert.Nil(t, s.betweenPolicyReads, "the writes ran between the reads")
}

// A policy whose read cannot begin, as under a context already cancelled,
// decides as read-only with its rules unread, so it refuses even a data read
// the stored policy would allow.
func TestAPolicyWhoseReadCannotBeginRefuses(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	setChatMode(t, s, c.ID, string(permissions.ModeAuto))
	read := permissions.Action{Principal: permissions.Chat, Target: permissions.Kubernetes, AccessLevel: permissions.DataRead,
		Scope: "1/web", AccountName: "ctx-1", Operation: "get", Resource: "secrets"}
	v, _ := s.policyFor(t.Context(), c.ID, permissions.Kubernetes, "1").Authorize(read)
	require.Equal(t, permissions.Allow, v.Effect, "the stored policy allows it")

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	p := s.policyFor(cancelled, c.ID, permissions.Kubernetes, "1")

	assert.Equal(t, permissions.Policy{Mode: permissions.ModeReadOnly, Rules: permissions.Unread()}, p)
	v, _ = p.Authorize(read)
	assert.Equal(t, permissions.Deny, v.Effect)
}

// A chat's mode that cannot be read, or a chat that is gone, decides as
// read-only.
func TestAChatsPermissionModeThatCannotBeReadIsReadOnly(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	gone := s.sessionFor("1", ChatID(appdb.NewID()), false, false)
	assert.Equal(t, permissions.ModeReadOnly, gone.Policy(t.Context(), permissions.Kubernetes, "1").Mode, "a chat that is gone")

	broken := startServiceOn(t, swapped(map[stmtID]string{stmtSelectChat: `SELECT 1, 2`}))
	c := seedChat(t, broken.db, aChat("1", time.Now()))
	p := broken.sessionFor(c.ClusterID, c.ID, false, false).Policy(t.Context(), permissions.Kubernetes, "1")
	assert.Equal(t, permissions.ModeReadOnly, p.Mode, "a read that fails")
}

// A set writes the chat's mode and pings the list, leaving updated_at alone.
// Nothing caps it: a chat on a read-only cluster takes manual. It refuses auto,
// which nothing sets yet, a mode Kubetail lacks, the empty string included, and
// a chat that is gone, writing nothing.
func TestSetPermissionMode_HasNoCeilingAndRefusesAuto(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC()))
	setChatMode(t, s, c.ID, string(permissions.ModeReadOnly))
	require.NoError(t, s.settings.SetMode(ctx, permissions.Kubernetes, "1", permissions.ModeReadOnly))
	w, err := s.WatchCollection(ctx)
	require.NoError(t, err)
	require.Len(t, collectChatSnapshot(t, w.Frames), 1)

	set, err := s.SetPermissionMode(ctx, c.ID, permissions.ModeManual)
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeManual, set.PermissionMode)
	assert.Equal(t, c.UpdatedAt, set.UpdatedAt)
	f := testutil.Recv(t, w.Frames, "the set")
	assert.Equal(t, permissions.ModeManual, f.Chat.PermissionMode)
	assert.Equal(t, permissions.ModeManual, s.policyFor(ctx, c.ID, permissions.Kubernetes, "1").Mode)

	for _, mode := range []permissions.Mode{permissions.ModeAuto, "", "bogus"} {
		_, err = s.SetPermissionMode(ctx, c.ID, mode)
		assert.ErrorIs(t, err, ErrBadRequest, "%q", mode)
	}
	_, err = s.SetPermissionMode(ctx, ChatID(appdb.NewID()), permissions.ModeReadOnly)
	assert.ErrorIs(t, err, ErrChatGone)
	stored, _, err := s.Get(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeManual, stored.PermissionMode, "nothing written")
}

// A set whose write fails writes nothing.
func TestAPermissionModeSetThatCannotWriteWritesNothing(t *testing.T) {
	t.Parallel()

	for name, table := range map[string][]sqlstmt.Statement{
		"the write fails": swapped(map[stmtID]string{stmtSetPermissionMode: `UPDATE chats SET permission_mode = ? WHERE id = ? AND json('x') RETURNING ` + chatColumns}),
		"the row is gone": swapped(map[stmtID]string{stmtSetPermissionMode: `UPDATE chats SET permission_mode = ? WHERE id = ? AND 0 RETURNING ` + chatColumns}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := startServiceOn(t, table)
			c := seedChat(t, s.db, aChat("1", time.Now()))

			_, err := s.SetPermissionMode(t.Context(), c.ID, permissions.ModeReadOnly)

			assert.Error(t, err)
			var mode string
			require.NoError(t, s.db.Read.QueryRow(`SELECT permission_mode FROM chats WHERE id = ?`, string(c.ID)).Scan(&mode))
			assert.Equal(t, string(permissions.ModeManual), mode)
		})
	}
}

// A stored mode Kubetail cannot use, the empty string included, is served and
// decided as read-only, so a bad value never loosens a decision.
func TestAPermissionModeKubetailCannotUseIsReadOnly(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"", "bogus"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			s := newTestService(t)
			c := seedChat(t, s.db, aChat("1", time.Now()))
			setChatMode(t, s, c.ID, mode)

			stored, _, err := s.Get(t.Context(), c.ID)
			require.NoError(t, err)
			assert.Equal(t, permissions.ModeReadOnly, stored.PermissionMode)
			assert.Equal(t, permissions.ModeReadOnly, s.policyFor(t.Context(), c.ID, permissions.Kubernetes, "1").Mode)
		})
	}
}

// A chat's action on its cluster is decided under the chat's mode alone: a
// cluster account's mode is where a new chat starts, never a ceiling.
func TestReadPolicy_ChatModeLooserThanClusterDecides(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	setChatMode(t, s, c.ID, string(permissions.ModeManual))
	require.NoError(t, s.settings.SetMode(ctx, permissions.Kubernetes, "1", permissions.ModeReadOnly))
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)

	assert.Equal(t, permissions.ModeManual, sess.Policy(ctx, permissions.Kubernetes, "1").Mode)
	assert.Equal(t, permissions.ModeManual, session.Narrow(sess).Policy(ctx, permissions.Kubernetes, "1").Mode, "a subagent's too")
}

// A cloud account's mode still caps every chat: with an AWS account at
// read-only, a chat at auto is refused an AWS write.
func TestReadPolicy_CloudAccountModeStillCaps(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	setChatMode(t, s, c.ID, string(permissions.ModeAuto))
	setAccountMode(t, s, permissions.AWS, "*", permissions.ModeAuto)
	require.NoError(t, s.settings.SetMode(ctx, permissions.AWS, "123456789012", permissions.ModeReadOnly))
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)

	p := sess.Policy(ctx, permissions.AWS, "123456789012")
	assert.Equal(t, permissions.ModeReadOnly, p.Mode)
	got, _ := p.Authorize(permissions.Action{Principal: permissions.Chat, Target: permissions.AWS, AccessLevel: permissions.Write,
		Scope: "123456789012/us-east-1", AccountName: "123456789012", Service: "s3", Operation: "PutObject", Resource: "bucket"})
	assert.Equal(t, permissions.Deny, got.Effect)
	assert.Equal(t, permissions.ModeAuto, sess.Policy(ctx, permissions.AWS, "210987654321").Mode, "an account at auto leaves the chat's")
}

// A cluster's mode in Settings is a default for new chats: setting it changes
// neither an existing chat's stored mode nor the decisions its running work
// makes.
func TestSettingsModeChangeReachesNoExistingChat(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)
	write := permissions.Action{Principal: permissions.Chat, Target: permissions.Kubernetes, AccessLevel: permissions.Write,
		Scope: "1/web", AccountName: "ctx-1", Operation: "patch", Resource: "deployments"}

	for _, account := range []string{"1", "*"} {
		require.NoError(t, s.settings.SetMode(ctx, permissions.Kubernetes, account, permissions.ModeReadOnly))
	}

	stored, _, err := s.Get(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeManual, stored.PermissionMode)
	p := sess.Policy(ctx, permissions.Kubernetes, "1")
	assert.Equal(t, permissions.ModeManual, p.Mode)
	got, _ := p.Authorize(write)
	assert.Equal(t, permissions.Ask, got.Effect, "a write still asks")
}

// A mode change reaches running work at its next decision: the turn's session
// and its subagent's, which background work runs under too, read the chat's
// mode at each action. Read-only refuses the next write, and auto runs it
// without asking.
func TestModeChangeReachesRunningWork(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	turn := s.sessionFor(c.ClusterID, c.ID, false, false)
	subagent := session.Narrow(turn)
	write := permissions.Action{Principal: permissions.Chat, Target: permissions.Kubernetes, AccessLevel: permissions.Write,
		Scope: "1/web", AccountName: "ctx-1", Operation: "patch", Resource: "deployments"}
	next := func(sess session.Session) permissions.Effect {
		v, _ := sess.Policy(ctx, permissions.Kubernetes, "1").Authorize(write)
		return v.Effect
	}
	require.Equal(t, permissions.Ask, next(turn), "manual asks")
	require.Equal(t, permissions.Ask, next(subagent))

	_, err := s.SetPermissionMode(ctx, c.ID, permissions.ModeReadOnly)
	require.NoError(t, err)
	assert.Equal(t, permissions.Deny, next(turn))
	assert.Equal(t, permissions.Deny, next(subagent))

	setChatMode(t, s, c.ID, string(permissions.ModeAuto))
	assert.Equal(t, permissions.Allow, next(turn))
	assert.Equal(t, permissions.Allow, next(subagent))
}
