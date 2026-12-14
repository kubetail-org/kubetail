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

package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/layout"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/lifecycle"
)

// The cluster reconciles read the kubeconfig on their first pass and defer while it
// reports unread, which is a state only this ordering keeps them out of: Start reads
// synchronously, so a service started after it always observes a read. Reversed, every
// record would observe its context absent and orphan itself — a mass write, not a
// pause — and the guards in cluster are the only thing that would stand between the
// reordering and that.
func TestAppStartsKubeconfigBeforeTheClusterService(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	assert.Less(t, partIndex(t, a, "kubeconfig service"), partIndex(t, a, "cluster service"))
}

// The logs service owns the log files and is built over the cluster service, so it
// closes first; the cache pass still removes a cache's file through it after that.
func TestAppAddsTheLogsServiceAfterTheClusterService(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	assert.Greater(t, partIndex(t, a, "logs service"), partIndex(t, a, "cluster service"))
}

// The Kubetail Cloud connector holds app.db's statements and a revocation's goroutine,
// so it is a part that closes before app.db does.
func TestAppClosesTheKubetailCloudConnectorBeforeAppDB(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	assert.Greater(t, partIndex(t, a, "kubetail cloud service"), partIndex(t, a, "app.db"))
}

// The memory service starts before the chat service and so stops after it: a
// turn reads the index and saves through it until the chat service has stopped.
func TestTheMemoryServiceOutlivesTheChatService(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	assert.Less(t, partIndex(t, a, "memory service"), partIndex(t, a, "chat service"))
}

// The monitor is built after the chat service, over the cluster service, so it
// stops before either; it starts and stops with the app.
func TestTheMonitorIsBuiltAfterTheChatService(t *testing.T) {
	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	assert.Less(t, partIndex(t, a, "cluster service"), partIndex(t, a, "monitor"))
	assert.Less(t, partIndex(t, a, "chat service"), partIndex(t, a, "monitor"))
	stop, err := a.Start(t.Context())
	require.NoError(t, err)
	require.NoError(t, stop(t.Context()))
}

// partIndex returns where the named part sits in start order.
func partIndex(t *testing.T, a *App, name string) int {
	t.Helper()
	i := slices.IndexFunc(a.rt.parts, func(p lifecycle.Part) bool { return p.Name == name })
	require.GreaterOrEqual(t, i, 0, "no part named %q", name)
	return i
}

// A constructor failing after the open closes the file. A service's statements fail
// to prepare on a database whose migration is recorded but whose tables are gone.
func TestAppClosesTheDatabaseWhenAConstructorFails(t *testing.T) {
	t.Parallel()

	for table, service := range map[string]string{"clusters": "cluster", "approvals": "chat", "memories": "memory", "env_vars": "variables"} {
		t.Run(service, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(serverDir(t, dir), "app.db")
			db, err := appdb.Open(path, 0)
			require.NoError(t, err)
			_, err = db.Write.Exec(`DROP TABLE ` + table)
			require.NoError(t, err)
			require.NoError(t, db.Close())

			_, err = New(t.Context(), withDirs(t, Config{Folders: layout.Folders{Data: dir}}))
			require.ErrorContains(t, err, table)
			assert.NoFileExists(t, path+"-wal")
		})
	}
}
