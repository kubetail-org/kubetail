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

package foldergrants

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/amorey/gobus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/session"
)

// fakeCheck refuses a new grant of a folder in fresh and a stored one of a
// folder in stored, and fails every check with err when it is set.
type fakeCheck struct {
	fresh, stored map[string]bool
	err           error
}

func (c *fakeCheck) CheckFolder(_ context.Context, path string, _ foldercheck.Access) error {
	return c.answer(c.fresh, path)
}

func (c *fakeCheck) CheckStoredFolder(_ context.Context, path string, _ foldercheck.Access) error {
	return c.answer(c.stored, path)
}

func (c *fakeCheck) answer(refused map[string]bool, path string) error {
	if c.err != nil {
		return c.err
	}
	if refused[path] {
		return foldercheck.Refusal{Rule: foldercheck.RuleNever, Reason: "refused: " + path}
	}
	return nil
}

// newService is a service over a fresh app.db holding cluster 1, on a machine
// with a sandbox, checked by check.
func newService(t *testing.T, check *fakeCheck) (*Service, *appdb.DB) {
	t.Helper()
	db := appdbtest.Open(t)
	exec(t, db, `INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES ('1', 'kubeconfig', 'ctx', 0, 0)`)
	s, err := New(db, check, true)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return s, db
}

// exec runs q on db's writer.
func exec(t *testing.T, db *appdb.DB, q string, args ...any) {
	t.Helper()
	_, err := db.Write.Exec(q, args...)
	require.NoError(t, err)
}

// seedChat writes a chats row on cluster 1 and answers its id.
func seedChat(t *testing.T, db *appdb.DB) apimeta.ChatID {
	t.Helper()
	id := appdb.NewID()
	exec(t, db, `INSERT INTO chats (id, cluster_id, mode, created_at, updated_at) VALUES (?, '1', 'chat', 0, 0)`, id)
	return apimeta.ChatID(id)
}

// seedGrant writes a folder_grants row as given, unchecked: chatID "" is an
// always one.
func seedGrant(t *testing.T, db *appdb.DB, chatID apimeta.ChatID, id, folder string, access foldercheck.Access) {
	t.Helper()
	exec(t, db, `INSERT INTO folder_grants (id, chat_id, folder, access, created_at) VALUES (?, nullif(?, ''), ?, ?, ?)`,
		id, string(chatID), folder, string(access), time.Now().UnixMilli())
}

// list is s.List, which must read.
func list(t *testing.T, s *Service, chatID apimeta.ChatID) []Grant {
	t.Helper()
	grants, err := s.List(t.Context(), chatID)
	require.NoError(t, err)
	return grants
}

// forRun is s.ForRun, which must read.
func forRun(t *testing.T, s *Service, chatID apimeta.ChatID) []session.Folder {
	t.Helper()
	folders, err := s.ForRun(t.Context(), chatID)
	require.NoError(t, err)
	return folders
}

// rowsIn is how many folder_grants rows db holds.
func rowsIn(t *testing.T, db *appdb.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.Read.QueryRow(`SELECT COUNT(*) FROM folder_grants`).Scan(&n))
	return n
}

// A run of a chat reads the chat's grants, then the always ones; a run with no
// chat, the always ones alone. Each place lists its own.
func TestARunReadsTheChatsGrantsThenTheAlwaysOnes(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	ctx := t.Context()
	c := seedChat(t, db)
	_, err := s.Grant(ctx, "", "/srv/svc", foldercheck.Write)
	require.NoError(t, err)
	_, err = s.Grant(ctx, c, "/srv/code", foldercheck.Read)
	require.NoError(t, err)

	assert.Equal(t, []session.Folder{{Path: "/srv/svc", Access: foldercheck.Write}}, forRun(t, s, ""))
	assert.Equal(t, []session.Folder{{Path: "/srv/code", Access: foldercheck.Read}, {Path: "/srv/svc", Access: foldercheck.Write}}, forRun(t, s, c))

	always, chat := list(t, s, ""), list(t, s, c)
	require.Len(t, always, 1)
	require.Len(t, chat, 1)
	assert.Equal(t, Grant{ID: always[0].ID, Path: "/srv/svc", Access: foldercheck.Write}, always[0])
	assert.Equal(t, Grant{ID: chat[0].ID, Path: "/srv/code", Access: foldercheck.Read}, chat[0])
	assert.Empty(t, list(t, s, apimeta.ChatID(appdb.NewID())), "a chat that is gone holds none")
}

// A grant answers the grant it wrote. A folder granted again in the same
// place keeps its grant's id and changes its access; a chat's grant and an
// always one of one folder are two.
func TestAGrantInTheSamePlaceChangesItsAccess(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c := seedChat(t, db)

	for _, place := range []apimeta.ChatID{c, ""} {
		first, err := s.Grant(t.Context(), place, "/srv/svc", foldercheck.Read)
		require.NoError(t, err)
		assert.Equal(t, []Grant{first}, list(t, s, place), "%q: the grant written", place)
		again, err := s.Grant(t.Context(), place, "/srv/svc", foldercheck.Write)
		require.NoError(t, err)
		assert.Equal(t, Grant{ID: first.ID, Path: "/srv/svc", Access: foldercheck.Write}, again, "%q: the first id, read-write", place)
		assert.Equal(t, []Grant{again}, list(t, s, place), "%q: one grant", place)
	}
	assert.Equal(t, 2, rowsIn(t, db))
}

// Two grants of one folder at once, in one place, leave one grant: each is an
// upsert on the folder.
func TestConcurrentGrantsOfOneFolderLeaveOne(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c := seedChat(t, db)
	for _, place := range []apimeta.ChatID{c, ""} {
		var wg sync.WaitGroup
		for i := range 8 {
			access := []foldercheck.Access{foldercheck.Read, foldercheck.Write}[i%2]
			wg.Go(func() {
				_, err := s.Grant(t.Context(), place, "/srv/svc", access)
				assert.NoError(t, err)
			})
		}
		wg.Wait()
	}
	assert.Len(t, list(t, s, ""), 1)
	assert.Len(t, list(t, s, c), 1)
}

// A grant is checked before it is written: one its check refuses answers the
// refusal and writes nothing, and one whose check cannot read writes nothing
// either.
func TestAGrantThatFailsItsCheckIsNotWritten(t *testing.T) {
	t.Parallel()
	check := &fakeCheck{fresh: map[string]bool{"/srv/secret": true}}
	s, db := newService(t, check)
	c := seedChat(t, db)

	for _, place := range []apimeta.ChatID{c, ""} {
		var refusal foldercheck.Refusal
		_, err := s.Grant(t.Context(), place, "/srv/secret", foldercheck.Read)
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, foldercheck.RuleNever, refusal.Rule)
	}
	check.err = errors.New("the PATH could not be read")
	_, err := s.Grant(t.Context(), "", "/srv/code", foldercheck.Read)
	assert.ErrorIs(t, err, check.err)
	assert.Zero(t, rowsIn(t, db))
}

// A stored grant is checked again wherever it is read: it is listed with its
// refusal, and no run takes it.
func TestARunTakesNoGrantThatFailsItsCheckNow(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{stored: map[string]bool{"/srv/moved": true}})
	c := seedChat(t, db)
	seedGrant(t, db, c, "chat", "/srv/moved", foldercheck.Write)
	seedGrant(t, db, "", "always", "/srv/code", foldercheck.Read)

	chat := list(t, s, c)
	require.Len(t, chat, 1)
	assert.Equal(t, "refused: /srv/moved", chat[0].Refusal)
	assert.Empty(t, list(t, s, "")[0].Refusal)
	assert.Equal(t, []session.Folder{{Path: "/srv/code", Access: foldercheck.Read}}, forRun(t, s, c))

	stored, err := s.Stored(t.Context(), c)
	require.NoError(t, err)
	assert.Len(t, stored, 2, "Stored reads unchecked")
}

// With no sandbox to confine a run no grant applies, and none is listed.
func TestNoGrantAppliesWithoutASandbox(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	seedGrant(t, db, "", "always", "/srv/code", foldercheck.Read)
	s, err := New(db, &fakeCheck{}, false)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })

	assert.Empty(t, forRun(t, s, ""))
	assert.Empty(t, list(t, s, ""))
}

// A grant for a chat that is gone is refused and writes nothing, and a chat's
// grants go with the chat.
func TestAGrantForAChatThatIsGoneIsRefused(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	_, err := s.Grant(t.Context(), apimeta.ChatID(appdb.NewID()), "/srv/code", foldercheck.Read)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.Zero(t, rowsIn(t, db))

	c := seedChat(t, db)
	_, err = s.Grant(t.Context(), c, "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	exec(t, db, `DELETE FROM chats WHERE id = ?`, string(c))
	assert.Zero(t, rowsIn(t, db), "the grant goes with the chat")
}

// A grant is revoked only in its own place: a chat's never through the always
// grants or another chat, and an always one never through a chat.
func TestAGrantIsRevokedOnlyInItsPlace(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c, other := seedChat(t, db), seedChat(t, db)
	seedGrant(t, db, c, "chat", "/srv/code", foldercheck.Read)
	seedGrant(t, db, "", "always", "/srv/svc", foldercheck.Write)

	assert.ErrorIs(t, s.Revoke(t.Context(), "", "chat"), ErrNotFound)
	assert.ErrorIs(t, s.Revoke(t.Context(), other, "chat"), ErrNotFound)
	assert.ErrorIs(t, s.Revoke(t.Context(), c, "always"), ErrNotFound)
	assert.Equal(t, 2, rowsIn(t, db))

	require.NoError(t, s.Revoke(t.Context(), c, "chat"))
	require.NoError(t, s.Revoke(t.Context(), "", "always"))
	assert.Zero(t, rowsIn(t, db))
	assert.ErrorIs(t, s.Revoke(t.Context(), "", "always"), ErrNotFound)
}

// A read that fails is an error wherever the grants are read, never an empty
// list, and so is a check whose read fails: a failed read must not look like
// a list of refused grants.
func TestAReadThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	check := &fakeCheck{}
	s, db := newService(t, check)
	c := seedChat(t, db)
	seedGrant(t, db, "", "always", "/srv/code", foldercheck.Read)

	check.err = errors.New("the PATH could not be read")
	for _, chatID := range []apimeta.ChatID{"", c} {
		_, err := s.ForRun(t.Context(), chatID)
		assert.ErrorIs(t, err, check.err)
	}
	_, err := s.List(t.Context(), "")
	assert.ErrorIs(t, err, check.err)

	check.err = nil
	exec(t, db, `DROP TABLE folder_grants`)
	for _, chatID := range []apimeta.ChatID{"", c} {
		_, err := s.ForRun(t.Context(), chatID)
		assert.ErrorContains(t, err, "folder_grants")
		_, err = s.List(t.Context(), chatID)
		assert.ErrorContains(t, err, "folder_grants")
	}
	assert.Error(t, s.Revoke(t.Context(), "", "always"))
	_, err = s.Grant(t.Context(), "", "/srv/code", foldercheck.Read)
	assert.Error(t, err)
}

// A read that fails after some rows were read answers none.
func TestAReadThatFailsPartwayAnswersNone(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c := seedChat(t, db)
	for _, q := range []string{
		`DROP TABLE folder_grants`,
		`CREATE TABLE folder_grants (id, chat_id, folder, access, created_at)`,
	} {
		exec(t, db, q)
	}
	exec(t, db, `INSERT INTO folder_grants VALUES ('a', ?1, '/srv/code', 'read', 1), ('b', ?1, NULL, 'read', 2)`, string(c))

	folders, err := s.ForRun(t.Context(), c)
	assert.ErrorContains(t, err, "scan folder grant")
	assert.Nil(t, folders)
}

// Each grant or revoke pings its place's key once it commits, which a watch of
// that chat, or of the always grants, hears; a refused one pings nothing.
func TestEachWritePingsItsPlacesKey(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{fresh: map[string]bool{"/srv/secret": true}})
	ctx := t.Context()
	c, other := seedChat(t, db), seedChat(t, db)
	chatRx, alwaysRx := s.ListenForChanges(c), s.ListenForChanges("")
	t.Cleanup(chatRx.Close)
	t.Cleanup(alwaysRx.Close)
	pinged := func(rx ChangeNotifications, what string) {
		t.Helper()
		_, err := rx.TryRecv()
		require.NoError(t, err, what)
	}
	quiet := func(rx ChangeNotifications, what string) {
		t.Helper()
		_, err := rx.TryRecv()
		require.ErrorIs(t, err, gobus.ErrEmpty, what)
	}

	_, err := s.Grant(ctx, c, "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	pinged(chatRx, "the chat's grant")
	quiet(alwaysRx, "the chat's grant, to a watch of the always ones")
	require.NoError(t, s.Revoke(ctx, c, list(t, s, c)[0].ID))
	pinged(chatRx, "the chat's grant revoked")

	_, err = s.Grant(ctx, "", "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	pinged(chatRx, "an always grant, to a chat's watch")
	pinged(alwaysRx, "an always grant")
	require.NoError(t, s.Revoke(ctx, "", list(t, s, "")[0].ID))
	pinged(alwaysRx, "an always grant revoked")
	pinged(chatRx, "an always grant revoked, to a chat's watch")

	_, err = s.Grant(ctx, other, "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	quiet(chatRx, "another chat's grant")
	_, err = s.Grant(ctx, c, "/srv/secret", foldercheck.Read)
	require.Error(t, err)
	require.ErrorIs(t, s.Revoke(ctx, c, "gone"), ErrNotFound)
	_, err = s.Grant(ctx, apimeta.ChatID(appdb.NewID()), "/srv/code", foldercheck.Read)
	require.ErrorIs(t, err, ErrNotFound)
	quiet(chatRx, "a refused write")
	quiet(alwaysRx, "a refused write")
}

// A write that fails reaches its caller, and pings nothing.
func TestAWriteThatFailsReachesTheCaller(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	seedGrant(t, db, "", "always", "/srv/code", foldercheck.Read)
	for _, q := range []string{
		`CREATE TRIGGER refuse_grant_write BEFORE INSERT ON folder_grants BEGIN SELECT RAISE(ABORT, 'refused'); END`,
		`CREATE TRIGGER refuse_grant_delete BEFORE DELETE ON folder_grants BEGIN SELECT RAISE(ABORT, 'refused'); END`,
	} {
		exec(t, db, q)
	}
	rx := s.ListenForChanges("")
	t.Cleanup(rx.Close)

	_, err := s.Grant(t.Context(), "", "/srv/data", foldercheck.Write)
	assert.ErrorContains(t, err, "refused")
	assert.ErrorContains(t, s.Revoke(t.Context(), "", "always"), "refused")
	_, err = rx.TryRecv()
	assert.ErrorIs(t, err, gobus.ErrEmpty)
}

// A Reader inside another service's write transaction sees what that
// transaction wrote before it commits.
func TestAReaderSeesItsTransactionsWrites(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c := seedChat(t, db)
	seedGrant(t, db, "", "always", "/srv/svc", foldercheck.Write)

	tx, err := db.Write.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck // a test transaction, never committed
	_, err = tx.Exec(`INSERT INTO folder_grants (id, chat_id, folder, access, created_at) VALUES ('chat', ?, '/srv/code', 'read', 1)`, string(c))
	require.NoError(t, err)

	stored, err := s.StoredIn(t.Context(), tx, c)
	require.NoError(t, err)
	assert.Equal(t, []Grant{
		{ID: "chat", Path: "/srv/code", Access: foldercheck.Read},
		{ID: "always", Path: "/srv/svc", Access: foldercheck.Write},
	}, stored)
}

func TestNewFailsWithoutTheTable(t *testing.T) {
	db := appdbtest.Open(t)
	exec(t, db, `DROP TABLE folder_grants`)
	_, err := New(db, &fakeCheck{}, true)
	assert.ErrorContains(t, err, "prepare folder grant statements")
}

// The login shell reads each always read-only grant that overlaps no write
// grant, always or any chat's, either way round and compared as files: a run
// that can write beside it could rewrite what the shell runs.
func TestStartupFoldersAreTheReadGrantsNoWriteGrantOverlaps(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	ctx := t.Context()
	base := t.TempDir()
	dir := func(name string) string {
		p := filepath.Join(base, name)
		require.NoError(t, os.MkdirAll(p, 0o700))
		return p
	}
	scripts, shared, lib, notes := dir("scripts"), dir("shared"), dir("code/lib"), dir("notes")
	for _, read := range []string{scripts, shared, lib, notes} {
		_, err := s.Grant(ctx, "", read, foldercheck.Read)
		require.NoError(t, err)
	}
	_, err := s.Grant(ctx, "", dir("code"), foldercheck.Write)
	require.NoError(t, err)
	c := seedChat(t, db)
	seedGrant(t, db, c, "w1", dir("shared/sub"), foldercheck.Write)
	seedGrant(t, db, c, "w2", dir("other"), foldercheck.Write)
	seedGrant(t, db, c, "r1", dir("chat-read"), foldercheck.Read)

	got, err := StartupFolders(ctx, db)

	require.NoError(t, err)
	assert.Equal(t, []string{scripts, notes}, got)

	exec(t, db, `DROP TABLE folder_grants`)
	_, err = StartupFolders(ctx, db)
	assert.Error(t, err, "a read that fails is an error, not an empty list")
}
