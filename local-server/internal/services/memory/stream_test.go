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

package memory

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

func (h *harness) watch(t *testing.T, cluster apimeta.ClusterID) *Stream[MemoryCollectionWatchFrame] {
	t.Helper()
	st, err := h.svc.WatchCollectionByCluster(t.Context(), &cluster)
	require.NoError(t, err)
	return st
}

// next is the watch's next frame, as its type and the memory's name.
func next(t *testing.T, st *Stream[MemoryCollectionWatchFrame]) (apimeta.CollectionWatchFrameType, string) {
	t.Helper()
	f := testutil.Recv(t, st.Frames, "a memory frame")
	if f.Memory == nil {
		return f.Type, ""
	}
	return f.Type, f.Memory.Name
}

func expect(t *testing.T, st *Stream[MemoryCollectionWatchFrame], typ apimeta.CollectionWatchFrameType, name string) {
	t.Helper()
	gotType, gotName := next(t, st)
	assert.Equal(t, typ, gotType)
	assert.Equal(t, name, gotName)
}

// A second cluster's changes never arrive: each is followed by one of this
// cluster's, which must be the next frame.
func TestMemoriesWatch(t *testing.T) {
	h := newHarness(t)
	h.save(t, clusterA, "first")
	h.global(t, "shared")

	st := h.watch(t, clusterA)
	expect(t, st, apimeta.CollectionWatchFrameAdded, "first")
	expect(t, st, apimeta.CollectionWatchFrameAdded, "shared")
	expect(t, st, apimeta.CollectionWatchFrameBookmark, "")

	h.save(t, clusterB, "elsewhere")
	h.save(t, clusterA, "second")
	expect(t, st, apimeta.CollectionWatchFrameAdded, "second")

	require.NoError(t, h.svc.Save(t.Context(), clusterA, "second", "rewritten", ""))
	expect(t, st, apimeta.CollectionWatchFrameModified, "second")

	require.NoError(t, h.svc.Forget(t.Context(), clusterA, "first"))
	expect(t, st, apimeta.CollectionWatchFrameDeleted, "first")

	_, err := h.svc.Update(t.Context(), h.get(t, clusterB, "elsewhere").ID, input(nil, "elsewhere"))
	require.NoError(t, err)
	expect(t, st, apimeta.CollectionWatchFrameAdded, "elsewhere")
}

// With no cluster record at all, the global memories are still read and changed. A
// cluster's own never arrive: each is followed by a global one, which must be the next
// frame.
func TestAWatchOfNoClusterIsTheGlobalMemoriesAlone(t *testing.T) {
	h := newHarness(t)
	h.save(t, clusterA, "own")
	h.global(t, "shared")

	st, err := h.svc.WatchCollectionByCluster(t.Context(), nil)
	require.NoError(t, err)
	expect(t, st, apimeta.CollectionWatchFrameAdded, "shared")
	expect(t, st, apimeta.CollectionWatchFrameBookmark, "")

	h.save(t, clusterA, "another")
	h.global(t, "second")
	expect(t, st, apimeta.CollectionWatchFrameAdded, "second")

	exec(t, h.db, `DELETE FROM clusters`)
	h.db.Notify(appdb.KeyClusters)
	h.global(t, "third")
	expect(t, st, apimeta.CollectionWatchFrameAdded, "third")

	require.NoError(t, h.svc.Clear(t.Context(), nil))
	for range 3 {
		f := testutil.Recv(t, st.Frames, "a memory frame")
		assert.Equal(t, apimeta.CollectionWatchFrameDeleted, f.Type)
	}
}

func TestAClustersDeleteLeavesItsWatchAsDeleted(t *testing.T) {
	h := newHarness(t)
	h.save(t, clusterA, "n")
	st := h.watch(t, clusterA)
	expect(t, st, apimeta.CollectionWatchFrameAdded, "n")
	expect(t, st, apimeta.CollectionWatchFrameBookmark, "")

	exec(t, h.db, `DELETE FROM clusters WHERE id = ?`, string(clusterA))
	h.db.Notify(appdb.KeyClusters)
	expect(t, st, apimeta.CollectionWatchFrameDeleted, "n")
}

// The chat is off the wire, so a change to it alone sends nothing: the next frame is the save that follows.
func TestAChangeOffTheWireSendsNoFrame(t *testing.T) {
	h := newHarness(t)
	exec(t, h.db, `INSERT INTO chats (id, cluster_id, mode, sandbox_json, permission_mode, provider, model, created_at, updated_at) VALUES ('c', ?, 'chat', '{}', 'manual', 'fake', 'fake', 0, 0)`, string(clusterA))
	require.NoError(t, h.svc.Save(t.Context(), clusterA, "n", "b", "c"))
	st := h.watch(t, clusterA)
	expect(t, st, apimeta.CollectionWatchFrameAdded, "n")
	expect(t, st, apimeta.CollectionWatchFrameBookmark, "")

	exec(t, h.db, `DELETE FROM chats WHERE id = 'c'`)
	h.db.Notify(appdb.KeyChats)
	h.save(t, clusterA, "next")
	expect(t, st, apimeta.CollectionWatchFrameAdded, "next")
}

func TestAWatchEndsWithTheService(t *testing.T) {
	h := newHarness(t)
	st := h.watch(t, clusterA)
	expect(t, st, apimeta.CollectionWatchFrameBookmark, "")

	require.NoError(t, h.svc.stop(t.Context()))
	testutil.WaitClosed(t, st.Frames, "the frames")
	require.NoError(t, st.Err())

	_, err := h.svc.WatchCollectionByCluster(t.Context(), new(clusterA))
	require.ErrorIs(t, err, ErrStopping)
}

// A watch whose reader stops reading still ends with the service, in its
// snapshot or in a change: more frames wait than the buffer of one holds, so a
// send blocks until the stop.
func TestAWatchNobodyReadsEndsWithTheService(t *testing.T) {
	for _, inSnapshot := range []bool{true, false} {
		h := newHarness(t)
		if inSnapshot {
			insertModelMemories(t, h.db, "a", "b", "c", "d")
		}
		st := h.watch(t, clusterA)
		if !inSnapshot {
			expect(t, st, apimeta.CollectionWatchFrameBookmark, "")
			insertModelMemories(t, h.db, "a", "b", "c", "d")
			h.db.Notify(appdb.KeyMemories)
		}
		expect(t, st, apimeta.CollectionWatchFrameAdded, "a")

		require.NoError(t, h.svc.stop(t.Context()))
		for range st.Frames {
		}
		require.NoError(t, st.Err())
	}
}

// A read that fails after the snapshot ends the watch with its reason.
func TestAWatchWhoseReadFailsEndsWithItsReason(t *testing.T) {
	h := newHarness(t)
	h.save(t, clusterA, "n")
	st := h.watch(t, clusterA)
	expect(t, st, apimeta.CollectionWatchFrameAdded, "n")
	expect(t, st, apimeta.CollectionWatchFrameBookmark, "")

	unscannable(t, h.db)
	h.db.Notify(appdb.KeyMemories)
	testutil.WaitClosed(t, st.Frames, "the frames")
	require.ErrorContains(t, st.Err(), "scan memory")
}

// insertModelMemories files the model's memories under clusterA in one
// transaction, so a watch reads them all in one pass.
func insertModelMemories(t *testing.T, db *appdb.DB, names ...string) {
	t.Helper()
	tx, err := db.Write.Begin()
	require.NoError(t, err)
	for _, name := range names {
		_, err := tx.Exec(`INSERT INTO memories (id, cluster_id, name, body, written_by, created_at, updated_at)
		VALUES (?, ?, ?, 'b', 'model', 0, 0)`, appdb.NewID(), string(clusterA), name)
		require.NoError(t, err)
	}
	require.NoError(t, tx.Commit())
}

// Each memory a clear takes arrives as Deleted on the watch.
func TestAClearLeavesItsWatchAsDeleted(t *testing.T) {
	h := newHarness(t)
	h.save(t, clusterA, "n")
	st := h.watch(t, clusterA)
	expect(t, st, apimeta.CollectionWatchFrameAdded, "n")
	expect(t, st, apimeta.CollectionWatchFrameBookmark, "")

	require.NoError(t, h.svc.Clear(t.Context(), new(clusterA)))
	expect(t, st, apimeta.CollectionWatchFrameDeleted, "n")
}

func TestMemoryCollectionWatchFrameIDIsItsMemory(t *testing.T) {
	t.Parallel()

	assert.Nil(t, MemoryCollectionWatchFrame{Type: apimeta.CollectionWatchFrameBookmark}.ID())
	frame := MemoryCollectionWatchFrame{Type: apimeta.CollectionWatchFrameAdded, Memory: &Memory{ID: "m1"}}
	assert.Equal(t, new(MemoryID("m1")), frame.ID())
}
