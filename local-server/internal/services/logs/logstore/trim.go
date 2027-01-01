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
	"time"
)

// trimFinished trims the stream id to its finished_at when it has one. It answers
// whether it removed anything and, when it did, the last moment it kept.
func trimFinished(ctx context.Context, st stmts, id int64) (cut int64, trimmed bool, err error) {
	var finished sql.NullInt64
	if err := st.QueryRow(ctx, stmtSelectFinishedAt, id).Scan(&finished); err != nil || !finished.Valid {
		return 0, false, err
	}
	trimmed, err = trim(ctx, st, id, finished.Int64)
	return FinishedBy(finished.Int64) - 1, trimmed, err
}

// restart is one restart of a container, by the ids of its instances before and after.
type restart struct{ namespace, podName, containerName, lastID, currentID string }

// dropUnproven drops, from the last instance of r when the current one started in or
// before the second the last one finished in, what the current one may have written
// from the second it started in. Both wrote there, so a line's moment cannot tell them
// apart: in one second, or from an earlier one when the node's clock was set back between
// them. A chunk is one instance's: one that starts before the second is the last
// instance's own, and one that starts in or past it goes, for a read of the previous log
// to bring back what was. at_end goes too, since the end a read reached may be the current
// instance's.
func dropUnproven(ctx context.Context, st stmts, r restart) error {
	var id, startedAt int64
	err := st.QueryRow(ctx, stmtSelectRestart, r.namespace, r.podName, r.containerName, r.lastID, r.currentID).Scan(&id, &startedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil: // coverage:ignore the filing just wrote the same table; only the file failing between reaches it
		return err
	}
	for _, stmt := range []stmtID{stmtDropUnprovenLines, stmtDropUnprovenChunks} {
		if _, err := st.Exec(ctx, stmt, id, startOfSecond(startedAt)); err != nil {
			return err
		}
	}
	_, err = st.Exec(ctx, stmtClearAtEnd, id)
	return err
}

// unproven is whether what a read of the plain log returned for the stream id, in a
// chunk starting at from, may be the next instance's: one that starts in or past the
// second id finished and the next instance started in. A restart moves the plain log
// to the next instance, so a tailer it passed by follows that one, and a page's read
// begun before it may have read it.
func unproven(ctx context.Context, st stmts, id int64, from Pos) (bool, error) {
	var finishedAt int64
	err := st.QueryRow(ctx, stmtSelectRestarted, id).Scan(&finishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && from.TS >= startOfSecond(finishedAt), err
}

// startOfSecond is the first nanosecond of ts's second.
func startOfSecond(ts int64) int64 { return ts - ts%int64(time.Second) }

// FinishedBy is the moment an instance that finished at finishedAt had finished by:
// the end of finishedAt's second, where the trim cuts its stream. A container status's
// times are whole seconds and a line's are nanoseconds.
func FinishedBy(finishedAt int64) int64 { return startOfSecond(finishedAt) + int64(time.Second) }

// trim cuts the stream id to the instance that finished at finishedAt, and is
// whether it removed anything. The cut is FinishedBy: the lines past it, which the next instance wrote under a lagging mirror's id, go, and the
// chunks are cut to the last line left. A trim that removed anything clears at_end,
// since the end that read reached was the next instance's. What the next instance wrote
// inside that second, or from an earlier one on a clock set back, is dropUnproven's.
func trim(ctx context.Context, st stmts, id, finishedAt int64) (bool, error) {
	cut := FinishedBy(finishedAt) - 1
	removed := int64(0)
	for _, stmt := range []stmtID{stmtTrimLines, stmtTrimChunks, stmtCutChunks} {
		res, err := st.Exec(ctx, stmt, id, cut)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		if err != nil { // coverage:ignore the sqlite driver's RowsAffected never fails
			return false, err
		}
		removed += n
	}
	if removed == 0 {
		return false, nil
	}
	_, err := st.Exec(ctx, stmtClearAtEnd, id)
	return true, err
}
