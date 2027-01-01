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
	"encoding/json"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
)

// stmtID names one statement of the file's table.
type stmtID int

const (
	stmtInsertStream stmtID = iota
	stmtUpdateStream
	stmtSelectStreamState
	stmtSelectStream
	stmtDefaultUnsettled
	stmtMoveDefault
	stmtSelectPodStreams
	stmtSelectChunks
	stmtInsertLine
	stmtInsertChunk
	stmtMarkAtBeginning
	stmtMarkAtEnd
	stmtLinkChunk
	stmtDropLinesAt
	stmtMoveChunksPast
	stmtDropChunksAt
	stmtEndChunksBefore
	stmtUnlinkFrom
	stmtSelectFinishedAt
	stmtTrimLines
	stmtTrimChunks
	stmtCutChunks
	stmtClearAtEnd
	stmtSelectRestart
	stmtSelectRestarted
	stmtDropUnprovenLines
	stmtDropUnprovenChunks
	stmtWalkForward
	stmtWalkBackward
	stmtAnyLineForward
	stmtAnyLineBackward
	stmtEvictLines
	stmtSelectOverlapping
	stmtEvictChunk
	stmtSelectChunkBounds
	stmtSelectChunkEndingAt
	stmtSelectChunk
	stmtCloseOpenChunks
	stmtCloseChunk
	stmtStampChunks
	stmtStreamExists
	stmtReplacedIn
	stmtStreamBytes
	stmtCandidates
	stmtEmptyStreams
	stmtRemoveStreams
)

// statements is every statement the store runs, each on the pool its callers need: a
// read a write runs inside its transaction is OnBoth, since on the reader it would miss
// the transaction's own writes.
var statements = []sqlstmt.Statement{
	stmtInsertStream: sqlstmt.OnWriter(`
		INSERT INTO streams (
			namespace, pod_name, pod_uid, container_name, is_default, container_id,
			started_at, finished_at, node_name, region, zone, os, arch, labels_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`),
	// The place, the labels and whether the container is the pod's default follow the
	// mirror while the pod is there; a time once known is kept, since an instance
	// starts and stops once. A row already so writes nothing, so a page over streams
	// that did not change commits no write.
	stmtUpdateStream: sqlstmt.OnWriter(`
		UPDATE streams SET
			node_name = ?5, region = ?6, zone = ?7, os = ?8, arch = ?9, labels_json = ?10, is_default = ?13,
			started_at = coalesce(started_at, ?11),
			finished_at = coalesce(finished_at, ?12)
		WHERE namespace = ?1 AND pod_name = ?2 AND container_name = ?3 AND container_id = ?4
			AND ((node_name, region, zone, os, arch, labels_json, is_default) IS NOT (?5, ?6, ?7, ?8, ?9, ?10, ?13)
				OR started_at IS NULL AND ?11 IS NOT NULL
				OR finished_at IS NULL AND ?12 IS NOT NULL)`),
	// A pod has one default container, so filing one moves the mark onto every
	// instance of it and off every other container's.
	stmtMoveDefault: sqlstmt.OnWriter(`
		UPDATE streams SET is_default = (container_name = ?4)
		WHERE namespace = ?1 AND pod_name = ?2 AND pod_uid = ?3 AND is_default <> (container_name = ?4)`),
	stmtSelectStreamState: sqlstmt.OnBoth(`
		SELECT id, started_at, finished_at FROM streams
		WHERE namespace = ? AND pod_name = ? AND container_name = ? AND container_id = ?`),
	stmtSelectStream: sqlstmt.OnReader(`
		SELECT ` + streamColumns + ` FROM streams
		WHERE namespace = ? AND pod_name = ? AND container_name = ? AND container_id = ?`),
	// Whether stmtMoveDefault would move the mark.
	stmtDefaultUnsettled: sqlstmt.OnReader(`
		SELECT EXISTS (
			SELECT 1 FROM streams
			WHERE namespace = ?1 AND pod_name = ?2 AND pod_uid = ?3 AND is_default <> (container_name = ?4)
		)`),
	stmtSelectPodStreams: sqlstmt.OnReader(`
		SELECT ` + streamColumns + ` FROM streams
		WHERE namespace = ?1 AND pod_name = ?2 AND (?3 = '' OR pod_uid = ?3)
		ORDER BY container_name, started_at DESC, id DESC`),
	// Every chunk's pattern is '', which the chunk statements name so the unique
	// index on (stream_id, pattern, from_ns, from_ord) serves them.
	stmtSelectChunks: sqlstmt.OnBoth(`
		SELECT ` + chunkColumns + ` FROM chunks
		WHERE stream_id = ?1 AND pattern = ''
		ORDER BY from_ns, from_ord, id`),
	stmtInsertLine: sqlstmt.OnWriter(`
		INSERT OR IGNORE INTO lines (stream_id, ts_ns, ord, message) VALUES (?, ?, ?, ?)`),
	// Two fills of one gap can start at one line, as two pages with different limits
	// read it, and so can a fill and a tail, and a tail extends its own chunk through
	// the same insert: the row keeps the later end, with its at_end, either's beginning
	// mark and link, since every claim each made holds, and stays open while a tail
	// writes it. Neither touches read_at, which Write and a page stamp apart.
	stmtInsertChunk: sqlstmt.OnWriter(`
		INSERT INTO chunks (
			stream_id, pattern, from_ns, from_ord, to_ns, to_ord, prev_ns, prev_ord,
			backend, at_beginning, at_end, is_open, byte_count, is_replaced
		) VALUES (?, '', ?, ?, ?, ?, ?, ?, 'kubelet', ?, ?, ?, ?, ?)
		ON CONFLICT (stream_id, pattern, from_ns, from_ord) DO UPDATE SET
			at_end = CASE
				WHEN (excluded.to_ns, excluded.to_ord) > (to_ns, to_ord) THEN excluded.at_end
				WHEN (excluded.to_ns, excluded.to_ord) = (to_ns, to_ord) THEN max(at_end, excluded.at_end)
				ELSE at_end END,
			to_ord = CASE WHEN (excluded.to_ns, excluded.to_ord) > (to_ns, to_ord) THEN excluded.to_ord ELSE to_ord END,
			to_ns = max(to_ns, excluded.to_ns),
			byte_count = max(byte_count, excluded.byte_count),
			at_beginning = max(at_beginning, excluded.at_beginning),
			prev_ns = coalesce(prev_ns, excluded.prev_ns),
			prev_ord = coalesce(prev_ord, excluded.prev_ord),
			is_open = max(is_open, excluded.is_open),
			is_replaced = max(is_replaced, excluded.is_replaced)
		RETURNING id, to_ns, to_ord, at_end, is_open, byte_count`),
	stmtMarkAtBeginning: sqlstmt.OnWriter(`
		UPDATE chunks SET at_beginning = 1
		WHERE stream_id = ?1 AND pattern = '' AND from_ns = ?2 AND from_ord = ?3`),
	stmtMarkAtEnd: sqlstmt.OnWriter(`
		UPDATE chunks SET at_end = 1
		WHERE stream_id = ?1 AND pattern = '' AND to_ns = ?2 AND to_ord = ?3`),
	stmtLinkChunk: sqlstmt.OnWriter(`
		UPDATE chunks SET prev_ns = ?4, prev_ord = ?5
		WHERE stream_id = ?1 AND pattern = '' AND from_ns = ?2 AND from_ord = ?3`),
	// Clearing the timestamp ?2 for a replacement (clearTimestamp): its lines go, a
	// chunk that starts in it starts at its first line past it, one that lies wholly in
	// it goes, and one that ends in it ends at its last line before it. A chunk moved off
	// it drops its replacement mark, which was that timestamp's. A link to a line in it
	// goes, since that line may be gone. A chunk that runs across the timestamp
	// keeps its claim, which the new lines hold. A chunk whose start past it is another
	// chunk's goes too (OR IGNORE): the other claims from there.
	stmtDropLinesAt: sqlstmt.OnWriter(`DELETE FROM lines WHERE stream_id = ?1 AND ts_ns = ?2`),
	stmtMoveChunksPast: sqlstmt.OnWriter(`
		UPDATE OR IGNORE chunks SET at_beginning = 0, is_replaced = 0, prev_ns = NULL, prev_ord = NULL, (from_ns, from_ord) = (
			SELECT ts_ns, ord FROM lines l
			WHERE l.stream_id = chunks.stream_id AND l.ts_ns > ?2 AND (l.ts_ns, l.ord) <= (chunks.to_ns, chunks.to_ord)
			ORDER BY ts_ns, ord LIMIT 1
		)
		WHERE stream_id = ?1 AND pattern = '' AND from_ns = ?2 AND to_ns > ?2`),
	stmtDropChunksAt: sqlstmt.OnWriter(`DELETE FROM chunks WHERE stream_id = ?1 AND pattern = '' AND from_ns = ?2`),
	stmtEndChunksBefore: sqlstmt.OnWriter(`
		UPDATE chunks SET at_end = 0, (to_ns, to_ord) = (
			SELECT ts_ns, ord FROM lines l
			WHERE l.stream_id = chunks.stream_id AND l.ts_ns < ?2 AND (l.ts_ns, l.ord) >= (chunks.from_ns, chunks.from_ord)
			ORDER BY ts_ns DESC, ord DESC LIMIT 1
		)
		WHERE stream_id = ?1 AND pattern = '' AND to_ns = ?2 AND from_ns < ?2`),
	stmtUnlinkFrom: sqlstmt.OnWriter(`
		UPDATE chunks SET prev_ns = NULL, prev_ord = NULL
		WHERE stream_id = ?1 AND pattern = '' AND prev_ns = ?2`),
	stmtSelectFinishedAt: sqlstmt.OnBoth(`SELECT finished_at FROM streams WHERE id = ?`),
	stmtTrimLines:        sqlstmt.OnWriter(`DELETE FROM lines WHERE stream_id = ?1 AND ts_ns > ?2`),
	stmtTrimChunks:       sqlstmt.OnWriter(`DELETE FROM chunks WHERE stream_id = ?1 AND from_ns > ?2`),
	// A chunk that starts before the cut keeps its first line, so a line is left to end
	// it at.
	stmtCutChunks: sqlstmt.OnWriter(`
		UPDATE chunks SET (to_ns, to_ord) = (
			SELECT ts_ns, ord FROM lines l
			WHERE l.stream_id = chunks.stream_id AND l.ts_ns <= ?2
				AND (l.ts_ns, l.ord) >= (chunks.from_ns, chunks.from_ord)
			ORDER BY ts_ns DESC, ord DESC LIMIT 1
		)
		WHERE stream_id = ?1 AND to_ns > ?2`),
	stmtClearAtEnd: sqlstmt.OnWriter(`UPDATE chunks SET at_end = 0 WHERE stream_id = ?`),
	// The container's last instance, and when its current one started, when that was in or
	// before the second the last one finished in: in an earlier second, the node's clock
	// was set back.
	stmtSelectRestart: sqlstmt.OnWriter(`
		SELECT l.id, c.started_at FROM streams l JOIN streams c
			ON c.namespace = l.namespace AND c.pod_name = l.pod_name AND c.container_name = l.container_name
				AND c.started_at / 1000000000 <= l.finished_at / 1000000000
		WHERE l.namespace = ?1 AND l.pod_name = ?2 AND l.container_name = ?3 AND l.container_id = ?4 AND c.container_id = ?5`),
	// Whether a later instance started in the second p finished in. Two that started in one
	// second go by id, since the file holds the earlier first, and so does a p whose start is
	// unknown.
	stmtSelectRestarted: sqlstmt.OnWriter(`
		SELECT p.finished_at FROM streams p JOIN streams n
			ON n.namespace = p.namespace AND n.pod_name = p.pod_name AND n.container_name = p.container_name
				AND n.pod_uid = p.pod_uid AND n.started_at / 1000000000 = p.finished_at / 1000000000
				AND (n.started_at, n.id) > (coalesce(p.started_at, n.started_at), p.id)
		WHERE p.id = ? LIMIT 1`),
	// A chunk from before the second may run into it, and claims its lines there. With no
	// such chunk the comparison is NULL, and every line goes.
	stmtDropUnprovenLines: sqlstmt.OnWriter(`
		DELETE FROM lines WHERE stream_id = ?1 AND ts_ns >= ?2 AND ((ts_ns, ord) <= (
			SELECT to_ns, to_ord FROM chunks WHERE stream_id = ?1 AND from_ns < ?2
			ORDER BY to_ns DESC, to_ord DESC LIMIT 1
		)) IS NOT TRUE`),
	stmtDropUnprovenChunks: sqlstmt.OnWriter(`DELETE FROM chunks WHERE stream_id = ?1 AND from_ns >= ?2`),
	// One walk of lines_stream_position each way, which the index answers in order.
	stmtWalkForward: sqlstmt.OnReader(`
		SELECT ts_ns, ord, message FROM lines
		WHERE stream_id = ?1 AND (ts_ns, ord) > (?2, ?3) AND (ts_ns, ord) <= (?4, ?5)
		ORDER BY ts_ns, ord`),
	stmtWalkBackward: sqlstmt.OnReader(`
		SELECT ts_ns, ord, message FROM lines
		WHERE stream_id = ?1 AND (ts_ns, ord) < (?2, ?3) AND (ts_ns, ord) >= (?4, ?5)
		ORDER BY ts_ns DESC, ord DESC`),
	// The position index alone answers it: no message is read.
	stmtAnyLineForward: sqlstmt.OnReader(`
		SELECT 1 FROM lines
		WHERE stream_id = ?1 AND (ts_ns, ord) > (?2, ?3) AND (ts_ns, ord) <= (?4, ?5)
		LIMIT 1`),
	stmtAnyLineBackward: sqlstmt.OnReader(`
		SELECT 1 FROM lines
		WHERE stream_id = ?1 AND (ts_ns, ord) < (?2, ?3) AND (ts_ns, ord) >= (?4, ?5)
		LIMIT 1`),
	// One range of the position index, which the caller cuts around the lines other
	// chunks claim.
	stmtEvictLines: sqlstmt.OnWriter(`
		DELETE FROM lines WHERE stream_id = ?1 AND (ts_ns, ord) >= (?2, ?3) AND (ts_ns, ord) <= (?4, ?5)`),
	// Fills of one range can overlap: each chunk sharing a line with ?6's range.
	stmtSelectOverlapping: sqlstmt.OnBoth(`
		SELECT from_ns, from_ord, to_ns, to_ord FROM chunks
		WHERE stream_id = ?1 AND id <> ?6 AND (to_ns, to_ord) >= (?2, ?3) AND (from_ns, from_ord) <= (?4, ?5)
		ORDER BY from_ns, from_ord`),
	stmtEvictChunk: sqlstmt.OnWriter(`DELETE FROM chunks WHERE id = ?`),
	// An open chunk is never evicted: its tail writes it back from what it holds of it,
	// and one evicted under the tail would come back claiming the evicted lines. Nor is
	// one read since the cutoff.
	stmtSelectChunkBounds: sqlstmt.OnBoth(`
		SELECT stream_id, from_ns, from_ord, to_ns, to_ord FROM chunks
		WHERE id = ?1 AND is_open = 0 AND (read_at IS NULL OR read_at < ?2)`),
	// An open chunk is its tailer's alone to extend.
	stmtSelectChunkEndingAt: sqlstmt.OnBoth(`
		SELECT ` + chunkColumns + ` FROM chunks
		WHERE stream_id = ? AND pattern = '' AND to_ns = ? AND to_ord = ? AND is_open = 0`),
	stmtSelectChunk:     sqlstmt.OnWriter(`SELECT ` + chunkColumns + ` FROM chunks WHERE id = ?`),
	stmtCloseOpenChunks: sqlstmt.OnWriter(`UPDATE chunks SET is_open = 0 WHERE is_open = 1`),
	stmtCloseChunk:      sqlstmt.OnWriter(`UPDATE chunks SET is_open = 0 WHERE id = ?`),
	stmtStreamExists:    sqlstmt.OnWriter(`SELECT 1 FROM streams WHERE id = ?`),
	// Each timestamp from ?2 to ?3 a replacement holds: its chunk starts there, marked.
	stmtReplacedIn: sqlstmt.OnWriter(`
		SELECT DISTINCT from_ns FROM chunks
		WHERE stream_id = ?1 AND pattern = '' AND from_ns BETWEEN ?2 AND ?3 AND is_replaced = 1`),
	stmtStreamBytes: sqlstmt.OnReader(`SELECT stream_id, sum(byte_count) FROM chunks GROUP BY stream_id`),
	// A never-read chunk goes before a read one: the oldest line first among the
	// never-read, the oldest stamp first among the read.
	stmtCandidates: sqlstmt.OnReader(`
		SELECT id, stream_id, byte_count FROM chunks
		WHERE is_open = 0 AND (read_at IS NULL OR read_at < ?1)
		ORDER BY read_at IS NOT NULL, read_at, from_ns, from_ord, id`),
	// A stream with no pod uid is never asked about, so never removed.
	stmtEmptyStreams: sqlstmt.OnReader(`
		SELECT id, pod_uid FROM streams s
		WHERE pod_uid <> '' AND NOT EXISTS (SELECT 1 FROM chunks c WHERE c.stream_id = s.id)`),
	// The chunk count is read again, since a fill may have written one since.
	stmtRemoveStreams: sqlstmt.OnWriter(`
		DELETE FROM streams
		WHERE id IN (SELECT value FROM json_each(?)) AND NOT EXISTS (SELECT 1 FROM chunks c WHERE c.stream_id = streams.id)`),
	// A chunk stamped within the interval keeps its stamp, so a page re-reading it
	// writes nothing.
	stmtStampChunks: sqlstmt.OnWriter(`
		UPDATE chunks SET read_at = ?1
		WHERE id IN (SELECT value FROM json_each(?2)) AND (read_at IS NULL OR read_at <= ?1 - ?3)`),
}

// idList is ids as the one JSON argument a statement reads through json_each.
func idList(ids []int64) string {
	arg, _ := json.Marshal(ids) // a list of integers always marshals
	return string(arg)
}

// chunkColumns is a chunk row as chunksOf reads it.
const chunkColumns = `
	id, from_ns, from_ord, to_ns, to_ord, prev_ns, prev_ord, at_beginning, at_end, is_open, byte_count,
	coalesce(read_at, 0), is_replaced`

// streamColumns is a stream row as scanStream reads it.
const streamColumns = `
	id, namespace, pod_name, pod_uid, container_name, is_default, container_id,
	started_at, finished_at, node_name, region, zone, os, arch, labels_json`
