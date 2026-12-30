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
	"slices"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
)

// objectWatch is one watch of the mirror's objects of one kind.
type objectWatch = *cluster.Stream[cluster.ClusterCachedDataObjectCollectionWatchFrame]

// view is a tail's watch on the mirror: what can change which instances the tail reads.
type view struct {
	// pods watches the pods of the view's namespaces, and no others.
	pods objectWatch
	// workloads watches each kind between a source and its pods: a Deployment's pod
	// can reach the mirror before its ReplicaSet does.
	workloads []objectWatch
	// nodes watches the nodes when a filter names a label: a node that leaves the
	// zone a view filters on ends its pod's stream, with no pod frame.
	nodes objectWatch
	// stop ends every watch.
	stop context.CancelFunc
}

// watch opens the view's watches on the cache cacheID, which last until the tail
// closes. Their frames wait for step 14, which makes each an event of the tail's loop.
// Frames settle: the first of a burst arms one wait of settings.settle, the frames
// after it share it, and one reconcile follows. A watch that ends clean, as a cache's
// clear ends it, is opened again; one that fails ends the tail.
func (t *tail) watch(ctx context.Context, cacheID cluster.ClusterCacheID) error {
	ctx, stop := context.WithCancel(ctx)
	v := &view{stop: stop}
	t.view = v
	data := t.s.clusters.CachedData()
	scope := t.start.scope
	namespaces := scope.namespaces()
	var err error
	if v.pods, err = data.WatchObjectCollectionByNamespaces(ctx, t.id, cacheID, "v1", "pods", namespaces); err != nil {
		return err
	}
	for _, kind := range scope.workloadKinds() {
		w, err := data.WatchObjectCollectionByNamespaces(ctx, t.id, cacheID, kind.apiVersion, kind.resource, namespaces)
		if err != nil {
			return err
		}
		v.workloads = append(v.workloads, w)
	}
	labels := slices.ContainsFunc(scope.Filters, func(f ScopeFilter) bool { return filterLabels[f.Field] != "" })
	if labels {
		if v.nodes, err = data.WatchObjectCollection(ctx, t.id, cacheID, "v1", "nodes"); err != nil {
			return err
		}
	}
	return nil
}

// reconcile turns the view into readers. It resolves the scope again, starts a reader
// for each instance that joined, from the tail's start or its position, and stops the
// reader of each that left. It runs after a mirror event, a node change, a reader's
// end and a retry. Once the tail is open, it alone starts or stops a reader.
//
// A source leaves the view once gone by UID: a pod of its name with another UID is
// another pod. A mirror still syncing is asked again after settings.retry, and until
// the view resolves again nothing is read.
func (t *tail) reconcile(ctx context.Context) error {
	panic("not implemented: step 14")
}
