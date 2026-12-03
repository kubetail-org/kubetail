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
// opens to a run, each granted for one chat or, with no chat, always.
package foldergrants

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/amorey/gobus/conflate"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/realpath"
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

// ErrNotFound is a grant id its place does not hold, or a grant for a chat
// that is gone.
var ErrNotFound = errors.New("foldergrants: no such grant or chat")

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

// List is chatID's grants, or with no chat the always ones, in the order
// written, each checked now with its refusal. None on a machine with no
// sandbox, and none for a chat that is gone. A read that fails, a check's
// included, is an error, so a failed read never looks like a list of refused
// grants.
func (s *Service) List(ctx context.Context, chatID apimeta.ChatID) ([]Grant, error) {
	if !s.sandboxed {
		return nil, nil
	}
	stored, err := selectGrants(ctx, s.stmts.Stmts(), chatID)
	if err != nil {
		return nil, err
	}
	return s.checked(ctx, stored)
}

// Grant writes a grant of path with access, once it passes its check: in
// chatID's grants, or with no chat an always one. A folder granted already in
// the same place keeps its grant's id and changes its access, an upsert on
// the folder, so two grants of one folder at once leave one. It answers the
// grant written, which passed its check. ErrNotFound for a chat that is gone.
func (s *Service) Grant(ctx context.Context, chatID apimeta.ChatID, path string, access foldercheck.Access) (Grant, error) {
	if err := s.check.CheckFolder(ctx, path, access); err != nil {
		return Grant{}, err
	}
	g := Grant{Path: path, Access: access}
	err := s.stmts.Stmts().QueryRow(ctx, stmtUpsert, appdb.NewID(), string(chatID), path, string(access), time.Now().UnixMilli()).Scan(&g.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	if err != nil {
		return Grant{}, fmt.Errorf("write folder grant: %w", err)
	}
	s.db.Notify(appdb.FolderGrantsKey(string(chatID)))
	return g, nil
}

// Revoke removes chatID's grant id, or with no chat the always grant id:
// ErrNotFound when that place holds none.
func (s *Service) Revoke(ctx context.Context, chatID apimeta.ChatID, id string) error {
	res, err := s.stmts.Stmts().Exec(ctx, stmtDelete, string(chatID), id)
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
	s.db.Notify(appdb.FolderGrantsKey(string(chatID)))
	return nil
}

// ForRun is the folders a run of chatID reads: the chat's grants, then the
// always ones, less every one that fails its check now; with no chat, the
// always ones alone. Each is read and checked live, so a grant written or
// revoked meanwhile applies to the next read. A read that fails is an error,
// never an empty list. None on a machine with no sandbox.
func (s *Service) ForRun(ctx context.Context, chatID apimeta.ChatID) ([]session.Folder, error) {
	stored, err := s.Stored(ctx, chatID)
	if err != nil {
		return nil, err
	}
	return s.Folders(ctx, chatID, stored)
}

// Stored is the grants a run of chatID reads, unchecked, as ForRun orders
// them. None on a machine with no sandbox.
func (s *Service) Stored(ctx context.Context, chatID apimeta.ChatID) ([]Grant, error) {
	return s.stored(ctx, s.stmts.Stmts(), chatID)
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

// StartupFolders is each always read-only grant the login shell may read as
// it starts, in the order written, unchecked: one that overlaps no write
// grant, always or any chat's, either way round and compared as files, since
// a run that can write there could rewrite what the shell runs. It reads db
// itself, since the launch's shell runs before any Service is built. A read
// that fails is an error.
func StartupFolders(ctx context.Context, db *appdb.DB) ([]string, error) {
	type grant struct {
		always bool
		session.Folder
	}
	rows, err := db.Read.QueryContext(ctx, selectEveryGrant)
	if err != nil {
		return nil, fmt.Errorf("select folder grants: %w", err)
	}
	defer rows.Close()
	var grants []grant
	for rows.Next() {
		var g grant
		if err := rows.Scan(&g.always, &g.Path, &g.Access); err != nil { // coverage:ignore a row of a STRICT table always scans
			return nil, fmt.Errorf("scan folder grant: %w", err)
		}
		grants = append(grants, g)
	}
	if err := rows.Err(); err != nil { // coverage:ignore an I/O error past the first row, which no test can inject
		return nil, err
	}
	var written []string
	for _, g := range grants {
		if g.Access == foldercheck.Write {
			written = append(written, g.Path)
		}
	}
	writable := realpath.ResolveDirs(written)
	var folders []string
	for _, g := range grants {
		if !g.always || g.Access == foldercheck.Write || writable.Holds(g.Path) {
			continue
		}
		if slices.ContainsFunc(written, realpath.ResolveDirs([]string{g.Path}).Holds) {
			continue
		}
		folders = append(folders, g.Path)
	}
	return folders, nil
}

// StartupFolders is StartupFolders over the service's DB.
func (s *Service) StartupFolders(ctx context.Context) ([]string, error) {
	return StartupFolders(ctx, s.db)
}

// StoredIn is Stored read inside tx, a write transaction another service
// over app.db began, so it sees what tx sees: a caller compares it with what
// it read before tx began.
func (s *Service) StoredIn(ctx context.Context, tx *sql.Tx, chatID apimeta.ChatID) ([]Grant, error) {
	return s.stored(ctx, s.stmts.On(tx), chatID)
}

// ListenForChanges notifies after each write or revoke of the always grants
// and, with a chat, the chat's commits. A cascade from a chat's delete
// notifies nothing. Listen before the first read.
func (s *Service) ListenForChanges(chatID apimeta.ChatID) ChangeNotifications {
	keys := []string{appdb.FolderGrantsKey("")}
	if chatID != "" {
		keys = append(keys, appdb.FolderGrantsKey(string(chatID)))
	}
	return s.db.ListenForChanges(keys...)
}

// stored is the chat's grants then the always ones, read through st,
// unchecked. None on a machine with no sandbox.
func (s *Service) stored(ctx context.Context, st stmts, chatID apimeta.ChatID) ([]Grant, error) {
	if !s.sandboxed {
		return nil, nil
	}
	var grants []Grant
	if chatID != "" {
		var err error
		if grants, err = selectGrants(ctx, st, chatID); err != nil {
			return nil, err
		}
	}
	always, err := selectGrants(ctx, st, "")
	if err != nil {
		return nil, err
	}
	return append(grants, always...), nil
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

// selectGrants is the grants of chatID's place in the order written,
// unchecked. A read that fails partway answers none.
func selectGrants(ctx context.Context, st stmts, chatID apimeta.ChatID) ([]Grant, error) {
	rows, err := st.Query(ctx, stmtSelect, string(chatID))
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
