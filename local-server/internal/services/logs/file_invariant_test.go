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

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// fileBreaks is every way one instance's part of the file breaks the file's
// invariant: a chunk holds every line the kubelet served inside its range and no
// other, and a link between two chunks says the kubelet held nothing between them.
// served is every line the kubelet served of the instance, at the place it served it.
// The seeded runs that write the file check it after every change (step 6).
func fileBreaks(ctx context.Context, file *logstore.Store, row int64, served []logstore.Line) (problems, error) {
	var chunks []logstore.Chunk
	var saved []logstore.Line
	err := file.Read(ctx, func(r logstore.Reader) error {
		var err error
		if chunks, err = r.Chunks(row); err != nil {
			return err
		}
		return r.Lines(row, logstore.Oldest, logstore.Newest, func(l logstore.Line) bool {
			saved = append(saved, l)
			return true
		})
	})
	if err != nil {
		return nil, err
	}

	var found problems
	inChunk := func(p logstore.Pos) bool {
		return slices.ContainsFunc(chunks, func(c logstore.Chunk) bool { return p.Compare(c.From) >= 0 && p.Compare(c.To) <= 0 })
	}
	for _, l := range saved {
		if inChunk(l.Pos) && !slices.Contains(served, l) {
			found.add("the file holds %+v inside a chunk, which the kubelet never served", l)
		}
	}
	for _, l := range served {
		if inChunk(l.Pos) && !slices.Contains(saved, l) {
			found.add("a chunk lacks %+v, which the kubelet served inside its range", l)
		}
	}
	for _, c := range chunks {
		switch {
		case c.Prev == nil:
			continue
		case c.Prev.Compare(c.From) >= 0:
			found.add("the chunk at %+v links to %+v, not before it", c.From, *c.Prev)
		case !slices.ContainsFunc(served, func(l logstore.Line) bool { return l.Pos == *c.Prev }):
			found.add("the chunk at %+v links to %+v, which the kubelet never served", c.From, *c.Prev)
		}
		for _, l := range served {
			if l.Compare(*c.Prev) > 0 && l.Compare(c.From) < 0 {
				found.add("the chunk at %+v links to %+v across %+v, which the kubelet served", c.From, *c.Prev, l)
			}
		}
	}
	return found, nil
}

// The file check passes a file that holds what the kubelet served, and fails one
// with a chunk that claims a line the kubelet never served, one that lacks a line
// inside its range, a link across a line, and a link to a line that is not an
// earlier one the kubelet served.
func TestTheFileCheckFindsABrokenFile(t *testing.T) {
	t.Parallel()
	line := func(sec, ord int, msg string) logstore.Line {
		return logstore.Line{TS: at(time.Duration(sec) * time.Second).UnixNano(), Ord: ord, Message: msg}
	}
	served := []logstore.Line{line(1, 0, "a"), line(2, 0, "b"), line(2, 1, "c"), line(3, 0, "d")}
	for _, tc := range []struct {
		name  string
		fills []logstore.Fill
		want  int
	}{
		{"what the kubelet served", []logstore.Fill{{Lines: served}}, 0},
		{"two reads, linked", []logstore.Fill{{Lines: served[:2]}, {Lines: served[2:], Prev: &served[1].Pos}}, 0},
		{"two reads, apart", []logstore.Fill{{Lines: served[:1]}, {Lines: served[3:]}}, 0},
		{"a line the kubelet never served", []logstore.Fill{{Lines: []logstore.Line{served[0], line(1, 1, "x"), served[1]}}}, 1},
		{"a changed message", []logstore.Fill{{Lines: []logstore.Line{served[0], line(2, 0, "x")}}}, 2},
		{"a line missing inside a chunk", []logstore.Fill{{Lines: []logstore.Line{served[0], served[1], served[3]}}}, 1},
		{"a link across a line", []logstore.Fill{{Lines: served[:1]}, {Lines: served[2:], Prev: &served[0].Pos}}, 1},
		{"a link to itself", []logstore.Fill{{Lines: served[:2]}, {Lines: served[2:], Prev: &served[2].Pos}}, 1},
		{"a link to a line never served", []logstore.Fill{{Lines: served[:3]}, {Lines: served[3:], Prev: &logstore.Pos{TS: line(2, 0, "").TS, Ord: 5}}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := logstore.NewManager(t.TempDir(), testRetention)
			t.Cleanup(func() { assert.NoError(t, m.Close()) })
			file, err := m.OpenOrCreate(1)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, file.Close()) })
			rows, err := file.PutStreams(t.Context(), []logstore.Stream{rowOf("web-1", "app")})
			require.NoError(t, err)
			for _, fill := range tc.fills {
				fill.Stream = rows[0]
				_, err := file.Write(t.Context(), []logstore.Fill{fill}, false)
				require.NoError(t, err)
			}

			found, err := fileBreaks(t.Context(), file, rows[0], served)
			require.NoError(t, err)
			assert.Len(t, found, tc.want, "%v", found)
		})
	}
}
