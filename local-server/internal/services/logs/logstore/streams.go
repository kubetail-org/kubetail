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
// pod, container and ContainerID, and the snapshot of it taken from the mirror while the
// pod was there. StartedAt and FinishedAt are unix nanoseconds, zero when unknown, and
// FinishedAt zero while the instance runs. LastID and CurrentID are the container's two
// instances by the pod's status, which alone tells their order, either empty with none.
// The file keeps neither, so a row read back has none.
type Stream struct {
	ID            int64
	Namespace     string
	PodName       string
	PodUID        string
	ContainerName string
	Default       bool
	ContainerID   string
	LastID        string
	CurrentID     string
	StartedAt     int64
	FinishedAt    int64
	NodeName      string
	Region        string
	Zone          string
	OS            string
	Arch          string
	Labels        string
}

// PutStreams files each row's instance, inserting the ones the file lacks and updating
// the place, the labels, the default mark and the times of the rest, and answers each
// row's id, in order. A row filed as its pod's default moves the mark onto every
// instance of its container and off the pod's other containers. A stream whose
// finished_at it sets is trimmed to it. The write that first gives the file both sides of
// a restart, when the last instance finished and the current one started, runs
// dropUnproven on it. Rows the file already holds as they are take no write.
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
			if row.Default {
				if _, err := st.Exec(ctx, stmtMoveDefault, row.Namespace, row.PodName, row.PodUID, row.ContainerName); err != nil {
					return err
				}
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

// filed is each row's id when the file already holds every row as PutStreams would
// leave it, so a page over streams that did not change takes no write lock.
func (s *Store) filed(ctx context.Context, rows []Stream) ([]int64, bool, error) {
	ids := make([]int64, len(rows))
	filed := false
	err := s.inReadTx(ctx, func(ctx context.Context, st stmts) error {
		for i, row := range rows {
			held, ok, err := selectStream(ctx, st, row)
			if err != nil || !ok || !current(held, row) {
				return err
			}
			if row.Default {
				var unsettled bool
				if err := st.QueryRow(ctx, stmtDefaultUnsettled, row.Namespace, row.PodName, row.PodUID, row.ContainerName).Scan(&unsettled); err != nil || unsettled {
					return err
				}
			}
			ids[i] = held.ID
		}
		filed = true
		return nil
	})
	return ids, filed, err
}

// selectStream is the file's row of row's instance, and whether it holds one.
func selectStream(ctx context.Context, st stmts, row Stream) (Stream, bool, error) {
	rows, err := st.Query(ctx, stmtSelectStream, row.Namespace, row.PodName, row.ContainerName, row.ContainerID)
	if err != nil {
		return Stream{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return Stream{}, false, rows.Err()
	}
	held, err := scanStream(rows)
	return held, err == nil, err
}

// current is whether held, the file's row of row's instance, is what
// stmtUpdateStream would leave it as.
func current(held, row Stream) bool {
	return held.NodeName == row.NodeName && held.Region == row.Region && held.Zone == row.Zone &&
		held.OS == row.OS && held.Arch == row.Arch && held.Labels == row.Labels && held.Default == row.Default &&
		(held.StartedAt != 0 || row.StartedAt == 0) && (held.FinishedAt != 0 || row.FinishedAt == 0)
}

// putStream files row and answers its id, and whether this write set its started_at and
// its finished_at.
func putStream(ctx context.Context, st stmts, row Stream) (id int64, started, finished bool, err error) {
	name := []any{row.Namespace, row.PodName, row.ContainerName, row.ContainerID}
	var wasStarted, wasFinished sql.NullInt64
	err = st.QueryRow(ctx, stmtSelectStreamState, name...).Scan(&id, &wasStarted, &wasFinished)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = st.QueryRow(ctx, stmtInsertStream, row.Namespace, row.PodName, row.PodUID, row.ContainerName, row.Default, row.ContainerID,
			nullable(row.StartedAt), nullable(row.FinishedAt), row.NodeName, row.Region, row.Zone, row.OS, row.Arch, row.Labels).Scan(&id)
		return id, err == nil && row.StartedAt != 0, err == nil && row.FinishedAt != 0, err
	case err != nil: // coverage:ignore filed just read the same row; only the file failing between reaches it
		return 0, false, false, err
	}
	_, err = st.Exec(ctx, stmtUpdateStream, append(name, row.NodeName, row.Region, row.Zone, row.OS, row.Arch, row.Labels,
		nullable(row.StartedAt), nullable(row.FinishedAt), row.Default)...)
	return id, err == nil && !wasStarted.Valid && row.StartedAt != 0, err == nil && !wasFinished.Valid && row.FinishedAt != 0, err
}

// PodStreams is every stream the file holds of the pod namespace/pod, of the pod podUID
// alone unless it is empty: a later pod of one name is another pod.
func (s *Store) PodStreams(ctx context.Context, namespace, pod, podUID string) ([]Stream, error) {
	var out []Stream
	err := s.with(ctx, func(ctx context.Context, st stmts) error {
		rows, err := st.Query(ctx, stmtSelectPodStreams, namespace, pod, podUID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			row, err := scanStream(rows)
			if err != nil { // coverage:ignore a STRICT row always scans into these fields
				return err
			}
			out = append(out, row)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("pod streams: %w", err)
	}
	return out, nil
}

// scanStream reads one row of streamColumns.
func scanStream(rows *sql.Rows) (Stream, error) {
	var row Stream
	var started, finished sql.NullInt64
	err := rows.Scan(&row.ID, &row.Namespace, &row.PodName, &row.PodUID, &row.ContainerName, &row.Default, &row.ContainerID,
		&started, &finished, &row.NodeName, &row.Region, &row.Zone, &row.OS, &row.Arch, &row.Labels)
	row.StartedAt, row.FinishedAt = started.Int64, finished.Int64
	return row, err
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
