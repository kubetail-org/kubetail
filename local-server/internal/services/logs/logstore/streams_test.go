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
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// app is the instance containerd://1 of web/api-7f9c's app container.
func app() Stream {
	return Stream{
		Namespace: "web", PodName: "api-7f9c", ContainerName: "app", ContainerID: "containerd://1",
		StartedAt: second(1), PodUID: "uid-api",
	}
}

// An instance is one row however often it is filed, and filing it again sets a time the
// file did not know, never what names it.
func TestPutStreamsInsertsOnceAndLearnsTheTimes(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	sidecar := app()
	sidecar.ContainerName, sidecar.ContainerID = "istio-proxy", "containerd://2"

	ids, err := s.PutStreams(t.Context(), []Stream{app(), sidecar})
	require.NoError(t, err)
	require.Len(t, ids, 2)
	assert.NotEqual(t, ids[0], ids[1])

	done := app()
	done.FinishedAt = second(9)
	again, err := s.PutStreams(t.Context(), []Stream{done})
	require.NoError(t, err)
	assert.Equal(t, ids[:1], again)

	assert.Equal(t, 2, streamsIn(t, s))
	started, finished := timesOf(t, s, ids[0])
	assert.Equal(t, second(1), started)
	assert.Equal(t, second(9), finished)
}

// timesOf is the stream id's started_at and finished_at, zero when unknown.
func timesOf(t *testing.T, s *Store, id int64) (started, finished int64) {
	t.Helper()
	using(t, s, func(f *file) {
		require.NoError(t, f.readDB.QueryRow(`SELECT coalesce(started_at, 0), coalesce(finished_at, 0) FROM streams WHERE id = ?`, id).Scan(&started, &finished))
	})
	return started, finished
}

// second is s seconds past 10:00 on 2026-10-08, in unix nanoseconds.
func second(s int64) int64 {
	return 1_791_453_600_000_000_000 + s*1_000_000_000
}

// Filing rows the file already holds as they are, or finishing rows it holds finished,
// takes no write lock: they pass while another connection holds it.
func TestUnchangedStreamsTakeNoWrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m := NewManager(dir, testRetention)
	t.Cleanup(func() { assert.NoError(t, m.Close()) })
	s, err := m.OpenOrCreate(1)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, s.Close()) })
	sidecar := app()
	sidecar.ContainerName, sidecar.ContainerID = "istio-proxy", "containerd://2"
	finished := app()
	finished.ContainerID, finished.FinishedAt = "containerd://0", second(0)
	ids, err := s.PutStreams(t.Context(), []Stream{finished, app(), sidecar})
	require.NoError(t, err)

	locker, err := sql.Open("sqlite", filepath.Join(dir, "1.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, locker.Close()) })
	lock, err := locker.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, lock.Close()) })
	_, err = lock.ExecContext(t.Context(), "BEGIN IMMEDIATE")
	require.NoError(t, err)

	again, err := s.PutStreams(t.Context(), []Stream{finished, app(), sidecar})
	require.NoError(t, err)
	assert.Equal(t, ids, again)
	_, err = lock.ExecContext(t.Context(), "ROLLBACK")
	require.NoError(t, err)
}

// A filing whose write the file refuses fails whole: the insert, the update of a time it
// learns, and the trim of a stream it finishes.
func TestAFilingTheFileRefusesFails(t *testing.T) {
	t.Parallel()
	unstarted, done := app(), app()
	unstarted.StartedAt = 0
	done.FinishedAt = second(5)
	for name, c := range map[string]struct {
		op, table string
		held      []Stream
		put       Stream
	}{
		"the insert": {"INSERT", "streams", nil, app()},
		"the update": {"UPDATE", "streams", []Stream{unstarted}, app()},
		"the trim":   {"DELETE", "lines", []Stream{app()}, done},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			ids, err := s.PutStreams(t.Context(), c.held)
			require.NoError(t, err)
			for _, id := range ids {
				write(t, s, Fill{Stream: id, Lines: lines(at(6, 0))})
			}
			refuse(t, s, c.op, c.table)

			_, err = s.PutStreams(t.Context(), []Stream{c.put})
			assert.ErrorContains(t, err, "put streams: ")
			assert.ErrorContains(t, err, "refused")
		})
	}
}
