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

// Package foldergrants owns the folder_grants table: the folders the sandbox
// opens to a run, each granted for one chat, for every chat on one cluster, or
// for every chat on every cluster.
package foldergrants

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/amorey/gobus/conflate"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlstmt"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/session"
)

// Grant is one folder grant. Refusal is why it fails its check now, so no run
// takes it; "" when it passes, or when it was read unchecked.
type Grant struct {
	ID string
	session.Folder
	Refusal string
}

// Place is where a grant applies: with ChatID, that chat alone; else with
// ClusterID, every chat on that cluster; else every chat on every cluster. The
// zero Place is every cluster's. A place never names both: a chat's grant
// applies on its chat's cluster alone.
type Place struct {
	ChatID    apimeta.ChatID
	ClusterID apimeta.ClusterID
}

// ErrNotFound is a grant id its place does not hold, or a grant for a chat
// that is gone or a cluster that is gone or marked for deletion.
var ErrNotFound = errors.New("foldergrants: no such grant, chat or cluster")

// ErrBadPlace is a place that names both a chat and a cluster.
var ErrBadPlace = errors.New("foldergrants: a place names a chat or a cluster, not both")

// ChangeNotifications pings after a write or revoke of the grants commits,
// coalesced. The key is the whole news: re-read on each. Close it when done.
type ChangeNotifications = *conflate.Receiver[string, struct{}]

// Checker checks a folder grant against the boundaries: settings.Service, which
// holds the boundaries' snapshot the PATH setting reads too. A refusal is a
// foldercheck.Refusal; any other error is a read that failed.
type Checker interface {
	// CheckFolder checks a new grant.
	CheckFolder(ctx context.Context, path string, access foldercheck.Access) error
	// CheckStoredFolder checks a stored one.
	CheckStoredFolder(ctx context.Context, path string, access foldercheck.Access) error
}

// Service owns the folder_grants table.
type Service struct {
	db    *appdb.DB
	stmts *sqlstmt.Set[stmtID]
	check Checker
	// sandboxed is whether a sandbox confines a run on this machine. Without
	// one no grant applies: it would open a folder to the file tools with
	// nothing keeping the never-readable list out.
	sandboxed bool
}

// New prepares the statements over the app's DB. check checks each grant;
// sandboxed is whether a sandbox confines a run on this machine.
func New(db *appdb.DB, check Checker, sandboxed bool) (*Service, error) {
	st, err := sqlstmt.Prepare[stmtID](context.Background(), db.Write.DB, db.Read.DB, statements)
	if err != nil {
		return nil, fmt.Errorf("prepare folder grant statements: %w", err)
	}
	return &Service{db: db, stmts: st, check: check, sandboxed: sandboxed}, nil
}

// Close releases the prepared statements.
func (s *Service) Close() error { return s.stmts.Close() }

// List is the grants of place, in the order written, each checked now with
// its refusal. None on a machine with no sandbox, and none for a chat or a
// cluster that is gone. A read that fails, a check's included, is an error, so
// a failed read never looks like a list of refused grants.
func (s *Service) List(ctx context.Context, place Place) ([]Grant, error) {
	if err := place.check(); err != nil {
		return nil, err
	}
	if !s.sandboxed {
		return nil, nil
	}
	stored, err := selectGrants(ctx, s.stmts.Stmts(), place)
	if err != nil {
		return nil, err
	}
	return s.checked(ctx, stored)
}

// Grant writes a grant of path with access in place, once it passes its
// check. A folder granted already in the same place keeps its grant's id and
// changes its access, an upsert on the folder, so two grants of one folder at
// once leave one. It answers the grant written, which passed its check.
// ErrNotFound for a chat that is gone, or a cluster that is gone or marked for
// deletion.
func (s *Service) Grant(ctx context.Context, place Place, path string, access foldercheck.Access) (Grant, error) {
	if err := place.check(); err != nil {
		return Grant{}, err
	}
	if err := s.check.CheckFolder(ctx, path, access); err != nil {
		return Grant{}, err
	}
	g := Grant{Path: path, Access: access}
	err := s.stmts.Stmts().QueryRow(ctx, stmtUpsert, appdb.NewID(), string(place.ChatID), string(place.ClusterID), path, string(access), time.Now().UnixMilli()).Scan(&g.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	if err != nil {
		return Grant{}, fmt.Errorf("write folder grant: %w", err)
	}
	s.db.Notify(place.key())
	return g, nil
}

// Revoke removes place's grant id: ErrNotFound when place holds none.
func (s *Service) Revoke(ctx context.Context, place Place, id string) error {
	if err := place.check(); err != nil {
		return err
	}
	res, err := s.stmts.Stmts().Exec(ctx, stmtDelete, string(place.ChatID), string(place.ClusterID), id)
	if err != nil {
		return fmt.Errorf("revoke folder grant: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil { // coverage:ignore modernc.org/sqlite's RowsAffected never fails
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	s.db.Notify(place.key())
	return nil
}

// ForRun is the folders a run of chatID on clusterID reads: the chat's
// grants, then the cluster's, then every cluster's, less every one that fails
// its check now. A run with no chat skips the chat's, and one with no cluster
// the cluster's. A chat's run names its chat's stored cluster. Each is read
// and checked live, so a grant written or revoked meanwhile applies to the
// next read. A read that fails is an error, never an empty list. None on a
// machine with no sandbox.
//
// A folder in more than one of them is granted with the wider access, as
// foldercheck.Set resolves overlapping grants.
func (s *Service) ForRun(ctx context.Context, clusterID apimeta.ClusterID, chatID apimeta.ChatID) ([]session.Folder, error) {
	stored, err := s.Stored(ctx, clusterID, chatID)
	if err != nil {
		return nil, err
	}
	return s.Folders(ctx, chatID, stored)
}

// Stored is the grants a run of chatID on clusterID reads, unchecked, as
// ForRun orders them. None on a machine with no sandbox.
func (s *Service) Stored(ctx context.Context, clusterID apimeta.ClusterID, chatID apimeta.ChatID) ([]Grant, error) {
	return s.stored(ctx, s.stmts.Stmts(), clusterID, chatID)
}

// Folders is stored, as Stored read it, less every grant that fails its check
// now, each logged under chatID. A check whose read fails is an error.
func (s *Service) Folders(ctx context.Context, chatID apimeta.ChatID, stored []Grant) ([]session.Folder, error) {
	checked, err := s.checked(ctx, stored)
	if err != nil {
		return nil, err
	}
	var folders []session.Folder
	for _, g := range checked {
		if g.Refusal != "" {
			slog.Info("folder grant left out", "chat", chatID, "folder", g.Path, "reason", g.Refusal)
			continue
		}
		folders = append(folders, g.Folder)
	}
	return folders, nil
}

// StoredIn is Stored read inside tx, a write transaction another service
// over app.db began, so it sees what tx sees: a caller compares it with what
// it read before tx began.
func (s *Service) StoredIn(ctx context.Context, tx *sql.Tx, clusterID apimeta.ClusterID, chatID apimeta.ChatID) ([]Grant, error) {
	return s.stored(ctx, s.stmts.On(tx), clusterID, chatID)
}

// ListenForChanges notifies after each write or revoke of every cluster's
// grants and, with a cluster, the cluster's and, with a chat, the chat's
// commits. With a cluster it also notifies on each change to the clusters,
// since its record's delete removes its grants by cascade, which notifies no
// grant key; the chat service notifies a chat's key on its delete. Listen
// before the first read.
func (s *Service) ListenForChanges(clusterID apimeta.ClusterID, chatID apimeta.ChatID) ChangeNotifications {
	keys := []string{Place{}.key()}
	if clusterID != "" {
		keys = append(keys, Place{ClusterID: clusterID}.key(), appdb.KeyClusters)
	}
	if chatID != "" {
		keys = append(keys, Place{ChatID: chatID}.key())
	}
	return s.db.ListenForChanges(keys...)
}

// stored is the chat's grants, then the cluster's, then every cluster's, read
// through st, unchecked. None on a machine with no sandbox.
func (s *Service) stored(ctx context.Context, st stmts, clusterID apimeta.ClusterID, chatID apimeta.ChatID) ([]Grant, error) {
	if !s.sandboxed {
		return nil, nil
	}
	var places []Place
	if chatID != "" {
		places = append(places, Place{ChatID: chatID})
	}
	if clusterID != "" {
		places = append(places, Place{ClusterID: clusterID})
	}
	places = append(places, Place{})
	var grants []Grant
	for _, p := range places {
		held, err := selectGrants(ctx, st, p)
		if err != nil {
			return nil, err
		}
		grants = append(grants, held...)
	}
	return grants, nil
}

// checked is grants, each checked now: a refusal stays on its grant, and a
// check whose read fails is an error.
func (s *Service) checked(ctx context.Context, grants []Grant) ([]Grant, error) {
	out := make([]Grant, 0, len(grants))
	for _, g := range grants {
		err := s.check.CheckStoredFolder(ctx, g.Path, g.Access)
		if _, refused := errors.AsType[foldercheck.Refusal](err); refused {
			g.Refusal = err.Error()
		} else if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

// selectGrants is the grants of place in the order written, unchecked. A read
// that fails partway answers none.
func selectGrants(ctx context.Context, st stmts, place Place) ([]Grant, error) {
	rows, err := st.Query(ctx, stmtSelect, string(place.ChatID), string(place.ClusterID))
	if err != nil {
		return nil, fmt.Errorf("select folder grants: %w", err)
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.ID, &g.Path, &g.Access); err != nil {
			return nil, fmt.Errorf("scan folder grant: %w", err)
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil { // coverage:ignore an I/O error past the first row, which no test can inject
		return nil, err
	}
	return out, nil
}

// check refuses a place that names both a chat and a cluster.
func (p Place) check() error {
	if p.ChatID != "" && p.ClusterID != "" {
		return ErrBadPlace
	}
	return nil
}

// key is the change key a write to p notifies.
func (p Place) key() string {
	if p.ClusterID != "" {
		return appdb.ClusterFolderGrantsKey(string(p.ClusterID))
	}
	return appdb.FolderGrantsKey(string(p.ChatID))
}
