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

package logs

//lint:file-ignore U1000 the engine's skeleton: a body not built yet is what calls this

import (
	"context"
	"sync/atomic"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
)

// coverer is the reader's side of its instance's syncer: a *logsync.Handle, or a
// script in a test.
type coverer interface {
	Cover(ctx context.Context, d logsync.Demand) (logsync.Outcome, error)
	Walked()
}

// lineReader is what a page reads one stream's lines through: a reader, or a script in
// a test.
type lineReader interface {
	next(ctx context.Context, n int) (readerResult, error)
}

// A reader hands out one stream's saved lines from a place, newer or older. It reads
// the file and never writes it. At a gap it sends its syncer a demand and walks again
// when the demand ends. A page and a tail walk the file the same way; a tail's reader
// goes on at the live end.
type reader struct {
	file   logsync.File
	syncer coverer
	// st is the instance read, which names each record, and row its row in the file.
	st  stream
	row int64
	at  logstore.Pos
	dir logline.Direction
	// far is the caller's far bound, nil for none.
	far  *logstore.Pos
	keep func(ts int64, message string) bool
	// from is the line the reader goes on from, nil when it starts at no line.
	from *logsync.PassedLine
	// hole is a hole the reader owes a line it has not given yet: one it passed with
	// lines the test rejected, a replaced timestamp's, or that of a tail's edge that is
	// a moment with no line.
	hole *logline.Gap
	// proved is the range the last demand proved empty, which the next walk alone
	// crosses.
	proved *logsync.Proved
	budget *walkBudget
	// lookBytes is what one look for a hole may read.
	lookBytes int64
}

// stop is why a reader's walk stopped. edge is where a Cut, a Failed or a Replaced
// walk stopped, nil when it proved nothing; cause says why it stopped Cut, End or
// Failed.
type stop struct {
	kind  stopKind
	edge  *logstore.Pos
	cause error
}

type stopKind int

const (
	// stopFull is the reader having the n lines asked for.
	stopFull stopKind = iota
	// stopFar is the reader reaching the caller's far bound.
	stopFar
	// stopEnd is the stream giving no more this way.
	stopEnd
	// stopCut is the syncer reading no further for this caller: a limit, a loud second,
	// or the walk's byte budget.
	stopCut
	// stopFailed is the syncer's tries spent.
	stopFailed
	// stopReplaced is the mirror no longer showing the instance where the read asked
	// for it. It cuts the page at its edge as stopCut does, so the next page resolves
	// again; it is not stopEnd.
	stopReplaced
	// stopLive is the reader at the live end: the follow has saved every line it
	// received. A page ends there; a tail waits for the next commit.
	stopLive
)

// readerResult is how one call of a reader went: its lines in its direction's order,
// and why it stopped.
type readerResult struct {
	st      stream
	records []logline.Record
	// passed holds each record's line as the file stores it: a sum taken from the
	// record would be of a message the page may cap or redact.
	passed []logsync.PassedLine
	stop   stop
	// first and last are the first and the last line it read, kept or not, which the
	// cursor goes on from. Nil when it read none.
	first, last *logsync.PassedLine
	// hole is a hole it passed that no kept line carried, nil with none. The cursor
	// keeps it for the next page, and the window's last page names it in a notice.
	hole *logline.Gap
	// replaced is the call giving a replaced timestamp again. Its lines then stand in
	// place of the position the reader came with, which names a line that is gone.
	replaced bool
	// chunks are the chunks its records came from, oldest first, which a page stamps
	// up to its cut.
	chunks []logstore.Chunk
}

// next is up to n lines the caller's test keeps, and why the walk stopped. It walks the
// file, demands each gap it meets that is live or the follow's, and walks again, until
// it has n lines or another stop. After each walk it tells the syncer it has walked.
//
// A walk is one read transaction, so it sees one state of the file. It crosses from one
// span to the next only through a link, a lost gap or the range the last demand proved,
// and never passes a line it did not read. A walk that spends the byte budget stops Cut
// at its last line.
//
// Each walk first looks for the line it goes on from. Where a chunk marked replaced
// begins at that line's timestamp, and the file holds no line at its position with its
// sum, a read that did not join has replaced that timestamp's lines. The walk then
// gives every line of the timestamp again, from its far side in the reader's direction
// (G47). The check is the reader's own, so it holds whoever caused the read: its own
// demand, another caller's, or the follow. With no sum, the position alone is checked.
//
// A hole belongs to the later in time of the two lines it lies between, whichever way
// the walk reads (holeBefore, G21). A replaced timestamp's is its oldest line's. Going
// older the reader meets that line last, and owes the hole until it gives it.
func (r *reader) next(ctx context.Context, n int) (readerResult, error) {
	panic("not implemented: step 4")
}

// walkBudget is the bytes a page's walks may still read from the file, shared by its
// readers.
type walkBudget struct{ left atomic.Int64 }
