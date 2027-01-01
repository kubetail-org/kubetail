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

package logstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
)

// Stream is one streams row: a runtime instance of a container, named by its namespace,
// pod, container and ContainerID. StartedAt and FinishedAt are unix nanoseconds, zero when
// unknown, and FinishedAt zero while the instance runs. LastID and CurrentID are the
// container's two instances by the pod's status, which alone tells their order, either
// empty with none. The file keeps neither.
type Stream struct {
	Namespace     string
	PodName       string
	PodUID        string
	ContainerName string
	ContainerID   string
	LastID        string
	CurrentID     string
	StartedAt     int64
	FinishedAt    int64
}

// PutStreams files each row's instance, inserting the ones the file lacks and giving the
// rest the times it did not know, and answers each row's id, in order. A stream whose
// finished_at it sets is trimmed to it. The write that first gives the file both sides of
// a restart, when the last instance finished and the current one started, runs
// dropUnproven on it. Rows that tell the file nothing new take no write.
func (s *Store) PutStreams(ctx context.Context, rows []Stream) ([]int64, error) {
	ids, filed, err := s.filed(ctx, rows)
	switch {
	case err != nil:
		return nil, fmt.Errorf("put streams: %w", err)
	case filed:
		return ids, nil
	}
	err = s.inTx(ctx, func(ctx context.Context, st stmts) error {
		restarts := map[restart]struct{}{}
		for i, row := range rows {
			id, started, finished, err := putStream(ctx, st, row)
			if err != nil {
				return err
			}
			ids[i] = id
			if started && row.ContainerID == row.CurrentID || finished && row.ContainerID == row.LastID {
				restarts[restart{row.Namespace, row.PodName, row.ContainerName, row.LastID, row.CurrentID}] = struct{}{}
			}
			if finished {
				if _, err := trim(ctx, st, id, row.FinishedAt); err != nil {
					return err
				}
			}
		}
		// Once every row is filed, so a restart is found whichever side is filed first.
		for r := range restarts {
			if err := dropUnproven(ctx, st, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("put streams: %w", err)
	}
	return ids, nil
}

// filed is each row's id, and whether the file holds every row with each time the row
// knows, so a page over streams that did not change takes no write lock.
func (s *Store) filed(ctx context.Context, rows []Stream) ([]int64, bool, error) {
	ids := make([]int64, len(rows))
	filed := false
	err := s.inReadTx(ctx, func(ctx context.Context, st stmts) error {
		for i, row := range rows {
			id, starts, finishes, err := streamState(ctx, st, row)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return nil
			case err != nil || starts || finishes:
				return err
			}
			ids[i] = id
		}
		filed = true
		return nil
	})
	return ids, filed, err
}

// streamState is the id of row's instance in the file, and whether row brings the start
// and the finish the file does not know. It is sql.ErrNoRows when the file lacks it.
func streamState(ctx context.Context, st stmts, row Stream) (id int64, starts, finishes bool, err error) {
	var started, finished sql.NullInt64
	err = st.QueryRow(ctx, stmtSelectStreamState, row.Namespace, row.PodName, row.ContainerName, row.ContainerID).Scan(&id, &started, &finished)
	return id, !started.Valid && row.StartedAt != 0, !finished.Valid && row.FinishedAt != 0, err
}

// putStream files row and answers its id, and whether this write set its started_at and
// its finished_at.
func putStream(ctx context.Context, st stmts, row Stream) (id int64, started, finished bool, err error) {
	id, started, finished, err = streamState(ctx, st, row)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = st.QueryRow(ctx, stmtInsertStream, row.Namespace, row.PodName, row.PodUID, row.ContainerName, row.ContainerID,
			nullable(row.StartedAt), nullable(row.FinishedAt)).Scan(&id)
		return id, started, finished, err
	case err != nil: // coverage:ignore filed just read the same row; only the file failing between reaches it
		return 0, false, false, err
	}
	_, err = st.Exec(ctx, stmtUpdateStream, row.Namespace, row.PodName, row.ContainerName, row.ContainerID,
		nullable(row.StartedAt), nullable(row.FinishedAt))
	return id, started, finished, err
}

// nullable is n as a column value, NULL for zero: a moment of zero is unknown.
func nullable(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

// stmts issues the file's statements.
type stmts = sqlstmt.Stmts[stmtID]
