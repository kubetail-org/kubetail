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
	"maps"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// A tail whose open panics gives back its place in the service, so Close does not wait
// for it.
func TestATailWhoseOpenPanicsLeavesTheService(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), newLogServer())
	svc.set.now = func() time.Time { panic("boom") }

	assert.PanicsWithValue(t, "boom", func() {
		_, _ = svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: web1Scope, Since: timeAt(0)})
	})

	closed := make(chan error, 1)
	go func() { closed <- svc.Close() }()
	assert.NoError(t, testutil.Recv(t, closed, "the service's close"))
}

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

	assert.Empty(t, rowsOf(t, f, "prod", "web-9"))
	assert.Len(t, rowsOf(t, f, "prod", "web-1"), 1)
}

// Close ends a page and a tail that are open, and returns once the page has answered
// and the tail's stream has ended: the page fails with the close, the tail's frames
// close though nobody takes them, with an error and no Ended frame (G42), and a page or
// a tail asked for after is refused.
func TestCloseEndsAnOpenPageAndTail(t *testing.T) {
	t.Parallel()
	server := newLogServer()
	server.Add("prod/web-1/app", logstest.LineEvery(3)...)
	server.Add("prod/web-2/app", logstest.LineEvery(3)...)
	// The page's first GET is held until the test ends: the page waits on it.
	held, release := make(chan struct{}), make(chan struct{})
	server.OnRequest = func(n int) {
		if n == 0 {
			close(held)
			<-release
		}
	}
	svc, _ := serviceOver(t, sharedMirror(t), server)
	t.Cleanup(func() { close(release) })
	page := make(chan error, 1)
	go func() {
		_, err := svc.Fetch(t.Context(), "7", FetchRequest{Sources: podSource("web-2", false, "app").Sources, PageFrom: PageFromFirst, Since: timeAt(0)})
		page <- err
	}()
	testutil.RecvClosed(t, held, "the page's GET")
	tail, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: web1Scope, Since: timeAt(0)})
	require.NoError(t, err)

	require.NoError(t, svc.Close())

	assert.ErrorIs(t, testutil.Recv(t, page, "the page's end"), errServiceClosed)
	// Close waited for the tail's stream, so its frames are closed already.
	for open := true; open; {
		var f TailFrame
		select {
		case f, open = <-tail.Frames.Frames:
			assert.Nil(t, f.Ended)
		default:
			t.Fatal("Close returned before the tail's frames closed")
		}
	}
	assert.ErrorIs(t, tail.Frames.Err(), logstore.ErrClosed)
	_, err = svc.Fetch(t.Context(), "7", FetchRequest{Sources: web1Scope.Sources, PageFrom: PageFromFirst})
	assert.ErrorIs(t, err, logstore.ErrClosed)
	_, err = svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: web1Scope, Since: timeAt(0)})
	assert.ErrorIs(t, err, logstore.ErrClosed)
}

// Close returns only once no goroutine of an open tail is left. The view's forwards
// and the claim's watch of the record each return after their watch ends, and in each
// case the watches one join waits for take an hour to end. The bubble's clock moves
// only while every goroutine waits, so no wait on Close's path lasts that long: a
// watch Close does not wait for is still open when it returns.
func TestCloseLeavesNoGoroutineOfATail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		slow func(resource string) bool
	}{
		{"the view's watches", func(resource string) bool { return resource != "clusters" }},
		{"the claim's watch", func(resource string) bool { return resource == "clusters" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := webMirror(t)
				f.lease = inMemory(outageBackend())
				var mu sync.Mutex
				open := map[string]int{}
				f.watching = func(resource string) func() {
					mu.Lock()
					defer mu.Unlock()
					open[resource]++
					return func() {
						if tc.slow(resource) {
							time.Sleep(time.Hour)
						}
						mu.Lock()
						defer mu.Unlock()
						open[resource]--
					}
				}
				svc := New(f, t.TempDir(), testRetention)
				t.Cleanup(func() { assert.NoError(t, svc.Close()) })
				_, err := svc.TailFromCursor(t.Context(), "7", TailRequest{Scope: web1Scope, Since: timeAt(0)})
				require.NoError(t, err)
				synctest.Wait()
				mu.Lock()
				opened := maps.Clone(open)
				mu.Unlock()
				require.Positive(t, opened["pods"], "the view watches the pods")
				require.Positive(t, opened["clusters"], "the claim watches the record")

				require.NoError(t, svc.Close())

				mu.Lock()
				defer mu.Unlock()
				for resource, n := range open {
					assert.Zero(t, n, "a watch of %s was open when Close returned", resource)
				}
			})
		})
	}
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
	svc.mu.Lock()
	defer svc.mu.Unlock()
	assert.NotContains(t, svc.caches, int64(4), "a removed cache keeps no entry")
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
