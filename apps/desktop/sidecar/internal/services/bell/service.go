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

package bell

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/drain"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/sqlstmt"
)

// ErrStopping is a watch opened, or a mark asked for, as the service stops.
var ErrStopping = errors.New("bell: stopping")

type stmtID int

const (
	stmtSelectMark stmtID = iota
	stmtSelectLastSeq
	stmtSetMark
)

var statements = []sqlstmt.Statement{
	// On both: the watch reads the mark, and MarkSeen reads the one it replaces
	// in its own transaction.
	stmtSelectMark:    sqlstmt.OnBoth(`SELECT coalesce((SELECT position FROM bell_seen), 0)`),
	stmtSelectLastSeq: sqlstmt.OnWriter(`SELECT ` + LastSeqSQL),
	stmtSetMark: sqlstmt.OnWriter(`INSERT INTO bell_seen (id, position) VALUES (1, ?)
	ON CONFLICT (id) DO UPDATE SET position = excluded.position`),
}

type stmts = sqlstmt.Stmts[stmtID]

// Service is the bell's state over its sources, each named by the runtime for
// the section it fills.
type Service struct {
	db      *appdb.DB
	set     *sqlstmt.Set[stmtID]
	sources map[string]Source

	// ctx ends every watch, which wg joins. mu orders a watch's join against the
	// stop that ends ctx. stopped is set once a stop func has run.
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	wg      sync.WaitGroup
	stopped bool
}

// New is the bell over db and its sources, by name. Nothing runs until Start.
func New(db *appdb.DB, sources map[string]Source) (*Service, error) {
	set, err := sqlstmt.Prepare[stmtID](context.Background(), db.Write.DB, db.Read.DB, statements)
	if err != nil {
		return nil, fmt.Errorf("prepare bell statements: %w", err)
	}
	s := &Service{db: db, set: set, sources: sources}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

// Start has no startup work; the func it returns ends the watches and joins them.
func (s *Service) Start(context.Context) (func(context.Context) error, error) {
	return func(ctx context.Context) error {
		s.mu.Lock()
		s.stopped = true
		s.mu.Unlock()
		s.halt()
		return drain.WithContext(ctx, s.wg.Wait)
	}, nil
}

// Close ends every watch, then releases the statements. With no stop func run,
// as on a service never started, it joins them first; after one, it never waits
// again on a watch that outlived the stop's deadline.
func (s *Service) Close() error {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	s.halt()
	if !stopped {
		s.wg.Wait()
	}
	return s.set.Close()
}

// halt ends every watch and refuses new ones.
func (s *Service) halt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel()
}

// enter joins the group stop waits on, ErrStopping once the service is
// stopping. The caller owes the matching wg.Done.
func (s *Service) enter() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return ErrStopping
	}
	s.wg.Add(1)
	return nil
}

// MarkSeen marks the bell seen now: it raises the mark to bell_seq's last in one
// transaction, never lowering it, and returns the mark it replaced, 0 before the
// first. A change that commits after it takes a later position, so it stays new.
// It notifies KeyBell after a commit that moved the mark. A service that is
// stopping refuses it, ErrStopping, and the stop ends one in flight.
func (s *Service) MarkSeen(ctx context.Context) (Position, error) {
	if err := s.enter(); err != nil {
		return 0, err
	}
	defer s.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	var replaced Position
	moved := false
	err := s.set.InTx(ctx, func(st stmts) error {
		var err error
		if replaced, err = mark(ctx, st); err != nil {
			return err
		}
		var last Position
		if err := st.QueryRow(ctx, stmtSelectLastSeq).Scan(&last); err != nil {
			return fmt.Errorf("read last position: %w", err)
		}
		if last <= replaced {
			return nil
		}
		if _, err := st.Exec(ctx, stmtSetMark, last); err != nil {
			return fmt.Errorf("write mark: %w", err)
		}
		moved = true
		return nil
	})
	if err != nil {
		return 0, err
	}
	if moved {
		s.db.Notify(appdb.KeyBell)
	}
	return replaced, nil
}

// mark is the stored mark, 0 before the first.
func mark(ctx context.Context, st stmts) (Position, error) {
	var p Position
	if err := st.QueryRow(ctx, stmtSelectMark).Scan(&p); err != nil {
		return 0, fmt.Errorf("read mark: %w", err)
	}
	return p, nil
}
