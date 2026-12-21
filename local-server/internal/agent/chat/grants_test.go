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

// A session's policy is the mode of the action's account, read live, and the
// chat's rules then the always rules.
func TestASessionReadsItsAccountsModeAndRules(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	withSettingsOnItsDB(t, s)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)
	k8s := permissions.Kubernetes

	assert.Equal(t, permissions.ModeManual, sess.Policy(ctx, k8s, "dev").Mode)
	require.NoError(t, s.settings.SetMode(ctx, k8s, "*", permissions.ModeAuto))
	assert.Equal(t, permissions.ModeAuto, sess.Policy(ctx, k8s, "dev").Mode, "a mode changed in Settings reaches the next write")
	require.NoError(t, s.settings.SetMode(ctx, k8s, "prod", permissions.ModeReadOnly))
	assert.Equal(t, permissions.ModeReadOnly, sess.Policy(ctx, k8s, "prod").Mode)
	assert.Equal(t, permissions.ModeAuto, sess.Policy(ctx, k8s, "dev").Mode)
	assert.Equal(t, permissions.ModeManual, sess.Policy(ctx, permissions.AWS, "123456789012").Mode, "another target's account has its own")
	require.NoError(t, s.settings.SetMode(ctx, permissions.AWS, "123456789012", permissions.ModeAuto))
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

// A policy whose mode or rules cannot be read is read-only and refuses every
// write and data read.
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

	p := s.sessionFor(c.ClusterID, c.ID, false, false).Policy(t.Context(), permissions.Kubernetes, "dev")
	assert.Equal(t, permissions.ModeReadOnly, p.Mode)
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

// A chat's action is decided under the stricter of the chat's mode and its
// account's, each read live: a stored mode looser than the account's, or one
// Kubetail cannot use, the empty string included, never loosens it, and a
// chat whose mode is NULL follows its cluster, deciding under the account's
// alone.
func TestChatPermissionMode_NeverLoosensTheAccountMode(t *testing.T) {
	t.Parallel()

	// follows leaves the seeded chat's mode NULL.
	const follows = "NULL"
	ro, manual, auto := permissions.ModeReadOnly, permissions.ModeManual, permissions.ModeAuto
	for _, tc := range []struct {
		account permissions.Mode
		chat    string
		want    permissions.Mode
	}{
		{manual, follows, manual},
		{auto, follows, auto},
		{auto, "", ro},
		{manual, "auto", manual},
		{ro, "auto", ro},
		{ro, "manual", ro},
		{auto, "manual", manual},
		{auto, "read-only", ro},
		{manual, "read-only", ro},
		{auto, "bogus", ro},
	} {
		t.Run(string(tc.account)+"/"+tc.chat, func(t *testing.T) {
			t.Parallel()

			s := newTestService(t)
			ctx := t.Context()
			c := seedChat(t, s.db, aChat("1", time.Now()))
			require.NoError(t, s.settings.SetMode(ctx, permissions.Kubernetes, "1", tc.account))
			if tc.chat != follows {
				setChatMode(t, s, c.ID, tc.chat)
			}
			sess := s.sessionFor(c.ClusterID, c.ID, false, false)

			assert.Equal(t, tc.want, sess.Policy(ctx, permissions.Kubernetes, "1").Mode)
			assert.Equal(t, tc.want, session.Narrow(sess).Policy(ctx, permissions.Kubernetes, "1").Mode, "a subagent's too")
		})
	}
}

// A chat's mode is read at each decision, so a set reaches a running turn's
// next action, and it caps every account the chat acts on, another target's
// included.
func TestAChatsPermissionModeIsReadAtEachDecision(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	require.NoError(t, s.settings.SetMode(ctx, permissions.AWS, "123456789012", permissions.ModeAuto))
	sess := s.sessionFor(c.ClusterID, c.ID, false, false)
	require.Equal(t, permissions.ModeManual, sess.Policy(ctx, permissions.Kubernetes, "1").Mode)

	_, err := s.SetPermissionMode(ctx, c.ID, permissions.ModeReadOnly)
	require.NoError(t, err)

	assert.Equal(t, permissions.ModeReadOnly, sess.Policy(ctx, permissions.Kubernetes, "1").Mode)
	assert.Equal(t, permissions.ModeReadOnly, sess.Policy(ctx, permissions.AWS, "123456789012").Mode)
	got, _ := sess.Policy(ctx, permissions.Kubernetes, "1").Authorize(permissions.Action{Principal: permissions.Chat, Target: permissions.Kubernetes,
		AccessLevel: permissions.Write, Scope: "1/web", AccountName: "ctx-1", Operation: "patch", Resource: "deployments"})
	assert.Equal(t, permissions.Deny, got.Effect)

	_, err = s.SetPermissionMode(ctx, c.ID, "")
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeManual, sess.Policy(ctx, permissions.Kubernetes, "1").Mode, "cleared, the chat follows its cluster")
}

// A decision reads the account's mode, the chat's and the rules from one
// snapshot, so it never pairs an account mode from before a write with a chat
// mode from after another. With the account at auto and the chat read-only,
// the account going read-only and then the chat's mode clearing between the
// two reads leave read-only in effect throughout; reads apart would answer
// the account's earlier auto.
func TestAPolicyIsReadFromOneSnapshot(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	require.NoError(t, s.settings.SetMode(ctx, permissions.Kubernetes, "1", permissions.ModeAuto))
	_, err := s.SetPermissionMode(ctx, c.ID, permissions.ModeReadOnly)
	require.NoError(t, err)
	s.betweenPolicyReads = func() {
		s.betweenPolicyReads = nil
		require.NoError(t, s.settings.SetMode(ctx, permissions.Kubernetes, "1", permissions.ModeReadOnly))
		_, err := s.SetPermissionMode(ctx, c.ID, "")
		require.NoError(t, err)
	}

	assert.Equal(t, permissions.ModeReadOnly, s.policyFor(ctx, c.ID, permissions.Kubernetes, "1").Mode)
	assert.Nil(t, s.betweenPolicyReads, "the writes ran between the reads")
}

// A policy whose read cannot begin, as under a context already cancelled,
// decides as read-only with its rules unread, so it refuses even a data read
// the stored policy would allow.
func TestAPolicyWhoseReadCannotBeginRefuses(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	require.NoError(t, s.settings.SetMode(t.Context(), permissions.Kubernetes, "1", permissions.ModeAuto))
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
	require.NoError(t, s.settings.SetMode(t.Context(), permissions.Kubernetes, "*", permissions.ModeAuto))
	gone := s.sessionFor("1", ChatID(appdb.NewID()), false, false)
	assert.Equal(t, permissions.ModeReadOnly, gone.Policy(t.Context(), permissions.Kubernetes, "1").Mode, "a chat that is gone")

	broken := startServiceOn(t, swapped(map[stmtID]string{stmtSelectChat: `SELECT 1, 2`}))
	c := seedChat(t, broken.db, aChat("1", time.Now()))
	require.NoError(t, broken.settings.SetMode(t.Context(), permissions.Kubernetes, "*", permissions.ModeAuto))
	p := broken.sessionFor(c.ClusterID, c.ID, false, false).Policy(t.Context(), permissions.Kubernetes, "1")
	assert.Equal(t, permissions.ModeReadOnly, p.Mode, "a read that fails")
}

// The mode in effect is the word the composer's button shows, worked out as
// the webview's modeInEffect works it out (permission-modes.test.ts).
func TestTheModeInEffectIsTheStricterOfTheChatsAndItsClusters(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		own, cluster, want permissions.Mode
	}{
		{"", permissions.ModeReadOnly, permissions.ModeReadOnly},
		{"", permissions.ModeManual, permissions.ModeManual},
		{permissions.ModeReadOnly, permissions.ModeManual, permissions.ModeReadOnly},
		{permissions.ModeAuto, permissions.ModeManual, permissions.ModeManual},
	} {
		assert.Equal(t, tc.want, modeInEffect(tc.own, tc.cluster), "%q under %q", tc.own, tc.cluster)
	}

	s := newTestService(t)
	cluster, err := readAccountMode(t.Context(), s.store.Stmts(), permissions.Kubernetes, "1")
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeManual, cluster, "a cluster with no mode of its own takes the default")
	require.NoError(t, s.settings.SetMode(t.Context(), permissions.Kubernetes, "*", permissions.ModeReadOnly))
	cluster, err = readAccountMode(t.Context(), s.store.Stmts(), permissions.Kubernetes, "1")
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeReadOnly, cluster)

	broken := startServiceOn(t, swapped(map[stmtID]string{stmtSelectAccountModes: `SELECT ?, ?, 3`}))
	_, err = readAccountMode(t.Context(), broken.store.Stmts(), permissions.Kubernetes, "1")
	assert.Error(t, err, "rows it cannot scan")
}

// A set writes the chat's mode and pings the list, leaving updated_at alone;
// it refuses a mode looser than the cluster's account allows, one Kubetail
// lacks, and a chat that is gone, writing nothing.
func TestSetPermissionModeRefusesAModeLooserThanTheAccount(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	ctx := t.Context()
	c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC()))
	w, err := s.WatchCollection(ctx)
	require.NoError(t, err)
	require.Len(t, collectChatSnapshot(t, w.Frames), 1)

	set, err := s.SetPermissionMode(ctx, c.ID, permissions.ModeManual)
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeManual, set.PermissionMode)
	assert.Equal(t, c.UpdatedAt, set.UpdatedAt)
	f := testutil.Recv(t, w.Frames, "the set")
	assert.Equal(t, permissions.ModeManual, f.Chat.PermissionMode)

	_, err = s.SetPermissionMode(ctx, c.ID, permissions.ModeAuto)
	assert.ErrorIs(t, err, ErrPermissionModeNotAllowed, "the account is at manual")
	require.NoError(t, s.settings.SetMode(ctx, permissions.Kubernetes, "1", permissions.ModeReadOnly))
	_, err = s.SetPermissionMode(ctx, c.ID, permissions.ModeManual)
	assert.ErrorIs(t, err, ErrPermissionModeNotAllowed, "the account is read-only")
	_, err = s.SetPermissionMode(ctx, c.ID, "bogus")
	assert.ErrorIs(t, err, ErrBadRequest)
	_, err = s.SetPermissionMode(ctx, ChatID(appdb.NewID()), permissions.ModeReadOnly)
	assert.ErrorIs(t, err, ErrChatGone)
	stored, _, err := s.Get(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeManual, stored.PermissionMode, "nothing written")

	ro, err := s.SetPermissionMode(ctx, c.ID, permissions.ModeReadOnly)
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeReadOnly, ro.PermissionMode, "read-only is always allowed")
	cleared, err := s.SetPermissionMode(ctx, c.ID, "")
	require.NoError(t, err)
	assert.Empty(t, cleared.PermissionMode)
}

// A set whose account mode or write fails writes nothing.
func TestAPermissionModeSetThatCannotReadOrWriteWritesNothing(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		table []sqlstmt.Statement
		// breakDB runs before the set.
		breakDB string
	}{
		"the write fails":   {table: swapped(map[stmtID]string{stmtSetPermissionMode: `UPDATE chats SET permission_mode = ? WHERE id = ? AND json('x') RETURNING ` + chatColumns})},
		"the row is gone":   {table: swapped(map[stmtID]string{stmtSetPermissionMode: `UPDATE chats SET permission_mode = ? WHERE id = ? AND 0 RETURNING ` + chatColumns})},
		"the account fails": {table: statements, breakDB: `DROP TABLE permission_modes`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := startServiceOn(t, tc.table)
			c := seedChat(t, s.db, aChat("1", time.Now()))
			if tc.breakDB != "" {
				exec(t, s.db, tc.breakDB)
			}

			_, err := s.SetPermissionMode(t.Context(), c.ID, permissions.ModeReadOnly)

			assert.Error(t, err)
			assert.NotErrorIs(t, err, ErrPermissionModeNotAllowed)
			var mode sql.NullString
			require.NoError(t, s.db.Read.QueryRow(`SELECT permission_mode FROM chats WHERE id = ?`, string(c.ID)).Scan(&mode))
			assert.False(t, mode.Valid)
		})
	}
}

// Only a NULL mode follows the cluster: an empty string is a value Kubetail
// cannot use, served and decided as read-only.
func TestAnEmptyPermissionModeIsReadOnly(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	stored, _, err := s.Get(t.Context(), c.ID)
	require.NoError(t, err)
	require.Empty(t, stored.PermissionMode, "NULL follows the cluster")

	setChatMode(t, s, c.ID, "")

	stored, _, err = s.Get(t.Context(), c.ID)
	require.NoError(t, err)
	assert.Equal(t, permissions.ModeReadOnly, stored.PermissionMode)
}
