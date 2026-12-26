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
	"errors"
	"testing"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pod is gone when the cache's own mirror, read active and trusted, lacks it.
// Anything less sure — another cache active, one still syncing, one that holds no
// pods, a cache the service no longer knows — answers nothing gone, since a stream
// removed is gone for good.
func TestPodsGoneAsksTheCachesMirror(t *testing.T) {
	t.Parallel()
	uids := []string{"uid-web-1", "uid-gone"}
	for name, tc := range map[string]struct {
		change  func(f *fakeService)
		cache   int64
		want    []string
		wantErr string
	}{
		"a cache that cannot be read": {cache: unreadableCache, wantErr: "db closed"},
		"pods that cannot be read": {
			change:  func(f *fakeService) { f.queryErr, f.queryErrOn = errors.New("db closed"), "json_each" },
			wantErr: "db closed",
		},
		"the active cache":     {want: []string{"uid-gone"}},
		"a cache not active":   {cache: 99},
		"a cache that is gone": {cache: goneCache},
		"a cache that syncs":   {change: func(f *fakeService) { f.health = cluster.ClusterCacheHealth{Reason: "Connecting"} }},
		"a cache with no pods": {change: func(f *fakeService) { f.store = newMirror(t).store }},
		"a cache it cannot read": {
			change:  func(f *fakeService) { f.healthErr = errors.New("unreadable") },
			wantErr: "unreadable",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, f := serviceOver(t, sharedMirror(t), newLogServer())
			if tc.change != nil {
				tc.change(f)
			}
			cache := int64(f.active.Cache.ID)
			if tc.cache != 0 {
				cache = tc.cache
			}

			gone, err := svc.podsGone(t.Context(), cache, uids)

			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, gone)
		})
	}
}

// The service tells its log files which pods are gone, so a sweep removes a gone pod's
// streams that hold nothing, and leaves a live pod's.
func TestASweepRemovesTheStreamsOfGonePods(t *testing.T) {
	t.Parallel()
	svc, f := serviceOver(t, sharedMirror(t), newLogServer())
	gone := rowOf("web-9", "app")
	seed(t, svc, f, gone)
	seed(t, svc, f, rowOf("web-1", "app"))

	sweepFile(t, svc, f)

	assert.Empty(t, rowsOf(t, svc, f, "web-9"))
	assert.Len(t, rowsOf(t, svc, f, "web-1"), 1)
}

// Only a panic of code not built yet is recovered: any other goes on, and a call that
// does not panic keeps its own answer.
func TestRecoverUnbuiltLetsAnyOtherPanicGoOn(t *testing.T) {
	t.Parallel()
	recovered := func(p any) (err error) {
		defer recoverUnbuilt(&err)
		if p == nil {
			return errors.New("its own")
		}
		panic(p)
	}

	assert.EqualError(t, recovered(nil), "its own")
	assert.EqualError(t, recovered("not implemented: step 9"), "logs: not implemented: step 9")
	assert.PanicsWithValue(t, "index out of range", func() { _ = recovered("index out of range") })
	assert.PanicsWithValue(t, 7, func() { _ = recovered(7) })
}

// Clear empties a cache's log file and leaves it usable; Remove retires it for good.
func TestClearAndRemoveReachTheCachesFile(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), newLogServer())
	file, err := svc.files.OpenOrCreate(4)
	require.NoError(t, err)
	require.NoError(t, file.Close())

	require.NoError(t, svc.Clear(4))
	file, err = svc.files.OpenOrCreate(4)
	require.NoError(t, err)
	require.NoError(t, file.Close())

	require.NoError(t, svc.Remove(4))
	_, err = svc.files.OpenOrCreate(4)
	assert.ErrorIs(t, err, logstore.ErrRemoved)
}

// Every page of one file shares its registry, and a closed service makes none.
func TestAFilesRegistryIsMadeOnceAndNotAfterClose(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc := New(f, t.TempDir(), testRetention)

	first, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)
	second, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)
	assert.Same(t, first, second)

	require.NoError(t, svc.Close())
	_, err = svc.registry("7", f.active.Cache.ID, "")
	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// A clear closes the file's registry, and the next page makes another.
func TestAClearClosesTheFilesRegistry(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	first, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)

	require.NoError(t, svc.Clear(int64(f.active.Cache.ID)))
	second, err := svc.registry("7", f.active.Cache.ID, "")
	require.NoError(t, err)
	assert.NotSame(t, first, second)
}

// A registry the manager cannot open a file for is not made.
func TestARegistryWithNoFileIsNotMade(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	require.NoError(t, svc.files.Remove(int64(f.active.Cache.ID)))

	_, err := svc.registry("7", f.active.Cache.ID, "")
	assert.Error(t, err)
}
