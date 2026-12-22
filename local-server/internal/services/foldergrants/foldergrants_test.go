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
	"sync"
	"testing"
	"time"

	"github.com/amorey/gobus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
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

// every is every cluster's grants; cluster1 and cluster2 are each cluster's.
var (
	every    = Place{}
	cluster1 = Place{ClusterID: "1"}
	cluster2 = Place{ClusterID: "2"}
)

// inChat is chatID's place.
func inChat(chatID apimeta.ChatID) Place { return Place{ChatID: chatID} }

// newService is a service over a fresh app.db holding clusters 1 and 2, on a
// machine with a sandbox, checked by check.
func newService(t *testing.T, check *fakeCheck) (*Service, *appdb.DB) {
	t.Helper()
	db := appdbtest.Open(t)
	exec(t, db, `INSERT INTO clusters (id, source, source_key, created_at, updated_at) VALUES ('1', 'kubeconfig', 'ctx', 0, 0), ('2', 'kubeconfig', 'ctx2', 0, 0)`)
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
	exec(t, db, `INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES (?, '1', 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`, id)
	return apimeta.ChatID(id)
}

// seedGrant writes a folder_grants row in place as given, unchecked.
func seedGrant(t *testing.T, db *appdb.DB, place Place, id, folder string, access foldercheck.Access) {
	t.Helper()
	exec(t, db, `INSERT INTO folder_grants (id, chat_id, cluster_id, folder, access, created_at) VALUES (?, nullif(?, ''), nullif(?, ''), ?, ?, ?)`,
		id, string(place.ChatID), string(place.ClusterID), folder, string(access), time.Now().UnixMilli())
}

// list is s.List, which must read.
func list(t *testing.T, s *Service, place Place) []Grant {
	t.Helper()
	grants, err := s.List(t.Context(), place)
	require.NoError(t, err)
	return grants
}

// forRun is s.ForRun, which must read.
func forRun(t *testing.T, s *Service, clusterID apimeta.ClusterID, chatID apimeta.ChatID) []session.Folder {
	t.Helper()
	folders, err := s.ForRun(t.Context(), clusterID, chatID)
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

// A run of a chat reads the chat's grants, then its cluster's, then every
// cluster's; a run with no chat skips the chat's, and one with no cluster the
// cluster's. Another cluster's grants reach none of them. Each place lists its
// own.
func TestARunReadsTheChatsGrantsThenTheClustersThenEveryClusters(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	ctx := t.Context()
	c := seedChat(t, db)
	granted := []struct {
		place  Place
		path   string
		access foldercheck.Access
	}{
		{every, "/srv/svc", foldercheck.Write},
		{cluster1, "/srv/prod", foldercheck.Read},
		{cluster2, "/srv/staging", foldercheck.Write},
		{inChat(c), "/srv/code", foldercheck.Read},
	}
	for _, g := range granted {
		_, err := s.Grant(ctx, g.place, g.path, g.access)
		require.NoError(t, err)
	}

	svc := session.Folder{Path: "/srv/svc", Access: foldercheck.Write}
	prod := session.Folder{Path: "/srv/prod", Access: foldercheck.Read}
	code := session.Folder{Path: "/srv/code", Access: foldercheck.Read}
	assert.Equal(t, []session.Folder{svc}, forRun(t, s, "", ""), "no chat, no cluster")
	assert.Equal(t, []session.Folder{prod, svc}, forRun(t, s, "1", ""), "a run on cluster 1 with no chat")
	assert.Equal(t, []session.Folder{code, prod, svc}, forRun(t, s, "1", c), "a chat on cluster 1")
	assert.Equal(t, []session.Folder{code, svc}, forRun(t, s, "", c), "a chat with no cluster named")

	for _, g := range granted {
		held := list(t, s, g.place)
		require.Len(t, held, 1, "%+v", g.place)
		assert.Equal(t, Grant{ID: held[0].ID, Path: g.path, Access: g.access}, held[0], "%+v", g.place)
	}
	assert.Empty(t, list(t, s, inChat(apimeta.ChatID(appdb.NewID()))), "a chat that is gone holds none")
	assert.Empty(t, list(t, s, Place{ClusterID: "gone"}), "a cluster that is gone holds none")
}

// A grant answers the grant it wrote. A folder granted again in the same
// place keeps its grant's id and changes its access; a chat's grant, a
// cluster's and every cluster's of one folder are three.
func TestAGrantInTheSamePlaceChangesItsAccess(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c := seedChat(t, db)

	for _, place := range []Place{inChat(c), every, cluster1} {
		first, err := s.Grant(t.Context(), place, "/srv/svc", foldercheck.Read)
		require.NoError(t, err)
		assert.Equal(t, []Grant{first}, list(t, s, place), "%+v: the grant written", place)
		again, err := s.Grant(t.Context(), place, "/srv/svc", foldercheck.Write)
		require.NoError(t, err)
		assert.Equal(t, Grant{ID: first.ID, Path: "/srv/svc", Access: foldercheck.Write}, again, "%+v: the first id, read-write", place)
		assert.Equal(t, []Grant{again}, list(t, s, place), "%+v: one grant", place)
	}
	assert.Equal(t, 3, rowsIn(t, db))
}

// Two grants of one folder at once, in one place, leave one grant: each is an
// upsert on the folder.
func TestConcurrentGrantsOfOneFolderLeaveOne(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c := seedChat(t, db)
	for _, place := range []Place{inChat(c), every, cluster1} {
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
	assert.Len(t, list(t, s, every), 1)
	assert.Len(t, list(t, s, cluster1), 1)
	assert.Len(t, list(t, s, inChat(c)), 1)
}

// A grant is checked before it is written: one its check refuses answers the
// refusal and writes nothing, and one whose check cannot read writes nothing
// either.
func TestAGrantThatFailsItsCheckIsNotWritten(t *testing.T) {
	t.Parallel()
	check := &fakeCheck{fresh: map[string]bool{"/srv/secret": true}}
	s, db := newService(t, check)
	c := seedChat(t, db)

	for _, place := range []Place{inChat(c), every, cluster1} {
		var refusal foldercheck.Refusal
		_, err := s.Grant(t.Context(), place, "/srv/secret", foldercheck.Read)
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, foldercheck.RuleNever, refusal.Rule)
	}
	check.err = errors.New("the PATH could not be read")
	_, err := s.Grant(t.Context(), every, "/srv/code", foldercheck.Read)
	assert.ErrorIs(t, err, check.err)
	assert.Zero(t, rowsIn(t, db))
}

// A stored grant is checked again wherever it is read: it is listed with its
// refusal, and no run takes it.
func TestARunTakesNoGrantThatFailsItsCheckNow(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{stored: map[string]bool{"/srv/moved": true}})
	c := seedChat(t, db)
	seedGrant(t, db, inChat(c), "chat", "/srv/moved", foldercheck.Write)
	seedGrant(t, db, cluster1, "cluster", "/srv/moved", foldercheck.Read)
	seedGrant(t, db, every, "always", "/srv/code", foldercheck.Read)

	chat := list(t, s, inChat(c))
	require.Len(t, chat, 1)
	assert.Equal(t, "refused: /srv/moved", chat[0].Refusal)
	assert.Equal(t, "refused: /srv/moved", list(t, s, cluster1)[0].Refusal)
	assert.Empty(t, list(t, s, every)[0].Refusal)
	assert.Equal(t, []session.Folder{{Path: "/srv/code", Access: foldercheck.Read}}, forRun(t, s, "1", c))

	stored, err := s.Stored(t.Context(), "1", c)
	require.NoError(t, err)
	assert.Len(t, stored, 3, "Stored reads unchecked")
}

// With no sandbox to confine a run no grant applies, and none is listed.
func TestNoGrantAppliesWithoutASandbox(t *testing.T) {
	t.Parallel()
	db := appdbtest.Open(t)
	seedGrant(t, db, every, "always", "/srv/code", foldercheck.Read)
	s, err := New(db, &fakeCheck{}, false)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })

	assert.Empty(t, forRun(t, s, "", ""))
	assert.Empty(t, list(t, s, every))
}

// A grant for a chat that is gone is refused and writes nothing, and a chat's
// grants go with the chat.
func TestAGrantForAChatThatIsGoneIsRefused(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	_, err := s.Grant(t.Context(), inChat(apimeta.ChatID(appdb.NewID())), "/srv/code", foldercheck.Read)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.Zero(t, rowsIn(t, db))

	c := seedChat(t, db)
	_, err = s.Grant(t.Context(), inChat(c), "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	exec(t, db, `DELETE FROM chats WHERE id = ?`, string(c))
	assert.Zero(t, rowsIn(t, db), "the grant goes with the chat")
}

// A grant for a cluster that is gone or marked for deletion is refused and
// writes nothing, and a cluster's grants go with its record, leaving every
// cluster's.
func TestAGrantForAClusterThatIsGoneIsRefused(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	_, err := s.Grant(t.Context(), Place{ClusterID: "gone"}, "/srv/code", foldercheck.Read)
	assert.ErrorIs(t, err, ErrNotFound)
	exec(t, db, `UPDATE clusters SET delete_requested_at = 1 WHERE id = '2'`)
	_, err = s.Grant(t.Context(), cluster2, "/srv/code", foldercheck.Read)
	assert.ErrorIs(t, err, ErrNotFound, "a cluster marked for deletion")
	assert.Zero(t, rowsIn(t, db))

	_, err = s.Grant(t.Context(), cluster1, "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	_, err = s.Grant(t.Context(), every, "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	exec(t, db, `DELETE FROM clusters WHERE id = '1'`)
	assert.Equal(t, 1, rowsIn(t, db), "the cluster's grant goes with it")
	assert.Len(t, list(t, s, every), 1)
}

// A place naming both a chat and a cluster is refused everywhere a place is
// taken: a chat's grant applies on its own chat's cluster alone.
func TestAPlaceNamingAChatAndAClusterIsRefused(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	both := Place{ChatID: seedChat(t, db), ClusterID: "1"}
	_, err := s.Grant(t.Context(), both, "/srv/code", foldercheck.Read)
	assert.ErrorIs(t, err, ErrBadPlace)
	_, err = s.List(t.Context(), both)
	assert.ErrorIs(t, err, ErrBadPlace)
	assert.ErrorIs(t, s.Revoke(t.Context(), both, "x"), ErrBadPlace)
	assert.Zero(t, rowsIn(t, db))
}

// A grant is revoked only in its own place: a chat's never through another
// place, a cluster's never through every cluster's or another cluster, and
// every cluster's never through a chat or a cluster.
func TestAGrantIsRevokedOnlyInItsPlace(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c, other := seedChat(t, db), seedChat(t, db)
	seedGrant(t, db, inChat(c), "chat", "/srv/code", foldercheck.Read)
	seedGrant(t, db, cluster1, "cluster", "/srv/prod", foldercheck.Read)
	seedGrant(t, db, every, "always", "/srv/svc", foldercheck.Write)

	for _, wrong := range []struct {
		place Place
		id    string
	}{
		{every, "chat"}, {inChat(other), "chat"}, {cluster1, "chat"},
		{every, "cluster"}, {cluster2, "cluster"}, {inChat(c), "cluster"},
		{inChat(c), "always"}, {cluster1, "always"},
	} {
		assert.ErrorIs(t, s.Revoke(t.Context(), wrong.place, wrong.id), ErrNotFound, "%+v", wrong)
	}
	assert.Equal(t, 3, rowsIn(t, db))

	require.NoError(t, s.Revoke(t.Context(), inChat(c), "chat"))
	require.NoError(t, s.Revoke(t.Context(), cluster1, "cluster"))
	require.NoError(t, s.Revoke(t.Context(), every, "always"))
	assert.Zero(t, rowsIn(t, db))
	assert.ErrorIs(t, s.Revoke(t.Context(), every, "always"), ErrNotFound)
}

// A read that fails is an error wherever the grants are read, never an empty
// list, and so is a check whose read fails: a failed read must not look like
// a list of refused grants.
func TestAReadThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	check := &fakeCheck{}
	s, db := newService(t, check)
	c := seedChat(t, db)
	seedGrant(t, db, every, "always", "/srv/code", foldercheck.Read)

	check.err = errors.New("the PATH could not be read")
	for _, chatID := range []apimeta.ChatID{"", c} {
		_, err := s.ForRun(t.Context(), "1", chatID)
		assert.ErrorIs(t, err, check.err)
	}
	_, err := s.List(t.Context(), every)
	assert.ErrorIs(t, err, check.err)

	check.err = nil
	exec(t, db, `DROP TABLE folder_grants`)
	for _, chatID := range []apimeta.ChatID{"", c} {
		_, err := s.ForRun(t.Context(), "1", chatID)
		assert.ErrorContains(t, err, "folder_grants")
		_, err = s.List(t.Context(), inChat(chatID))
		assert.ErrorContains(t, err, "folder_grants")
	}
	assert.Error(t, s.Revoke(t.Context(), every, "always"))
	_, err = s.Grant(t.Context(), every, "/srv/code", foldercheck.Read)
	assert.Error(t, err)
}

// A read that fails after some rows were read answers none.
func TestAReadThatFailsPartwayAnswersNone(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c := seedChat(t, db)
	for _, q := range []string{
		`DROP TABLE folder_grants`,
		`CREATE TABLE folder_grants (id, chat_id, cluster_id, folder, access, created_at)`,
	} {
		exec(t, db, q)
	}
	exec(t, db, `INSERT INTO folder_grants VALUES ('a', ?1, NULL, '/srv/code', 'read', 1), ('b', ?1, NULL, NULL, 'read', 2)`, string(c))

	folders, err := s.ForRun(t.Context(), "1", c)
	assert.ErrorContains(t, err, "scan folder grant")
	assert.Nil(t, folders)
}

// Each grant or revoke pings its place's key once it commits, which a watch
// naming that place hears: every cluster's reaches every watch, a cluster's
// a watch of that cluster, a chat's a watch of that chat. A refused one pings
// nothing.
func TestEachWritePingsItsPlacesKey(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{fresh: map[string]bool{"/srv/secret": true}})
	ctx := t.Context()
	c, other := seedChat(t, db), seedChat(t, db)
	chatRx, clusterRx, alwaysRx := s.ListenForChanges("1", c), s.ListenForChanges("1", ""), s.ListenForChanges("", "")
	t.Cleanup(chatRx.Close)
	t.Cleanup(clusterRx.Close)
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

	_, err := s.Grant(ctx, inChat(c), "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	pinged(chatRx, "the chat's grant")
	quiet(clusterRx, "the chat's grant, to a watch of the cluster")
	quiet(alwaysRx, "the chat's grant, to a watch of every cluster's")
	require.NoError(t, s.Revoke(ctx, inChat(c), list(t, s, inChat(c))[0].ID))
	pinged(chatRx, "the chat's grant revoked")

	_, err = s.Grant(ctx, cluster1, "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	pinged(chatRx, "the cluster's grant, to a chat's watch")
	pinged(clusterRx, "the cluster's grant")
	quiet(alwaysRx, "the cluster's grant, to a watch of every cluster's")
	require.NoError(t, s.Revoke(ctx, cluster1, list(t, s, cluster1)[0].ID))
	pinged(chatRx, "the cluster's grant revoked, to a chat's watch")
	pinged(clusterRx, "the cluster's grant revoked")

	_, err = s.Grant(ctx, every, "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	pinged(chatRx, "every cluster's grant, to a chat's watch")
	pinged(clusterRx, "every cluster's grant, to a cluster's watch")
	pinged(alwaysRx, "every cluster's grant")
	require.NoError(t, s.Revoke(ctx, every, list(t, s, every)[0].ID))
	pinged(alwaysRx, "every cluster's grant revoked")
	pinged(clusterRx, "every cluster's grant revoked, to a cluster's watch")
	pinged(chatRx, "every cluster's grant revoked, to a chat's watch")

	_, err = s.Grant(ctx, inChat(other), "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	_, err = s.Grant(ctx, cluster2, "/srv/code", foldercheck.Read)
	require.NoError(t, err)
	quiet(chatRx, "another chat's or cluster's grant")
	quiet(clusterRx, "another chat's or cluster's grant")
	_, err = s.Grant(ctx, inChat(c), "/srv/secret", foldercheck.Read)
	require.Error(t, err)
	require.ErrorIs(t, s.Revoke(ctx, inChat(c), "gone"), ErrNotFound)
	_, err = s.Grant(ctx, inChat(apimeta.ChatID(appdb.NewID())), "/srv/code", foldercheck.Read)
	require.ErrorIs(t, err, ErrNotFound)
	quiet(chatRx, "a refused write")
	quiet(alwaysRx, "a refused write")
}

// A cluster's delete removes its grants by cascade and pings no grant key, so a
// watch of the cluster wakes on the clusters' key to read them gone.
func TestAClustersDeleteWakesAWatchOfItsGrants(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	_, err := s.Grant(t.Context(), cluster1, "/srv/prod", foldercheck.Read)
	require.NoError(t, err)
	clusterRx, alwaysRx := s.ListenForChanges("1", ""), s.ListenForChanges("", "")
	t.Cleanup(clusterRx.Close)
	t.Cleanup(alwaysRx.Close)

	exec(t, db, `DELETE FROM clusters WHERE id = '1'`)
	db.Notify(appdb.KeyClusters)

	_, err = clusterRx.TryRecv()
	require.NoError(t, err, "a watch of the cluster")
	assert.Empty(t, list(t, s, cluster1))
	_, err = alwaysRx.TryRecv()
	assert.ErrorIs(t, err, gobus.ErrEmpty, "a watch of every cluster's grants")
}

// A write that fails reaches its caller, and pings nothing.
func TestAWriteThatFailsReachesTheCaller(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	seedGrant(t, db, every, "always", "/srv/code", foldercheck.Read)
	for _, q := range []string{
		`CREATE TRIGGER refuse_grant_write BEFORE INSERT ON folder_grants BEGIN SELECT RAISE(ABORT, 'refused'); END`,
		`CREATE TRIGGER refuse_grant_delete BEFORE DELETE ON folder_grants BEGIN SELECT RAISE(ABORT, 'refused'); END`,
	} {
		exec(t, db, q)
	}
	rx := s.ListenForChanges("", "")
	t.Cleanup(rx.Close)

	_, err := s.Grant(t.Context(), every, "/srv/data", foldercheck.Write)
	assert.ErrorContains(t, err, "refused")
	assert.ErrorContains(t, s.Revoke(t.Context(), every, "always"), "refused")
	_, err = rx.TryRecv()
	assert.ErrorIs(t, err, gobus.ErrEmpty)
}

// A Reader inside another service's write transaction sees what that
// transaction wrote before it commits.
func TestAReaderSeesItsTransactionsWrites(t *testing.T) {
	t.Parallel()
	s, db := newService(t, &fakeCheck{})
	c := seedChat(t, db)
	seedGrant(t, db, every, "always", "/srv/svc", foldercheck.Write)
	seedGrant(t, db, cluster1, "cluster", "/srv/prod", foldercheck.Read)

	tx, err := db.Write.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck // a test transaction, never committed
	_, err = tx.Exec(`INSERT INTO folder_grants (id, chat_id, folder, access, created_at) VALUES ('chat', ?, '/srv/code', 'read', 1)`, string(c))
	require.NoError(t, err)

	stored, err := s.StoredIn(t.Context(), tx, "1", c)
	require.NoError(t, err)
	assert.Equal(t, []Grant{
		{ID: "chat", Path: "/srv/code", Access: foldercheck.Read},
		{ID: "cluster", Path: "/srv/prod", Access: foldercheck.Read},
		{ID: "always", Path: "/srv/svc", Access: foldercheck.Write},
	}, stored)
}

func TestNewFailsWithoutTheTable(t *testing.T) {
	db := appdbtest.Open(t)
	exec(t, db, `DROP TABLE folder_grants`)
	_, err := New(db, &fakeCheck{}, true)
	assert.ErrorContains(t, err, "prepare folder grant statements")
}
